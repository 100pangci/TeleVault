package vault

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
)

func managementLock(dir string) (*os.File, error) {
	name := filepath.Join(dir, "vault.lock")
	p, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), name), nil
}
