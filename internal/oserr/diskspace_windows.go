//go:build windows

package oserr

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsDiskFull recognizes Go ENOSPC and both Windows disk-full errno values, including wrapped errors.
func IsDiskFull(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.ENOSPC) ||
		errors.Is(err, windows.ERROR_DISK_FULL) ||
		errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
