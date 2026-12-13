package storage

import (
	"strings"
	"testing"
)

func testCurrentConfig() *Config {
	return &Config{
		Staging:      "/srv/staging",
		StateDir:     "/srv/state",
		VeraCryptBin: "/usr/bin/veracrypt",
		Backends: []Backend{{
			ID:           "media",
			Kind:         KindVeraCrypt,
			ScanDir:      "/srv/volumes",
			Pattern:      `^volume([0-9]+)\.hc$`,
			NumberGroup:  1,
			MountPoint:   "/mnt/media",
			Subdirectory: "Telegram",
			ReserveBytes: 1024,
		}},
	}
}

func TestPolicyFromConfigAndAllowlist(t *testing.T) {
	current := testCurrentConfig()
	allowed := allowedTargetsFromConfig(current)
	if len(allowed) != 1 || allowed[0].Kind != KindVeraCrypt ||
		allowed[0].ScanDir != "/srv/volumes" || allowed[0].MountPoint != "/mnt/media" {
		t.Fatalf("unexpected allowlist: %+v", allowed)
	}
	policy := PolicyFromConfig(current)
	if len(policy.Backends) != 1 || policy.Backends[0].ID != "media" {
		t.Fatalf("unexpected policy: %+v", policy)
	}
	view := policyViewFromConfig(current, allowed)
	if view.Staging != current.Staging || view.VeraCryptBin != current.VeraCryptBin ||
		len(view.Allowed) != 1 {
		t.Fatalf("unexpected view: %+v", view)
	}
}

func TestBuildPolicyConfigAllowlist(t *testing.T) {
	current := testCurrentConfig()
	allowed := allowedTargetsFromConfig(current)
	valid := Policy{Backends: []PolicyBackend{{
		ID:           "album",
		Kind:         KindVeraCrypt,
		ScanDir:      "/srv/volumes",
		Pattern:      `^album([0-9]+)\.hc$`,
		NumberGroup:  1,
		MountPoint:   "/mnt/media",
		Subdirectory: "Telegram/Albums",
		ReserveBytes: 4096,
	}}}
	next, err := buildPolicyConfig(current, allowed, valid)
	if err != nil {
		t.Fatalf("authorized policy rejected: %v", err)
	}
	if next.Staging != current.Staging || next.StateDir != current.StateDir ||
		next.VeraCryptBin != current.VeraCryptBin {
		t.Fatalf("fixed paths changed: %+v", next)
	}
	if next.Backends[0].Subdirectory != "Telegram/Albums" || next.Backends[0].ReserveBytes != 4096 {
		t.Fatalf("editable fields ignored: %+v", next.Backends[0])
	}

	for name, mutate := range map[string]func(*Policy){
		"new mount point": func(p *Policy) { p.Backends[0].MountPoint = "/mnt/other" },
		"new scan dir":    func(p *Policy) { p.Backends[0].ScanDir = "/srv/other" },
		"new kind":        func(p *Policy) { p.Backends[0].Kind = KindLocal },
		"empty list":      func(p *Policy) { p.Backends = nil },
		"unsafe subdir":   func(p *Policy) { p.Backends[0].Subdirectory = "../escape" },
		"bad pattern":     func(p *Policy) { p.Backends[0].Pattern = "[" },
		"bad id":          func(p *Policy) { p.Backends[0].ID = "a/b" },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := Policy{Backends: append([]PolicyBackend(nil), valid.Backends...)}
			mutate(&candidate)
			if _, err := buildPolicyConfig(current, allowed, candidate); err == nil {
				t.Fatal("unauthorized policy accepted")
			}
		})
	}
}

func TestMarshalPolicyRoundTrip(t *testing.T) {
	configs := []*Config{
		testCurrentConfig(),
		{
			Staging:      "/srv/staging",
			StateDir:     "/srv/state",
			VeraCryptBin: "/usr/bin/veracrypt",
			Backends: []Backend{{
				ID:           "local",
				Kind:         KindLocal,
				MountPoint:   "/srv/destination",
				Subdirectory: "Telegram/Nested",
				ReserveBytes: 42,
			}},
		},
	}
	for _, config := range configs {
		data, err := marshalPolicy(config)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		parsed, err := ParseConfig(data)
		if err != nil {
			t.Fatalf("parse generated policy: %v\n%s", err, data)
		}
		if len(parsed.Backends) != 1 ||
			parsed.Backends[0].Subdirectory != config.Backends[0].Subdirectory ||
			parsed.Backends[0].ReserveBytes != config.Backends[0].ReserveBytes {
			t.Fatalf("round trip mismatch: %+v", parsed.Backends)
		}
		if config.Backends[0].Kind == KindLocal && strings.Contains(string(data), "scan_dir") {
			t.Fatalf("local policy emitted rotation fields:\n%s", data)
		}
	}
}

func TestStatusRendering(t *testing.T) {
	selected := VolumeStatus{Number: 8, Name: "volume8.hc", Path: "/srv/volumes/volume8.hc", Size: 2 << 20, Regular: true, Selected: true, Mounted: true}
	mounted := selected
	report := &StatusReport{
		Staging:  "/srv/staging",
		StateDir: "/srv/state",
		Backends: []BackendStatus{{
			ID:           "media",
			Kind:         KindVeraCrypt,
			ScanDir:      "/srv/volumes",
			Pattern:      `^volume([0-9]+)\.hc$`,
			NumberGroup:  1,
			MountPoint:   "/mnt/media",
			Subdirectory: "Telegram",
			ReserveBytes: 1 << 30,
			Volumes: []VolumeStatus{
				{Number: 7, Name: "volume7.hc", Path: "/srv/volumes/volume7.hc", Size: 1 << 20, Regular: true},
				selected,
			},
			Selected:       &selected,
			Mounted:        &mounted,
			Mount:          MountStatus{Mounted: true, Verified: true, ReadWrite: true, ID: 42, Source: "/dev/mapper/veracrypt1", FSType: "ext4"},
			Destination:    DestinationStatus{Exists: true, Writable: true},
			FreeBytes:      10 << 30,
			ArchiveAllowed: true,
		}},
	}
	text := report.String()
	for _, want := range []string{
		"staging=/srv/staging",
		"[media] kind=veracrypt archive=allowed",
		"scan_dir",
		"^volume([0-9]+)",
		"#7",
		"#8",
		"selected",
		"mounted",
		"verified rw",
		"free",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output missing %q:\n%s", want, text)
		}
	}
	preview := (&PolicyPreview{Valid: true, ArchiveReady: true, Status: report}).String()
	if !strings.Contains(preview, "policy valid (archive-ready)") {
		t.Fatalf("unexpected preview: %s", preview)
	}
	invalid := (&PolicyPreview{Valid: false, Error: "bad policy"}).String()
	if !strings.Contains(invalid, "policy invalid: bad policy") {
		t.Fatalf("unexpected invalid preview: %s", invalid)
	}
}
