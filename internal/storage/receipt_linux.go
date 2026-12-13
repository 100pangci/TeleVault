//go:build linux

package storage

import (
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

const maxReceiptSize = 64 << 10

// openReceiptDirectory pins the private receipts directory below the
// application data root. When create is false a missing directory is not an
// error; present reports whether a handle was returned.
func openReceiptDirectory(data string, create bool) (fd int, present bool, err error) {
	if err := validateAbsolutePath(data); err != nil {
		return -1, false, fmt.Errorf("storage: invalid data root: %w", err)
	}
	dataFD, err := openAbsoluteDirectory(data)
	if err != nil {
		return -1, false, fmt.Errorf("storage: open data root: %w", err)
	}
	defer unix.Close(dataFD)

	created := false
	receiverFD, err := openChildDirectory(dataFD, "receipts", false, true)
	if errors.Is(err, unix.ENOENT) && create {
		if mkdirErr := unix.Mkdirat(dataFD, "receipts", 0o700); mkdirErr != nil {
			if !errors.Is(mkdirErr, unix.EEXIST) {
				return -1, false, fmt.Errorf("storage: create receipt directory: %w", mkdirErr)
			}
		} else {
			created = true
			if syncErr := syncDirectory(dataFD); syncErr != nil {
				return -1, false, fmt.Errorf("storage: synchronize data root: %w", syncErr)
			}
		}
		receiverFD, err = openChildDirectory(dataFD, "receipts", false, true)
	}
	if errors.Is(err, unix.ENOENT) {
		return -1, false, nil
	}
	if err != nil {
		return -1, false, fmt.Errorf("storage: open receipt directory: %w", err)
	}
	if created {
		if err := unix.Fchmod(receiverFD, 0o700); err != nil {
			unix.Close(receiverFD)
			return -1, false, fmt.Errorf("storage: secure receipt directory: %w", err)
		}
	}
	var info unix.Stat_t
	if err := unix.Fstat(receiverFD, &info); err != nil {
		unix.Close(receiverFD)
		return -1, false, fmt.Errorf("storage: stat receipt directory: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Uid != uint32(os.Geteuid()) ||
		info.Mode&0o077 != 0 {
		unix.Close(receiverFD)
		return -1, false, errors.New("storage: receipt directory must be private and owned by the application")
	}
	return receiverFD, true, nil
}

func loadReceiptAt(directoryFD int, targetPath string, request Request) (value receipt, data []byte, present bool, err error) {
	if directoryFD < 0 {
		return receipt{}, nil, false, nil
	}
	name := receiptFile(request.Task, request.Backend, request.Name, targetPath)
	fd, err := unix.Openat(directoryFD, name,
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENOENT) {
		return receipt{}, nil, false, nil
	}
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("storage: open receipt: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		unix.Close(fd)
		return receipt{}, nil, false, errors.New("storage: invalid receipt descriptor")
	}
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return receipt{}, nil, false, fmt.Errorf("storage: stat receipt: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Geteuid()) ||
		info.Mode&0o077 != 0 || info.Size < 0 || info.Size > maxReceiptSize {
		return receipt{}, nil, false, errors.New("storage: unsafe receipt file")
	}
	data, err = io.ReadAll(io.LimitReader(file, maxReceiptSize+1))
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("storage: read receipt: %w", err)
	}
	value, err = parseReceipt(data)
	if err != nil {
		return receipt{}, nil, false, fmt.Errorf("storage: read receipt: %w", err)
	}
	return value, data, true, nil
}

// storeReceipt installs the first receipt for one staged file. A concurrent
// or recovered process may already have installed the same request's receipt;
// that durable value wins and is returned byte-for-byte.
func storeReceipt(directoryFD int, targetPath string, request Request, data []byte) (string, error) {
	if directoryFD < 0 {
		return "", errors.New("storage: receipt directory is unavailable")
	}
	name := receiptFile(request.Task, request.Backend, request.Name, targetPath)
	temporary, err := temporaryName(request.Task)
	if err != nil {
		return "", err
	}
	fd, err := unix.Openat(directoryFD, temporary,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("storage: create receipt: %w", err)
	}
	file := os.NewFile(uintptr(fd), temporary)
	if file == nil {
		unix.Close(fd)
		_ = unix.Unlinkat(directoryFD, temporary, 0)
		return "", errors.New("storage: invalid receipt descriptor")
	}
	defer func() {
		_ = file.Close()
		_ = unix.Unlinkat(directoryFD, temporary, 0)
	}()
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("storage: write receipt: %w", err)
	}
	if err := unix.Fsync(fd); err != nil {
		return "", fmt.Errorf("storage: synchronize receipt: %w", err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("storage: close receipt: %w", err)
	}

	installed := false
	if err := unix.Renameat2(directoryFD, temporary, directoryFD, name, uint(unix.RENAME_NOREPLACE)); err == nil {
		installed = true
	} else if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		if linkErr := unix.Linkat(directoryFD, temporary, directoryFD, name, 0); linkErr == nil {
			installed = true
			_ = unix.Unlinkat(directoryFD, temporary, 0)
		} else if !errors.Is(linkErr, unix.EEXIST) {
			return "", fmt.Errorf("storage: install receipt: %w", linkErr)
		}
	} else if !errors.Is(err, unix.EEXIST) {
		return "", fmt.Errorf("storage: install receipt: %w", err)
	}
	_ = unix.Unlinkat(directoryFD, temporary, 0)
	if installed {
		if err := syncDirectory(directoryFD); err != nil {
			return "", fmt.Errorf("storage: synchronize receipt directory: %w", err)
		}
	}

	existing, existingData, present, err := loadReceiptAt(directoryFD, targetPath, request)
	if err != nil {
		return "", err
	}
	if present {
		if !receiptMatches(existing, request) {
			return "", errors.New("storage: conflicting receipt for task")
		}
		return string(existingData), nil
	}
	return "", errors.New("storage: receipt was not installed")
}
