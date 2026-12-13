//go:build !linux

package storage

import "net"

// The storage service is Linux-only. The client package still compiles on
// Windows for tooling and tests.
func authorizePeer(net.Conn) error { return nil }
