//go:build !windows

package ptyhost

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
)

var errEndpointOccupied = errors.New("pty endpoint occupied")

func bindWorkerListener(ctx context.Context, endpoint string) (net.Listener, func(), error) {
	if daemonEndpointListening(ctx, endpoint) {
		return nil, nil, errEndpointOccupied
	}
	if st, err := os.Lstat(endpoint); err == nil {
		if st.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(endpoint)
		} else {
			return nil, nil, errEndpointOccupied
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: endpoint, Net: "unix"})
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, nil, errEndpointOccupied
		}
		return nil, nil, err
	}
	bound, err := os.Lstat(endpoint)
	if err != nil {
		_ = ln.Close()
		return nil, nil, err
	}
	ln.SetUnlinkOnClose(false)
	cleanup := func() {
		if current, err := os.Lstat(endpoint); err == nil && os.SameFile(bound, current) {
			_ = os.Remove(endpoint)
		}
		_ = ln.Close()
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	return ln, cleanup, nil
}
