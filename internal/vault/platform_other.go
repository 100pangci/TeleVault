//go:build !linux

package vault

import (
	"errors"
	"os"
)

func Private()                      {}
func lock(string) (*os.File, error) { return nil, errors.New("service requires Linux") }
func free(string) (int64, error)    { return 0, errors.New("requires Linux") }
