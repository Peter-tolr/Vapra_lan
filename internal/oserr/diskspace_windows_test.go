//go:build windows

package oserr

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIsDiskFullMappings(t *testing.T) {
	for _, err := range []error{
		syscall.ENOSPC,
		windows.ERROR_DISK_FULL,
		windows.ERROR_HANDLE_DISK_FULL,
		fmt.Errorf("wrapped: %w", windows.ERROR_DISK_FULL),
	} {
		if !IsDiskFull(err) {
			t.Errorf("IsDiskFull(%v) = false", err)
		}
	}
	if IsDiskFull(errors.New("not full")) || IsDiskFull(nil) || IsDiskFull(windows.ERROR_FILE_NOT_FOUND) {
		t.Fatal("non-disk-full errors must not match")
	}
}
