//go:build windows

package ptyhost

import (
	"context"
	"errors"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var errEndpointOccupied = errors.New("pty endpoint occupied")

func bindWorkerListener(_ context.Context, endpoint string) (net.Listener, func(), error) {
	if present, _ := daemonEndpointPresent(endpoint); present {
		return nil, nil, errEndpointOccupied
	}
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	ln, err := winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GRGW;;;" + owner.User.Sid.String() + ")",
	})
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, nil, errEndpointOccupied
		}
		return nil, nil, err
	}
	cleanup := func() {
		_ = ln.Close()
	}
	return ln, cleanup, nil
}
