//go:build !windows

package main

import "errors"

func peakWorkingSetBytes(int) (uint64, error) {
	return 0, errors.New("peak working set is Windows-only")
}
