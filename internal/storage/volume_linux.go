//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/sys/unix"
)

type volumeEvidence struct {
	number int
	path   string
	device uint64
	inode  uint64
	size   int64
}

type targetEvidence struct {
	destFD      int
	destDevice  uint64
	destInode   uint64
	mountID     uint64
	mountPoint  string
	mountSource string
	fsType      string
	free        uint64
	volume      *volumeEvidence
}

func sameVolume(left, right *volumeEvidence) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.number == right.number &&
		left.path == right.path &&
		left.device == right.device &&
		left.inode == right.inode &&
		left.size == right.size
}

// latestVolume rescans the controlled directory on every call. Duplicate or
// malformed matching names are fatal; silently picking one could archive to
// the wrong source.
func latestVolume(directory string, expression *regexp.Regexp, group int) (*volumeEvidence, error) {
	fd, err := openDirectory(directory, false, dirTrusted)
	if err != nil {
		return nil, fmt.Errorf("open volume directory: %w", err)
	}
	handle := os.NewFile(uintptr(fd), directory)
	if handle == nil {
		unix.Close(fd)
		return nil, errors.New("invalid volume directory descriptor")
	}
	entries, readErr := handle.ReadDir(-1)
	if readErr != nil {
		handle.Close()
		return nil, fmt.Errorf("scan volume directory: %w", readErr)
	}

	candidates := make(map[int]*volumeEvidence)
	for _, entry := range entries {
		number, matched, err := volumeNumber(entry.Name(), expression, group)
		if err != nil {
			handle.Close()
			return nil, fmt.Errorf("volume %q: %w", entry.Name(), err)
		}
		if !matched {
			continue
		}
		if _, duplicate := candidates[number]; duplicate {
			handle.Close()
			return nil, fmt.Errorf("ambiguous volume number %d", number)
		}
		fileFD, err := unix.Openat(int(handle.Fd()), entry.Name(),
			unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			handle.Close()
			return nil, fmt.Errorf("open volume %q: %w", entry.Name(), err)
		}
		var info unix.Stat_t
		statErr := unix.Fstat(fileFD, &info)
		unix.Close(fileFD)
		if statErr != nil {
			handle.Close()
			return nil, fmt.Errorf("stat volume %q: %w", entry.Name(), statErr)
		}
		if info.Mode&unix.S_IFMT != unix.S_IFREG {
			handle.Close()
			return nil, fmt.Errorf("volume %q is not a regular file", entry.Name())
		}
		candidates[number] = &volumeEvidence{
			number: number,
			path:   canonicalPath(filepath.Join(directory, entry.Name())),
			device: info.Dev,
			inode:  info.Ino,
			size:   info.Size,
		}
	}
	handle.Close()
	if len(candidates) == 0 {
		return nil, errors.New("no matching volumes")
	}
	var selected *volumeEvidence
	for number, candidate := range candidates {
		if selected == nil || number > selected.number {
			selected = candidate
		}
	}
	return selected, nil
}

func readMountInfo() ([]mountEntry, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, fmt.Errorf("read mount table: %w", err)
	}
	if len(data) > 64<<20 {
		return nil, errors.New("mount table is too large")
	}
	return parseMountInfo(data)
}

func (a *Agent) observeTarget(
	ctx context.Context,
	backend *Backend,
	required uint64,
	create bool,
	previous *targetEvidence,
) (*targetEvidence, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var volume *volumeEvidence
	var err error
	if backend.Kind == KindVeraCrypt {
		volume, err = latestVolume(backend.ScanDir, backend.pattern(), backend.NumberGroup)
		if err != nil {
			return nil, fmt.Errorf("select volume: %w", err)
		}
	}

	mountFD, err := openDirectory(backend.MountPoint, false, dirAny)
	if err != nil {
		return nil, fmt.Errorf("open mount point: %w", err)
	}
	defer unix.Close(mountFD)
	var mountInfo unix.Stat_t
	if err := unix.Fstat(mountFD, &mountInfo); err != nil {
		return nil, fmt.Errorf("stat mount point: %w", err)
	}
	if mountInfo.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, errors.New("mount point is not a directory")
	}

	entry, err := a.mountEvidence(ctx, backend, mountFD, mountInfo, volume)
	if err != nil {
		return nil, err
	}

	destinationFD, err := openSubdirectory(mountFD, backend.Subdirectory, create)
	if err != nil {
		return nil, err
	}
	closeDestination := true
	defer func() {
		if closeDestination {
			unix.Close(destinationFD)
		}
	}()
	var destination unix.Stat_t
	if err := unix.Fstat(destinationFD, &destination); err != nil {
		return nil, fmt.Errorf("stat destination: %w", err)
	}
	if destination.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, errors.New("destination is not a directory")
	}
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(destinationFD, &filesystem); err != nil {
		return nil, fmt.Errorf("inspect destination: %w", err)
	}
	if filesystem.Flags&unix.ST_RDONLY != 0 {
		return nil, errors.New("destination filesystem is read-only")
	}
	free := availableSpace(&filesystem)
	if free < required {
		return nil, fmt.Errorf("insufficient space: need %d bytes, have %d", required, free)
	}
	if err := writable(destinationFD); err != nil {
		return nil, err
	}

	evidence := &targetEvidence{
		destFD:      destinationFD,
		destDevice:  destination.Dev,
		destInode:   destination.Ino,
		mountID:     entry.ID,
		mountPoint:  backend.MountPoint,
		mountSource: entry.Source,
		fsType:      entry.FSType,
		free:        free,
		volume:      volume,
	}
	if err := checkUnchanged(previous, evidence); err != nil {
		return nil, err
	}
	closeDestination = false
	return evidence, nil
}

// mountEvidence re-reads the mount table and verifies the configured mount
// point. Local backends do not require a mount.
func (a *Agent) mountEvidence(
	ctx context.Context,
	backend *Backend,
	mountFD int,
	mountInfo unix.Stat_t,
	volume *volumeEvidence,
) (mountEntry, error) {
	entry := mountEntry{MountPoint: backend.MountPoint}
	if backend.Kind == KindLocal {
		return entry, nil
	}
	entries, err := readMountInfo()
	if err != nil {
		return mountEntry{}, err
	}
	entry, err = findMount(entries, backend.MountPoint)
	if err != nil {
		return mountEntry{}, err
	}
	var statx unix.Statx_t
	if err := unix.Statx(mountFD, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &statx); err != nil || statx.Mask&unix.STATX_MNT_ID == 0 || statx.Mnt_id != entry.ID {
		return mountEntry{}, errors.New("open handle no longer matches mount ID")
	}
	if !entry.ReadWrite {
		return mountEntry{}, errors.New("mount point is read-only")
	}
	if unix.Major(uint64(mountInfo.Dev)) != entry.Major || unix.Minor(uint64(mountInfo.Dev)) != entry.Minor {
		return mountEntry{}, errors.New("mount point identity does not match the mount table")
	}
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(mountFD, &filesystem); err != nil {
		return mountEntry{}, fmt.Errorf("inspect mount point: %w", err)
	}
	if filesystem.Flags&unix.ST_RDONLY != 0 {
		return mountEntry{}, errors.New("mount point filesystem is read-only")
	}
	if backend.Kind == KindVeraCrypt {
		if err := verifyVolumeMounted(ctx, entry, volume, a.config.VeraCryptBin); err != nil {
			return mountEntry{}, err
		}
	}
	return entry, nil
}

// backendStatus renders a read-only status line for the application. It never
// creates directories, probes writability or archives anything.
func (a *Agent) backendStatus(ctx context.Context, backend *Backend) string {
	prefix := fmt.Sprintf("backend %s: kind=%s", backend.ID, backend.Kind)
	if backend.Kind == KindLocal {
		mountFD, err := openDirectory(backend.MountPoint, false, dirAny)
		if err != nil {
			return prefix + " directory=failed"
		}
		defer unix.Close(mountFD)
		destinationFD, err := openSubdirectory(mountFD, backend.Subdirectory, false)
		if err != nil {
			return prefix + " directory=failed"
		}
		defer unix.Close(destinationFD)
		var filesystem unix.Statfs_t
		if err := unix.Fstatfs(destinationFD, &filesystem); err != nil ||
			filesystem.Flags&unix.ST_RDONLY != 0 ||
			availableSpace(&filesystem) < uint64(max(backend.ReserveBytes, 0)) {
			return prefix + " directory=failed"
		}
		return prefix + " directory=ready"
	}

	var volume *volumeEvidence
	if backend.Kind == KindVeraCrypt {
		selected, err := latestVolume(backend.ScanDir, backend.pattern(), backend.NumberGroup)
		if err != nil {
			return prefix + " volume=none mount=failed"
		}
		volume = selected
	}
	mountFD, err := openDirectory(backend.MountPoint, false, dirAny)
	if err != nil {
		return volumeStatus(prefix, volume, false)
	}
	defer unix.Close(mountFD)
	var mountInfo unix.Stat_t
	if err := unix.Fstat(mountFD, &mountInfo); err != nil {
		return volumeStatus(prefix, volume, false)
	}
	if _, err := a.mountEvidence(ctx, backend, mountFD, mountInfo, volume); err != nil {
		return volumeStatus(prefix, volume, false)
	}
	return volumeStatus(prefix, volume, true)
}

func volumeStatus(prefix string, volume *volumeEvidence, verified bool) string {
	number := "none"
	if volume != nil {
		number = fmt.Sprintf("%d", volume.number)
	}
	state := "failed"
	if verified {
		state = "verified"
	}
	return fmt.Sprintf("%s volume=%s mount=%s", prefix, number, state)
}

// verifyVolumeMounted proves that the selected volume file is the one backing
// this exact mount. VeraCrypt's list output is the authority: a single line
// must agree on volume path, virtual device and mount point. This supports
// FUSE mounts and kernel mounts on /dev/mapper/veracryptN or /dev/loopN while
// rejecting a bare loop mount that VeraCrypt never registered.
func verifyVolumeMounted(ctx context.Context, entry mountEntry, volume *volumeEvidence, binary string) error {
	if volume == nil {
		return errors.New("missing volume evidence")
	}
	mounts, err := queryVeraCryptList(ctx, binary)
	if err != nil {
		return err
	}
	for _, mounted := range mounts {
		if samePath(mounted.Volume, volume.path) &&
			samePath(mounted.MountPoint, entry.MountPoint) &&
			sameDevice(mounted.Device, entry.Source) {
			return nil
		}
	}
	return errors.New("VeraCrypt list does not match the selected volume, device and mount point")
}

func queryVeraCryptList(ctx context.Context, binary string) ([]veraCryptMount, error) {
	if binary == "" {
		binary = "/usr/bin/veracrypt"
	}
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := exec.CommandContext(queryCtx, binary, "-t", "--list")
	command.Dir = "/"
	command.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LC_ALL=C.UTF-8",
		"LANG=C.UTF-8",
	}
	output, err := command.Output()
	if err != nil {
		if queryCtx.Err() != nil {
			return nil, queryCtx.Err()
		}
		return nil, fmt.Errorf("query VeraCrypt mounted volumes: %w", err)
	}
	if len(output) > 64<<10 {
		return nil, errors.New("VeraCrypt list output is too large")
	}
	mounts := parseVeraCryptList(output)
	if len(mounts) == 0 {
		return nil, errors.New("VeraCrypt list did not report a mounted volume")
	}
	return mounts, nil
}

func checkUnchanged(previous, evidence *targetEvidence) error {
	if previous != nil {
		if !sameVolume(previous.volume, evidence.volume) {
			return errors.New("selected volume changed during archive")
		}
		if previous.mountID != evidence.mountID {
			return errors.New("mount changed during archive")
		}
		if previous.destDevice != evidence.destDevice || previous.destInode != evidence.destInode {
			return errors.New("destination directory changed during archive")
		}
	}
	return nil
}
