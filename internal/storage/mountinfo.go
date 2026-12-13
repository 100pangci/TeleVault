package storage

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type mountEntry struct {
	ID         uint64
	ParentID   uint64
	Major      uint32
	Minor      uint32
	Root       string
	MountPoint string
	Options    string
	Optional   string
	ReadWrite  bool
	FSType     string
	Source     string
	SuperOpts  string
}

func parseMountInfo(data []byte) ([]mountEntry, error) {
	var entries []mountEntry
	for number, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		entry, err := parseMountInfoLine(line)
		if err != nil {
			return nil, fmt.Errorf("mountinfo line %d: %w", number+1, err)
		}
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return nil, errors.New("empty mount table")
	}
	return entries, nil
}

func parseMountInfoLine(line string) (mountEntry, error) {
	fields := strings.Fields(line)
	if len(fields) < 10 {
		return mountEntry{}, errors.New("too few fields")
	}
	separator := -1
	for index := 6; index < len(fields); index++ {
		if fields[index] == "-" {
			separator = index
			break
		}
	}
	if separator < 0 || len(fields)-separator < 4 {
		return mountEntry{}, errors.New("missing separator")
	}
	id, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || id == 0 {
		return mountEntry{}, errors.New("invalid mount ID")
	}
	parent, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return mountEntry{}, errors.New("invalid parent ID")
	}
	major, minor, err := parseDeviceField(fields[2])
	if err != nil {
		return mountEntry{}, err
	}
	root, err := unescapeMountField(fields[3])
	if err != nil {
		return mountEntry{}, err
	}
	mountPoint, err := unescapeMountField(fields[4])
	if err != nil {
		return mountEntry{}, err
	}
	if mountPoint == "" || !strings.HasPrefix(mountPoint, "/") {
		return mountEntry{}, errors.New("invalid mount point")
	}
	readWrite := false
	readOnly := false
	for _, option := range strings.Split(fields[5], ",") {
		switch option {
		case "rw":
			readWrite = true
		case "ro":
			readOnly = true
		}
	}
	readWrite = readWrite && !readOnly
	fstype := fields[separator+1]
	source, err := unescapeMountField(fields[separator+2])
	if err != nil {
		return mountEntry{}, err
	}
	if fstype == "" || source == "" {
		return mountEntry{}, errors.New("missing filesystem metadata")
	}
	return mountEntry{
		ID:         id,
		ParentID:   parent,
		Major:      major,
		Minor:      minor,
		Root:       root,
		MountPoint: mountPoint,
		Options:    fields[5],
		Optional:   strings.Join(fields[6:separator], " "),
		ReadWrite:  readWrite,
		FSType:     fstype,
		Source:     source,
		SuperOpts:  strings.Join(fields[separator+3:], " "),
	}, nil
}

func parseDeviceField(value string) (uint32, uint32, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, 0, errors.New("invalid device")
	}
	major, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil {
		return 0, 0, errors.New("invalid device major")
	}
	minor, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return 0, 0, errors.New("invalid device minor")
	}
	return uint32(major), uint32(minor), nil
}

func unescapeMountField(value string) (string, error) {
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		if value[index] != '\\' {
			builder.WriteByte(value[index])
			continue
		}
		if index+3 >= len(value) {
			return "", errors.New("truncated escape")
		}
		digits := value[index+1 : index+4]
		number, err := strconv.ParseUint(digits, 8, 8)
		if err != nil {
			return "", errors.New("invalid escape")
		}
		builder.WriteByte(byte(number))
		index += 3
	}
	return builder.String(), nil
}

// coversMount reports whether mountPoint is name itself or an ancestor of it.
func coversMount(mountPoint, name string) bool {
	if mountPoint == "/" {
		return strings.HasPrefix(name, "/")
	}
	return name == mountPoint || strings.HasPrefix(name, mountPoint+"/")
}

// findMount selects the exact mount point matching an already-open directory.
// The statx mount ID disambiguates stacked mounts; without it, duplicate mount
// points are rejected as ambiguous.
func findMount(entries []mountEntry, mountPoint string, mountID uint64, hasMountID bool) (mountEntry, error) {
	var matches []mountEntry
	for _, entry := range entries {
		if entry.MountPoint == mountPoint {
			matches = append(matches, entry)
		}
	}
	if hasMountID {
		for _, entry := range matches {
			if entry.ID == mountID {
				return entry, nil
			}
		}
		if len(matches) > 0 {
			return mountEntry{}, errors.New("open directory does not match the mount table entry")
		}
		return mountEntry{}, errors.New("target is not a mount point")
	}
	switch len(matches) {
	case 0:
		return mountEntry{}, errors.New("target is not a mount point")
	case 1:
		return matches[0], nil
	default:
		return mountEntry{}, errors.New("target mount point is ambiguous")
	}
}

// coveringMount selects the mount that contains name. If the open directory's
// mount ID is known, it is authoritative; otherwise the longest matching mount
// point wins.
func coveringMount(entries []mountEntry, name string, mountID uint64, hasMountID bool) (mountEntry, error) {
	if hasMountID {
		for _, entry := range entries {
			if entry.ID == mountID && coversMount(entry.MountPoint, name) {
				return entry, nil
			}
		}
		return mountEntry{}, errors.New("open directory is missing from the mount table")
	}
	var selected *mountEntry
	for index := range entries {
		entry := &entries[index]
		if !coversMount(entry.MountPoint, name) {
			continue
		}
		if selected == nil || len(entry.MountPoint) > len(selected.MountPoint) {
			copy := *entry
			selected = &copy
			continue
		}
		if len(entry.MountPoint) == len(selected.MountPoint) && entry.MountPoint != selected.MountPoint {
			return mountEntry{}, errors.New("mount table is ambiguous")
		}
	}
	if selected == nil {
		return mountEntry{}, errors.New("path is missing from the mount table")
	}
	return *selected, nil
}
