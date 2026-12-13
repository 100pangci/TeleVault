package storage

import (
	"errors"
	"fmt"

	"github.com/pelletier/go-toml/v2"
)

const maxPolicyBackends = 64

// Policy is the editable backend list accepted by PreviewPolicy and
// ApplyPolicy. Staging, state_dir and veracrypt_bin are fixed at agent startup
// and are deliberately absent: a socket caller cannot change them.
type Policy struct {
	Backends []PolicyBackend `json:"backends"`
}

// PolicyBackend mirrors one [[backends]] entry. Kind, ScanDir and MountPoint
// must match one of the host-authorized targets returned by GetPolicy.
type PolicyBackend struct {
	ID           string      `json:"id"`
	Kind         BackendKind `json:"kind"`
	ScanDir      string      `json:"scan_dir,omitempty"`
	Pattern      string      `json:"pattern,omitempty"`
	NumberGroup  int         `json:"number_group,omitempty"`
	MountPoint   string      `json:"mount_point"`
	Subdirectory string      `json:"subdirectory"`
	ReserveBytes int64       `json:"reserve_bytes"`
}

// PolicyView is the current editable policy plus the targets that the host
// configuration authorized at agent startup. A WebUI can only submit backends
// whose Kind, ScanDir and MountPoint appear in Allowed.
type PolicyView struct {
	Staging      string          `json:"staging"`
	StateDir     string          `json:"state_dir"`
	VeraCryptBin string          `json:"veracrypt_bin"`
	Backends     []PolicyBackend `json:"backends"`
	Allowed      []AllowedTarget `json:"allowed"`
}

// AllowedTarget is one pre-authorized backend destination combination.
type AllowedTarget struct {
	Kind       BackendKind `json:"kind"`
	ScanDir    string      `json:"scan_dir,omitempty"`
	MountPoint string      `json:"mount_point"`
}

// PolicyFromConfig converts a validated host configuration to the editable
// policy form. It never includes staging, state_dir or the VeraCrypt binary.
func PolicyFromConfig(config *Config) Policy {
	policy := Policy{}
	if config == nil {
		return policy
	}
	for _, backend := range config.Backends {
		policy.Backends = append(policy.Backends, PolicyBackend{
			ID:           backend.ID,
			Kind:         backend.Kind,
			ScanDir:      backend.ScanDir,
			Pattern:      backend.Pattern,
			NumberGroup:  backend.NumberGroup,
			MountPoint:   backend.MountPoint,
			Subdirectory: backend.Subdirectory,
			ReserveBytes: backend.ReserveBytes,
		})
	}
	return policy
}

func allowedTargetsFromConfig(config *Config) []AllowedTarget {
	var allowed []AllowedTarget
	seen := make(map[AllowedTarget]struct{})
	for _, backend := range config.Backends {
		target := AllowedTarget{
			Kind:       backend.Kind,
			ScanDir:    backend.ScanDir,
			MountPoint: backend.MountPoint,
		}
		if _, duplicate := seen[target]; duplicate {
			continue
		}
		seen[target] = struct{}{}
		allowed = append(allowed, target)
	}
	return allowed
}

func policyViewFromConfig(config *Config, allowed []AllowedTarget) *PolicyView {
	if config == nil {
		return nil
	}
	view := &PolicyView{
		Staging:      config.Staging,
		StateDir:     config.StateDir,
		VeraCryptBin: config.VeraCryptBin,
		Backends:     PolicyFromConfig(config).Backends,
		Allowed:      append([]AllowedTarget(nil), allowed...),
	}
	return view
}

func targetAllowed(allowed []AllowedTarget, backend Backend) bool {
	for _, target := range allowed {
		if target.Kind == backend.Kind &&
			target.ScanDir == backend.ScanDir &&
			target.MountPoint == backend.MountPoint {
			return true
		}
	}
	return false
}

// buildPolicyConfig validates a candidate against the current fixed paths and
// the startup allowlist. It never accepts a new mount point, scan directory or
// backend kind from the caller.
func buildPolicyConfig(current *Config, allowed []AllowedTarget, candidate Policy) (*Config, error) {
	if current == nil {
		return nil, errors.New("missing current policy")
	}
	if len(candidate.Backends) == 0 {
		return nil, errors.New("at least one backend is required")
	}
	if len(candidate.Backends) > maxPolicyBackends {
		return nil, fmt.Errorf("at most %d backends are supported", maxPolicyBackends)
	}
	next := &Config{
		Staging:      current.Staging,
		StateDir:     current.StateDir,
		VeraCryptBin: current.VeraCryptBin,
		Backends:     make([]Backend, 0, len(candidate.Backends)),
	}
	for _, source := range candidate.Backends {
		next.Backends = append(next.Backends, Backend{
			ID:           source.ID,
			Kind:         source.Kind,
			ScanDir:      source.ScanDir,
			Pattern:      source.Pattern,
			NumberGroup:  source.NumberGroup,
			MountPoint:   source.MountPoint,
			Subdirectory: source.Subdirectory,
			ReserveBytes: source.ReserveBytes,
		})
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	for _, backend := range next.Backends {
		if !targetAllowed(allowed, backend) {
			return nil, fmt.Errorf("backend %s: kind, scan_dir and mount_point are not authorized by the host policy", backend.ID)
		}
	}
	return next, nil
}

func policyPreview(status *StatusReport) *PolicyPreview {
	preview := &PolicyPreview{Valid: true, ArchiveReady: true, Status: status}
	for _, backend := range status.Backends {
		if !backend.ArchiveAllowed {
			preview.ArchiveReady = false
		}
	}
	return preview
}

type policyTOML struct {
	Staging      string              `toml:"staging"`
	StateDir     string              `toml:"state_dir"`
	VeraCryptBin string              `toml:"veracrypt_bin"`
	Backends     []policyTOMLBackend `toml:"backends"`
}

type policyTOMLBackend struct {
	ID           string `toml:"id"`
	Kind         string `toml:"kind"`
	ScanDir      string `toml:"scan_dir,omitempty"`
	Pattern      string `toml:"pattern,omitempty"`
	NumberGroup  int    `toml:"number_group,omitempty"`
	MountPoint   string `toml:"mount_point"`
	Subdirectory string `toml:"subdirectory"`
	ReserveBytes int64  `toml:"reserve_bytes,omitempty"`
}

// marshalPolicy renders the canonical host file for an activated policy and
// re-parses it so a generated file can never drift from the accepted format.
func marshalPolicy(config *Config) ([]byte, error) {
	document := policyTOML{
		Staging:      config.Staging,
		StateDir:     config.StateDir,
		VeraCryptBin: config.VeraCryptBin,
	}
	for _, backend := range config.Backends {
		document.Backends = append(document.Backends, policyTOMLBackend{
			ID:           backend.ID,
			Kind:         string(backend.Kind),
			ScanDir:      backend.ScanDir,
			Pattern:      backend.Pattern,
			NumberGroup:  backend.NumberGroup,
			MountPoint:   backend.MountPoint,
			Subdirectory: backend.Subdirectory,
			ReserveBytes: backend.ReserveBytes,
		})
	}
	data, err := toml.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode policy: %w", err)
	}
	if _, err := ParseConfig(data); err != nil {
		return nil, fmt.Errorf("generated policy is invalid: %w", err)
	}
	return data, nil
}
