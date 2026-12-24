//go:build !windows

package main

import "errors"

func peakWorkingSetBytes(pid int) (uint64, error) {
	return 0, errors.New("GetProcessMemoryInfo is only implemented for Windows acceptance")
}
