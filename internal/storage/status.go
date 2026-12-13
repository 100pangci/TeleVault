package storage

import (
	"fmt"
	"strings"
)

// StatusReport is a read-only live view of the agent policy and its backends.
// Volume names are limited to entries matching a configured pattern inside a
// configured scan directory; the report never exposes an arbitrary listing.
type StatusReport struct {
	Staging  string          `json:"staging"`
	StateDir string          `json:"state_dir"`
	Backends []BackendStatus `json:"backends"`
}

// BackendStatus combines one backend's configured policy with its current
// volume and mount evidence.
type BackendStatus struct {
	ID                string            `json:"id"`
	Kind              BackendKind       `json:"kind"`
	ScanDir           string            `json:"scan_dir,omitempty"`
	Pattern           string            `json:"pattern,omitempty"`
	NumberGroup       int               `json:"number_group,omitempty"`
	MountPoint        string            `json:"mount_point"`
	Subdirectory      string            `json:"subdirectory"`
	ReserveBytes      int64             `json:"reserve_bytes"`
	Volumes           []VolumeStatus    `json:"volumes,omitempty"`
	Selected          *VolumeStatus     `json:"selected,omitempty"`
	Mounted           *VolumeStatus     `json:"mounted,omitempty"`
	MountedVolumePath string            `json:"mounted_volume_path,omitempty"`
	Mount             MountStatus       `json:"mount"`
	Destination       DestinationStatus `json:"destination"`
	FreeBytes         uint64            `json:"free_bytes"`
	ArchiveAllowed    bool              `json:"archive_allowed"`
	Problem           string            `json:"problem,omitempty"`
}

// VolumeStatus describes one name in a rotation scan directory that matched
// the configured pattern. Number is -1 when the capture group was malformed.
type VolumeStatus struct {
	Number   int    `json:"number"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Regular  bool   `json:"regular"`
	Selected bool   `json:"selected"`
	Mounted  bool   `json:"mounted"`
	Problem  string `json:"problem,omitempty"`
}

// MountStatus reports whether the configured mount point is present, whether
// its identity is verified, and whether it is writable.
type MountStatus struct {
	Mounted   bool   `json:"mounted"`
	Verified  bool   `json:"verified"`
	ReadWrite bool   `json:"read_write"`
	ID        uint64 `json:"id,omitempty"`
	Source    string `json:"source,omitempty"`
	FSType    string `json:"fs_type,omitempty"`
	Problem   string `json:"problem,omitempty"`
}

// DestinationStatus reports the archive subdirectory without creating it.
type DestinationStatus struct {
	Exists     bool   `json:"exists"`
	WillCreate bool   `json:"will_create"`
	Writable   bool   `json:"writable"`
	Problem    string `json:"problem,omitempty"`
}

// PolicyPreview is the result of parsing, validating and live-inspecting a
// candidate policy. Nothing is written when Valid is false.
type PolicyPreview struct {
	Valid        bool          `json:"valid"`
	ArchiveReady bool          `json:"archive_ready"`
	Error        string        `json:"error,omitempty"`
	Status       *StatusReport `json:"status,omitempty"`
}

func (r *StatusReport) String() string {
	if r == nil {
		return "storage status: unavailable"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "storage staging=%s state=%s\n", r.Staging, r.StateDir)
	if len(r.Backends) == 0 {
		builder.WriteString("no backends configured\n")
		return builder.String()
	}
	for _, backend := range r.Backends {
		backend.writeTo(&builder)
	}
	return builder.String()
}

func (b BackendStatus) writeTo(builder *strings.Builder) {
	state := "blocked"
	if b.ArchiveAllowed {
		state = "allowed"
	}
	fmt.Fprintf(builder, "[%s] kind=%s archive=%s\n", b.ID, b.Kind, state)
	switch b.Kind {
	case KindVeraCrypt:
		line(builder, "scan_dir", b.ScanDir)
		line(builder, "pattern", b.Pattern)
		line(builder, "number_group", fmt.Sprintf("%d", b.NumberGroup))
		line(builder, "mount_point", b.MountPoint)
		line(builder, "subdirectory", b.Subdirectory)
		line(builder, "reserve", formatBytes(uint64(max(b.ReserveBytes, 0))))
		if len(b.Volumes) == 0 {
			line(builder, "volumes", "none")
		} else {
			line(builder, "volumes", "")
			for _, volume := range b.Volumes {
				builder.WriteString("    ")
				builder.WriteString(volume.String())
				builder.WriteByte('\n')
			}
		}
		line(builder, "selected", volumeLabel(b.Selected))
		line(builder, "mounted", volumeLabel(b.Mounted))
		if b.MountedVolumePath != "" {
			line(builder, "mounted_path", b.MountedVolumePath)
		}
	case KindMount:
		line(builder, "mount_point", b.MountPoint)
		line(builder, "subdirectory", b.Subdirectory)
		line(builder, "reserve", formatBytes(uint64(max(b.ReserveBytes, 0))))
	case KindLocal:
		line(builder, "mount_point", b.MountPoint)
		line(builder, "subdirectory", b.Subdirectory)
		line(builder, "reserve", formatBytes(uint64(max(b.ReserveBytes, 0))))
	}
	if b.Kind == KindLocal {
		line(builder, "mount", "not-required")
	} else {
		line(builder, "mount", b.Mount.String())
	}
	line(builder, "destination", b.Destination.String())
	line(builder, "free", formatBytes(b.FreeBytes))
	if b.Problem != "" {
		line(builder, "problem", b.Problem)
	}
}

func (v VolumeStatus) String() string {
	number := "#?"
	if v.Number >= 0 {
		number = fmt.Sprintf("#%d", v.Number)
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "%-4s %-32s %s", number, v.Name, formatBytes(uint64(max(v.Size, 0))))
	if !v.Regular {
		builder.WriteString("  irregular")
	}
	if v.Selected {
		builder.WriteString("  selected")
	}
	if v.Mounted {
		builder.WriteString("  mounted")
	}
	if v.Problem != "" {
		builder.WriteString("  problem=")
		builder.WriteString(v.Problem)
	}
	return builder.String()
}

func (m MountStatus) String() string {
	if !m.Mounted && m.Source == "" {
		if m.Problem != "" {
			return "not-mounted (" + m.Problem + ")"
		}
		return "not-mounted"
	}
	state := "unverified"
	if m.Verified {
		state = "verified"
	}
	mode := "ro"
	if m.ReadWrite {
		mode = "rw"
	}
	value := fmt.Sprintf("%s %s", state, mode)
	if m.ID != 0 {
		value += fmt.Sprintf(" id=%d", m.ID)
	}
	if m.Source != "" {
		value += " source=" + m.Source
	}
	if m.FSType != "" {
		value += " fs=" + m.FSType
	}
	if m.Problem != "" {
		value += " (" + m.Problem + ")"
	}
	return value
}

func (d DestinationStatus) String() string {
	switch {
	case d.Exists && d.Writable:
		return "ready"
	case d.Exists:
		return "not-writable"
	case d.WillCreate && d.Writable:
		return "will-create"
	case d.WillCreate:
		return "not-writable"
	default:
		if d.Problem != "" {
			return "unavailable (" + d.Problem + ")"
		}
		return "unavailable"
	}
}

func (p *PolicyPreview) String() string {
	if p == nil {
		return "policy preview: unavailable"
	}
	if !p.Valid {
		return "policy invalid: " + p.Error + "\n"
	}
	state := "not archive-ready"
	if p.ArchiveReady {
		state = "archive-ready"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "policy valid (%s)\n", state)
	builder.WriteString(p.Status.String())
	return builder.String()
}

func line(builder *strings.Builder, key, value string) {
	fmt.Fprintf(builder, "  %-13s %s\n", key, value)
}

func volumeLabel(volume *VolumeStatus) string {
	if volume == nil {
		return "none"
	}
	if volume.Number >= 0 {
		return fmt.Sprintf("#%d", volume.Number)
	}
	return "#?"
}

func formatBytes(value uint64) string {
	const unit = uint64(1024)
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	divisor, exponent := unit, 0
	for next := value / unit; next >= unit && exponent < 5; next /= unit {
		divisor *= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %ciB", float64(value)/float64(divisor), "KMGTPE"[exponent])
}
