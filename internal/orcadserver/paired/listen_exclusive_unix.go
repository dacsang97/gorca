//go:build !windows

package paired

import (
	"errors"
	"net"
	"strings"
	"syscall"
)

func listenTCP4Exclusive(addr string) (net.Listener, error) {
	return net.Listen("tcp4", addr)
}

func isPortInUseError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "address already in use")
}
