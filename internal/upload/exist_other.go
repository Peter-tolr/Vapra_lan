//go:build !windows

package upload

import (
	"errors"
	"io/fs"
	"syscall"
)

func isExist(err error) bool {
	return errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.EEXIST)
}
