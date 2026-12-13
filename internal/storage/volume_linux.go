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
	"sort"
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

type volumeCandidate struct {
	number  int
	name    string
	path    string
	device  uint64
	inode   uint64
	size    int64
	regular bool
	problem string
}

type mountReport struct {
	Entry             mountEntry
	Mounted           bool
	Verified          bool
	ReadWrite         bool
	MountedVolumePath string
	Problem           string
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

// scanVolumes lists every entry whose whole name matches the configured
// expression. Unlike latestVolume it records per-entry problems instead of
// failing, so status output can show exactly what the policy recognizes.
func scanVolumes(directory string, expression *regexp.Regexp, group int) ([]volumeCandidate, error) {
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

	candidates := make([]volumeCandidate, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		number, matched, matchErr := volumeNumber(name, expression, group)
		if matchErr != nil && !matched {
			handle.Close()
			return nil, fmt.Errorf("volume %q: %w", name, matchErr)
		}
		if !matched {
			continue
		}
		candidate := volumeCandidate{
			number: number,
			name:   name,
			path:   filepath.Join(directory, name),
		}
		if matchErr != nil {
			candidate.number = -1
			candidate.problem = matchErr.Error()
			candidates = append(candidates, candidate)
			continue
		}
		fileFD, openErr := unix.Openat(int(handle.Fd()), name,
			unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if openErr != nil {
			candidate.problem = openErr.Error()
			candidates = append(candidates, candidate)
			continue
		}
		var info unix.Stat_t
		statErr := unix.Fstat(fileFD, &info)
		unix.Close(fileFD)
		if statErr != nil {
			candidate.problem = statErr.Error()
			candidates = append(candidates, candidate)
			continue
		}
		candidate.device = info.Dev
		candidate.inode = info.Ino
		candidate.size = info.Size
		if info.Mode&unix.S_IFMT != unix.S_IFREG {
			candidate.problem = "not a regular file"
			candidates = append(candidates, candidate)
			continue
		}
		candidate.regular = true
		candidate.path = canonicalPath(candidate.path)
		candidates = append(candidates, candidate)
	}
	handle.Close()
	sort.Slice(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.number < 0 && right.number >= 0 {
			return false
		}
		if right.number < 0 && left.number >= 0 {
			return true
		}
		if left.number != right.number {
			return left.number < right.number
		}
		return left.name < right.name
	})
	return candidates, nil
}

// latestVolume rescans the controlled directory on every call. Duplicate or
// malformed matching names are fatal; silently picking one could archive to
// the wrong source.
func latestVolume(directory string, expression *regexp.Regexp, group int) (*volumeEvidence, error) {
	candidates, err := scanVolumes(directory, expression, group)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, errors.New("no matching volumes")
	}
	seen := make(map[int]string, len(candidates))
	var selected *volumeCandidate
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.problem != "" {
			return nil, fmt.Errorf("volume %q: %s", candidate.name, candidate.problem)
		}
		if candidate.number < 0 {
			return nil, fmt.Errorf("volume %q: invalid volume number", candidate.name)
		}
		if previous, duplicate := seen[candidate.number]; duplicate {
			return nil, fmt.Errorf("ambiguous volume number %d (%q and %q)", candidate.number, previous, candidate.name)
		}
		seen[candidate.number] = candidate.name
		if selected == nil || candidate.number > selected.number {
			selected = candidate
		}
	}
	return &volumeEvidence{
		number: selected.number,
		path:   selected.path,
		device: selected.device,
		inode:  selected.inode,
		size:   selected.size,
	}, nil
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

// inspectMountState reports identity and writability without modifying the
// mount. VeraCrypt correlation still requires the CLI list to name the same
// volume, device and mount point on one line.
func inspectMountState(
	ctx context.Context,
	backend *Backend,
	mountFD int,
	mountInfo unix.Stat_t,
	volume *volumeEvidence,
	veracryptBin string,
) mountReport {
	report := mountReport{}
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(mountFD, &filesystem); err != nil {
		report.Problem = fmt.Sprintf("inspect mount point: %v", err)
		return report
	}
	report.ReadWrite = filesystem.Flags&unix.ST_RDONLY == 0
	if backend.Kind == KindLocal {
		report.Verified = true
		return report
	}

	entries, err := readMountInfo()
	if err != nil {
		report.Problem = err.Error()
		return report
	}
	entry, err := findMount(entries, backend.MountPoint)
	if err != nil {
		report.Problem = err.Error()
		return report
	}
	report.Entry = entry
	report.Mounted = true
	report.ReadWrite = report.ReadWrite && entry.ReadWrite

	var statx unix.Statx_t
	if err := unix.Statx(mountFD, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &statx); err != nil ||
		statx.Mask&unix.STATX_MNT_ID == 0 || statx.Mnt_id != entry.ID {
		report.Problem = "open handle no longer matches mount ID"
		return report
	}
	if unix.Major(uint64(mountInfo.Dev)) != entry.Major || unix.Minor(uint64(mountInfo.Dev)) != entry.Minor {
		report.Problem = "mount point identity does not match the mount table"
		return report
	}
	if backend.Kind == KindVeraCrypt {
		mounts, err := queryVeraCryptList(ctx, veracryptBin)
		if err != nil {
			report.Problem = err.Error()
			return report
		}
		matched := false
		for _, mounted := range mounts {
			if samePath(mounted.MountPoint, entry.MountPoint) && sameDevice(mounted.Device, entry.Source) {
				if report.MountedVolumePath == "" {
					report.MountedVolumePath = mounted.Volume
				}
				if volume != nil && samePath(mounted.Volume, volume.path) {
					matched = true
				}
			}
		}
		if !matched {
			report.Problem = "VeraCrypt list does not match the selected volume, device and mount point"
			return report
		}
	}
	report.Verified = true
	return report
}

func (a *Agent) observeTarget(
	ctx context.Context,
	config *Config,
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

	entry, err := a.mountEvidence(ctx, config, backend, mountFD, mountInfo, volume)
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
// point. Local backends do not require a mount. Archiving additionally
// requires a writable mount.
func (a *Agent) mountEvidence(
	ctx context.Context,
	config *Config,
	backend *Backend,
	mountFD int,
	mountInfo unix.Stat_t,
	volume *volumeEvidence,
) (mountEntry, error) {
	report := inspectMountState(ctx, backend, mountFD, mountInfo, volume, config.VeraCryptBin)
	if !report.Verified {
		if report.Problem == "" {
			report.Problem = "mount verification failed"
		}
		return mountEntry{}, errors.New(report.Problem)
	}
	if !report.ReadWrite {
		return mountEntry{}, errors.New("mount point is read-only")
	}
	return report.Entry, nil
}

// backendStatus renders a read-only status line for the application. It never
// creates directories, probes writability or archives anything.
func (a *Agent) backendStatus(ctx context.Context, config *Config, backend *Backend) string {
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
	if _, err := a.mountEvidence(ctx, config, backend, mountFD, mountInfo, volume); err != nil {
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
