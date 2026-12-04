//go:build windows

package paired

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const soExclusiveAddrUse = ^windows.SO_REUSEADDR

func listenTCP4Exclusive(addr string) (net.Listener, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				sockErr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse, 1)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	return lc.Listen(context.Background(), "tcp4", addr)
}

func isPortInUseError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, windows.WSAEACCES) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "address already in use") ||
		strings.Contains(low, "only one usage of each socket address") ||
		strings.Contains(low, "forbidden by its access permissions")
}
