//go:build !windows

package oserr

import (
	"errors"
	"syscall"
)

func IsDiskFull(err error) bool {
	return err != nil && (errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT))
}
