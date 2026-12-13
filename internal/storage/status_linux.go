//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// InspectConfig returns a read-only live snapshot. It never creates
// directories, writes a probe, runs mount/unlock commands, or lists names
// outside the configured scan directories.
func InspectConfig(ctx context.Context, config *Config) (*StatusReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if config == nil {
		return nil, errors.New("storage: nil config")
	}
	// Validate a private copy: Config.Validate compiles and stores regular
	// expressions, and the live agent may read its immutable snapshot from
	// archive requests concurrently.
	validated := *config
	validated.Backends = append([]Backend(nil), config.Backends...)
	if err := validated.Validate(); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	report := &StatusReport{Staging: validated.Staging, StateDir: validated.StateDir}
	for index := range validated.Backends {
		report.Backends = append(report.Backends, inspectBackend(ctx, &validated, &validated.Backends[index]))
	}
	return report, nil
}

func inspectBackend(ctx context.Context, config *Config, backend *Backend) BackendStatus {
	value := BackendStatus{
		ID:           backend.ID,
		Kind:         backend.Kind,
		ScanDir:      backend.ScanDir,
		Pattern:      backend.Pattern,
		NumberGroup:  backend.NumberGroup,
		MountPoint:   backend.MountPoint,
		Subdirectory: backend.Subdirectory,
		ReserveBytes: backend.ReserveBytes,
	}

	var selectedEvidence *volumeEvidence
	if backend.Kind == KindVeraCrypt {
		candidates, err := scanVolumes(backend.ScanDir, backend.pattern(), backend.NumberGroup)
		if err != nil {
			value.Problem = "volume scan: " + err.Error()
		} else {
			value.Volumes, value.Selected, selectedEvidence, value.Problem = summarizeVolumes(candidates)
		}
	}

	mountFD, err := openDirectory(backend.MountPoint, false, dirAny)
	if err != nil {
		value.Mount.Problem = "mount point unavailable"
		value.Destination.Problem = "mount point unavailable"
		if value.Problem == "" {
			value.Problem = value.Mount.Problem
		}
		return value
	}
	defer unix.Close(mountFD)
	var mountInfo unix.Stat_t
	if err := unix.Fstat(mountFD, &mountInfo); err != nil {
		value.Mount.Problem = "mount point unavailable"
		value.Destination.Problem = "mount point unavailable"
		if value.Problem == "" {
			value.Problem = value.Mount.Problem
		}
		return value
	}
	if mountInfo.Mode&unix.S_IFMT != unix.S_IFDIR {
		value.Mount.Problem = "mount point is not a directory"
		value.Destination.Problem = value.Mount.Problem
		if value.Problem == "" {
			value.Problem = value.Mount.Problem
		}
		return value
	}

	report := inspectMountState(ctx, backend, mountFD, mountInfo, selectedEvidence, config.VeraCryptBin)
	value.Mount = MountStatus{
		Mounted:   report.Mounted,
		Verified:  report.Verified,
		ReadWrite: report.ReadWrite,
		ID:        report.Entry.ID,
		Source:    report.Entry.Source,
		FSType:    report.Entry.FSType,
		Problem:   report.Problem,
	}
	if backend.Kind == KindVeraCrypt {
		value.MountedVolumePath = report.MountedVolumePath
		value.Mounted = markMounted(value.Volumes, report.MountedVolumePath)
	}

	destination, free, destinationErr := inspectDestination(backend, mountFD)
	value.Destination = destination
	value.FreeBytes = free

	reserve := uint64(max(backend.ReserveBytes, 0))
	allowed := value.Problem == "" &&
		report.Verified && report.ReadWrite &&
		destination.Writable &&
		free >= reserve
	if backend.Kind == KindVeraCrypt && selectedEvidence == nil {
		allowed = false
	}
	if value.Problem == "" {
		switch {
		case !report.Verified:
			value.Problem = firstNonEmpty(report.Problem, "mount identity is not verified")
		case !report.ReadWrite:
			value.Problem = "mount point is read-only"
		case destinationErr != nil:
			value.Problem = firstNonEmpty(destination.Problem, "destination is unavailable")
		case !destination.Writable:
			value.Problem = "destination is not writable"
		case free < reserve:
			value.Problem = "insufficient free space"
		}
	}
	value.ArchiveAllowed = allowed
	return value
}

// summarizeVolumes reports every pattern match. Malformed or duplicate
// numbers block archiving but remain visible for diagnosis.
func summarizeVolumes(candidates []volumeCandidate) ([]VolumeStatus, *VolumeStatus, *volumeEvidence, string) {
	statuses := make([]VolumeStatus, 0, len(candidates))
	counts := make(map[int]int)
	problem := ""
	var selected *volumeCandidate
	for index := range candidates {
		candidate := &candidates[index]
		statuses = append(statuses, VolumeStatus{
			Number:  candidate.number,
			Name:    candidate.name,
			Path:    candidate.path,
			Size:    candidate.size,
			Regular: candidate.regular,
			Problem: candidate.problem,
		})
		if candidate.problem != "" {
			if problem == "" {
				problem = fmt.Sprintf("volume %q: %s", candidate.name, candidate.problem)
			}
			continue
		}
		if candidate.number < 0 {
			continue
		}
		counts[candidate.number]++
		if selected == nil || candidate.number > selected.number {
			selected = candidate
		}
	}
	for number, count := range counts {
		if count > 1 {
			if problem == "" {
				problem = fmt.Sprintf("ambiguous volume number %d", number)
			}
			break
		}
	}
	if len(candidates) == 0 {
		problem = "no matching volumes"
	}

	var selectedStatus *VolumeStatus
	var evidence *volumeEvidence
	if selected != nil {
		for index := range statuses {
			candidate := &candidates[index]
			if candidate.name != selected.name || candidate.number != selected.number {
				continue
			}
			statuses[index].Selected = true
			copied := statuses[index]
			selectedStatus = &copied
			evidence = &volumeEvidence{
				number: candidate.number,
				path:   candidate.path,
				device: candidate.device,
				inode:  candidate.inode,
				size:   candidate.size,
			}
			break
		}
	}
	return statuses, selectedStatus, evidence, problem
}

func markMounted(statuses []VolumeStatus, mountedPath string) *VolumeStatus {
	if mountedPath == "" {
		return nil
	}
	var mounted *VolumeStatus
	for index := range statuses {
		if !statuses[index].Regular || !samePath(statuses[index].Path, mountedPath) {
			continue
		}
		statuses[index].Mounted = true
		if mounted == nil {
			copied := statuses[index]
			mounted = &copied
		}
	}
	return mounted
}

// inspectDestination checks the configured subdirectory without creating it.
// A missing subdirectory is reported as will_create when the mount point
// itself is writable, matching what the archive path would do.
func inspectDestination(backend *Backend, mountFD int) (DestinationStatus, uint64, error) {
	destinationFD, err := openSubdirectory(mountFD, backend.Subdirectory, false)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			free, freeErr := filesystemFree(mountFD)
			if freeErr != nil {
				return DestinationStatus{WillCreate: true, Problem: freeErr.Error()}, 0, freeErr
			}
			writable := unix.Faccessat(mountFD, ".", unix.W_OK, unix.AT_EACCESS) == nil
			return DestinationStatus{WillCreate: true, Writable: writable}, free, nil
		}
		return DestinationStatus{Problem: err.Error()}, 0, err
	}
	defer unix.Close(destinationFD)
	free, err := filesystemFree(destinationFD)
	if err != nil {
		return DestinationStatus{Exists: true, Problem: err.Error()}, 0, err
	}
	writable := unix.Faccessat(destinationFD, ".", unix.W_OK, unix.AT_EACCESS) == nil
	return DestinationStatus{Exists: true, Writable: writable}, free, nil
}

func filesystemFree(fd int) (uint64, error) {
	var filesystem unix.Statfs_t
	if err := unix.Fstatfs(fd, &filesystem); err != nil {
		return 0, fmt.Errorf("inspect filesystem: %w", err)
	}
	return availableSpace(&filesystem), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
