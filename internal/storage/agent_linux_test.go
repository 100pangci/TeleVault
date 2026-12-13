//go:build linux

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func localConfig(t *testing.T) (*Config, string, string) {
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
	return config, staging, destination
}

func stageFile(t *testing.T, staging, task, name string, content []byte) Request {
	t.Helper()
	directory := filepath.Join(staging, task)
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, name), content, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	return Request{
		Task:    task,
		Backend: "media",
		Name:    name,
		SHA256:  hex.EncodeToString(digest[:]),
		Size:    int64(len(content)),
	}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var coded *codedError
	if !errors.As(err, &coded) || coded.code != code {
		t.Fatalf("error %v does not have code %q", err, code)
	}
}

func TestAgentLocalArchiveAndReplay(t *testing.T) {
	config, staging, destination := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	task := strings.Repeat("a", 32)
	request := stageFile(t, staging, task, "hello.txt", []byte("hello archive\n"))
	receiptText, err := agent.Handle(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	value, err := parseReceipt([]byte(receiptText))
	if err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if value.Task != task || value.Destination != path.Join(destination, "Telegram", "hello.txt") {
		t.Fatalf("unexpected receipt: %+v", value)
	}
	if value.Volume != nil || value.Mount.ID != 0 {
		t.Fatalf("local receipt exposed volume evidence: %+v", value)
	}
	archived, err := os.ReadFile(value.Destination)
	if err != nil || string(archived) != "hello archive\n" {
		t.Fatalf("archived content=%q err=%v", archived, err)
	}
	if _, err := os.Stat(filepath.Join(staging, task, "hello.txt")); err != nil {
		t.Fatalf("staging was removed: %v", err)
	}
	if status, err := agent.Handle(context.Background(), Request{Task: task, Name: ""}); err != nil || status != statusArchived {
		t.Fatalf("status=%q err=%v", status, err)
	}
	replay, err := agent.Handle(context.Background(), request)
	if err != nil || replay != receiptText {
		t.Fatalf("replay mismatch: err=%v\nfirst=%s\nsecond=%s", err, receiptText, replay)
	}
	if status, err := agent.Handle(context.Background(), Request{Task: strings.Repeat("f", 32)}); err != nil || status != statusUnknown {
		t.Fatalf("unknown status=%q err=%v", status, err)
	}

	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	agent, err = OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	replay, err = agent.Handle(context.Background(), request)
	if err != nil || replay != receiptText {
		t.Fatalf("replay after restart: err=%v", err)
	}

	mismatch := request
	mismatch.SHA256 = strings.Repeat("c", 64)
	_, err = agent.Handle(context.Background(), mismatch)
	requireCode(t, err, codeConflict)

	if matches, err := filepath.Glob(filepath.Join(destination, "Telegram", ".televault-*")); err != nil || len(matches) != 0 {
		t.Fatalf("temporary files left: %v err=%v", matches, err)
	}
}

func TestAgentAlbumReceiptsArePerFile(t *testing.T) {
	config, staging, destination := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	task := strings.Repeat("9", 32)
	first := stageFile(t, staging, task, "first.txt", []byte("first entry"))
	second := stageFile(t, staging, task, "second.txt", []byte("second entry"))
	firstReceipt, err := agent.Handle(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	secondReceipt, err := agent.Handle(context.Background(), second)
	if err != nil {
		t.Fatalf("second file in the same task failed: %v", err)
	}
	if firstReceipt == secondReceipt {
		t.Fatal("album files shared one receipt")
	}
	for request, expected := range map[Request]string{first: firstReceipt, second: secondReceipt} {
		value, err := parseReceipt([]byte(expected))
		if err != nil {
			t.Fatal(err)
		}
		if value.Name != request.Name || value.Task != task {
			t.Fatalf("receipt does not identify the file: %+v", value)
		}
		replay, err := agent.Handle(context.Background(), request)
		if err != nil || replay != expected {
			t.Fatalf("replay for %s: %v", request.Name, err)
		}
		if _, err := os.Stat(path.Join(destination, "Telegram", request.Name)); err != nil {
			t.Fatalf("missing archived %s: %v", request.Name, err)
		}
	}
	bad := first
	bad.SHA256 = strings.Repeat("0", 64)
	if _, err := agent.Handle(context.Background(), bad); err == nil {
		t.Fatal("mismatched album receipt accepted")
	}
}

func TestAgentBackendStatus(t *testing.T) {
	config, _, _ := localConfig(t)
	if err := os.MkdirAll(path.Join(config.Backends[0].MountPoint, "Telegram"), 0o750); err != nil {
		t.Fatal(err)
	}
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	status, err := agent.Handle(context.Background(), Request{Backend: "media"})
	if err != nil || !strings.Contains(status, "backend media") ||
		!strings.Contains(status, "kind=local") || !strings.Contains(status, "directory=ready") {
		t.Fatalf("local status=%q err=%v", status, err)
	}
	if ready, err := agent.Handle(context.Background(), Request{}); err != nil || ready != statusReady {
		t.Fatalf("liveness=%q err=%v", ready, err)
	}
	if _, err := agent.Handle(context.Background(), Request{Backend: "missing"}); err == nil {
		t.Fatal("unknown backend status accepted")
	}
}

func TestVeraCryptBackendStatus(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(scan, "volume7.hc"), []byte("volume"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := ParseConfig([]byte(fmt.Sprintf(`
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
`, staging, state, scan, mountPoint)))
	if err != nil {
		t.Fatal(err)
	}
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	status, err := agent.Handle(context.Background(), Request{Backend: "media"})
	if err != nil || !strings.Contains(status, "kind=veracrypt") ||
		!strings.Contains(status, "volume=7") || !strings.Contains(status, "mount=failed") {
		t.Fatalf("veracrypt status=%q err=%v", status, err)
	}
	if _, err := os.Stat(filepath.Join(mountPoint, "Telegram")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status query created a destination: %v", err)
	}
}

func TestAgentUnknownBackendAndInvalidSource(t *testing.T) {
	config, staging, destination := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	task := strings.Repeat("b", 32)
	request := stageFile(t, staging, task, "file.bin", []byte("data"))
	unknown := request
	unknown.Backend = "other"
	_, err = agent.Handle(context.Background(), unknown)
	requireCode(t, err, codeUnknown)

	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkTask := strings.Repeat("c", 32)
	linkDirectory := filepath.Join(staging, linkTask)
	if err := os.Mkdir(linkDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(linkDirectory, "file.bin")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	linkRequest := request
	linkRequest.Task = linkTask
	_, err = agent.Handle(context.Background(), linkRequest)
	requireCode(t, err, codeSource)

	if _, err := os.Stat(filepath.Join(destination, "Telegram", "file.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive unexpectedly created: %v", err)
	}
}

func TestAgentDoesNotOverwrite(t *testing.T) {
	config, staging, destination := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	targetDirectory := filepath.Join(destination, "Telegram")
	if err := os.Mkdir(targetDirectory, 0o750); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(targetDirectory, "same.bin")
	if err := os.WriteFile(target, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := stageFile(t, staging, strings.Repeat("d", 32), "same.bin", []byte("new content"))
	_, err = agent.Handle(context.Background(), request)
	requireCode(t, err, codeConflict)
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "existing" {
		t.Fatalf("existing file was modified: %q err=%v", content, err)
	}
	if _, err := os.Stat(filepath.Join(staging, request.Task, request.Name)); err != nil {
		t.Fatalf("staging was removed on conflict: %v", err)
	}
}

func TestLatestVolumeRotation(t *testing.T) {
	directory := t.TempDir()
	expression := regexp.MustCompile(`^volume([0-9]+)\.hc$`)
	write := func(name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("volume6.hc", 1)
	write("volume7.hc", 2)
	write("ignore.txt", 3)
	selected, err := latestVolume(directory, expression, 1)
	if err != nil || selected.number != 7 || selected.size != 2 {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	write("volume8.hc", 4)
	selected, err = latestVolume(directory, expression, 1)
	if err != nil || selected.number != 8 {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	write("volume010.hc", 5)
	selected, err = latestVolume(directory, expression, 1)
	if err != nil || selected.number != 10 {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	if selected.device == 0 && selected.inode == 0 {
		t.Fatal("volume identity was not captured")
	}

	ambiguous := t.TempDir()
	for _, name := range []string{"volume7.hc", "volume07.hc"} {
		if err := os.WriteFile(filepath.Join(ambiguous, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := latestVolume(ambiguous, expression, 1); err == nil {
		t.Fatal("duplicate volume number accepted")
	}

	symlinked := t.TempDir()
	target := filepath.Join(symlinked, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(symlinked, "volume9.hc")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := latestVolume(symlinked, expression, 1); err == nil {
		t.Fatal("symlink volume accepted")
	}
}

func TestVerifyVeraCryptListCorrelation(t *testing.T) {
	volumePath := filepath.Join(t.TempDir(), "volume7.hc")
	if err := os.WriteFile(volumePath, []byte("volume"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(t.TempDir(), "volume8.hc")
	if err := os.WriteFile(otherPath, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	volume := &volumeEvidence{number: 7, path: canonicalPath(volumePath), size: 6}
	ctx := context.Background()
	writeList := func(output string) string {
		t.Helper()
		script := filepath.Join(t.TempDir(), "veracrypt")
		content := "#!/bin/sh\ncat <<'EOF'\n" + output + "EOF\n"
		if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
		return script
	}

	kernel := mountEntry{FSType: "ext4", Source: "/dev/loop7", MountPoint: "/mnt/media"}
	accepted := writeList(fmt.Sprintf("1: %s /dev/loop7 /mnt/media\n", volumePath))
	if err := verifyVolumeMounted(ctx, kernel, volume, accepted); err != nil {
		t.Fatalf("kernel VeraCrypt mount rejected: %v", err)
	}
	fuse := mountEntry{FSType: "fuse.veracrypt", Source: "veracrypt", MountPoint: "/mnt/media"}
	fuseList := writeList(fmt.Sprintf("1: %s veracrypt /mnt/media\n", volumePath))
	if err := verifyVolumeMounted(ctx, fuse, volume, fuseList); err != nil {
		t.Fatalf("FUSE VeraCrypt mount rejected: %v", err)
	}

	// Fields that match on different lines are not evidence.
	crossed := writeList(fmt.Sprintf("1: %s /dev/loop7 /mnt/other\n2: %s /dev/loop7 /mnt/media\n", volumePath, otherPath))
	if err := verifyVolumeMounted(ctx, kernel, volume, crossed); err == nil {
		t.Fatal("cross-line correlation accepted")
	}
	wrongDevice := writeList(fmt.Sprintf("1: %s /dev/loop8 /mnt/media\n", volumePath))
	if err := verifyVolumeMounted(ctx, kernel, volume, wrongDevice); err == nil {
		t.Fatal("wrong virtual device accepted")
	}
	wrongMount := writeList(fmt.Sprintf("1: %s /dev/loop7 /mnt/other\n", volumePath))
	if err := verifyVolumeMounted(ctx, kernel, volume, wrongMount); err == nil {
		t.Fatal("wrong mount point accepted")
	}
	bareLoop := writeList(fmt.Sprintf("1: %s /dev/loop8 /mnt/other\n", otherPath))
	if err := verifyVolumeMounted(ctx, kernel, volume, bareLoop); err == nil {
		t.Fatal("unlisted bare loop mount accepted as VeraCrypt")
	}
	empty := writeList("")
	if err := verifyVolumeMounted(ctx, kernel, volume, empty); err == nil {
		t.Fatal("empty VeraCrypt list accepted")
	}
	if err := verifyVolumeMounted(ctx, kernel, nil, accepted); err == nil {
		t.Fatal("missing volume evidence accepted")
	}
}

func TestAgentServeAndCall(t *testing.T) {
	config, staging, _ := localConfig(t)
	agent, err := OpenAgent(config)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	request := stageFile(t, staging, strings.Repeat("e", 32), "network.bin", []byte("over the socket"))

	socket := filepath.Join(t.TempDir(), "agent.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, socket) }()

	var receipt string
	for attempt := 0; attempt < 200; attempt++ {
		receipt, err = Call(context.Background(), socket, request)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if _, err := parseReceipt([]byte(receipt)); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	status, err := Call(context.Background(), socket, Request{Task: request.Task})
	if err != nil || status != statusArchived {
		t.Fatalf("status=%q err=%v", status, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket was not removed: %v", err)
	}
}

func TestAgentRejectsUntrustedStaging(t *testing.T) {
	config, staging, _ := localConfig(t)
	if err := os.Chmod(staging, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAgent(config); err == nil {
		t.Fatal("world-writable staging accepted")
	}
}

func TestRevalidateDuringCopy(t *testing.T) {
	cfg, _, dest := localConfig(t)
	agent, err := OpenAgent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	backend := &cfg.Backends[0]
	before, err := agent.observeTarget(t.Context(), cfg, backend, 1, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(before.destFD)
	if _, err = agent.observeTarget(t.Context(), cfg, backend, ^uint64(0), false, before); err == nil {
		t.Fatal("accepted insufficient free space")
	}
	if err = os.Rename(dest, dest+"-detached"); err != nil {
		t.Fatal(err)
	}
	if _, err = agent.observeTarget(t.Context(), cfg, backend, 0, false, before); err == nil {
		t.Fatal("removed mount accepted")
	}
	if err = os.MkdirAll(filepath.Join(dest, backend.Subdirectory), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = agent.observeTarget(t.Context(), cfg, backend, 0, false, before); err == nil {
		t.Fatal("replacement directory accepted")
	}
	snapshot := targetEvidence{mountID: 32, volume: &volumeEvidence{number: 7, inode: 45}}
	for _, next := range []targetEvidence{{mountID: 33, volume: snapshot.volume}, {mountID: 32, volume: &volumeEvidence{number: 8, inode: 46}}, {mountID: 32, volume: &volumeEvidence{number: 7, inode: 47}}} {
		if checkUnchanged(&snapshot, &next) == nil {
			t.Fatal("volume or mount identity change accepted")
		}
	}
}
