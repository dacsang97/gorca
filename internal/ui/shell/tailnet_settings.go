package shell

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo"
)

func (a *App) watchTailnetSettings(ctx context.Context, window *mygo.Window) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		cl := a.Client()
		var status *orcarpc.TailnetStatus
		if cl != nil && cl.Local != nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			st, err := cl.Local.TailnetStatus(callCtx)
			cancel()
			if err == nil {
				status = &st
			}
		}
		hostTS := orcad.DetectTailscaleIPv4()
		hostLAN := orcad.DetectPrivateLANIPv4()
		mygo.RunOnMain(func() {
			if a.settingsWindow.Load() != window || a.Client() != cl || a.settings.TailnetBusy {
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

func (a *App) updateTailnet(action func(*orcarpc.LocalClient, context.Context) (orcarpc.TailnetStatus, error)) {
	cl := a.Client()
	if cl == nil || cl.Local == nil || a.settings.TailnetBusy {
		return
	}
	a.settings.TailnetBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		st, err := action(cl.Local, ctx)
		mygo.RunOnMain(func() {
			a.settings.TailnetBusy = false
			if a.Client() == cl {
				if err != nil {
					a.PostToast("Embedded Tailscale: " + err.Error())
				} else {
					if a.settings.Tailnet != nil && a.settings.Tailnet.PreferredHostname != st.PreferredHostname {
						a.settings.EditingTailnetHostname = false
					}
					a.settings.Tailnet = &st
				}
			}
			a.invalidateSettings()
		})
	}()
}
