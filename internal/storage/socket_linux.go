//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Serve binds a restricted Unix socket and serves until the context is
// cancelled. The socket is private to the agent UID and removed on shutdown.
func (a *Agent) Serve(ctx context.Context, socket string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a == nil {
		return errors.New("storage: nil agent")
	}
	if err := a.Ping(); err != nil {
		return err
	}
	listener, err := listenAgentSocket(socket)
	if err != nil {
		return err
	}
	return serve(ctx, listener, a)
}

func listenAgentSocket(socket string) (net.Listener, error) {
	if socket == "" || !filepath.IsAbs(socket) || filepath.Clean(socket) != socket ||
		strings.ContainsRune(socket, 0) {
		return nil, errors.New("storage: invalid socket path")
	}
	if len(socket) >= 108 {
		return nil, errors.New("storage: socket path is too long")
	}
	parent := filepath.Dir(socket)
	if parent == socket {
		return nil, errors.New("storage: invalid socket path")
	}
	parentFD, err := openDirectory(parent, false, dirTrusted)
	if errors.Is(err, os.ErrNotExist) {
		parentFD, err = openDirectory(parent, true, dirPrivate)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: socket directory: %w", err)
	}
	var parentInfo unix.Stat_t
	statErr := unix.Fstat(parentFD, &parentInfo)
	unix.Close(parentFD)
	if statErr != nil {
		return nil, fmt.Errorf("storage: socket directory: %w", statErr)
	}
	if parentInfo.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("storage: socket directory must be owned by the agent")
	}

	if _, err := os.Lstat(socket); err == nil {
		var existing unix.Stat_t
		if err := unix.Lstat(socket, &existing); err != nil {
			return nil, fmt.Errorf("storage: inspect existing socket: %w", err)
		}
		if existing.Mode&unix.S_IFMT != unix.S_IFSOCK || existing.Uid != uint32(os.Geteuid()) {
			return nil, errors.New("storage: refusing to replace an untrusted socket path")
		}
		if err := os.Remove(socket); err != nil {
			return nil, fmt.Errorf("storage: remove stale socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("storage: inspect socket: %w", err)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("storage: listen: %w", err)
	}
	listener.SetUnlinkOnClose(true)
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("storage: secure socket: %w", err)
	}
	return listener, nil
}
