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
	major, minor, err := parseDevice(fields[2])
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

func parseDevice(value string) (uint32, uint32, error) {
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

func findMount(entries []mountEntry, mountPoint string) (mountEntry, error) {
	var found *mountEntry
	for index := range entries {
		if entries[index].MountPoint != mountPoint {
			continue
		}
		if found != nil {
			return mountEntry{}, errors.New("ambiguous mount point")
		}
		entry := entries[index]
		found = &entry
	}
	if found == nil {
		return mountEntry{}, errors.New("mount point is not mounted")
	}
	return *found, nil
}
