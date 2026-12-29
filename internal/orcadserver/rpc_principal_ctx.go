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

// rpcPrincipalOf is the owner's app behind a call, or nil: a paired phone, or the GOrca desktop
// known at accept (desktop_identity.go). A "runtime" credential is neither: the desktop's own
// WebSocket credential sits in a file any program of the user's can read, and a local caller can
// mint one, so it never counts as the owner's app.
func rpcPrincipalOf(ctx context.Context) *paired.Principal {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	if appGrade(p) {
		return p
	}
	if fromDesktopApp(ctx) {
		return desktopPrincipal
	}
	return nil
}

// appGrade: a paired phone, or a device paired from the owner's app (grant "owner-app"); never one a
// terminal of a computer with the desktop paired.
func appGrade(p *paired.Principal) bool {
	return p != nil && !p.HasGrant(paired.GrantTerminalOffer) && (p.Scope == "mobile" || p.HasGrant("owner-app"))
}
