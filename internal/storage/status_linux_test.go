//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectLocalBackend(t *testing.T) {
	config, _, destination := localConfig(t)
	subdirectory := path.Join(destination, "Telegram")
	if err := os.Mkdir(subdirectory, 0o750); err != nil {
		t.Fatal(err)
	}
	report, err := InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Backends) != 1 {
		t.Fatalf("unexpected backends: %+v", report.Backends)
	}
	backend := report.Backends[0]
	if backend.Kind != KindLocal || !backend.Mount.Verified || !backend.Mount.ReadWrite ||
		!backend.Destination.Exists || !backend.Destination.Writable ||
		!backend.ArchiveAllowed || backend.FreeBytes == 0 || backend.Problem != "" {
		t.Fatalf("unexpected local status: %+v", backend)
	}

	if err := os.RemoveAll(subdirectory); err != nil {
		t.Fatal(err)
	}
	report, err = InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	backend = report.Backends[0]
	if backend.Destination.Exists || !backend.Destination.WillCreate ||
		!backend.Destination.Writable || !backend.ArchiveAllowed {
		t.Fatalf("missing destination not reported as creatable: %+v", backend.Destination)
	}
	if _, err := os.Stat(subdirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspection created the destination: %v", err)
	}

	config.Backends[0].ReserveBytes = int64(^uint64(0) >> 1)
	report, err = InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	backend = report.Backends[0]
	if backend.ArchiveAllowed || !strings.Contains(backend.Problem, "insufficient free space") {
		t.Fatalf("reserve was not enforced: %+v", backend)
	}
}

func TestInspectVeraCryptVolumes(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	state := filepath.Join(root, "state")
	scan := filepath.Join(root, "volumes")
	mountPoint := filepath.Join(root, "media")
	for _, directory := range []string{staging, scan, mountPoint} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"volume6.hc", "volume7.hc", "volume8.hc", "ignore.txt"} {
		if err := os.WriteFile(filepath.Join(scan, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	document := fmt.Sprintf(`
staging = %q
state_dir = %q
[[backends]]
id = "media"
kind = "veracrypt"
scan_dir = %q
pattern = '^volume([0-9]+)\.hc$'
number_group = 1
mount_point = %q
subdirectory = "Telegram"
`, staging, state, scan, mountPoint)
	config, err := ParseConfig([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	report, err := InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	backend := report.Backends[0]
	if len(backend.Volumes) != 3 {
		t.Fatalf("unexpected volumes: %+v", backend.Volumes)
	}
	for index, number := range []int{6, 7, 8} {
		if backend.Volumes[index].Number != number || !backend.Volumes[index].Regular {
			t.Fatalf("volume %d: %+v", index, backend.Volumes[index])
		}
	}
	if backend.Selected == nil || backend.Selected.Number != 8 {
		t.Fatalf("selected=%+v", backend.Selected)
	}
	if backend.Mount.Verified || backend.ArchiveAllowed || backend.Problem == "" {
		t.Fatalf("unmounted backend reported as ready: %+v", backend)
	}

	if err := os.WriteFile(filepath.Join(scan, "volume08.hc"), []byte("duplicate"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	backend = report.Backends[0]
	if backend.ArchiveAllowed || !strings.Contains(backend.Problem, "ambiguous volume number 8") {
		t.Fatalf("duplicate volume accepted: %+v", backend)
	}

	if err := os.WriteFile(filepath.Join(scan, "volume1234567890123456789.hc"), []byte("long"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = InspectConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	backend = report.Backends[0]
	found := false
	for _, volume := range backend.Volumes {
		if volume.Number == -1 && volume.Problem != "" {
			found = true
		}
	}
	if !found || backend.ArchiveAllowed {
		t.Fatalf("malformed volume number not reported: %+v", backend)
	}
}

func localConfigWithFile(t *testing.T) (*Config, string, string) {
	t.Helper()
	root := t.TempDir()
	staging := filepath.Join(root, "staging")
	state := filepath.Join(root, "state")
	destination := filepath.Join(root, "destination")
	for _, directory := range []string{staging, destination} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	document := fmt.Sprintf(`
staging = %q
state_dir = %q
[[backends]]
id = "media"
kind = "local"
mount_point = %q
subdirectory = "Telegram"
`, staging, state, destination)
	config, err := ParseConfig([]byte(document))
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	filename := filepath.Join(root, "agent.toml")
	if err := os.WriteFile(filename, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	return config, filename, destination
}

func TestAgentPolicyLifecycle(t *testing.T) {
	_, filename, destination := localConfigWithFile(t)
	agent, err := OpenAgentFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	view, err := agent.GetPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Backends) != 1 || len(view.Allowed) != 1 ||
		view.Allowed[0].MountPoint != destination || view.Allowed[0].Kind != KindLocal {
		t.Fatalf("unexpected policy view: %+v", view)
	}

	candidate := Policy{Backends: []PolicyBackend{{
		ID:           "media",
		Kind:         KindLocal,
		MountPoint:   destination,
		Subdirectory: "Other",
		ReserveBytes: 1024,
	}}}
	preview, err := agent.PreviewPolicy(context.Background(), candidate)
	if err != nil || !preview.Valid || preview.Status == nil {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	if preview.Status.Backends[0].Subdirectory != "Other" || !preview.ArchiveReady {
		t.Fatalf("preview did not reflect candidate: %+v", preview.Status.Backends[0])
	}
	data, err := os.ReadFile(filename)
	if err != nil || strings.Contains(string(data), "Other") {
		t.Fatalf("preview modified the config: %v %s", err, data)
	}

	unauthorized := candidate
	unauthorized.Backends = append([]PolicyBackend(nil), candidate.Backends...)
	unauthorized.Backends[0].MountPoint = "/srv/not-authorized"
	preview, err = agent.PreviewPolicy(context.Background(), unauthorized)
	if err != nil || preview.Valid || !strings.Contains(preview.Error, "not authorized") {
		t.Fatalf("unauthorized preview=%+v err=%v", preview, err)
	}

	applied, err := agent.ApplyPolicy(context.Background(), candidate)
	if err != nil || !applied.Valid {
		t.Fatalf("apply=%+v err=%v", applied, err)
	}
	reloaded, err := LoadConfig(filename)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Backends[0].Subdirectory != "Other" || reloaded.Backends[0].ReserveBytes != 1024 {
		t.Fatalf("config was not updated: %+v", reloaded.Backends[0])
	}
	if agent.Config().Backends[0].Subdirectory != "Other" {
		t.Fatalf("agent did not activate the policy: %+v", agent.Config().Backends[0])
	}

	invalid, err := agent.ApplyPolicy(context.Background(), Policy{})
	if err != nil || invalid.Valid {
		t.Fatalf("invalid apply=%+v err=%v", invalid, err)
	}
	reloaded, err = LoadConfig(filename)
	if err != nil || reloaded.Backends[0].Subdirectory != "Other" {
		t.Fatalf("invalid apply changed the config: %v %+v", err, reloaded)
	}
}

func TestAgentPolicyRequiresConfigFile(t *testing.T) {
	config, _, _ := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	candidate := PolicyFromConfig(config)
	_, err = agent.ApplyPolicy(context.Background(), candidate)
	requireCode(t, err, codePolicy)
}

func TestAgentPolicyWriteFailureKeepsOldPolicy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	_, filename, _ := localConfigWithFile(t)
	agent, err := OpenAgentFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	parent := filepath.Dir(filename)
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0o700)

	candidate := Policy{Backends: []PolicyBackend{{
		ID:           "media",
		Kind:         KindLocal,
		MountPoint:   agent.Config().Backends[0].MountPoint,
		Subdirectory: "Changed",
	}}}
	if _, err := agent.ApplyPolicy(context.Background(), candidate); err == nil {
		t.Fatal("write failure was ignored")
	}
	if agent.Config().Backends[0].Subdirectory != "Telegram" {
		t.Fatalf("in-memory policy changed after failure: %+v", agent.Config().Backends[0])
	}
	reloaded, err := LoadConfig(filename)
	if err != nil || reloaded.Backends[0].Subdirectory != "Telegram" {
		t.Fatalf("config file changed after failure: %v %+v", err, reloaded)
	}
}

func TestOpenAgentFileRejectsRelativePath(t *testing.T) {
	if _, err := OpenAgentFile("agent.toml"); err == nil {
		t.Fatal("relative config path accepted")
	}
}
