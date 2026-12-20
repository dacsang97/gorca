package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
			} else if err == nil && d.stop == nil {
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

const waitingForBrowser = "Continue in your browser."

func (a *App) renderCloudAccount(c *ui.Context) {
	id := a.localCloudProfileID()
	if id == "" || a.CloudRoot == "" || a.OpenCloudURL == nil {
		return
	}
	if a.cloud == nil || a.cloud.id != id {
		a.resetCloudProfile()
		a.cloud = &cloudProfile{id: id, client: orcacloud.New(a.CloudRoot, id)}
		a.runCloudAction(a.cloud, "Checking account…", a.cloud.client.Restore)
	}
	d := a.cloud
	if !d.checked {
		a.runCloudAction(d, "Checking account…", d.client.Restore)
	}
	if d.account.Email != "" && d.cancel == nil && d.err == nil && time.Now().After(d.refreshAfter) && time.Until(d.account.ExpiresAt) < time.Minute {
		a.runCloudAction(d, "Refreshing session…", d.client.Restore)
	}
	p := a.palette()
	button := func(label string) bool {
		return uikit.Button(c.Key("cloud-"+label), label, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked()
	}
	ui.Column(c.Key("orca-cloud")).FillWidth().Gap(6).Children(func() {
		ui.Text(c, "Orca Cloud").PaddingLeft(12).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
		ui.Column(c).FillWidth().Padding(12).Gap(8).Radius(10).Background(p.TextPrimary.Alpha(.04)).Children(func() {
			note := func(text string) { ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap() }
			note("Your GOrca account connects Cloud webhooks and Orca Mobile for this profile.")
			if d.pending != "" {
				note(d.pending)
				if d.pending == waitingForBrowser && button("Cancel") {
					d.cancel()
				}
				return
			}
			if d.hooks.Err != nil {
				note(d.hooks.Err.Error())
			}
			if d.err != nil {
				note(d.err.Error())
			}
			if d.account.Email != "" {
				note(d.account.Email)
				if d.relayStatus != "" {
					note(d.relayStatus)
				} else if !d.account.Relay {
					note("Orca Relay is unavailable for this account.")
				}
				if d.err != nil && button("Retry") {
					a.runCloudAction(d, "Checking account…", d.client.Restore)
				}
				if button("Sign out") {
					d.stopRelay()
					d.stopWebhooks()
					a.runCloudAction(d, "Signing out…", d.client.SignOut)
				}
				return
			}
			if button("Sign in to Orca Cloud") {
				a.runCloudAction(d, waitingForBrowser, func(ctx context.Context) (orcacloud.Account, error) { return a.cloudLogin(ctx, d) })
			}
		})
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
