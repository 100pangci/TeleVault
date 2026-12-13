package storage

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	targetNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	fileSystemPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
)

// Validate applies the deployment policy for a Target. It is the only
// function that requires the path to live at or below /archive; Probe and
// Archive keep working with temporary directories so they can be tested and
// called directly. The application must call Validate before persisting or
// using a target.
func Validate(t Target) error {
	if err := validateTargetShape(t); err != nil {
		return err
	}
	switch t.Strategy {
	case StrategyDirect:
		if !withinArchive(t.Path) {
			return errors.New("storage: direct targets must be /archive or a subdirectory")
		}
		return nil
	case StrategyMountAuto, StrategyMountConfirm:
		if t.Path == ArchiveRoot || !withinArchive(t.Path) {
			return errors.New("storage: mount targets require a subdirectory below /archive")
		}
		if !validDevice(t.Device) {
			return errors.New("storage: mount targets require a major:minor device")
		}
		if !fileSystemPattern.MatchString(t.FSType) {
			return errors.New("storage: mount targets require a filesystem type")
		}
		return nil
	default:
		return fmt.Errorf("storage: unsupported strategy %q", t.Strategy)
	}
}

// validateTargetShape checks target fields without imposing the /archive
// deployment policy. It is shared by Probe, Archive and Validate so direct
// calls cannot bypass structural safety.
func validateTargetShape(t Target) error {
	if !targetNamePattern.MatchString(t.Name) {
		return errors.New("storage: target name must be 1-64 letters, digits, _ or -")
	}
	if err := validateAbsolutePath(t.Path); err != nil {
		return fmt.Errorf("storage: invalid target path: %w", err)
	}
	// Paths below /archive are always accepted by the shape check. Other
	// absolute paths are reserved for tests and direct embedding; deployment
	// policy is enforced by Validate.
	switch t.Strategy {
	case StrategyDirect:
	case StrategyMountAuto, StrategyMountConfirm:
	default:
		return fmt.Errorf("storage: unsupported strategy %q", t.Strategy)
	}
	if t.Device != "" && !validDevice(t.Device) {
		return errors.New("storage: device must be major:minor")
	}
	if t.FSType != "" && !fileSystemPattern.MatchString(t.FSType) {
		return errors.New("storage: invalid filesystem type")
	}
	if t.MinFree < 0 {
		return errors.New("storage: MinFree must not be negative")
	}
	return nil
}

func withinArchive(value string) bool {
	return value == ArchiveRoot || strings.HasPrefix(value, ArchiveRoot+"/")
}

func validDevice(value string) bool {
	major, minor, ok := parseDevice(value)
	return ok && major <= math.MaxUint32 && minor <= math.MaxUint32
}

func parseDevice(value string) (uint64, uint64, bool) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return 0, 0, false
	}
	major, err := strconv.ParseUint(parts[0], 10, 32)
	if err != nil {
		return 0, 0, false
	}
	minor, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

func sameDevice(left, right string) bool {
	leftMajor, leftMinor, leftOK := parseDevice(left)
	rightMajor, rightMinor, rightOK := parseDevice(right)
	return leftOK && rightOK && leftMajor == rightMajor && leftMinor == rightMinor
}

// validateAbsolutePath accepts a normalized Linux absolute path that is not
// "/" and contains no traversal, empty, control or separator-ambiguous
// components.
func validateAbsolutePath(value string) error {
	if value == "" || value[0] != '/' {
		return errors.New("expected a normalized absolute path")
	}
	if value == "/" {
		return errors.New("path must not be the filesystem root")
	}
	if !utf8.ValidString(value) {
		return errors.New("path is not valid UTF-8")
	}
	if strings.ContainsAny(value, "\\\x00") || unsafeText(value) {
		return errors.New("path contains an unsafe character")
	}
	if strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return errors.New("expected a normalized absolute path")
	}
	for _, part := range strings.Split(value[1:], "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("path contains an unsafe component")
		}
	}
	return nil
}

func unsafeText(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f ||
			unicode.In(character, unicode.Cf, unicode.Co, unicode.Cs) {
			return true
		}
	}
	return false
}
