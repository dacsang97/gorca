package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo"
)

// watchTailnetSettings follows this computer's embedded Tailscale node while
// Settings is open. With another machine's workspace open it keeps a client
// of its own to this computer's runtime.
func (a *App) watchTailnetSettings(ctx context.Context, window *mygo.Window) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var own *orcarpc.Client
	dropOwn := func() {
		if own != nil {
			_ = own.Close()
			own = nil
		}
	}
	defer dropOwn()
	for {
		var local *orcarpc.LocalClient
		if cl := a.Client(); cl != nil && a.isActiveMachine("") {
			dropOwn()
			local = cl.Local
		} else if a.ConnectMachine != nil {
			if own == nil {
				connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				own, _ = a.ConnectMachine(connectCtx, "")
				cancel()
			}
			if own != nil {
				local = own.Local
			}
		}
		var status *orcarpc.TailnetStatus
		if local != nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			st, err := local.TailnetStatus(callCtx)
			cancel()
			if err == nil {
				status = &st
			} else {
				dropOwn() // Reconnect on the next tick.
			}
		}
		var developer *orcarpc.DeveloperStatus
		if local != nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			developer, _ = local.DeveloperStatus(callCtx)
			cancel()
		}
		hostTS := orcad.DetectTailscaleIPv4()
		hostLAN := orcad.DetectPrivateLANIPv4()
		mygo.RunOnMain(func() {
			if a.settingsWindow.Load() != window {
				return
			}
			if !a.settings.DeveloperBusy && !developerStatusEqual(a.settings.Developer, developer) {
				a.settings.Developer = developer
				a.invalidateSettings()
			}
			if a.settings.TailnetBusy {
				return
			}
			old := a.settings.Tailnet
			tailnetSame := (old == nil && status == nil) || (old != nil && status != nil && *old == *status)
			ipsSame := a.settings.HostTailscaleIP == hostTS && a.settings.HostLANIP == hostLAN
			if tailnetSame && ipsSame {
				return
			}
			a.settings.Tailnet = status
			a.settings.HostTailscaleIP = hostTS
			a.settings.HostLANIP = hostLAN
			a.invalidateSettings()
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) setTailnetEnabled(enabled bool) {
	a.updateTailnet(func(cl *orcarpc.LocalClient, ctx context.Context) (orcarpc.TailnetStatus, error) {
		return cl.SetTailnetEnabled(ctx, enabled)
	})
}

func (a *App) signOutTailnet() {
	a.updateTailnet((*orcarpc.LocalClient).SignOutTailnet)
}

func (a *App) configureTailnet(patch orcarpc.TailnetSettingsPatch) {
	a.updateTailnet(func(cl *orcarpc.LocalClient, ctx context.Context) (orcarpc.TailnetStatus, error) {
		return cl.ConfigureTailnet(ctx, patch)
	})
}

// updateTailnet changes this computer's embedded Tailscale node, whichever
// machine's workspace is open.
func (a *App) updateTailnet(action func(*orcarpc.LocalClient, context.Context) (orcarpc.TailnetStatus, error)) {
	if a.settings.TailnetBusy {
		return
	}
	a.settings.TailnetBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var st orcarpc.TailnetStatus
		err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
			if cl.Local == nil {
				return errors.New("this computer's runtime is not reachable")
			}
			var err error
			st, err = action(cl.Local, ctx)
			return err
		})
		mygo.RunOnMain(func() {
			a.settings.TailnetBusy = false
			if err != nil {
				a.PostToast("Embedded Tailscale: " + err.Error())
			} else {
				if a.settings.Tailnet != nil && a.settings.Tailnet.PreferredHostname != st.PreferredHostname {
					a.settings.EditingTailnetHostname = false
				}
				a.settings.Tailnet = &st
			}
			a.invalidateSettings()
		})
	}()
}
