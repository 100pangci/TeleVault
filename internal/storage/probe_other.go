//go:build !linux

package storage

// Probe is unavailable outside Linux. The API stays buildable so callers and
// tests can compile on every platform.
func Probe(Target) (Status, error) {
	return Status{}, ErrUnsupported
}
