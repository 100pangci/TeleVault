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
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type dirPolicy int

const (
	dirAny dirPolicy = iota
	dirTrusted
	dirPrivate
)

func openDirectory(name string, create bool, policy dirPolicy) (int, error) {
	if create {
		if err := os.MkdirAll(name, 0o700); err != nil {
			return -1, fmt.Errorf("create directory: %w", err)
		}
	}
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, fmt.Errorf("open directory: %w", err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		unix.Close(fd)
		return -1, fmt.Errorf("stat directory: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		unix.Close(fd)
		return -1, errors.New("not a directory")
	}
	switch policy {
	case dirPrivate:
		if info.Uid != uint32(os.Geteuid()) || info.Mode&0o077 != 0 {
			unix.Close(fd)
			return -1, errors.New("directory must be private and owned by the agent")
		}
	case dirTrusted:
		if info.Mode&0o022 != 0 {
			unix.Close(fd)
			return -1, errors.New("directory must not be writable by group or others")
		}
	}
	return fd, nil
}

func openDirectoryAt(parent int, name string) (int, error) {
	fd, err := unix.Openat2(parent, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW,
		Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH,
	})
	if err != nil {
		return -1, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		unix.Close(fd)
		return -1, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		unix.Close(fd)
		return -1, errors.New("not a directory")
	}
	return fd, nil
}

func openSubdirectory(rootFD int, subdirectory string, create bool) (int, error) {
	current, err := unix.Openat(rootFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("copy mount directory handle: %w", err)
	}
	for _, component := range splitSubdirectory(subdirectory) {
		next, openErr := openDirectoryAt(current, component)
		if openErr != nil && errors.Is(openErr, unix.ENOENT) && create {
			if mkdirErr := unix.Mkdirat(current, component, 0o750); mkdirErr != nil && !errors.Is(mkdirErr, unix.EEXIST) {
				unix.Close(current)
				return -1, fmt.Errorf("create destination: %w", mkdirErr)
			}
			next, openErr = openDirectoryAt(current, component)
		}
		unix.Close(current)
		if openErr != nil {
			return -1, fmt.Errorf("open destination: %w", openErr)
		}
		current = next
	}
	return current, nil
}

func splitSubdirectory(value string) []string {
	var parts []string
	start := 0
	for index := 0; index <= len(value); index++ {
		if index == len(value) || value[index] == '/' {
			parts = append(parts, value[start:index])
			start = index + 1
		}
	}
	return parts
}

type sourceFile struct {
	file *os.File
	info unix.Stat_t
}

func openSource(stagingFD int, request Request) (*sourceFile, error) {
	taskFD, err := openDirectoryAt(stagingFD, request.Task)
	if err != nil {
		return nil, fmt.Errorf("open task directory: %w", err)
	}
	defer unix.Close(taskFD)
	fd, err := unix.Openat(taskFD, request.Name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open staged file: %w", err)
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("stat staged file: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return nil, errors.New("staged path is not a regular file")
	}
	if info.Size < 0 || info.Size != request.Size {
		unix.Close(fd)
		return nil, errors.New("staged file size does not match the request")
	}
	file := os.NewFile(uintptr(fd), request.Name)
	if file == nil {
		unix.Close(fd)
		return nil, errors.New("invalid staged file descriptor")
	}
	return &sourceFile{file: file, info: info}, nil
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

// copyToTemp writes below the fixed destination directory handle, verifies the
// digest while copying, then synchronizes the temporary file before any
// commit attempt. The caller owns cleanup of the returned temporary name.
func copyToTemp(ctx context.Context, source *sourceFile, destinationFD int, request Request) (string, error) {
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
	limited := io.LimitReader(&contextReader{ctx: ctx, reader: source.file}, request.Size+1)
	written, err := io.CopyBuffer(io.MultiWriter(file, hasher), limited, make([]byte, 1<<20))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("copy staged file: %w", err)
	}
	if written != request.Size {
		return "", coded(codeSource, errors.New("staged file changed while copying"))
	}
	if digest := hex.EncodeToString(hasher.Sum(nil)); digest != request.SHA256 {
		return "", coded(codeSource, errors.New("staged file digest does not match the request"))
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

func verifyFinal(ctx context.Context, directoryFD int, name string, request Request) (unix.Stat_t, error) {
	fd, err := unix.Openat(directoryFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unix.Stat_t{}, err
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		unix.Close(fd)
		return unix.Stat_t{}, errors.New("invalid archived file descriptor")
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return unix.Stat_t{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Size != request.Size {
		return unix.Stat_t{}, errors.New("archived file already exists with different metadata")
	}
	hasher := sha256.New()
	read, err := io.Copy(hasher, &contextReader{ctx: ctx, reader: file})
	if err != nil {
		return unix.Stat_t{}, err
	}
	if read != request.Size || hex.EncodeToString(hasher.Sum(nil)) != request.SHA256 {
		return unix.Stat_t{}, errors.New("archived file already exists with different content")
	}
	return info, nil
}

func buildReceipt(backend *Backend, request Request, evidence *targetEvidence, info unix.Stat_t) receipt {
	value := receipt{
		Version:     receiptVersion,
		Task:        request.Task,
		Backend:     request.Backend,
		Name:        request.Name,
		SHA256:      request.SHA256,
		Size:        request.Size,
		Destination: path.Join(backend.MountPoint, backend.Subdirectory, request.Name),
		Mount: receiptMount{
			ID:     evidence.mountID,
			Point:  backend.MountPoint,
			Source: evidence.mountSource,
			FSType: evidence.fsType,
		},
		Committed: time.Unix(info.Mtim.Sec, info.Mtim.Nsec).UTC().Format(time.RFC3339Nano),
	}
	if evidence.volume != nil {
		value.Volume = &receiptVolume{
			Number: evidence.volume.number,
			Path:   evidence.volume.path,
			Device: evidence.volume.device,
			Inode:  evidence.volume.inode,
		}
	}
	return value
}

func requiredSpace(size, reserve int64) (uint64, error) {
	if size < 0 || reserve < 0 {
		return 0, errors.New("invalid space requirement")
	}
	if uint64(size) > math.MaxUint64-uint64(reserve) {
		return 0, errors.New("space requirement overflow")
	}
	return uint64(size) + uint64(reserve), nil
}

func availableSpace(info *unix.Statfs_t) uint64 {
	unit := info.Frsize
	if unit <= 0 {
		unit = info.Bsize
	}
	if unit <= 0 {
		return 0
	}
	if info.Bavail > math.MaxUint64/uint64(unit) {
		return math.MaxUint64
	}
	return info.Bavail * uint64(unit)
}

func writable(directoryFD int) error {
	name, err := temporaryName("probe")
	if err != nil {
		return err
	}
	fd, err := unix.Openat(directoryFD, name,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("destination is not writable: %w", err)
	}
	if closeErr := unix.Close(fd); closeErr != nil {
		_ = unix.Unlinkat(directoryFD, name, 0)
		return fmt.Errorf("destination is not writable: %w", closeErr)
	}
	if err := unix.Unlinkat(directoryFD, name, 0); err != nil {
		return fmt.Errorf("clean writability probe: %w", err)
	}
	return nil
}

func (a *Agent) loadReceiptFile(name string) (receipt, []byte, bool, error) {
	fd, err := unix.Openat(a.receiptsFD, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return receipt{}, nil, false, nil
	}
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("open receipt: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		unix.Close(fd)
		return receipt{}, nil, false, errors.New("invalid receipt descriptor")
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return receipt{}, nil, false, fmt.Errorf("stat receipt: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Geteuid()) ||
		info.Mode&0o077 != 0 || info.Size < 0 || info.Size > 64<<10 {
		return receipt{}, nil, false, errors.New("unsafe receipt file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("read receipt: %w", err)
	}
	value, err := parseReceipt(data)
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("read receipt: %w", err)
	}
	return value, data, true, nil
}

func (a *Agent) loadReceipt(request Request) (receipt, []byte, bool, error) {
	return a.loadReceiptFile(receiptFile(request.Task, request.Backend, request.Name))
}

// loadTaskReceipts lists every file-level receipt that belongs to one staging
// task. This is used by the status query, which has no Name.
func (a *Agent) loadTaskReceipts(task string) ([]receipt, error) {
	duplicate, err := unix.Dup(a.receiptsFD)
	if err != nil {
		return nil, fmt.Errorf("open receipt directory: %w", err)
	}
	if _, err := unix.FcntlInt(uintptr(duplicate), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		unix.Close(duplicate)
		return nil, fmt.Errorf("open receipt directory: %w", err)
	}
	handle := os.NewFile(uintptr(duplicate), "receipts")
	if handle == nil {
		unix.Close(duplicate)
		return nil, errors.New("invalid receipt directory descriptor")
	}
	entries, err := handle.ReadDir(-1)
	handle.Close()
	if err != nil {
		return nil, fmt.Errorf("scan receipt directory: %w", err)
	}
	prefix := task + "-"
	var receipts []receipt
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		value, _, present, err := a.loadReceiptFile(name)
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		if value.Task != task || receiptFile(value.Task, value.Backend, value.Name) != name {
			return nil, errors.New("receipt key mismatch")
		}
		receipts = append(receipts, value)
	}
	return receipts, nil
}

// storeReceipt atomically installs the first receipt for one staged file. A
// concurrent or recovered process may already have installed the same
// request's receipt; that durable value wins and is returned byte-for-byte.
func (a *Agent) storeReceipt(request Request, data []byte) (string, error) {
	name := receiptFile(request.Task, request.Backend, request.Name)
	temporary, err := temporaryName(request.Task)
	if err != nil {
		return "", err
	}
	fd, err := unix.Openat(a.receiptsFD, temporary,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("create receipt: %w", err)
	}
	file := os.NewFile(uintptr(fd), temporary)
	if file == nil {
		unix.Close(fd)
		return "", errors.New("invalid receipt descriptor")
	}
	defer func() {
		_ = file.Close()
		_ = unix.Unlinkat(a.receiptsFD, temporary, 0)
	}()
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("write receipt: %w", err)
	}
	if err := unix.Fsync(fd); err != nil {
		return "", fmt.Errorf("synchronize receipt: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close receipt: %w", err)
	}

	installed := false
	if err := unix.Renameat2(a.receiptsFD, temporary, a.receiptsFD, name, uint(unix.RENAME_NOREPLACE)); err == nil {
		installed = true
	} else if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		if linkErr := unix.Linkat(a.receiptsFD, temporary, a.receiptsFD, name, 0); linkErr == nil {
			installed = true
			_ = unix.Unlinkat(a.receiptsFD, temporary, 0)
		} else if !errors.Is(linkErr, unix.EEXIST) {
			return "", fmt.Errorf("install receipt: %w", linkErr)
		}
	} else if !errors.Is(err, unix.EEXIST) {
		return "", fmt.Errorf("install receipt: %w", err)
	}
	_ = unix.Unlinkat(a.receiptsFD, temporary, 0)
	if installed {
		if err := syncDirectory(a.receiptsFD); err != nil {
			return "", fmt.Errorf("synchronize receipt directory: %w", err)
		}
	}

	existing, existingData, present, err := a.loadReceipt(request)
	if err != nil {
		return "", err
	}
	if present {
		if !receiptMatches(existing, request) {
			return "", errors.New("conflicting receipt for task")
		}
		return string(existingData), nil
	}
	return "", errors.New("receipt was not installed")
}
