package shell

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// updateNotice is one line of the update pill in the bottom right corner of
// the main window: what is waiting and the one action that applies it.
type updateNotice struct {
	// ID changes with every version, so closing a notice hides only that
	// version and a newer one shows again.
	ID     string
	Text   string
	Action string
	Hint   string
	Busy   bool
	run    func()
}

// updateNoticeState is what the pill keeps between frames. It lives on the
// UI thread.
type updateNoticeState struct {
	appVersion string
	// appInstalled is the desktop release already downloaded and installed
	// in the background, which runs once GOrca relaunches.
	appInstalled string
	dismissed    map[string]bool
	// helperRunning is set while a helper action started from the pill runs,
	// so the pill shows its progress and failure but stays quiet for checks
	// that run in the background.
	helperRunning bool
}

// SetAppUpdateVersion publishes the newer desktop release the updater found,
// or "" when there is none.
func (a *App) SetAppUpdateVersion(version string) {
	mygo.RunOnMain(func() {
		a.updates.appVersion = version
		a.InvalidateViews()
	})
}

// SetAppUpdateInstalled records that the updater installed version in the
// background, so the notice offers the relaunch that applies it.
func (a *App) SetAppUpdateInstalled(version string) {
	mygo.RunOnMain(func() {
		a.updates.appInstalled = version
		a.InvalidateViews()
	})
}

// updateNotices lists what the pill offers, desktop app first.
func (a *App) updateNotices() []updateNotice {
	var out []updateNotice
	if v := a.updates.appVersion; v != "" && v == a.updates.appInstalled {
		out = append(out, updateNotice{
			ID:     "app-ready:" + v,
			Text:   "GOrca " + v + " is ready",
			Action: "Restart",
			Hint:   "Restart GOrca to finish updating to " + v + ". Terminals and agents keep running.",
			run:    a.relaunchApp,
		})
	} else if v != "" {
		out = append(out, updateNotice{
			ID:     "app:" + v,
			Text:   "GOrca " + v + " is available",
			Action: "Update",
			Hint:   "Download and install GOrca " + v + ". Terminals and agents keep running.",
			run:    a.openAppUpdate,
		})
	}
	if n, ok := a.helperUpdateNotice(a.settings.Helpers); ok {
		out = append(out, n)
	}
	visible := out[:0]
	for _, n := range out {
		if !a.updates.dismissed[n.ID] {
			visible = append(visible, n)
		}
	}
	return visible
}

func (a *App) helperUpdateNotice(st settings.HelperStatus) (updateNotice, bool) {
	run := a.settings.RunHelperAction
	if !st.Managed || run == nil {
		return updateNotice{}, false
	}
	if !st.Busy && st.Error == "" {
		a.updates.helperRunning = false
	}
	start := func(action string) func() {
		return func() {
			a.updates.helperRunning = true
			run(action)
		}
	}
	switch {
	case st.Busy && a.updates.helperRunning:
		text := "Downloading Orca Web Shell…"
		if st.Operation == "restart" {
			text = "Restarting local runtime…"
		}
		return updateNotice{ID: "helpers-busy", Text: text, Busy: true}, true
	case st.Busy:
		return updateNotice{}, false
	case st.Error != "" && a.updates.helperRunning:
		return updateNotice{ID: "helpers-error:" + st.Error, Text: "Orca Web Shell update failed", Action: "Details", Hint: st.Error, run: func() {
			a.updates.helperRunning = false
			a.openUpdatesSettings()
		}}, true
	case st.RestartRequired && a.settings.CanRestartHelpers:
		if st.CoreOutdated && !st.HelpersOutdated {
			id := "core-restart:" + st.CoreVersion
			return updateNotice{
				ID:     id,
				Text:   "Orcad update is ready",
				Action: "Restart",
				Hint:   "Restart the local Orcad daemon to apply the updated build. Terminal sessions stay open and reconnect.",
				run:    start("restart"),
			}, true
		}
		return updateNotice{
			ID:     "helpers-restart:" + st.Installed,
			Text:   "Orca Web Shell " + st.Installed + " is ready",
			Action: "Restart",
			Hint:   "Restart the local runtime to apply the Orca Web Shell update. Verified terminal sessions reconnect afterwards.",
			run:    start("restart"),
		}, true
	case st.TerminalHostStale && a.settings.CanRestartHelpers:
		// Restarting the host closes every terminal, so the notice only
		// points to Settings, where the user chooses when to do it.
		return updateNotice{
			ID:     "terminal-host-stale:" + st.CoreVersion,
			Text:   "Terminal fixes need a terminal host restart",
			Action: "Details",
			Hint:   "Open terminals still run on an older terminal host. Restarting it closes them.",
			run:    a.openUpdatesSettings,
		}, true
	case st.UpdateAvailable():
		return updateNotice{
			ID:     "helpers:" + st.Available,
			Text:   "Orca Web Shell " + st.Available + " is available",
			Action: "Update",
			Hint:   "Download and apply Orca Web Shell " + st.Available + ".",
			run:    start("install"),
		}, true
	}
	return updateNotice{}, false
}

// openAppUpdate opens the desktop updater, which installs the release found.
func (a *App) openAppUpdate() { updater.CheckForUpdates() }

// relaunchApp restarts GOrca into the release installed in the background.
// Tests replace it.
var relaunchProcess = func() { mygo.App.Relaunch() }

func (a *App) relaunchApp() { relaunchProcess() }

func (a *App) openUpdatesSettings() {
	a.showSettingsWindow(func() { a.settings.ActiveTab = settings.TabUpdates })
}

// renderUpdateNotices draws the pill above everything else in the bottom
// right corner, so neither a pane nor a dialog hides it.
func (a *App) renderUpdateNotices(c *ui.Context, p theme.Palette) {
	notices := a.updateNotices()
	if len(notices) == 0 {
		return
	}
	ui.Overlay(c, func() {
		col := ui.Column(c.Key("update-notices")).Attach(ui.AnchorBottomRight, ui.AnchorBottomRight).
			Right(theme.Space4).Bottom(theme.Space4).Gap(theme.Space2).Width(340)
		col.Children(func() {
			for _, n := range notices {
				a.renderUpdateNotice(c.Key("update-notice-"+n.ID), n, p)
			}
		})
	})
}

func (a *App) renderUpdateNotice(c *ui.Context, n updateNotice, p theme.Palette) {
	row := ui.Row(c).FillWidth().MinHeight(36).Padding(theme.Space1).PaddingLeft(theme.Space3).Gap(theme.Space2).
		AlignItems(ui.Center).Background(p.BgElevated).Radius(theme.RadiusPill)
	p.Elevate(row, theme.ElevationOverlay)
	row.Role(ui.RoleStatus).Label(n.Text)
	row.Children(func() {
		ui.Text(c, n.Text).Grow(1).MinWidth(0).FontSize(theme.FontBase).TextColor(p.TextPrimary).SingleLine()
		if n.Busy {
			uikit.Button(c, "Working…", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: true, Loading: true})
			return
		}
		if uikit.Button(c, n.Action, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Tooltip: n.Hint}).Clicked() && n.run != nil {
			n.run()
			c.Invalidate()
		}
		if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 11, Title: "Hide until the next version"}).Clicked() {
			if a.updates.dismissed == nil {
				a.updates.dismissed = make(map[string]bool)
			}
			a.updates.dismissed[n.ID] = true
			c.Invalidate()
		}
	})
}
