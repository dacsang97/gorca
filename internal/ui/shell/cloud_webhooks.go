package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) StopCloud() { a.resetCloudProfile() }

// Restore the app account when a local profile becomes active, independently
// of which screen is visible or whether Bots is enabled.
func (a *App) syncCloudProfile() {
	if a.CloudRoot == "" || a.OpenCloudURL == nil {
		return
	}
	id := a.localCloudProfileID()
	if a.cloud != nil && a.cloud.id != id {
		a.resetCloudProfile()
	}
	if id == "" || a.cloud != nil {
		return
	}
	d := &cloudProfile{id: id, client: orcacloud.New(a.CloudRoot, id)}
	a.cloud = d
	a.runCloudAction(d, "Checking account…", d.client.Restore)
}

func (d *cloudProfile) stopWebhooks() {
	if d.stop != nil {
		d.stop()
	}
	d.stop = nil
	d.actions = nil
	d.hooks = orcacloud.HookStatus{}
	d.confirm = ""
	d.busy = false
}

func (a *App) startCloudWebhooks(d *cloudProfile) {
	local, err := a.botsLocal()
	if err != nil {
		d.err = err
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.stop = cancel
	actions := make(chan orcacloud.HookAction, 1)
	d.actions = actions
	version := a.updates.appVersion
	if version == "" {
		version = orcad.GoCandidateVersion
	}
	go d.client.RunWebhooks(ctx, local, version, actions, func(status orcacloud.HookStatus) {
		a.postUI(func() {
			if a.cloud != d || ctx.Err() != nil || d.actions != actions {
				return
			}
			if status.Finished {
				d.stopWebhooks()
				d.err = status.Err
				a.InvalidateViews()
				return
			}
			if status.CopyKey != "" {
				if a.CopyText != nil {
					a.CopyText(status.CopyKey)
					a.PostToast("Copied Cloud webhook key")
				}
				status.CopyKey = ""
			}
			d.hooks = status
			if status.ActionDone {
				d.busy = false
			}
			a.InvalidateViews()
		})
	})
}

// cloudHookView is what a webhook's Cloud section shows; the zero value is nothing.
type cloudHookView struct {
	mode       string // "link", "copy", "remove" or "live"
	state, url string
}

func (a *App) cloudHookView(id string) cloudHookView {
	d := a.cloud
	if d == nil || d.account.Email == "" || d.actions == nil {
		return cloudHookView{}
	}
	h, linked := d.hooks.Hooks[id]
	switch {
	case !linked:
		return cloudHookView{mode: "link"}
	case d.confirm == "remove-"+id:
		return cloudHookView{mode: "remove"}
	case d.confirm == "copy-"+id:
		return cloudHookView{mode: "copy"}
	}
	return cloudHookView{mode: "live", state: h.State, url: h.URL}
}

func (a *App) renderCloudWebhook(id string) {
	view := rx.Derive(func() cloudHookView { return a.cloudHookView(id) }, &a.rev)
	ui.DynamicOn(view.Get, func(v cloudHookView) { a.renderCloudWebhookView(id, v) })
}

func (a *App) renderCloudWebhookView(id string, v cloudHookView) {
	p := a.palette()
	busy := func() bool { a.rev.Track(); return a.cloud != nil && a.cloud.busy }
	// act runs fn on the profile shown, unless it is at work.
	act := func(fn func(d *cloudProfile)) func() {
		return func() {
			if d := a.cloud; d != nil && !d.busy {
				fn(d)
				a.touch()
			}
		}
	}
	confirm := func(what string) func() { return act(func(d *cloudProfile) { d.confirm = what }) }
	send := func(action string) func() {
		return act(func(d *cloudProfile) {
			select {
			case d.actions <- orcacloud.HookAction{LocalID: id, Action: action}:
				d.busy = true
				d.confirm = ""
			default:
				a.PostToast("Wait for the current Cloud action.")
			}
		})
	}
	button := func(label string, variant uikit.ButtonVariant, run func()) {
		uikit.Button(label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: busy}).OnClick(run)
	}
	switch v.mode {
	case "link":
		ui.Row().Style(s.Width(s.Fill)).Children(func() { button("Enable Orca Cloud", uikit.BtnDefault, send("enable")) })
	case "copy", "remove":
		label, prompt, variant := "Copy secret key", "Copy the Cloud key to your clipboard?", uikit.BtnDefault
		if v.mode == "remove" {
			label, prompt, variant = "Delete Cloud URL", "Delete this Cloud URL? Local calls will still work.", uikit.BtnDanger
		}
		ui.Text(prompt).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			button(label, variant, send(v.mode))
			button("Cancel", uikit.BtnGhost, confirm(""))
		})
	case "live":
		bots.WebhookEndpoint(p, "Cloud", v.state, func() {
			button("Copy URL", uikit.BtnGhost, act(func(*cloudProfile) {
				if a.CopyText != nil {
					a.CopyText(v.url)
					a.PostToast("Copied Cloud webhook URL")
				}
			}))
			uikit.ActionIcon(icons.KeyRound, p, uikit.ActionIconProps{Title: "Copy key…", Tooltip: "Copy Cloud key…", Size: theme.SizeSM, Disabled: busy}).OnClick(confirm("copy-" + id))
			uikit.ActionIcon(icons.Trash, p, uikit.ActionIconProps{Title: "Disable Cloud…", Size: theme.SizeSM, Disabled: busy}).OnClick(confirm("remove-" + id))
		})
	}
}
