package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

func (a *App) renderCloudWebhook(c *ui.Context, id string) {
	d := a.cloud
	if d == nil || d.account.Email == "" || d.actions == nil {
		return
	}
	p := a.palette()
	button := func(key, label string) bool {
		variant := uikit.BtnDefault
		if key == "confirm" && d.confirm == "remove-"+id {
			variant = uikit.BtnDanger
		}
		if key == "cancel" {
			variant = uikit.BtnGhost
		}
		return uikit.Button(c.Key(id+"-"+key), label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: d.busy}).Clicked() && !d.busy
	}
	send := func(action string) {
		select {
		case d.actions <- orcacloud.HookAction{LocalID: id, Action: action}:
			d.busy = true
			d.confirm = ""
		default:
			a.PostToast("Wait for the current Cloud action.")
		}
	}
	h, linked := d.hooks.Hooks[id]
	if !linked {
		ui.Row(c).FillWidth().Children(func() {
			if button("link", "Enable Orca Cloud") {
				send("enable")
			}
		})
		return
	}
	if d.confirm == "remove-"+id || d.confirm == "copy-"+id {
		remove := d.confirm == "remove-"+id
		label, prompt := "Copy secret key", "Copy the Cloud key to your clipboard?"
		if remove {
			label, prompt = "Delete Cloud URL", "Delete this Cloud URL? Local calls will still work."
		}
		ui.Text(c, prompt).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			if button("confirm", label) {
				if remove {
					send("remove")
				} else {
					send("copy")
				}
			}
			if button("cancel", "Cancel") {
				d.confirm = ""
			}
		})
		return
	}
	bots.WebhookEndpoint(c, p, "Cloud", h.State, func() {
		if uikit.Button(c.Key(id+"-url"), "Copy URL", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: d.busy}).Clicked() && !d.busy && a.CopyText != nil {
			a.CopyText(h.URL)
			a.PostToast("Copied Cloud webhook URL")
		}
		if uikit.ActionIcon(c.Key(id+"-key"), icons.KeyRound, p, uikit.ActionIconProps{Title: "Copy key…", Tooltip: "Copy Cloud key…", Size: theme.SizeSM, Disabled: d.busy}).Clicked() && !d.busy {
			d.confirm = "copy-" + id
		}
		if uikit.ActionIcon(c.Key(id+"-remove"), icons.Trash, p, uikit.ActionIconProps{Title: "Disable Cloud…", Size: theme.SizeSM, Disabled: d.busy}).Clicked() && !d.busy {
			d.confirm = "remove-" + id
		}
	})
}
