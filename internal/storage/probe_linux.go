//go:build linux

package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

type targetEvidence struct {
	fd       int
	mountID  uint64
	entry    mountEntry
	hasEntry bool
}

type inspection struct {
	status   Status
	evidence *targetEvidence
	reason   string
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

// Probe inspects a Target without creating, writing or deleting anything.
// Invalid targets and an unreadable mount table return an error; a directory
// or mount that is simply not archive-ready returns Ready=false with the
// current detection basis.
func Probe(t Target) (Status, error) {
	result, err := inspectTarget(t)
	if err != nil {
		return Status{}, err
	}
	if result.evidence != nil {
		_ = unix.Close(result.evidence.fd)
	}
	return result.status, nil
}

func inspectTarget(t Target) (*inspection, error) {
	if err := validateTargetShape(t); err != nil {
		return nil, err
	}
	entries, err := readMountInfo()
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}

	fd, err := openAbsoluteDirectory(t.Path)
	if err != nil {
		return &inspection{
			status: Status{Ready: false},
			reason: "target directory is unavailable",
		}, nil
	}
	closeFD := true
	defer func() {
		if closeFD {
			_ = unix.Close(fd)
		}
	}()

	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return &inspection{status: Status{Ready: false}, reason: "target cannot be inspected"}, nil
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return &inspection{status: Status{Ready: false}, reason: "target is not a directory"}, nil
	}
	boot, err := currentBootID()
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	mountID, hasMountID := statMountID(fd)
	uniqueID, _ := statUniqueMountID(fd)

	free, total, readOnly, err := statFilesystem(fd)
	if err != nil {
		return &inspection{status: Status{Ready: false}, reason: "target filesystem cannot be inspected"}, nil
	}
	status := Status{
		Ready:  false,
		Free:   free,
		Total:  total,
		Device: formatDevice(uint64(info.Dev)),
	}
	reason := ""
	if !hasMountID {
		reason = "statx mount ID is unavailable"
	}

	var entry mountEntry
	var hasEntry bool
	switch t.Strategy {
	case StrategyMountAuto, StrategyMountConfirm:
		entry, err = findMount(entries, t.Path, mountID, hasMountID)
		if err != nil {
			if reason == "" {
				reason = "target is not a verified mount point"
			}
		} else {
			hasEntry = true
			status.Device = fmt.Sprintf("%d:%d", entry.Major, entry.Minor)
			status.FSType = entry.FSType
			if reason == "" {
				switch {
				case unix.Major(uint64(info.Dev)) != entry.Major ||
					unix.Minor(uint64(info.Dev)) != entry.Minor:
					reason = "mount device does not match the open directory"
				case !entry.ReadWrite:
					reason = "mount point is read-only"
				default:
					parentDevice, parentErr := directoryDevice(path.Dir(t.Path))
					if parentErr != nil {
						reason = fmt.Sprintf("target parent directory cannot be inspected: %v", parentErr)
					} else if parentDevice == uint64(info.Dev) {
						reason = "target is a bind mount of the same filesystem"
					}
				}
			}
		}
	case StrategyDirect:
		if covering, coverErr := coveringMount(entries, t.Path, mountID, hasMountID); coverErr == nil {
			entry = covering
			hasEntry = true
			status.FSType = covering.FSType
		}
		// Direct archiving below /archive must still land on a deployment
		// mount rather than the container's writable layer. Temporary test
		// paths outside /archive are intentionally exempt.
		if reason == "" && withinArchive(t.Path) && (!hasEntry || entry.MountPoint == "/") {
			reason = "/archive is not mapped to a deployment mount"
		}
	}

	if reason == "" && readOnly {
		reason = "target filesystem is read-only"
	}
	if reason == "" {
		if err := checkWritableAccess(fd); err != nil {
			reason = "target is not writable"
		}
	}
	if reason == "" && status.Free < t.MinFree {
		reason = "insufficient free space"
	}
	if reason == "" && t.Device != "" && !sameDevice(t.Device, status.Device) {
		reason = "device does not match the configured target"
	}
	if reason == "" && t.FSType != "" && t.FSType != status.FSType {
		reason = "filesystem does not match the configured target"
	}

	status.Identity = basisIdentity(t.Strategy, info, entry, boot, mountID, uniqueID)
	status.Ready = reason == ""
	if !status.Ready {
		return &inspection{status: status, reason: reason}, nil
	}
	closeFD = false
	return &inspection{
		status: status,
		evidence: &targetEvidence{
			fd:       fd,
			mountID:  mountID,
			entry:    entry,
			hasEntry: hasEntry,
		},
	}, nil
}

func directoryDevice(name string) (uint64, error) {
	// Only the parent device identity is needed. A search-only parent (for
	// example, SELinux mnt_t) need not allow opening it for directory reads.
	fd, err := openDirectoryAllowRoot(name, unix.O_PATH)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return 0, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return 0, errors.New("not a directory")
	}
	return uint64(info.Dev), nil
}

func formatDevice(device uint64) string {
	return fmt.Sprintf("%d:%d", unix.Major(device), unix.Minor(device))
}

// basisIdentity is deterministic for as long as the directory and its mount
// stay unchanged. Archive compares the value it receives with a fresh probe.
// boot_id and, when the kernel exports it, STATX_MNT_ID_UNIQUE prevent a
// reboot or mount-ID reuse from falsely confirming an old identity.
func basisIdentity(strategy string, info unix.Stat_t, entry mountEntry, boot string, mountID, uniqueID uint64) string {
	fields := []string{"televault-target-v1", strategy, fmt.Sprint(info.Dev), fmt.Sprint(info.Ino), boot, fmt.Sprint(mountID), fmt.Sprint(uniqueID), entry.Root, entry.MountPoint, entry.FSType, entry.Source}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}
