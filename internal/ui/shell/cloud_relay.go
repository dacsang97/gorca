package shell

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (d *cloudProfile) stopRelay() {
	if d.cancelRelay != nil {
		d.cancelRelay()
	}
	d.cancelRelay = nil
	d.relayStatus = ""
}

// The desktop owns the refresh token. The daemon only gets a short-lived grant
// tied to its current public key, even when the runtime restarts.
func (a *App) startRelay(d *cloudProfile) {
	if d.cancelRelay != nil || !d.account.Relay {
		return
	}
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancelRelay = cancel
	version := a.updates.appVersion
	if version == "" {
		version = orcad.GoCandidateVersion
	}
	d.relayStatus = "Connecting to Orca Relay…"
	go func() {
		session := orcarpc.RelaySession{ProfileID: d.id, SessionID: id}
		defer func() {
			stop, done := context.WithTimeout(context.Background(), 3*time.Second)
			defer done()
			if local, e := a.botsLocal(); e == nil {
				session.Stop = true
				_ = local.Call(stop, "pairing.relaySession", session, &struct{}{})
			}
		}()
		var grant orcarpc.RelaySession
		var key string
		for ctx.Err() == nil {
			var state struct {
				PublicKeyB64 string
				Ready        bool
				SessionID    string
			}
			local, e := a.botsLocal()
			if e == nil {
				e = local.Call(ctx, "pairing.relayStatus", session, &state)
			}
			if e == nil && (key != state.PublicKeyB64 || time.Until(time.UnixMilli(grant.ExpiresAt)) <= 45*time.Second) {
				grant, e = d.client.RelayGrant(ctx, state.PublicKeyB64, version)
				if e == nil {
					key = state.PublicKeyB64
					grant.SessionID = id
					state.SessionID = ""
				}
			}
			if e == nil && state.SessionID != id {
				e = local.Call(ctx, "pairing.relaySession", grant, &state)
			}
			label := "Connecting to Orca Relay…"
			delay := 2 * time.Second
			if e != nil {
				label = "Orca Relay unavailable. Retrying…"
				delay = 15 * time.Second
			} else if state.Ready {
				label = "Orca Relay connected"
				delay = 15 * time.Second
			}
			a.postUI(func() {
				if ctx.Err() == nil && a.cloud == d && d.relayStatus != label {
					d.relayStatus = label
					a.InvalidateViews()
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}()
}
