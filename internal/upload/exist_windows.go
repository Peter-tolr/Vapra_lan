//go:build windows

package upload

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/windows"
)

func isExist(err error) bool {
	return errors.Is(err, fs.ErrExist) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS)
}
