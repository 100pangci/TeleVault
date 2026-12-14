//go:build linux

package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func openAbsoluteDirectory(name string) (int, error) {
	if name == "" || name[0] != '/' || name == "/" {
		return -1, errors.New("expected a non-root absolute directory")
	}
	return openDirectoryAllowRoot(name, unix.O_RDONLY)
}

// openDirectoryAllowRoot additionally accepts "/" for parent-directory
// inspection. Use O_PATH for metadata-only inspection and O_RDONLY for
// callers that need to read or operate on a directory.
func openDirectoryAllowRoot(name string, accessMode int) (int, error) {
	flags := accessMode | unix.O_DIRECTORY | unix.O_CLOEXEC
	if name == "/" {
		fd, err := unix.Open("/", flags, 0)
		if err != nil {
			return -1, fmt.Errorf("open filesystem root: %w", err)
		}
		return fd, nil
	}
	if name == "" || name[0] != '/' {
		return -1, errors.New("expected an absolute directory")
	}
	root, err := unix.Open("/", flags, 0)
	if err != nil {
		return -1, fmt.Errorf("open filesystem root: %w", err)
	}
	defer unix.Close(root)
	relative := strings.TrimPrefix(name, "/")
	fd, err := unix.Openat2(root, relative, &unix.OpenHow{
		Flags:   uint64(flags),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	})
	if err == nil {
		return fd, nil
	}
	if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.EOPNOTSUPP) {
		return -1, fmt.Errorf("open directory: %w", err)
	}
	return openAbsoluteDirectoryFallback(name, flags)
}

// openAbsoluteDirectoryFallback walks one component at a time with O_NOFOLLOW
// for kernels without openat2 support.
func openAbsoluteDirectoryFallback(name string, flags int) (int, error) {
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return -1, fmt.Errorf("open filesystem root: %w", err)
	}
	for _, part := range strings.Split(strings.TrimPrefix(name, "/"), "/") {
		next, openErr := unix.Openat(fd, part,
			flags|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if openErr != nil {
			return -1, fmt.Errorf("open directory component %q: %w", part, openErr)
		}
		fd = next
	}
	return fd, nil
}

func validChildName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\\\x00") && len(name) <= 255
}

// openChildDirectory opens or creates one directory entry below parent.
// noXDev refuses crossing into another mount, which keeps archive writes on
// the verified target filesystem.
func openChildDirectory(parent int, name string, create bool, noXDev bool) (int, error) {
	if !validChildName(name) {
		return -1, errors.New("invalid directory name")
	}
	resolve := uint64(unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS)
	if noXDev {
		resolve |= unix.RESOLVE_NO_XDEV
	}
	how := &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: resolve,
	}
	fd, err := unix.Openat2(parent, name, how)
	if errors.Is(err, unix.ENOENT) && create {
		if mkdirErr := unix.Mkdirat(parent, name, 0o750); mkdirErr != nil {
			if !errors.Is(mkdirErr, unix.EEXIST) {
				return -1, fmt.Errorf("create directory: %w", mkdirErr)
			}
		} else {
			if syncErr := syncDirectory(parent); syncErr != nil {
				return -1, fmt.Errorf("synchronize parent directory: %w", syncErr)
			}
		}
		fd, err = unix.Openat2(parent, name, how)
	}
	if err == nil {
		return fd, nil
	}
	if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.EOPNOTSUPP) {
		return -1, fmt.Errorf("open directory: %w", err)
	}
	return openChildDirectoryFallback(parent, name, create, noXDev)
}

func openChildDirectoryFallback(parent int, name string, create bool, noXDev bool) (int, error) {
	if create {
		if err := unix.Mkdirat(parent, name, 0o750); err != nil {
			if !errors.Is(err, unix.EEXIST) {
				return -1, fmt.Errorf("create directory: %w", err)
			}
		} else {
			if syncErr := syncDirectory(parent); syncErr != nil {
				return -1, fmt.Errorf("synchronize parent directory: %w", syncErr)
			}
		}
	}
	fd, err := unix.Openat(parent, name,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, fmt.Errorf("open directory: %w", err)
	}
	if noXDev {
		parentMount, parentOK := statMountID(parent)
		childMount, childOK := statMountID(fd)
		if !parentOK || !childOK || parentMount != childMount {
			unix.Close(fd)
			return -1, errors.New("directory crosses a mount point")
		}
	}
	return fd, nil
}

func statMountID(fd int) (uint64, bool) {
	var info unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &info); err != nil {
		return 0, false
	}
	if info.Mask&unix.STATX_MNT_ID == 0 || info.Mnt_id == 0 {
		return 0, false
	}
	return info.Mnt_id, true
}

// statUniqueMountID asks for the kernel's globally unique mount ID (Linux
// 6.8+). The field is absent on older kernels, in which case the caller falls
// back to the namespace mount ID plus the boot ID.
func statUniqueMountID(fd int) (uint64, bool) {
	var info unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID_UNIQUE, &info); err != nil {
		return 0, false
	}
	if info.Mask&unix.STATX_MNT_ID_UNIQUE == 0 || info.Mnt_id == 0 {
		return 0, false
	}
	return info.Mnt_id, true
}

func currentBootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("read boot ID: %w", err)
	}
	value := strings.TrimSpace(string(data))
	if len(value) < 8 || len(value) > 128 || unsafeText(value) ||
		strings.ContainsAny(value, "/\\\x00") {
		return "", errors.New("invalid boot ID")
	}
	return value, nil
}

func clampBytes(value uint64) int64 {
	if value > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(value)
}

func multiplyBytes(count uint64, unit int64) uint64 {
	if unit <= 0 {
		return 0
	}
	if count > math.MaxUint64/uint64(unit) {
		return math.MaxUint64
	}
	return count * uint64(unit)
}

func statFilesystem(fd int) (free, total int64, readOnly bool, err error) {
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(fd, &filesystem); err != nil {
		return 0, 0, false, fmt.Errorf("inspect filesystem: %w", err)
	}
	unit := filesystem.Frsize
	if unit <= 0 {
		unit = filesystem.Bsize
	}
	free = clampBytes(multiplyBytes(filesystem.Bavail, unit))
	total = clampBytes(multiplyBytes(filesystem.Blocks, unit))
	return free, total, filesystem.Flags&unix.ST_RDONLY != 0, nil
}

func checkWritableAccess(fd int) error {
	if err := unix.Faccessat(fd, ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS); err != nil {
		return fmt.Errorf("destination is not writable: %w", err)
	}
	return nil
}

func randomHex(bytesCount int) (string, error) {
	buffer := make([]byte, bytesCount)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate temporary name: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

func temporaryName(task string) (string, error) {
	suffix, err := randomHex(16)
	if err != nil {
		return "", err
	}
	prefix := task
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	return fmt.Sprintf(".televault-%s-%s.tmp", prefix, suffix), nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

const (
	copyRecheckBytes    = 16 << 20
	copyRecheckInterval = 2 * time.Second
)

// checkingReader revalidates the target periodically while a large file is
// copied. A mount or directory swap aborts the copy before commit.
type checkingReader struct {
	ctx     context.Context
	reader  io.Reader
	check   func() error
	amount  int64
	checked time.Time
}

func (r *checkingReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.check != nil && (r.amount >= copyRecheckBytes || time.Since(r.checked) >= copyRecheckInterval) {
		if err := r.check(); err != nil {
			return 0, err
		}
		r.amount = 0
		r.checked = time.Now()
	}
	read, err := r.reader.Read(buffer)
	r.amount += int64(read)
	return read, err
}

func openStagedFile(stageFD int, request Request) (*os.File, unix.Stat_t, error) {
	taskFD, err := openChildDirectory(stageFD, request.Task, false, true)
	if err != nil {
		return nil, unix.Stat_t{}, fmt.Errorf("open task directory: %w", err)
	}
	defer unix.Close(taskFD)
	fd, err := unix.Openat(taskFD, request.Name,
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, unix.Stat_t{}, fmt.Errorf("open staged file: %w", err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		unix.Close(fd)
		return nil, unix.Stat_t{}, fmt.Errorf("stat staged file: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return nil, unix.Stat_t{}, errors.New("staged path is not a regular file")
	}
	if info.Size < 0 || info.Size != request.Size {
		unix.Close(fd)
		return nil, unix.Stat_t{}, errors.New("staged file size does not match the request")
	}
	file := os.NewFile(uintptr(fd), request.Name)
	if file == nil {
		unix.Close(fd)
		return nil, unix.Stat_t{}, errors.New("invalid staged file descriptor")
	}
	return file, info, nil
}

type progressWriter struct {
	writer   io.Writer
	progress func(int64)
	written  int64
}

func (w *progressWriter) Write(buffer []byte) (int, error) {
	written, err := w.writer.Write(buffer)
	if written > 0 {
		w.written += int64(written)
		if w.progress != nil {
			w.progress(w.written)
		}
	}
	return written, err
}

// copyToTemp writes below the already-verified target directory, hashes while
// copying, and synchronizes the bytes before any commit attempt. The check
// callback revalidates the target periodically during long copies; progress is
// called with the cumulative copied byte count after each successful write.
// The caller owns cleanup of the returned temporary name.
func copyToTemp(ctx context.Context, source *os.File, destinationFD int, request Request, progress func(int64), check func() error) (string, error) {
	if request.Size == math.MaxInt64 {
		return "", errors.New("staged file is too large")
	}
	name, err := temporaryName(request.Task)
	if err != nil {
		return "", err
	}
	fd, err := unix.Openat(destinationFD, name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temporary file: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		unix.Close(fd)
		return "", errors.New("invalid temporary file descriptor")
	}
	closed := false
	cleanup := true
	defer func() {
		if !closed {
			_ = file.Close()
		}
		if cleanup {
			_ = unix.Unlinkat(destinationFD, name, 0)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(&checkingReader{
		ctx:    ctx,
		reader: source,
		check:  check,
	}, request.Size+1)
	writer := io.MultiWriter(file, hasher)
	if progress != nil {
		writer = &progressWriter{writer: writer, progress: progress}
	}
	written, err := io.CopyBuffer(writer, limited, make([]byte, 1<<20))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("copy staged file: %w", err)
	}
	if written != request.Size {
		return "", errors.New("staged file changed while copying")
	}
	if digest := hex.EncodeToString(hasher.Sum(nil)); digest != request.SHA256 {
		return "", errors.New("staged file digest does not match the request")
	}
	if err := unix.Fchmod(fd, 0o600); err != nil {
		return "", fmt.Errorf("set temporary file mode: %w", err)
	}
	if err := unix.Fsync(fd); err != nil {
		return "", fmt.Errorf("synchronize temporary file: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close temporary file: %w", err)
	}
	closed = true
	cleanup = false
	return name, nil
}

var errArchiveFileConflict = errors.New("archived file has different size or content")

// verifyFileAt re-reads name below directoryFD and verifies its size and
// digest. It is used for both the temporary file and an existing destination.
func verifyFileAt(ctx context.Context, directoryFD int, name string, size int64, digest string) (unix.Stat_t, error) {
	fd, err := unix.Openat(directoryFD, name,
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unix.Stat_t{}, err
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		unix.Close(fd)
		return unix.Stat_t{}, errors.New("invalid file descriptor")
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return unix.Stat_t{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return unix.Stat_t{}, errors.New("archived path is not a regular file")
	}
	directoryMount, directoryOK := statMountID(directoryFD)
	fileMount, fileOK := statMountID(fd)
	if !directoryOK || !fileOK || directoryMount != fileMount {
		return unix.Stat_t{}, errors.New("archived file crosses a mount point")
	}
	if info.Size != size {
		return unix.Stat_t{}, errArchiveFileConflict
	}
	hasher := sha256.New()
	read, err := io.Copy(hasher, &contextReader{ctx: ctx, reader: file})
	if err != nil {
		return unix.Stat_t{}, err
	}
	if read != size || hex.EncodeToString(hasher.Sum(nil)) != digest {
		return unix.Stat_t{}, errArchiveFileConflict
	}
	// The open descriptor may still refer to the old inode after a replacement.
	current, err := fileInfoAt(directoryFD, name)
	if err != nil || current.Dev != info.Dev || current.Ino != info.Ino ||
		current.Size != size || current.Ctim != info.Ctim || current.Mtim != info.Mtim {
		return unix.Stat_t{}, errors.New("archived file changed while verifying")
	}
	return info, nil
}

func commitTemporary(preparedFD int, temporary string, committedFD int, finalName string) error {
	err := unix.Renameat2(preparedFD, temporary, committedFD, finalName, uint(unix.RENAME_NOREPLACE))
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EEXIST) {
		return unix.EEXIST
	}
	if !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EOPNOTSUPP) {
		return err
	}
	// Hard links provide the same atomic no-clobber property on filesystems
	// without renameat2 support.
	if linkErr := unix.Linkat(preparedFD, temporary, committedFD, finalName, 0); linkErr != nil {
		return linkErr
	}
	if unlinkErr := unix.Unlinkat(preparedFD, temporary, 0); unlinkErr != nil {
		return unlinkErr
	}
	return nil
}

func syncDirectory(fd int) error {
	return unix.Fsync(fd)
}

func fileInfoAt(directoryFD int, name string) (unix.Stat_t, error) {
	var info unix.Stat_t
	if err := unix.Fstatat(directoryFD, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return unix.Stat_t{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return unix.Stat_t{}, errors.New("archived path is not a regular file")
	}
	return info, nil
}

// directoryUnchanged proves that name below parent is still the same
// directory as the open handle captured before the copy.
func directoryUnchanged(parentFD int, name string, expected unix.Stat_t) error {
	var current unix.Stat_t
	if err := unix.Fstatat(parentFD, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("destination directory disappeared: %w", err)
	}
	if current.Mode&unix.S_IFMT != unix.S_IFDIR ||
		current.Dev != expected.Dev || current.Ino != expected.Ino {
		return errors.New("destination directory changed during archive")
	}
	return nil
}

func modificationTime(info unix.Stat_t) time.Time {
	return time.Unix(info.Mtim.Sec, info.Mtim.Nsec).UTC()
}
