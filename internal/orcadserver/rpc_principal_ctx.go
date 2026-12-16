package orcadserver

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

type rpcPrincipalKey struct{}

// withRPCPrincipal carries who made an RPC call (nil: this computer's own socket) to handlers
// that need it.
func withRPCPrincipal(ctx context.Context, p *paired.Principal) context.Context {
	return context.WithValue(ctx, rpcPrincipalKey{}, p)
}

func rpcPrincipalOf(ctx context.Context) *paired.Principal {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	return p
}
