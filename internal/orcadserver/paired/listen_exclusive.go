package paired

import "net"

// ListenTCP4Exclusive listens on an IPv4 TCP address that no other process
// may share (Windows exclusive address use; the default elsewhere).
func ListenTCP4Exclusive(addr string) (net.Listener, error) { return listenTCP4Exclusive(addr) }

// IsPortInUseError reports whether err means another process holds the port.
func IsPortInUseError(err error) bool { return isPortInUseError(err) }
