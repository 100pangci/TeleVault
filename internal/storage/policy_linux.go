//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// PreviewPolicy validates a candidate against the startup allowlist and
// returns the live result of what that policy would recognize. It never writes
// a file or creates a destination directory.
func (a *Agent) PreviewPolicy(ctx context.Context, candidate Policy) (*PolicyPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next, err := buildPolicyConfig(a.currentConfig(), a.allowed, candidate)
	if err != nil {
		return &PolicyPreview{Valid: false, Error: err.Error()}, nil
	}
	status, err := InspectConfig(ctx, next)
	if err != nil {
		return nil, err
	}
	return policyPreview(status), nil
}

// ApplyPolicy validates, live-inspects, atomically installs and then activates
// a candidate policy. The startup allowlist is never expanded. If installation
// fails, the previous file and in-memory policy remain in effect.
func (a *Agent) ApplyPolicy(ctx context.Context, candidate Policy) (*PolicyPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.applyMu.Lock()
	defer a.applyMu.Unlock()

	current := a.currentConfig()
	next, err := buildPolicyConfig(current, a.allowed, candidate)
	if err != nil {
		return &PolicyPreview{Valid: false, Error: err.Error()}, nil
	}
	if a.configPath == "" {
		return nil, coded(codePolicy, errors.New("policy updates require a host config file"))
	}
	status, err := InspectConfig(ctx, next)
	if err != nil {
		return nil, coded(codePolicy, err)
	}
	data, err := marshalPolicy(next)
	if err != nil {
		return nil, coded(codePolicy, err)
	}
	if err := writeConfigFile(a.configPath, data); err != nil {
		return nil, coded(codePolicy, err)
	}
	a.setConfig(next)
	return policyPreview(status), nil
}

// writeConfigFile replaces the agent-owned policy file. The temporary file is
// created in the same trusted directory, synchronized, and renamed over the
// destination. A crash leaves either the old or the new complete file.
func writeConfigFile(filename string, data []byte) error {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return errors.New("config path must be a normalized absolute path")
	}
	if len(data) == 0 || len(data) > 1<<20 {
		return errors.New("config file size is invalid")
	}
	parent := filepath.Dir(filename)
	base := filepath.Base(filename)
	if base == "." || base == ".." || strings.ContainsRune(base, 0) {
		return errors.New("invalid config path")
	}
	parentFD, err := openDirectory(parent, false, dirTrusted)
	if err != nil {
		return fmt.Errorf("open config directory: %w", err)
	}
	defer unix.Close(parentFD)
	var parentInfo unix.Stat_t
	if err := unix.Fstat(parentFD, &parentInfo); err != nil {
		return fmt.Errorf("stat config directory: %w", err)
	}
	if parentInfo.Uid != uint32(os.Geteuid()) {
		return errors.New("config directory must be owned by the agent")
	}
	var existing unix.Stat_t
	if err := unix.Fstatat(parentFD, base, &existing, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("inspect config file: %w", err)
	}
	if existing.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("config path must be a regular file")
	}
	if existing.Uid != uint32(os.Geteuid()) {
		return errors.New("config file must be owned by the agent")
	}
	if existing.Mode&0o022 != 0 {
		return errors.New("config file must not be writable by group or others")
	}

	suffix, err := randomHex(8)
	if err != nil {
		return err
	}
	temporary := ".televault-policy-" + suffix + ".tmp"
	fd, err := unix.Openat(parentFD, temporary,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}
	file := os.NewFile(uintptr(fd), temporary)
	if file == nil {
		unix.Close(fd)
		_ = unix.Unlinkat(parentFD, temporary, 0)
		return errors.New("invalid config descriptor")
	}
	cleanup := true
	defer func() {
		_ = file.Close()
		if cleanup {
			_ = unix.Unlinkat(parentFD, temporary, 0)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := unix.Fsync(fd); err != nil {
		return fmt.Errorf("synchronize config: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close config: %w", err)
	}
	if err := unix.Renameat(parentFD, temporary, parentFD, base); err != nil {
		return fmt.Errorf("install config: %w", err)
	}
	cleanup = false
	if err := syncDirectory(parentFD); err != nil {
		slog.Warn("storage agent config directory fsync failed", "error", err)
	}
	return nil
}
