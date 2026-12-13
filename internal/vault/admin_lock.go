//go:build !windows

package vault

import "os"

func managementLock(dir string) (*os.File, error) { return lock(dir) }
