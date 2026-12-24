//go:build !windows

package sendpc

import "net"

func actualSendBuffer(net.Conn) (int, error) { return 0, nil }
