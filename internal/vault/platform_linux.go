package vault

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
)

func Private() { unix.Umask(0077) }
func lock(dir string) (*os.File, error) {
	f, e := os.OpenFile(filepath.Join(dir, "vault.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func free(dir string) (int64, error) {
	var s unix.Statfs_t
	e := unix.Statfs(dir, &s)
	return int64(s.Bavail) * int64(s.Bsize), e
}
