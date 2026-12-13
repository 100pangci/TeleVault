//go:build linux

package storage

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestProbeDirectTemporaryDirectory(t *testing.T) {
	root := t.TempDir()
	target := Target{Name: "media", Path: root, Strategy: StrategyDirect}
	status, err := Probe(target)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !status.Ready {
		t.Fatalf("temporary direct target is not ready: %+v", status)
	}
	if status.Identity == "" {
		t.Fatal("identity is empty")
	}
	if status.Free <= 0 || status.Total < status.Free {
		t.Fatalf("unexpected space: free=%d total=%d", status.Free, status.Total)
	}
	var info unix.Stat_t
	if err := unix.Stat(root, &info); err != nil {
		t.Fatal(err)
	}
	if status.Device != formatDevice(uint64(info.Dev)) {
		t.Fatalf("device=%q want %q", status.Device, formatDevice(uint64(info.Dev)))
	}
	if status.FSType == "" {
		t.Fatal("filesystem type was not detected")
	}
	again, err := Probe(target)
	if err != nil || again.Identity != status.Identity {
		t.Fatalf("identity is not stable: %+v err=%v", again, err)
	}

	low := target
	low.MinFree = math.MaxInt64
	if value, err := Probe(low); err != nil || value.Ready {
		t.Fatalf("excessive MinFree accepted: %+v err=%v", value, err)
	}
}

func TestProbeDirectRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for name, path := range map[string]string{
		"missing": filepath.Join(root, "missing"),
		"file":    file,
		"symlink": link,
	} {
		t.Run(name, func(t *testing.T) {
			status, err := Probe(Target{Name: "media", Path: path, Strategy: StrategyDirect})
			if err != nil {
				t.Fatalf("probe returned an infrastructure error: %v", err)
			}
			if status.Ready {
				t.Fatalf("unsafe path accepted: %+v", status)
			}
		})
	}
	if _, err := Probe(Target{Name: "media", Path: "relative", Strategy: StrategyDirect}); err == nil {
		t.Fatal("relative target accepted")
	}
	if _, err := Probe(Target{Name: "media", Path: root, Strategy: "other"}); err == nil {
		t.Fatal("unknown strategy accepted")
	}
}

func TestProbeDirectExpectedBasis(t *testing.T) {
	root := t.TempDir()
	status, err := Probe(Target{Name: "media", Path: root, Strategy: StrategyDirect})
	if err != nil || !status.Ready {
		t.Fatalf("probe: %+v err=%v", status, err)
	}
	badDevice := "0:0"
	if sameDevice(badDevice, status.Device) {
		badDevice = "0:1"
	}
	if value, err := Probe(Target{Name: "media", Path: root, Strategy: StrategyDirect, Device: badDevice}); err != nil || value.Ready {
		t.Fatalf("device mismatch accepted: %+v err=%v", value, err)
	}
	if value, err := Probe(Target{Name: "media", Path: root, Strategy: StrategyDirect, FSType: "nonesuch"}); err != nil || value.Ready {
		t.Fatalf("filesystem mismatch accepted: %+v err=%v", value, err)
	}
}

func writableMountPoint(t *testing.T) string {
	t.Helper()
	entries, err := readMountInfo()
	if err != nil {
		t.Skipf("mount table unavailable: %v", err)
	}
	preferred := []string{"/dev/shm", "/run", "/tmp"}
	for _, name := range preferred {
		for _, entry := range entries {
			if entry.MountPoint != name || !entry.ReadWrite {
				continue
			}
			fd, err := openAbsoluteDirectory(name)
			if err != nil {
				continue
			}
			writable := unix.Faccessat(fd, ".", unix.W_OK, unix.AT_EACCESS) == nil
			unix.Close(fd)
			if writable {
				return name
			}
		}
	}
	t.Skip("no writable mount point available for mount-strategy tests")
	return ""
}

func TestProbeMountStrategies(t *testing.T) {
	mountPoint := writableMountPoint(t)
	auto, err := Probe(Target{Name: "media", Path: mountPoint, Strategy: StrategyMountAuto})
	if err != nil {
		t.Fatalf("mount auto probe: %v", err)
	}
	if !auto.Ready {
		t.Skipf("mount point %s is not archive-ready in this environment: %+v", mountPoint, auto)
	}
	if auto.Identity == "" || auto.Device == "" || auto.FSType == "" {
		t.Fatalf("incomplete mount status: %+v", auto)
	}

	for _, strategy := range []string{StrategyMountAuto, StrategyMountConfirm} {
		target := Target{
			Name:     "media",
			Path:     mountPoint,
			Strategy: strategy,
			Device:   auto.Device,
			FSType:   auto.FSType,
		}
		status, err := Probe(target)
		if err != nil || !status.Ready {
			t.Fatalf("%s probe failed: %+v err=%v", strategy, status, err)
		}
		if status.Device != auto.Device || status.FSType != auto.FSType {
			t.Fatalf("%s basis changed: %+v", strategy, status)
		}
		stable, err := Probe(target)
		if err != nil || stable.Identity != status.Identity {
			t.Fatalf("%s identity is not stable: %+v err=%v", strategy, stable, err)
		}
	}

	wrongDevice := "0:0"
	if sameDevice(wrongDevice, auto.Device) {
		wrongDevice = "0:1"
	}
	if status, err := Probe(Target{
		Name: "media", Path: mountPoint, Strategy: StrategyMountConfirm,
		Device: wrongDevice, FSType: auto.FSType,
	}); err != nil || status.Ready {
		t.Fatalf("wrong device accepted: %+v err=%v", status, err)
	}
	if status, err := Probe(Target{
		Name: "media", Path: mountPoint, Strategy: StrategyMountConfirm,
		Device: auto.Device, FSType: "nonesuch",
	}); err != nil || status.Ready {
		t.Fatalf("wrong filesystem accepted: %+v err=%v", status, err)
	}
}

func TestProbeMountRejectsPlainDirectory(t *testing.T) {
	root := t.TempDir()
	status, err := Probe(Target{Name: "media", Path: root, Strategy: StrategyMountAuto})
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if status.Ready {
		t.Fatalf("plain directory accepted as a mount: %+v", status)
	}
}

func TestIdentityIncludesBootID(t *testing.T) {
	boot, err := currentBootID()
	if err != nil {
		t.Fatal(err)
	}
	key := func(boot string, mount, unique uint64) string {
		return basisIdentity(StrategyMountConfirm, unix.Stat_t{}, mountEntry{}, boot, mount, unique)
	}
	original := key(boot, 9, 100)
	if original == key(boot+"-new", 9, 100) || original == key(boot, 10, 100) || original == key(boot, 9, 101) {
		t.Fatal("mount identity survived a reboot, remount or recycled mount ID")
	}
}
