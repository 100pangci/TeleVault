//go:build !linux

package storage

import "context"

// Archive is unavailable outside Linux. The API stays buildable so callers and
// tests can compile on every platform.
func Archive(ctx context.Context, stage, data string, t Target, identity string, r Request) (string, error) {
	return ArchiveProgress(ctx, stage, data, t, identity, r, nil)
}

// ArchiveProgress is unavailable outside Linux.
func ArchiveProgress(context.Context, string, string, Target, string, Request, func(int64)) (string, error) {
	return "", ErrUnsupported
}
