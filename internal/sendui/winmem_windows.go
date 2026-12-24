//go:build windows

package sendui

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// readWinMemory and writeWinMemory are the only helpers that copy bytes to
// or from an address supplied by Win32. The address may point at a window
// message lParam, a COM caller's result buffer, or a block allocated with
// LocalAlloc; it never represents a Go heap object. The address stays an
// integer (and is passed to x/sys/windows) rather than being converted back
// to unsafe.Pointer. The typed Go destination/source keeps the local buffer
// alive and pinned for the duration of the process-memory call.
func readWinMemory[T any](address uintptr, dst *T) bool {
	if address == 0 || dst == nil {
		return false
	}
	size := unsafe.Sizeof(*dst)
	var read uintptr
	err := windows.ReadProcessMemory(windows.CurrentProcess(), address, (*byte)(unsafe.Pointer(dst)), size, &read)
	return err == nil && read == size
}

func writeWinMemory[T any](address uintptr, src *T) bool {
	if address == 0 || src == nil {
		return false
	}
	size := unsafe.Sizeof(*src)
	var written uintptr
	err := windows.WriteProcessMemory(windows.CurrentProcess(), address, (*byte)(unsafe.Pointer(src)), size, &written)
	return err == nil && written == size
}
