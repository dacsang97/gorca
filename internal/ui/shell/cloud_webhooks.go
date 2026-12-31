package shell

import (
	"context"
	"net/url"
	"strings"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcad"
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
	d.busyAction = ""
}

func (a *App) syncCloudWebhooks() {
	d := a.cloud
	if d == nil || d.account.Email == "" || d.actions == nil {
		return
	}
	select {
	case d.actions <- orcacloud.HookAction{Action: "sync"}:
	default:
	}
}

func (a *App) startCloudWebhooks(d *cloudProfile) {
	if d.stop != nil {
		return
	}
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
			if status.CopyURL != "" {
				if a.CopyText != nil {
					a.CopyText(status.CopyURL)
					a.PostToast("Copied webhook URL")
				}
				status.CopyURL = ""
			}
			if status.CopyKey != "" {
				if a.CopyText != nil {
					a.CopyText(status.CopyKey)
					a.PostToast("Copied webhook key")
				}
				status.CopyKey = ""
			}
			if status.SampleSent {
				a.PostToast("Sample call sent")
				status.SampleSent = false
			}
			if status.ActionDone && status.Err != nil {
				a.PostToast(status.Err.Error())
			}
			d.hooks = status
			if status.ActionDone {
				d.busy = false
				d.busyAction = ""
			}
			a.InvalidateViews()
		})
	})
}

type cloudWebhooksNoticeView struct {
	offered                           bool
	email, pending, err, hookErr      string
	remoteMachine, missingLocalBridge bool
}

func (a *App) cloudWebhooksNoticeView() cloudWebhooksNoticeView {
	offered := a.cloudAccountOffered()
	v := cloudWebhooksNoticeView{offered: offered}
	if !offered {
		a.mu.RLock()
		v.remoteMachine = a.activeMachineID != ""
		a.mu.RUnlock()
		return v
	}
	d := a.cloud
	if d == nil {
		return v
	}
	v.email, v.pending = d.account.Email, d.pending
	if d.err != nil {
		v.err = d.err.Error()
	}
	if d.hooks.Err != nil {
		v.hookErr = d.hooks.Err.Error()
	}
	v.missingLocalBridge = v.email != "" && d.actions == nil
	return v
}

func (a *App) renderCloudWebhooksNotice() {
	a.follow(a.ensureCloudReady)
	view := rx.Derive(a.cloudWebhooksNoticeView, &a.rev)
	p := a.palette()
	ui.DynamicOn(view.Get, func(v cloudWebhooksNoticeView) {
		if !v.offered {
			if v.remoteMachine {
				ui.Text("Cloud webhooks are managed on that computer.").Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted))
			}
			return
		}
		if v.email != "" && v.err == "" && v.hookErr == "" && !v.missingLocalBridge {
			ui.Text("Orca Cloud · "+v.email).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted))
			return
		}
		ui.Column().Key("webhook-cloud-notice").Style(s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Radius(8), s.Background(p.TextPrimary.Alpha(.04))).Children(func() {
			if v.pending == waitingForBrowser {
				ui.Text("Continue in your browser to sign in to Orca Cloud.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
				uikit.Button("Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Key("webhook-cloud-cancel").OnClick(func() {
					if d := a.cloud; d != nil && d.cancel != nil {
						d.cancel()
					}
				})
				return
			}
			if v.pending != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					uikit.Spinner(12, p.TextSecondary)
					ui.Text(v.pending).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
				})
				return
			}
			if v.email == "" {
				if v.err != "" {
					ui.Text(v.err).Style(s.FontSize(theme.FontSM), s.TextColor(p.Danger))
				}
				ui.Text("Webhooks connect through Orca Cloud. Sign in to get webhook URLs and receive requests.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
				uikit.Button("Sign in to Orca Cloud", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Key("webhook-cloud-signin").OnClick(func() {
					if d := a.cloud; d != nil {
						a.startCloudLogin(d)
					}
				})
				return
			}
			problem := v.hookErr
			if problem == "" {
				problem = v.err
			}
			if problem != "" {
				ui.Text(problem).Style(s.FontSize(theme.FontSM), s.TextColor(p.Danger))
			} else if v.missingLocalBridge {
				ui.Text("Orca Cloud webhook sync is disconnected.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
			}
			uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Key("webhook-cloud-retry").OnClick(func() {
				a.retryCloudWebhooks("")
			})
		})
	})
}

func (a *App) retryCloudWebhooks(hookID string) {
	d := a.cloud
	if d == nil {
		return
	}
	if d.err != nil {
		d.err = nil
		a.runCloudAction(d, "Checking account…", d.client.Restore)
		return
	}
	if d.actions == nil {
		a.startCloudWebhooks(d)
		a.touch()
		return
	}
	action := "sync"
	if hookID != "" {
		action = "enable"
	}
	select {
	case d.actions <- orcacloud.HookAction{LocalID: hookID, Action: action}:
		d.busy = true
		d.busyAction = action + "-" + hookID
		a.touch()
	default:
		a.PostToast("Wait for the current Cloud action.")
	}
}

// cloudHookView is what a webhook's Cloud section shows; the zero value is nothing.
type cloudHookView struct {
	mode                string // "signed-out", "waiting", "pending", "error", "delete" or "live"
	state, url, errText string
}

func (a *App) cloudHookView(id string) cloudHookView {
	d := a.cloud
	if d == nil || d.account.Email == "" {
		if !a.cloudAccountOffered() {
			return cloudHookView{}
		}
		if d != nil && d.pending == waitingForBrowser {
			return cloudHookView{mode: "waiting"}
		}
		return cloudHookView{mode: "signed-out"}
	}
	if d.confirm == "delete-"+id {
		return cloudHookView{mode: "delete"}
	}
	var errText string
	if d.hooks.Err != nil {
		errText = d.hooks.Err.Error()
	} else if d.err != nil {
		errText = d.err.Error()
	}
	if d.actions == nil {
		return cloudHookView{mode: "error", errText: errText}
	}
	h, linked := d.hooks.Hooks[id]
	if !linked {
		if errText != "" {
			return cloudHookView{mode: "error", errText: errText}
		}
		return cloudHookView{mode: "pending"}
	}
	return cloudHookView{mode: "live", state: h.State, url: h.URL, errText: errText}
}

func (a *App) renderCloudWebhook(id string) {
	a.follow(a.ensureCloudReady)
	view := rx.Derive(func() cloudHookView { return a.cloudHookView(id) }, &a.rev)
	ui.DynamicOn(view.Get, func(v cloudHookView) { a.renderCloudWebhookView(id, v) })
}

func maskedCloudWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw + "/••••••••"
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/") + "/••••••••"
}

func (a *App) sendCloudHookAction(d *cloudProfile, id, action string) {
	if d.actions == nil {
		a.PostToast("Orca Cloud webhook sync is unavailable.")
		return
	}
	select {
	case d.actions <- orcacloud.HookAction{LocalID: id, Action: action}:
		d.busy = true
		d.busyAction = action + "-" + id
		d.confirm = ""
	default:
		a.PostToast("Wait for the current Cloud action.")
	}
}

func (a *App) renderCloudWebhookView(id string, v cloudHookView) {
	p := a.palette()
	busy := func() bool { a.rev.Track(); return a.cloud != nil && a.cloud.busy }
	busyFor := func(what string) func() bool {
		return func() bool {
			a.rev.Track()
			return a.cloud != nil && a.cloud.busy && a.cloud.busyAction == what
		}
	}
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
		return act(func(d *cloudProfile) { a.sendCloudHookAction(d, id, action) })
	}
	button := func(label string, variant uikit.ButtonVariant, loading func() bool, run func()) {
		uikit.Button(label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: busy, Loading: loading}).OnClick(run)
	}

	switch v.mode {
	case "signed-out":
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text("Sign in to Orca Cloud for a public webhook URL.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				uikit.Button("Sign in to Orca Cloud", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
					if d := a.cloud; d != nil {
						a.startCloudLogin(d)
					}
				})
			})
		})
	case "waiting":
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			uikit.Spinner(12, p.TextSecondary)
			ui.Text("Continue in your browser.").Style(s.Grow(1), s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
			uikit.Button("Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(func() {
				if d := a.cloud; d != nil && d.cancel != nil {
					d.cancel()
				}
			})
		})
	case "pending":
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			uikit.Spinner(12, p.TextSecondary)
			ui.Text("Setting up Orca Cloud URL…").Style(s.Grow(1), s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
			button("Retry", uikit.BtnGhost, busyFor("enable-"+id), func() { a.retryCloudWebhooks(id) })
		})
	case "error":
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			msg := v.errText
			if msg == "" {
				msg = "Could not connect this webhook to Orca Cloud."
			}
			ui.Text(msg).Style(s.FontSize(theme.FontSM), s.TextColor(p.Danger))
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				button("Retry", uikit.BtnDefault, busyFor("enable-"+id), func() { a.retryCloudWebhooks(id) })
			})
		})
	case "delete":
		ui.Text("Delete this webhook? Its URL will stop working.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			button("Delete webhook", uikit.BtnDanger, nil, act(func(d *cloudProfile) {
				d.confirm = ""
				a.deleteWebhook(id)
			}))
			button("Cancel", uikit.BtnGhost, nil, confirm(""))
		})
	case "live":
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				label, tone := "Setting up", uikit.ToneInfo
				switch v.state {
				case "live":
					label, tone = "Live", uikit.ToneSuccess
				case "paused":
					label, tone = "Paused", uikit.ToneNeutral
				}
				uikit.StatusBadge(label, tone, p)
				ui.Text(maskedCloudWebhookURL(v.url)).
					Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary)).
					Tooltip(v.url)
				button("Copy URL", uikit.BtnDefault, busyFor("copy-url-"+id), send("copy-url"))
			})
			if v.errText != "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(v.errText).Style(s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontSM), s.TextColor(p.Danger))
					button("Retry", uikit.BtnGhost, busyFor("enable-"+id), func() { a.retryCloudWebhooks(id) })
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
				button("Copy key", uikit.BtnGhost, busyFor("copy-"+id), send("copy"))
				uikit.Button("Send sample", p, uikit.ButtonProps{
					Variant:  uikit.BtnGhost,
					Size:     theme.SizeSM,
					Disabled: func() bool { return busy() || v.state != "live" },
					Loading:  busyFor("sample-" + id),
				}).OnClick(send("sample"))
				pauseLabel := "Pause"
				if v.state == "paused" {
					pauseLabel = "Resume"
				}
				button(pauseLabel, uikit.BtnGhost, nil, act(func(*cloudProfile) {
					a.setWebhookPaused(id, v.state != "paused")
				}))
				ui.Box().Style(s.Grow(1))
				uikit.Button("Delete…", p, uikit.ButtonProps{
					Variant:  uikit.BtnGhost,
					Size:     theme.SizeSM,
					Icon:     icons.Trash,
					Disabled: busy,
				}).OnClick(confirm("delete-" + id))
			})
		})
	}
}
