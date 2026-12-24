//go:build windows

package sendpc

import (
	"golang.org/x/sys/windows"
	"net"
)

func actualSendBuffer(c net.Conn) (int, error) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return 0, nil
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var actual int
	var qerr error
	if err := raw.Control(func(fd uintptr) {
		actual, qerr = windows.GetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_SNDBUF)
	}); err != nil {
		return 0, err
	}
	return actual, qerr
}
