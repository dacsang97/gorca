//go:build !windows

package orcarpc

import (
	"context"
	"net"

	"github.com/dacsang97/gorca/internal/orcad"
)

func dialLocalEndpoint(ctx context.Context, socketPath string) (net.Conn, error) {
	if err := orcad.ValidateUnixSocketPath(socketPath); err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", socketPath)
}
