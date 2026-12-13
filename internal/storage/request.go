package storage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Request identifies one staged file or one status query.
//
// For an archive request Task, Backend, Name, SHA256 and Size are required.
// For an empty Name the request is a status query: Task and Backend are
// optional, and any supplied SHA256 or Size is ignored.
type Request struct {
	Task    string `json:"task"`
	Backend string `json:"backend"`
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

const (
	statusReady    = "ready"
	statusArchived = "archived"
	statusUnknown  = "unknown"
)

var (
	taskPattern    = regexp.MustCompile(`^[a-f0-9]{32}$`)
	backendPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	sha256Pattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func (r Request) archive() bool { return r.Name != "" }

// Validate checks all request fields. Status queries intentionally allow an
// empty Task so that Call can be used for a liveness check.
func (r Request) Validate() error {
	if r.archive() {
		if !taskPattern.MatchString(r.Task) {
			return errors.New("task must be 32 lowercase hexadecimal characters")
		}
		if !backendPattern.MatchString(r.Backend) {
			return errors.New("invalid backend identifier")
		}
		if err := validateName(r.Name); err != nil {
			return err
		}
		if !sha256Pattern.MatchString(r.SHA256) {
			return errors.New("sha256 must be 64 lowercase hexadecimal characters")
		}
		if r.Size < 0 {
			return errors.New("size must not be negative")
		}
		return nil
	}
	if r.Task != "" && !taskPattern.MatchString(r.Task) {
		return errors.New("task must be 32 lowercase hexadecimal characters")
	}
	if r.Backend != "" && !backendPattern.MatchString(r.Backend) {
		return errors.New("invalid backend identifier")
	}
	if r.SHA256 != "" && !sha256Pattern.MatchString(r.SHA256) {
		return errors.New("sha256 must be 64 lowercase hexadecimal characters")
	}
	if r.Size < 0 {
		return errors.New("size must not be negative")
	}
	return nil
}

func validateName(name string) error {
	if name == "" {
		return errors.New("name is required")
	}
	if len(name) > 255 {
		return errors.New("name is too long")
	}
	if !utf8.ValidString(name) {
		return errors.New("name is not valid UTF-8")
	}
	if name == "." || name == ".." {
		return errors.New("invalid name")
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return errors.New("name must be a single path component")
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f || unicode.In(c, unicode.Cf, unicode.Co, unicode.Cs) {
			return errors.New("name contains a control or format character")
		}
	}
	return nil
}

func describeRequest(r Request) string {
	return fmt.Sprintf("task=%s backend=%s", r.Task, r.Backend)
}
