//go:build windows

package orcarpc

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

func dialLocalEndpoint(ctx context.Context, pipePath string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, pipePath)
}
