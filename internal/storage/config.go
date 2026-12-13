package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/pelletier/go-toml/v2"
)

// BackendKind selects how the agent obtains a destination directory.
type BackendKind string

const (
	// KindVeraCrypt mounts the newest numbered volume from ScanDir at MountPoint.
	KindVeraCrypt BackendKind = "veracrypt"
	// KindMount requires MountPoint to be a live, writable mount.
	KindMount BackendKind = "mount"
	// KindLocal archives below MountPoint without requiring it to be a mount.
	KindLocal BackendKind = "local"
)

// Backend is one trusted destination configured on the host.
type Backend struct {
	ID           string
	Kind         BackendKind
	ScanDir      string
	Pattern      string
	NumberGroup  int
	MountPoint   string
	Subdirectory string
	ReserveBytes int64

	expression *regexp.Regexp
}

func (b Backend) pattern() *regexp.Regexp { return b.expression }

// Config is the complete host-only agent policy.
type Config struct {
	Staging      string
	StateDir     string
	VeraCryptBin string
	Backends     []Backend
}

func (c *Config) backend(id string) (*Backend, bool) {
	for i := range c.Backends {
		if c.Backends[i].ID == id {
			return &c.Backends[i], true
		}
	}
	return nil, false
}

// Validate rechecks a Config that may have been constructed programmatically
// rather than parsed from TOML.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("nil config")
	}
	if err := validatePath(c.Staging); err != nil {
		return fmt.Errorf("invalid staging: %w", err)
	}
	if c.StateDir == "" {
		c.StateDir = path.Join(path.Dir(c.Staging), ".televault-agent")
	}
	if err := validatePath(c.StateDir); err != nil {
		return fmt.Errorf("invalid state_dir: %w", err)
	}
	if c.VeraCryptBin == "" {
		c.VeraCryptBin = "/usr/bin/veracrypt"
	}
	if err := validatePath(c.VeraCryptBin); err != nil {
		return fmt.Errorf("invalid veracrypt_bin: %w", err)
	}
	if c.StateDir == c.Staging || within(c.StateDir, c.Staging) || within(c.Staging, c.StateDir) {
		return errors.New("staging and state_dir must be separate")
	}
	if len(c.Backends) == 0 {
		return errors.New("at least one backend is required")
	}
	if len(c.Backends) > maxPolicyBackends {
		return fmt.Errorf("at most %d backends are supported", maxPolicyBackends)
	}
	seen := make(map[string]struct{}, len(c.Backends))
	roots := []string{c.Staging, c.StateDir}
	for index := range c.Backends {
		backend := &c.Backends[index]
		if !backendPattern.MatchString(backend.ID) {
			return fmt.Errorf("backend %d: invalid id", index+1)
		}
		if _, duplicate := seen[backend.ID]; duplicate {
			return fmt.Errorf("duplicate backend ID %q", backend.ID)
		}
		seen[backend.ID] = struct{}{}
		switch backend.Kind {
		case KindVeraCrypt:
			if err := validatePath(backend.ScanDir); err != nil {
				return fmt.Errorf("backend %s: invalid scan_dir: %w", backend.ID, err)
			}
			if backend.Pattern == "" || backend.NumberGroup < 1 {
				return fmt.Errorf("backend %s: pattern and number_group are required", backend.ID)
			}
			expression, err := regexp.Compile(backend.Pattern)
			if err != nil || expression.NumSubexp() < backend.NumberGroup {
				return fmt.Errorf("backend %s: invalid pattern", backend.ID)
			}
			backend.expression = expression
			roots = append(roots, backend.ScanDir)
		case KindMount, KindLocal:
			if backend.ScanDir != "" || backend.Pattern != "" || backend.NumberGroup != 0 {
				return fmt.Errorf("backend %s: rotation fields require veracrypt", backend.ID)
			}
		default:
			return fmt.Errorf("backend %s: unsupported kind %q", backend.ID, backend.Kind)
		}
		if err := validatePath(backend.MountPoint); err != nil {
			return fmt.Errorf("backend %s: invalid mount_point: %w", backend.ID, err)
		}
		if err := validateSubdirectory(backend.Subdirectory); err != nil {
			return fmt.Errorf("backend %s: %w", backend.ID, err)
		}
		if backend.ReserveBytes < 0 {
			return fmt.Errorf("backend %s: reserve_bytes must not be negative", backend.ID)
		}
		roots = append(roots, backend.MountPoint)
	}
	for i := range roots {
		for j := i + 1; j < len(roots); j++ {
			if roots[i] == roots[j] || within(roots[i], roots[j]) || within(roots[j], roots[i]) {
				return fmt.Errorf("overlapping directories %q and %q", roots[i], roots[j])
			}
		}
	}
	for index := range c.Backends {
		destination := path.Join(c.Backends[index].MountPoint, c.Backends[index].Subdirectory)
		for _, other := range []string{c.Staging, c.StateDir} {
			if destination == other || within(other, destination) || within(destination, other) {
				return errors.New("destination overlaps staging or state directory")
			}
		}
	}
	return nil
}

// LoadConfig reads a regular TOML file. The file is host policy and must not
// be a symlink; it is kept separate from application configuration.
func LoadConfig(filename string) (*Config, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return nil, fmt.Errorf("storage: read config: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("storage: config must be a regular file")
	}
	if info.Size() > 1<<20 {
		return nil, errors.New("storage: config is too large")
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("storage: read config: %w", err)
	}
	return ParseConfig(data)
}

// rawConfig shares the application's TOML decoder. Pointer fields distinguish
// omitted keys from explicitly empty values where that matters.
type rawConfig struct {
	Staging      *string      `toml:"staging"`
	StateDir     *string      `toml:"state_dir"`
	VeraCryptBin *string      `toml:"veracrypt_bin"`
	Backends     []rawBackend `toml:"backends"`
}

type rawBackend struct {
	ID           *string `toml:"id"`
	Kind         *string `toml:"kind"`
	ScanDir      *string `toml:"scan_dir"`
	Pattern      *string `toml:"pattern"`
	NumberGroup  *int64  `toml:"number_group"`
	MountPoint   *string `toml:"mount_point"`
	Subdirectory *string `toml:"subdirectory"`
	ReserveBytes *int64  `toml:"reserve_bytes"`
}

// ParseConfig validates the host-only TOML policy. Unknown keys are rejected.
func ParseConfig(data []byte) (*Config, error) {
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var raw rawConfig
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("storage: invalid config: %w", err)
	}
	if raw.Staging == nil {
		return nil, errors.New("storage: staging is required")
	}
	config := &Config{Staging: *raw.Staging}
	if raw.StateDir != nil {
		if *raw.StateDir == "" {
			return nil, errors.New("storage: state_dir must not be empty")
		}
		config.StateDir = *raw.StateDir
	}
	if raw.VeraCryptBin != nil {
		config.VeraCryptBin = *raw.VeraCryptBin
	}
	if len(raw.Backends) == 0 {
		return nil, errors.New("storage: at least one backend is required")
	}
	for index, source := range raw.Backends {
		backend := Backend{}
		if source.ID != nil {
			backend.ID = *source.ID
		}
		if source.Kind != nil {
			backend.Kind = BackendKind(*source.Kind)
		}
		if source.ScanDir != nil {
			backend.ScanDir = *source.ScanDir
		}
		if source.Pattern != nil {
			backend.Pattern = *source.Pattern
		}
		if source.NumberGroup != nil {
			if *source.NumberGroup < 0 || *source.NumberGroup > int64(^uint(0)>>1) {
				return nil, fmt.Errorf("storage: backend %d: invalid number_group", index+1)
			}
			backend.NumberGroup = int(*source.NumberGroup)
		}
		if source.MountPoint != nil {
			backend.MountPoint = *source.MountPoint
		}
		if source.Subdirectory != nil {
			backend.Subdirectory = *source.Subdirectory
		}
		if source.ReserveBytes != nil {
			backend.ReserveBytes = *source.ReserveBytes
		}
		config.Backends = append(config.Backends, backend)
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	return config, nil
}

func validatePath(value string) error {
	if value == "" || value[0] != '/' || unsafeText(value) {
		return errors.New("expected a normalized absolute Linux path")
	}
	clean := path.Clean(value)
	if clean != value || clean == "/" || path.Base(value) == "." {
		return errors.New("expected a normalized absolute Linux path")
	}
	return nil
}

func validateSubdirectory(value string) error {
	if value == "" || strings.ContainsAny(value, "\\\x00") || strings.HasPrefix(value, "/") || unsafeText(value) {
		return errors.New("unsafe subdirectory")
	}
	if path.Clean(value) != value || value == "." {
		return errors.New("unsafe subdirectory")
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || len(part) > 255 {
			return errors.New("unsafe subdirectory")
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

func within(child, parent string) bool {
	return child != parent && strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}
