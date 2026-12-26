package shell

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// updateNotice is one line of the update pill in the bottom right corner of
// the main window: what is waiting and the one action that applies it.
type updateNotice struct {
	noticeText
	run func()
}

// noticeText is what a notice shows.
type noticeText struct {
	// ID changes with every version, so closing a notice hides only that
	// version and a newer one shows again.
	ID     string
	Text   string
	Action string
	Hint   string
	Busy   bool
}

// updateNoticeState is what the pill keeps. It lives on the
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
		out = append(out, updateNotice{noticeText: noticeText{
			ID:     "app-ready:" + v,
			Text:   "GOrca " + v + " is ready",
			Action: "Restart",
			Hint:   "Restart GOrca to finish updating to " + v + ". Terminals and agents keep running.",
		}, run: a.relaunchApp})
	} else if v != "" {
		out = append(out, updateNotice{noticeText: noticeText{
			ID:     "app:" + v,
			Text:   "GOrca " + v + " is available",
			Action: "Update",
			Hint:   "Download and install GOrca " + v + ". Terminals and agents keep running.",
		}, run: a.openAppUpdate})
	}
	if len(out) == 0 || a.updates.dismissed[out[0].ID] {
		if n, ok := a.helperUpdateNotice(a.settings.Helpers); ok {
			out = append(out, n)
		}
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
	// Retries make it busy every few seconds; the notice stays through them.
	case st.RestartRequired && st.RestartOverdue && (st.BusyRefused || st.Operation == "auto-restart"):
		hint := "GOrca's background service still runs the old version. GOrca will update it when its work allows."
		if st.BusyReason != "" {
			hint = st.BusyReason + " GOrca's background service still runs the old version until then."
		}
		return updateNotice{noticeText: noticeText{
			ID:     "runtime-waiting:" + st.DesktopVersion,
			Text:   "Update is still waiting to finish",
			Action: "Details",
			Hint:   hint,
		}, run: a.openUpdatesSettings}, true
	case st.Busy && a.updates.helperRunning:
		text := "Downloading Orca Web Shell…"
		if st.Operation == "restart" {
			text = "Restarting local runtime…"
		}
		return updateNotice{noticeText: noticeText{ID: "helpers-busy", Text: text, Busy: true}}, true
	case st.Busy:
		return updateNotice{}, false
	case st.Error != "" && a.updates.helperRunning:
		return updateNotice{noticeText: noticeText{ID: "helpers-error:" + st.Error, Text: "Orca Web Shell update failed", Action: "Details", Hint: st.Error}, run: func() {
			a.updates.helperRunning = false
			a.openUpdatesSettings()
		}}, true
	case st.RestartRequired:
		return updateNotice{}, false
	case st.UpdateAvailable():
		return updateNotice{noticeText: noticeText{
			ID:     "helpers:" + st.Available,
			Text:   "Orca Web Shell " + st.Available + " is available",
			Action: "Update",
			Hint:   "Download and apply Orca Web Shell " + st.Available + ".",
		}, run: start("install")}, true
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
	a.settings.ActiveTab = settings.TabUpdates
	a.openSettings()
}

// renderUpdateNotices draws the pill above everything else in the bottom
// right corner, so neither a pane nor a dialog hides it.
func (a *App) renderUpdateNotices(p theme.Palette) {
	notices := rx.DeriveDeep(func() []noticeText {
		var out []noticeText
		for _, n := range a.updateNotices() {
			out = append(out, n.noticeText)
		}
		return out
	}, &a.rev, &a.settings.Rev)
	ui.Show(func() bool { return len(notices.Get()) > 0 }, func() {
		ui.Overlay(func() {
			ui.Column().Key("update-notices").Style(s.Attach(s.AnchorBottomRight, s.AnchorBottomRight), s.Right(theme.Space4), s.Bottom(theme.Space4), s.Gap(theme.Space2), s.Width(340)).Children(func() {
				ui.For(notices, func(n noticeText) string { return n.ID }, func(n noticeText) { a.renderUpdateNotice(n, p) })
			})
		})
	})
}

func (a *App) renderUpdateNotice(n noticeText, p theme.Palette) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(36), s.Padding(theme.Space1, theme.Space1, theme.Space1, theme.Space3), s.Gap(theme.Space2), s.Align(s.Center), s.Background(p.BgElevated), s.Radius(theme.RadiusPill), p.Elevate(theme.ElevationOverlay)).
		Role(ui.RoleStatus).Label(n.Text).Children(func() {
		ui.Text(n.Text).Style(s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontBase), s.TextColor(p.TextPrimary), s.SingleLine(true))
		if n.Busy {
			uikit.Button("Working…", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: uikit.Yes, Loading: uikit.Yes})
			return
		}
		uikit.Button(n.Action, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Tooltip: n.Hint}).OnClick(func() {
			for _, now := range a.updateNotices() {
				if now.ID == n.ID && now.run != nil {
					now.run()
					break
				}
			}
			a.touch()
		})
		uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 11, Title: "Hide until the next version"}).OnClick(func() {
			if a.updates.dismissed == nil {
				a.updates.dismissed = make(map[string]bool)
			}
			a.updates.dismissed[n.ID] = true
			a.touch()
		})
	})
}
