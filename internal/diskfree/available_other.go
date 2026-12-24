//go:build !windows

package diskfree

import "syscall"

// Available is a best-effort Unix fallback for local development; release targets Windows.
func Available(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
