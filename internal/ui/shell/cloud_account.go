package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only the UI thread updates this state. The vault and network run off-thread.
type cloudProfile struct {
	cancelRelay  context.CancelFunc
	relayStatus  string
	checked      bool
	hooks        orcacloud.HookStatus
	actions      chan orcacloud.HookAction
	stop         context.CancelFunc
	confirm      string
	busy         bool
	busyAction   string
	id           string
	client       *orcacloud.Client
	account      orcacloud.Account
	refreshAfter time.Time
	pending      string
	cancel       context.CancelFunc
	err          error
}

func (a *App) localCloudProfileID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.activeMachineID != "" || a.Migration == nil || a.client == nil || a.client.Local == nil {
		return ""
	}
	return a.Migration.ActiveProfileID
}

func (a *App) resetCloudProfile() {
	if a.cloud != nil && a.cloud.cancel != nil {
		a.cloud.cancel()
	}
	if a.cloud != nil {
		a.cloud.stopRelay()
		a.cloud.stopWebhooks()
	}
	a.cloud = nil
}

type cloudAction func(context.Context) (orcacloud.Account, error)

func (a *App) runCloudAction(d *cloudProfile, label string, action cloudAction) {
	if d.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.checked = true
	d.cancel, d.pending, d.err = cancel, label, nil
	a.touch()
	go func() {
		defer cancel()
		account, err := action(ctx)
		a.postUI(func() {
			if a.cloud != d {
				return
			}
			d.cancel, d.pending = nil, ""
			if errors.Is(err, context.Canceled) {
				err = nil
			}
			if errors.Is(err, context.DeadlineExceeded) {
				err = errors.New("Sign-in timed out. Try again.")
			}
			d.account, d.err = account, err
			if account.Email == "" || !account.Relay {
				d.stopRelay()
			} else if err == nil {
				a.startRelay(d)
			}
			if account.Email == "" {
				d.stopWebhooks()
			} else if d.stop == nil {
				a.startCloudWebhooks(d)
			}
			d.refreshAfter = time.Now().Add(30 * time.Second)
			a.InvalidateViews()
		})
	}()
}

func (a *App) cloudLogin(ctx context.Context, d *cloudProfile) (orcacloud.Account, error) {
	return d.client.SignIn(ctx, func(link string) error {
		opened := make(chan error, 1)
		a.postUI(func() {
			if ctx.Err() != nil || a.cloud != d || a.localCloudProfileID() != d.id {
				opened <- context.Canceled
				return
			}
			opened <- a.OpenCloudURL(link)
		})
		select {
		case err := <-opened:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func (a *App) startCloudLogin(d *cloudProfile) {
	a.runCloudAction(d, waitingForBrowser, func(ctx context.Context) (orcacloud.Account, error) { return a.cloudLogin(ctx, d) })
}

// ensureCloudReady ensures the account is checked and the Cloud webhook bridge is running when signed in.
func (a *App) ensureCloudReady() {
	if !a.cloudAccountOffered() {
		return
	}
	a.ensureCloudAccount()
	if d := a.cloud; d != nil && d.account.Email != "" && d.stop == nil && d.cancel == nil && d.err == nil {
		if _, err := a.botsLocal(); err == nil {
			a.startCloudWebhooks(d)
		}
	}
}

const waitingForBrowser = "Continue in your browser."

// cloudAccountOffered reports whether this machine and profile may sign in.
func (a *App) cloudAccountOffered() bool {
	return a.CloudRoot != "" && a.OpenCloudURL != nil && a.localCloudProfileID() != ""
}

// ensureCloudAccount checks the account on screen, again once its session is about to expire.
func (a *App) ensureCloudAccount() {
	if !a.cloudAccountOffered() {
		return
	}
	if id := a.localCloudProfileID(); a.cloud == nil || a.cloud.id != id {
		a.resetCloudProfile()
		a.cloud = &cloudProfile{id: id, client: orcacloud.New(a.CloudRoot, id)}
	}
	d := a.cloud
	if !d.checked {
		a.runCloudAction(d, "Checking account…", d.client.Restore)
	}
	if d.account.Email != "" && d.cancel == nil && d.err == nil && time.Now().After(d.refreshAfter) && time.Until(d.account.ExpiresAt) < time.Minute {
		a.runCloudAction(d, "Refreshing session…", d.client.Restore)
	}
}

// cloudAccountView is what the account section shows.
type cloudAccountView struct {
	pending, hookErr, err, email, relayStatus string
	relay                                     bool
}

func (a *App) cloudAccountView() cloudAccountView {
	d := a.cloud
	if d == nil {
		return cloudAccountView{}
	}
	v := cloudAccountView{pending: d.pending, email: d.account.Email, relayStatus: d.relayStatus, relay: d.account.Relay}
	if d.hooks.Err != nil {
		v.hookErr = d.hooks.Err.Error()
	}
	if d.err != nil {
		v.err = d.err.Error()
	}
	return v
}

func (a *App) renderCloudAccount() {
	a.follow(a.ensureCloudAccount)
	offered := rx.Derive(a.cloudAccountOffered, &a.rev)
	view := rx.Derive(a.cloudAccountView, &a.rev)
	p := a.palette()
	ui.Show(offered, func() {
		ui.Column().Key("orca-cloud").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text("Orca Cloud").Style(s.Padding(0, 0, 0, 12), s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextMuted))
			ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8), s.Radius(10), s.Background(p.TextPrimary.Alpha(.04))).Children(func() {
				cloudNote("Your GOrca account connects Cloud webhooks and Orca Mobile for this profile.", p)
				ui.DynamicOn(view.Get, func(v cloudAccountView) { a.renderCloudAccountState(v, p) })
			})
		})
	})
}

func cloudNote(text string, p theme.Palette) {
	if text != "" {
		ui.Text(text).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
	}
}

func (a *App) renderCloudAccountState(v cloudAccountView, p theme.Palette) {
	button := func(label string, run func(d *cloudProfile)) {
		uikit.Button(label, p, uikit.ButtonProps{Size: theme.SizeSM}).Key("cloud-" + label).OnClick(func() {
			if a.cloud != nil {
				run(a.cloud)
			}
		})
	}
	if v.pending != "" {
		cloudNote(v.pending, p)
		if v.pending == waitingForBrowser {
			button("Cancel", func(d *cloudProfile) {
				if d.cancel != nil {
					d.cancel()
				}
			})
		}
		return
	}
	cloudNote(v.hookErr, p)
	cloudNote(v.err, p)
	if v.email == "" {
		button("Sign in to Orca Cloud", a.startCloudLogin)
		return
	}
	cloudNote(v.email, p)
	if v.relayStatus != "" {
		cloudNote(v.relayStatus, p)
	} else if !v.relay {
		cloudNote("Orca Relay is unavailable for this account.", p)
	}
	if v.err != "" {
		button("Retry", func(d *cloudProfile) { a.runCloudAction(d, "Checking account…", d.client.Restore) })
	}
	button("Sign out", func(d *cloudProfile) {
		d.stopRelay()
		d.stopWebhooks()
		a.runCloudAction(d, "Signing out…", d.client.SignOut)
	})
}

func (a *App) openCloudSettings() {
	a.settings.ActiveTab = settings.TabProfiles
	a.openSettings()
}

func (a *App) cloudEmail() string {
	if a.cloud == nil {
		return ""
	}
	return a.cloud.account.Email
}
