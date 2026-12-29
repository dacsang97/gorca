package shell

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

func (a *App) addSSHTarget(t orcarpc.SSHTarget) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	if err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		_, err := cl.SSHAddTarget(ctx, t)
		return err
	}); err != nil {
		a.PostToast("Could not save SSH configuration: " + err.Error())
		return
	}
	a.refreshSettingsHosts()
}

func (a *App) removeSSHTarget(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	if err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		return cl.SSHRemoveTarget(ctx, id)
	}); err != nil {
		a.PostToast("Could not remove SSH configuration: " + err.Error())
		return
	}
	a.refreshSettingsHosts()
}

func (a *App) OpenMobilePairing() { a.openPairing() }

func (a *App) openPairing() {
	a.backFromSettings()
	if a.pairingWatchCancel != nil {
		a.pairingWatchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.pairingWatchCtx = ctx
	a.pairingWatchCancel = cancel
	a.Pairing.Open = true
	a.Pairing.Loading = true
	a.Pairing.Copied = false
	if a.Pairing.Reach == "" && a.cloud != nil && a.cloud.account.Relay {
		a.Pairing.Reach = "relay"
	}
	a.InvalidateViews()
	reach := a.Pairing.Reach
	go a.requestMobilePairingOfferWithReach(ctx, reach, true, false)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			hostTS := orcad.DetectTailscaleIPv4()
			hostLAN := orcad.DetectPrivateLANIPv4()
			a.postUI(func() {
				if ctx.Err() != nil {
					return
				}
				a.Pairing.HostTailscaleIP = hostTS
				a.Pairing.HostLANIP = hostLAN
				if a.Pairing.TakeRefresh(time.Now()) {
					go a.requestMobilePairingOfferWithReach(ctx, a.Pairing.Reach, true, false)
				}
				a.InvalidateViews()
			})
			a.refreshPairedDevices(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Pairing administers this computer, even when the active workspace is remote.
func (a *App) withPairingOwner(ctx context.Context, fn func(*orcarpc.LocalClient) error) error {
	a.pairingRPCMu.Lock()
	defer a.pairingRPCMu.Unlock()
	return a.withHostOwner(ctx, fn)
}

// withHostOwner runs fn on this computer's runtime over its owner socket,
// whichever machine's workspace is open: settings that act on this computer
// (pairing, agent hooks, the Orchestrator skill) never go to a remote.
func (a *App) withHostOwner(ctx context.Context, fn func(*orcarpc.LocalClient) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cl := a.Client(); cl != nil && cl.Local != nil {
		return fn(cl.Local)
	}
	if a.Supervisor == nil {
		return orcarpc.ErrOwnerLocalUnavailable
	}
	info, err := a.Supervisor.Start(ctx)
	if err != nil {
		return err
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(info.Metadata)
	if err != nil {
		return err
	}
	defer owner.Close()
	return fn(owner)
}

// withHostOwnerClient is withHostOwner for the owner-only calls of
// orcarpc.Client, which a client holding only the owner socket serves.
func (a *App) withHostOwnerClient(ctx context.Context, fn func(context.Context, *orcarpc.Client) error) error {
	return a.withHostOwner(ctx, func(owner *orcarpc.LocalClient) error {
		return fn(ctx, &orcarpc.Client{Local: owner})
	})
}

func (a *App) requestMobilePairingOfferWithReach(ctx context.Context, reach string, relay, rotate bool) {
	if ctx == nil {
		return
	}
	var offer *orcarpc.CreatePairingOfferResult
	var err error
	if reach == "relay" {
		err = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
			var e error
			offer, e = owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "mobile", Reach: "relay", Relay: &relay, Rotate: &rotate})
			return e
		})
	} else if reach == "lan" {
		lanIP := orcad.DetectPrivateLANIPv4()
		if lanIP == "" {
			offer = &orcarpc.CreatePairingOfferResult{
				Available: false,
				Scope:     "mobile",
				Reason:    "lan_unavailable",
				Guidance:  "Connect this computer to Wi-Fi or Ethernet, or switch the network route above to Tailscale.",
			}
		} else {
			err = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
				var cErr error
				offer, cErr = owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
					Scope: "mobile", Address: lanIP, Relay: &relay, Rotate: &rotate,
				})
				return cErr
			})
		}
	} else {
		err = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
			var cErr error
			offer, cErr = owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
				Scope:          "mobile",
				RequireTailnet: reach == "tailnet",
				Relay:          &relay,
				Rotate:         &rotate,
			})
			return cErr
		})
	}
	a.postUI(func() {
		if ctx.Err() != nil || a.Pairing.Reach != reach {
			return
		}
		if err != nil {
			a.Pairing.Clear()
			a.Pairing.Loading = false
			a.Pairing.ErrorMsg = err.Error()
		} else {
			_ = a.Pairing.SetOffer(offer)
		}
		a.InvalidateViews()
	})
}

func (a *App) refreshPairedDevices(ctx context.Context) {
	_ = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
		devs, err := owner.ListPairedDevices(ctx)
		if err != nil {
			return err
		}
		mobileCount := 0
		for _, d := range devs {
			if d.Scope == "mobile" && d.LastSeenAt != nil && *d.LastSeenAt > 0 {
				mobileCount++
			}
		}
		a.postUI(func() {
			if ctx.Err() != nil {
				return
			}
			a.Pairing.Devices = devs
			a.Store.Enqueue(state.Event{Kind: state.EventPairedMobilesSet, PairedMobiles: mobileCount})
		})
		return nil
	})
}

func (a *App) removePairedDevice(ctx context.Context, deviceID string) {
	var result struct {
		Revoked bool `json:"revoked"`
	}
	err := a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
		return owner.Call(ctx, "pairing.revokeDevice", map[string]string{"deviceId": deviceID}, &result)
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		a.PostToast("Unpair failed: " + err.Error())
		return
	}
	a.refreshPairedDevices(ctx)
	if result.Revoked {
		a.PostToast("Device unpaired")
	} else {
		a.PostToast("Device was already unpaired")
	}
}

// restartOrcadBindMode restarts this computer's runtime on another listening
// mode. The workspace reconnects only when this computer's is the one open;
// another machine's stays as it is.
func (a *App) restartOrcadBindMode(mode orcad.BindMode) {
	if err := a.restartLocalRuntime(mode); err != nil {
		a.PostToast("Restart orcad failed: " + err.Error())
	}
}

func (a *App) restartLocalRuntime(mode orcad.BindMode) error {
	if !a.Supervisor.CanRestart() {
		return errors.New("This runtime is externally managed")
	}
	previous := a.Client()
	localOpen := previous != nil && previous.Local != nil && a.isActiveMachine("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := a.Supervisor.RestartWithBindMode(ctx, mode)
	if err != nil {
		return err
	}
	a.requestMachineCatalogRefresh()
	if !localOpen {
		a.InvalidateViews()
		a.PostToast("orcad restarted on " + info.BindHost)
		return nil
	}
	if a.Client() != previous {
		return nil
	}
	_ = previous.Close()
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{RuntimeInfo: info})
	if err != nil {
		return fmt.Errorf("daemon restarted but reconnect failed: %w", err)
	}
	if a.Client() != previous {
		_ = cl.Close()
		return nil
	}
	a.SetClient(cl)
	rt := a.Store.Snapshot().Runtime
	rt.Connected = true
	rt.PID = info.PID
	rt.BindHost = info.BindHost
	rt.BindMode = string(info.BindMode)
	a.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
	a.PostToast("orcad restarted on " + info.BindHost)
	return nil
}
