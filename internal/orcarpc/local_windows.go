//go:build windows

package orcarpc

import (
	"context"
	"net"

	"github.com/dacsang97/gorca/internal/orcad"
)

func dialLocalEndpoint(ctx context.Context, pipePath string, expected orcad.PeerExpectation) (net.Conn, error) {
	return orcad.DialVerifiedLocalEndpoint(ctx, pipePath, expected)
}
