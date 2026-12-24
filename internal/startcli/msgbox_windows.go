//go:build windows

package startcli

import (
	"golang.org/x/sys/windows"
)

func showStartupFailure(title, message string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(message)
	windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_ICONERROR)
}
