//go:build linux

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type archiveFixture struct {
	root      string
	stage     string
	data      string
	targetDir string
	task      string
	name      string
	content   []byte
	target    Target
	status    Status
	request   Request
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	data := filepath.Join(root, "data")
	targetDir := filepath.Join(root, "archive")
	for _, directory := range []string{stage, data, targetDir} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	task := strings.Repeat("a", 32)
	name := "hello.txt"
	content := []byte("hello archive\n")
	if err := os.Mkdir(filepath.Join(stage, task), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, task, name), content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	request := Request{
		Task:    task,
		Backend: "media",
		Name:    name,
		SHA256:  hex.EncodeToString(sum[:]),
		Size:    int64(len(content)),
	}
	target := Target{Name: "media", Path: targetDir, Strategy: StrategyDirect}
	status, err := Probe(target)
	if err != nil || !status.Ready {
		t.Fatalf("fixture probe: %+v err=%v", status, err)
	}
	return &archiveFixture{
		root: root, stage: stage, data: data, targetDir: targetDir,
		task: task, name: name, content: content,
		target: target, status: status, request: request,
	}
}

func (f *archiveFixture) archive() (string, error) {
	return Archive(context.Background(), f.stage, f.data, f.target, f.status.Identity, f.request)
}

func (f *archiveFixture) destination() string {
	return filepath.Join(f.targetDir, f.name)
}

func (f *archiveFixture) receiptPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(f.data, "receipts", receiptFile(f.task, "media", f.name, f.targetDir))
}

func TestArchiveDirect(t *testing.T) {
	f := newArchiveFixture(t)
	raw, err := f.archive()
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	if !MatchesReceipt(raw, f.request) {
		t.Fatal("returned receipt does not match the request")
	}
	value, err := parseReceipt([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if value.Destination != f.destination() || value.Mount.Point != f.targetDir {
		t.Fatalf("receipt does not identify the target: %+v", value)
	}
	content, err := os.ReadFile(f.destination())
	if err != nil || string(content) != string(f.content) {
		t.Fatalf("archived content=%q err=%v", content, err)
	}
	info, err := os.Stat(f.destination())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("archived mode=%v err=%v", info.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(f.stage, f.task, f.name)); err != nil {
		t.Fatalf("staging was removed: %v", err)
	}
	entries, err := os.ReadDir(f.targetDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != f.name || entries[0].IsDir() {
		t.Fatalf("expected one flat archive file: %v err=%v", entries, err)
	}

	receipts := filepath.Join(f.data, "receipts")
	dirInfo, err := os.Stat(receipts)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("receipt directory mode=%v err=%v", dirInfo.Mode(), err)
	}
	receiptInfo, err := os.Stat(f.receiptPath(t))
	if err != nil || receiptInfo.Mode().Perm() != 0o600 {
		t.Fatalf("receipt mode=%v err=%v", receiptInfo.Mode(), err)
	}
	stored, err := os.ReadFile(f.receiptPath(t))
	if err != nil || string(stored) != raw {
		t.Fatalf("persisted receipt mismatch: %q err=%v", stored, err)
	}

	replay, err := f.archive()
	if err != nil || replay != raw {
		t.Fatalf("replay mismatch: err=%v", err)
	}
	again, err := Probe(f.target)
	if err != nil || again.Identity != f.status.Identity {
		t.Fatalf("target identity changed after archive: %+v err=%v", again, err)
	}
}

func TestArchiveReceiptReplayVerifiesTargetFile(t *testing.T) {
	f := newArchiveFixture(t)
	raw, err := f.archive()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.destination(), []byte("HELLO ARCHIVE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err == nil || replay != "" {
		t.Fatalf("corrupt destination replayed: %q err=%v", replay, err)
	}
	if err := os.Remove(f.destination()); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err == nil || replay != "" {
		t.Fatalf("missing destination replayed: %q err=%v", replay, err)
	}
	// Restoring the exact bytes makes the durable receipt valid again.
	if err := os.MkdirAll(filepath.Dir(f.destination()), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.destination(), f.content, 0o600); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err != nil || replay != raw {
		t.Fatalf("restored destination did not replay: %q err=%v", replay, err)
	}
}

func TestArchiveReceiptBindsTargetPath(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.archive(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.root, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	target := Target{Name: "media", Path: other, Strategy: StrategyDirect}
	status, err := Probe(target)
	if err != nil || !status.Ready {
		t.Fatalf("other target probe: %+v err=%v", status, err)
	}
	raw, err := Archive(context.Background(), f.stage, f.data, target, status.Identity, f.request)
	if err != nil {
		t.Fatal(err)
	}
	value, err := parseReceipt([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if value.Destination != filepath.Join(other, f.name) || value.Mount.Point != other {
		t.Fatalf("re-pointed archive kept the old receipt: %+v", value)
	}
	content, err := os.ReadFile(filepath.Join(other, f.name))
	if err != nil || string(content) != string(f.content) {
		t.Fatalf("re-pointed content=%q err=%v", content, err)
	}
}

func TestArchiveReceiptReplayBindsIdentity(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.archive(); err != nil {
		t.Fatal(err)
	}
	wrong := strings.Repeat("0", 64)
	replay, err := Archive(context.Background(), f.stage, f.data, f.target, wrong, f.request)
	if err == nil || replay != "" {
		t.Fatalf("receipt replayed for a different identity: %q err=%v", replay, err)
	}
}

func TestArchiveReceiptReplayRequiresReadyTarget(t *testing.T) {
	f := newArchiveFixture(t)
	if _, err := f.archive(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.targetDir); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err == nil || replay != "" {
		t.Fatalf("receipt replayed for an unavailable target: %q err=%v", replay, err)
	}
}

func TestArchiveProgress(t *testing.T) {
	f := newArchiveFixture(t)
	var reports []int64
	raw, err := ArchiveProgress(context.Background(), f.stage, f.data, f.target, f.status.Identity, f.request, func(written int64) {
		reports = append(reports, written)
	})
	if err != nil {
		t.Fatalf("archive with progress: %v", err)
	}
	if !MatchesReceipt(raw, f.request) {
		t.Fatal("receipt does not match")
	}
	if len(reports) == 0 || reports[len(reports)-1] != f.request.Size {
		t.Fatalf("progress did not reach the file size: %v", reports)
	}
	for index := 1; index < len(reports); index++ {
		if reports[index] < reports[index-1] {
			t.Fatalf("progress regressed: %v", reports)
		}
	}
}

func TestArchiveDoesNotOverwrite(t *testing.T) {
	f := newArchiveFixture(t)
	existing := []byte("existing")
	if err := os.WriteFile(f.destination(), existing, 0o600); err != nil {
		t.Fatal(err)
	}
	// Also occupy the first suffixed candidate, with different bytes of the
	// same size, to test both size and digest collisions.
	firstCandidate := filepath.Join(f.targetDir, archiveName(f.request, 1))
	other := []byte(strings.Repeat("x", len(f.content)))
	if err := os.WriteFile(firstCandidate, other, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := f.archive()
	if err != nil || !MatchesReceipt(raw, f.request) {
		t.Fatalf("collision was not safely resolved: %q err=%v", raw, err)
	}
	value, err := parseReceipt([]byte(raw))
	if err != nil || value.Destination != filepath.Join(f.targetDir, archiveName(f.request, 2)) {
		t.Fatalf("receipt destination mismatch: %+v err=%v", value, err)
	}
	for name, want := range map[string][]byte{f.destination(): existing, firstCandidate: other, value.Destination: f.content} {
		content, err := os.ReadFile(name)
		if err != nil || string(content) != string(want) {
			t.Fatalf("%s content=%q err=%v", name, content, err)
		}
	}
	if replay, err := f.archive(); err != nil || replay != raw {
		t.Fatalf("suffixed receipt did not replay: %q err=%v", replay, err)
	}
	// Simulate a crash after the final rename but before the receipt write.
	if err := os.Remove(f.receiptPath(t)); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err != nil || replay != raw {
		t.Fatalf("unreceipted commit was not recovered: %q err=%v", replay, err)
	}
	entries, err := os.ReadDir(f.targetDir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("expected three files and no temporaries: %v err=%v", entries, err)
	}
	if err := os.WriteFile(value.Destination, other, 0o600); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err == nil || replay != "" {
		t.Fatalf("damaged suffixed destination replayed: %q err=%v", replay, err)
	}
	if _, err := os.Stat(filepath.Join(f.stage, f.task, f.name)); err != nil {
		t.Fatalf("staging was removed: %v", err)
	}
}

func TestArchiveLegacyReceipt(t *testing.T) {
	f := newArchiveFixture(t)
	raw, err := f.archive()
	if err != nil {
		t.Fatal(err)
	}
	value, err := parseReceipt([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(f.targetDir, f.task)
	if err := os.Mkdir(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	value.Destination = filepath.Join(legacyDir, f.name)
	if err := os.Rename(f.destination(), value.Destination); err != nil {
		t.Fatal(err)
	}
	legacyRaw, err := marshalReceipt(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.receiptPath(t), legacyRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err != nil || replay != string(legacyRaw) {
		t.Fatalf("legacy receipt did not replay: %q err=%v", replay, err)
	}
	if _, err := os.Stat(f.destination()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy receipt created a new flat file: %v", err)
	}
	if err := os.Remove(value.Destination); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.archive(); err == nil || replay != "" {
		t.Fatalf("missing legacy destination replayed: %q err=%v", replay, err)
	}
}

func TestArchiveLongFilenameCollision(t *testing.T) {
	f := newArchiveFixture(t)
	name := strings.Repeat("影", 83) + ".mp4"
	f.request.Name = name
	if err := os.Rename(filepath.Join(f.stage, f.task, f.name), filepath.Join(f.stage, f.task, name)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.targetDir, name), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := f.archive()
	if err != nil {
		t.Fatal(err)
	}
	value, err := parseReceipt([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	actual := filepath.Base(value.Destination)
	if err := validateName(actual); err != nil || !strings.HasSuffix(actual, ".mp4") || actual == name {
		t.Fatalf("invalid renamed file %q: %v", actual, err)
	}
	if content, err := os.ReadFile(value.Destination); err != nil || string(content) != string(f.content) {
		t.Fatalf("wrong archived content: %q err=%v", content, err)
	}
}

func TestArchiveIdempotentExistingFile(t *testing.T) {
	f := newArchiveFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.destination()), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.destination(), f.content, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := f.archive()
	if err != nil {
		t.Fatalf("identical existing file rejected: %v", err)
	}
	if !MatchesReceipt(raw, f.request) {
		t.Fatal("receipt does not match")
	}
	if _, err := os.Stat(f.receiptPath(t)); err != nil {
		t.Fatalf("receipt was not persisted: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(f.targetDir, ".televault-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files left: %v err=%v", matches, err)
	}
}

func TestArchiveRejectsSymlinks(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		f := newArchiveFixture(t)
		outside := filepath.Join(f.root, "outside")
		if err := os.WriteFile(outside, f.content, 0o600); err != nil {
			t.Fatal(err)
		}
		source := filepath.Join(f.stage, f.task, f.name)
		if err := os.Remove(source); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, source); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if raw, err := f.archive(); err == nil || raw != "" {
			t.Fatalf("symlink source archived: %q err=%v", raw, err)
		}
		if _, err := os.Stat(f.destination()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("destination unexpectedly created: %v", err)
		}
	})
	t.Run("destination file", func(t *testing.T) {
		f := newArchiveFixture(t)
		outside := filepath.Join(f.root, "outside")
		if err := os.WriteFile(outside, f.content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, f.destination()); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if raw, err := f.archive(); err == nil || raw != "" {
			t.Fatalf("symlink destination archived: %q err=%v", raw, err)
		}
		content, err := os.ReadFile(outside)
		if err != nil || string(content) != string(f.content) {
			t.Fatalf("modified symlink target: %q err=%v", content, err)
		}
	})
}

func TestArchiveRejectsInvalidInputs(t *testing.T) {
	t.Run("canceled context", func(t *testing.T) {
		f := newArchiveFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := Archive(ctx, f.stage, f.data, f.target, f.status.Identity, f.request); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled context error=%v", err)
		}
	})
	t.Run("missing data root", func(t *testing.T) {
		f := newArchiveFixture(t)
		if err := os.RemoveAll(f.data); err != nil {
			t.Fatal(err)
		}
		if _, err := f.archive(); err == nil {
			t.Fatal("missing data root accepted")
		}
	})
	t.Run("relative paths", func(t *testing.T) {
		f := newArchiveFixture(t)
		if _, err := Archive(context.Background(), "stage", f.data, f.target, f.status.Identity, f.request); err == nil {
			t.Fatal("relative staging accepted")
		}
		if _, err := Archive(context.Background(), f.stage, "data", f.target, f.status.Identity, f.request); err == nil {
			t.Fatal("relative data root accepted")
		}
	})
	t.Run("missing identity", func(t *testing.T) {
		f := newArchiveFixture(t)
		if _, err := Archive(context.Background(), f.stage, f.data, f.target, "", f.request); err == nil {
			t.Fatal("missing identity accepted")
		}
	})
	t.Run("wrong identity", func(t *testing.T) {
		f := newArchiveFixture(t)
		if _, err := Archive(context.Background(), f.stage, f.data, f.target, strings.Repeat("0", 64), f.request); err == nil {
			t.Fatal("wrong identity accepted")
		}
		if _, err := os.Stat(f.destination()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("destination created with wrong identity: %v", err)
		}
	})
	t.Run("digest mismatch", func(t *testing.T) {
		f := newArchiveFixture(t)
		f.request.SHA256 = strings.Repeat("0", 64)
		if _, err := f.archive(); err == nil {
			t.Fatal("digest mismatch accepted")
		}
		matches, err := filepath.Glob(filepath.Join(f.targetDir, ".televault-*"))
		if err != nil || len(matches) != 0 {
			t.Fatalf("temporary files left: %v err=%v", matches, err)
		}
		if _, err := os.Stat(f.destination()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("destination created after digest mismatch: %v", err)
		}
	})
	t.Run("size mismatch", func(t *testing.T) {
		f := newArchiveFixture(t)
		f.request.Size++
		if _, err := f.archive(); err == nil {
			t.Fatal("size mismatch accepted")
		}
	})
	t.Run("negative MinFree", func(t *testing.T) {
		f := newArchiveFixture(t)
		f.target.MinFree = -1
		if _, err := f.archive(); err == nil {
			t.Fatal("negative MinFree accepted")
		}
	})
}

func TestArchiveMinFree(t *testing.T) {
	f := newArchiveFixture(t)
	target := f.target
	// Other CI jobs may be writing to this filesystem. Avoid asserting that
	// successive reads of free space are identical.
	target.MinFree = 1<<63 - 1
	if _, err := Archive(context.Background(), f.stage, f.data, target, f.status.Identity, f.request); err == nil {
		t.Fatal("archive ignored the minimum free space")
	}
	if _, err := os.Stat(f.destination()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination created without space: %v", err)
	}
}

func TestArchiveCancellationDuringCopyRetainsSource(t *testing.T) {
	f := newArchiveFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var copied bool
	raw, err := ArchiveProgress(ctx, f.stage, f.data, f.target, f.status.Identity, f.request, func(written int64) {
		if written > 0 {
			copied = true
			cancel()
		}
	})
	if !copied || !errors.Is(err, context.Canceled) || raw != "" {
		t.Fatalf("copy was not interrupted: copied=%v receipt=%q err=%v", copied, raw, err)
	}
	entries, err := os.ReadDir(f.targetDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cancelled copy left destination files: %v %v", entries, err)
	}
	source, err := os.ReadFile(filepath.Join(f.stage, f.task, f.name))
	if err != nil || string(source) != string(f.content) {
		t.Fatalf("cancelled copy changed staging: %q %v", source, err)
	}
	if raw, err = f.archive(); err != nil || !MatchesReceipt(raw, f.request) {
		t.Fatalf("retry failed: %q %v", raw, err)
	}
}
