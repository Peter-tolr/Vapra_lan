//go:build !windows

package sendzip

import "os"

func isReparsePoint(_ string, info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
