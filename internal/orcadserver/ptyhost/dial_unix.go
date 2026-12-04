//go:build !windows

package ptyhost

import (
	"context"
	"net"

	"github.com/dacsang97/gorca/internal/orcad"
)

func dialEndpoint(ctx context.Context, endpoint string, expected orcad.PeerExpectation) (net.Conn, error) {
	return orcad.DialVerifiedLocalEndpoint(ctx, endpoint, expected)
}
