//go:build linux

package storage

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// authorizePeer restricts the socket to the agent's own UID (or root). File
// permissions are the first barrier; SO_PEERCRED closes the gap left by a
// misconfigured shared runtime directory.
func authorizePeer(connection net.Conn) error {
	unixConnection, ok := connection.(*net.UnixConn)
	if !ok {
		return errors.New("storage: expected a Unix socket peer")
	}
	raw, err := unixConnection.SyscallConn()
	if err != nil {
		return fmt.Errorf("storage: inspect peer: %w", err)
	}
	var credentials *unix.Ucred
	var credentialErr error
	if err := raw.Control(func(fd uintptr) {
		credentials, credentialErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return fmt.Errorf("storage: inspect peer: %w", err)
	}
	if credentialErr != nil {
		return fmt.Errorf("storage: read peer credentials: %w", credentialErr)
	}
	if credentials == nil || credentials.Pid <= 0 {
		return errors.New("storage: missing peer credentials")
	}
	if credentials.Uid != uint32(os.Geteuid()) && credentials.Uid != 0 {
		return fmt.Errorf("storage: peer UID %d is not permitted", credentials.Uid)
	}
	return nil
}
