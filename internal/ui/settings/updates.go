package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// UpdateAvailable reports a checked helper release newer than the installed one.
func (st HelperStatus) UpdateAvailable() bool {
	return st.Installed != "" && st.Available != "" && st.Available != st.Installed
}

func formatVersionSummary(st HelperStatus, rt state.RuntimeStatus) string {
	var b strings.Builder
	desktop := st.DesktopVersion
	if desktop == "" {
		desktop = "dev"
	}
	fmt.Fprintf(&b, "GOrca Desktop: %s (%s/%s)\n", desktop, runtime.GOOS, runtime.GOARCH)
	pid := st.CorePID
	if pid == 0 {
		pid = rt.PID
	}
	coreVer := st.CoreVersion
	if coreVer == "" {
		coreVer = "unknown"
	}
	if pid > 0 {
		fmt.Fprintf(&b, "Orcad Core: %s (PID %d)", coreVer, pid)
		if st.CoreOutdated {
			b.WriteString(" [restart pending]")
		}
		b.WriteByte('\n')
	} else {
		b.WriteString("Orcad Core: not running\n")
	}
	if st.Installed != "" {
		fmt.Fprintf(&b, "Orca Web Shell: %s\n", st.Installed)
	}
	return strings.TrimSpace(b.String())
}

// updates is what the Updates page shows.
type updates struct {
	st HelperStatus

	managed, restarting, runtimeAction, canRestart, canForce, webUpdate bool

	desktop, desktopLabel          string
	desktopPrimary, desktopRestart bool

	core, coreLabel string
	coreBadge       badge // instead of a button

	web, webLabel, webAction string
}

func (u updates) webButton() bool { return u.managed && !u.runtimeAction }
func (u updates) canRepair() bool { return u.webButton() && !u.webUpdate }

func (v *view) updates() updates {
	s, st, rt := v.s, v.s.Helpers, v.rt.Get()
	u := updates{st: st, managed: st.Managed && v.helperAction() != nil, canRestart: s.CanRestartHelpers}
	u.restarting = st.Busy && (st.Operation == "restart" || st.Operation == "auto-restart" || st.Operation == "force-restart")
	u.runtimeAction = u.managed && st.Installed != "" && (st.RestartRequired || st.RestartFailed || u.restarting)
	u.canForce = u.runtimeAction && s.CanRestartHelpers && !st.Busy && st.ForceTargetPID > 0 && (st.RestartFailed || st.BusyRefused)
	u.webUpdate = u.managed && (st.Installed == "" || st.UpdateAvailable())

	u.desktop, u.desktopLabel = st.DesktopVersion, "Check for updates…"
	if u.desktop == "" {
		u.desktop = "Development build"
	}
	if s.DesktopRelease != "" {
		u.desktop += " → " + s.DesktopRelease
		u.desktopLabel = "Update GOrca…"
		if s.DesktopReady {
			u.desktopLabel, u.desktopRestart = "Restart GOrca", true
		}
	}
	u.desktopPrimary = !u.runtimeAction && !u.webUpdate && !st.Busy

	u.core = "Updates with GOrca desktop"
	if st.CoreVersion != "" {
		u.core = "Build " + st.CoreVersion
	}
	switch {
	case !u.runtimeAction:
		u.coreBadge = badge{"Offline", uikit.ToneNeutral}
		if rt.Connected || st.CorePID > 0 || rt.PID > 0 {
			u.coreBadge = badge{"Running", uikit.ToneSuccess}
		}
	case !s.CanRestartHelpers:
		u.coreBadge = badge{"Manual restart", uikit.ToneWarning}
	}
	if u.runtimeAction {
		switch {
		case u.restarting:
			u.core = "Reconnecting terminal sessions…"
		case st.RestartFailed:
			u.core = "Runtime update failed"
		case st.BusyRefused:
			u.core = "Waiting for a safe restart"
		default:
			u.core = "Restart required"
		}
	}
	switch {
	case u.restarting && st.Operation == "force-restart":
		u.coreLabel = "Force restarting…"
	case u.restarting:
		u.coreLabel = "Restarting…"
	case st.RestartFailed || st.BusyRefused:
		u.coreLabel = "Retry restart"
	default:
		u.coreLabel = "Restart Orcad"
	}

	u.web, u.webLabel, u.webAction = st.Installed, "Check Web Shell", "check"
	switch {
	case !u.managed:
		u.web = "Managed externally"
	case st.Busy && !u.restarting:
		switch st.Operation {
		case "":
			u.webLabel = "Preparing…"
		case "check":
			u.webLabel = "Checking…"
		case "download":
			u.webLabel = "Downloading…"
		case "repair":
			u.webLabel = "Repairing…"
		default:
			u.webLabel = "Installing…"
		}
		if u.web == "" {
			u.web = "For mobile and browser access"
		}
	case st.Installed == "":
		u.web, u.webLabel, u.webAction = "Not installed", "Install Web Shell", "install"
	case u.runtimeAction:
		u.web += " · Installed"
	case st.UpdateAvailable():
		u.web += " → " + st.Available
		u.webLabel, u.webAction = "Update Web Shell", "install"
	case st.Available != "" && st.Error == "":
		u.web += " · Up to date"
	}
	return u
}

// helperAction is how update actions run now, nil while they cannot.
func (v *view) helperAction() func(string) {
	if v.cb.OnHelperAction != nil {
		return v.cb.OnHelperAction
	}
	return v.s.RunHelperAction
}

func (v *view) runHelper(action string) {
	if run := v.helperAction(); run != nil {
		run(action)
	}
}

// Keep the control beside the component it affects. The version line may
// wrap (for example, a prerelease build) without squeezing the action.
func updateRow(p theme.Palette, icon *ui.SVG, name string, detail func() string, action func()) {
	ui.Row().Style(style.Width(style.Fill), style.Padding(theme.Space4), style.Gap(theme.Space3), style.Align(style.Center)).Children(func() {
		ui.Icon(icon).Style(style.Width(theme.FontLG), style.Height(theme.FontLG), style.TextColor(p.TextSecondary), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space1)).Children(func() {
			ui.Text(name).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
			ui.Text(detail).Style(style.FontSize(theme.FontSM), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary))
		})
		ui.Row().Style(style.NoShrink(true), style.Align(style.Center)).Children(action)
	})
}

func (v *view) updatesPage() {
	s, p, cb := v.s, v.p, v.cb
	u := rx.Derive(v.updates, &s.Rev)
	confirming := func() bool { return s.ConfirmForcePID.Get() != 0 }
	// The process asked about must still be the one that would be stopped.
	ui.Watch(func() bool {
		now := u.Get()
		return confirming() && (!now.canForce || s.ConfirmForcePID.Get() != now.st.ForceTargetPID)
	}, func(stale, _ bool) {
		if stale {
			s.ConfirmForcePID.Set(0)
		}
	})
	focus := s.takeHelperFocus(ui.Untrack(u.Get))

	uikit.SectionGroup("", "", p, func() {
		updateRow(p, icons.Desktop, "GOrca desktop", func() string { return u.Get().desktop }, func() {
			check := func() func() {
				if u.Get().desktopRestart {
					return cb.OnRestartApp
				}
				return cb.OnCheckAppUpdates
			}
			// Another intent must not inherit the previous button's press.
			ui.DynamicOn(func() string { return u.Get().desktopLabel }, func(label string) {
				variantButton(rx.Const(label), func() bool { return u.Get().desktopPrimary && check() != nil }, p, uikit.ButtonProps{
					Disabled: func() bool {
						return check() == nil || follow(v, func() bool { return s.DesktopReady })() && u.Get().st.Busy
					},
				}, func() {
					if run := ui.Untrack(check); run != nil {
						run()
					}
				})
			})
		})
		theme.HDivider(p.BorderSubtle)

		updateRow(p, icons.Server, "Orcad core", func() string { return u.Get().core }, func() {
			statusBadge(p, func() badge { return u.Get().coreBadge })
			ui.Show(func() bool { return u.Get().coreBadge.label == "" && !confirming() }, func() {
				v.helperButton(u, func() string { return u.Get().coreLabel }, "restart", func() bool { return true }, func() bool { return u.Get().restarting }, focus == "restart")
			})
		})
		ui.Show(func() bool { return u.Get().runtimeAction && !u.Get().restarting }, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(theme.Space3, theme.Space4), style.Gap(theme.Space2), style.Background(p.FillQuaternary)).Children(func() {
				ui.Show(confirming, v.confirmForceRestart, func() { v.runtimeRecovery(u) })
			})
		})
		theme.HDivider(p.BorderSubtle)

		updateRow(p, icons.Globe, "Orca Web Shell", func() string { return u.Get().web }, func() {
			ui.Show(func() bool { return u.Get().webButton() }, func() {
				v.helperButton(u, func() string { return u.Get().webLabel }, "", func() bool { return u.Get().webUpdate }, func() bool { return u.Get().st.Busy }, focus == "web")
			}, func() {
				ui.Show(func() bool { return u.Get().runtimeAction && u.Get().st.HelpersOutdated }, func() {
					uikit.StatusBadge("Pending restart", uikit.ToneWarning, p)
				})
			})
		})
		ui.Show(func() bool { return u.Get().webButton() && !u.Get().st.Busy && u.Get().st.Error != "" }, func() {
			uikit.Alert("Web Shell update failed", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: func() string { return u.Get().st.Error }, Flush: true})
		})
	})
	v.updateDetails(u, focus == "details")
}

// takeHelperFocus answers a request for the keyboard with the first control
// that can take it: "restart", "web" or "details", "" when none was asked.
func (s *State) takeHelperFocus(u updates) string {
	if !s.focusHelperAction {
		return ""
	}
	s.focusHelperAction = false
	switch {
	case !u.st.Busy && u.coreBadge.label == "":
		return "restart"
	case !u.st.Busy && u.webButton():
		return "web"
	}
	return "details"
}

// helperButton runs action, or the web shell's action of the moment for "".
func (v *view) helperButton(u *ui.Memo[updates], label func() string, action string, primary, loading func() bool, focus bool) {
	ui.DynamicOn(func() bool { return primary() && !u.Get().st.Busy }, func(primary bool) {
		variant := uikit.BtnDefault
		if primary {
			variant = uikit.BtnPrimary
		}
		b := uikit.Button(label, v.p, uikit.ButtonProps{Variant: variant, Disabled: func() bool { return u.Get().st.Busy }, Loading: loading}).OnClick(func() {
			now := u.Peek()
			switch {
			case now.st.Busy:
			case action != "":
				v.runHelper(action)
			default:
				v.runHelper(now.webAction)
			}
		})
		if focus {
			focus = false
			b.AutoFocus()
		}
	})
}

func (v *view) confirmForceRestart() {
	s, p := v.s, v.p
	// It stays while the section closes, when the signal is 0 already.
	pid := s.ConfirmForcePID.Peek()
	ui.Text(fmt.Sprintf("Force restart Orcad (PID %d)?", pid)).Style(style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
	ui.Text("This interrupts active agent turns. Terminal sessions stay open.").Style(style.TextColor(p.TextSecondary))
	cancel := func() { s.ConfirmForcePID.Set(0) }
	ui.Shortcut(0, ui.KeyEscape, cancel)
	// Keep the destructive target away from the disclosure's click
	// position, even when the error above it was a single line.
	ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween)).Children(func() {
		uikit.Button("Force restart", p, uikit.ButtonProps{Variant: uikit.BtnDanger}).OnClick(func() {
			cancel()
			v.runHelper("force-restart")
		})
		uikit.Button("Cancel", p, uikit.ButtonProps{}).OnClick(cancel).AutoFocus()
	})
}

func (v *view) runtimeRecovery(u *ui.Memo[updates]) {
	p := v.p
	ui.Row().Style(style.Width(style.Fill), style.Gap(theme.Space3), style.Align(style.Center)).Children(func() {
		failed := func() bool { return u.Get().st.Error != "" || u.Get().st.RestartFailed }
		waiting := func() bool { return u.Get().canRestart && u.Get().st.BusyRefused }
		problem := func() string { return u.Get().st.Error }
		ui.Icon(func() *ui.SVG {
			switch {
			case failed():
				return icons.TriangleAlert
			case waiting():
				return icons.Clock
			}
			return icons.Refresh
		}).Style(style.Width(theme.FontLG), style.Height(theme.FontLG), style.NoShrink(true), style.TextColor(func() style.Color {
			switch {
			case failed():
				return p.Danger
			case waiting():
				return p.Warning
			}
			return p.TextSecondary
		}))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space1)).Children(func() {
			ui.Show(func() bool { return problem() != "" }, func() {
				ui.Text(problem).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary))
			})
			ui.Show(func() bool { return problem() == "" || !u.Get().canRestart }, func() {
				ui.Text(func() string {
					switch now := u.Get(); {
					case !now.canRestart:
						return "Restart local Orcad manually to apply the update."
					case now.st.BusyRefused && now.st.BusyReason != "":
						return now.st.BusyReason + " GOrca will retry automatically."
					case now.st.BusyRefused:
						return "GOrca will retry automatically when agents, approvals and terminals are ready."
					case now.st.RestartFailed:
						return "Retry to reconnect your terminals."
					}
					return "Restart Orcad to apply the update. Paired machines are not affected."
				}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.Pretty(true))
			})
		})
		ui.Show(func() bool { return u.Get().canForce }, func() {
			uikit.Button("Force restart…", p, uikit.ButtonProps{Variant: uikit.BtnDefault}).Style(style.NoShrink(true)).
				OnClick(func() { v.s.ConfirmForcePID.Set(u.Peek().st.ForceTargetPID) })
		})
	})
}

func (v *view) updateDetails(u *ui.Memo[updates], focus bool) {
	s, p, cb := v.s, v.p, v.cb
	open := s.helperDetails
	summary := ui.NewMemo(func() string { return formatVersionSummary(u.Get().st, v.rt.Get()) })
	ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space2)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			button := swapIconButton("Version details", func() *ui.SVG {
				if open.Get() {
					return icons.ChevronDown
				}
				return icons.ChevronRight
			}, p, uikit.ButtonProps{Variant: uikit.BtnGhost}).Expanded(open)
			toggle := func() {
				open.Set(!open.Peek())
				button.Focus()
			}
			button.OnClick(toggle).OnKey(func(k ui.KeyEvent) bool {
				if k.Key != ui.KeyEscape || k.Mods != 0 || !open.Peek() {
					return false
				}
				toggle()
				return true
			})
			if focus {
				button.AutoFocus()
			}
			if cb.OnCopyText != nil {
				uikit.Button("Copy version info", p, uikit.ButtonProps{Icon: icons.Copy, Variant: uikit.BtnGhost}).
					OnClick(func() { cb.OnCopyText("version info", summary.Peek()) })
			}
		})
		ui.Show(open, func() {
			uikit.SectionGroup("", "", p, func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(theme.Space3, theme.Space4)).Children(func() {
					ui.Text(summary).Style(style.FontSize(theme.FontSM), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary))
					ui.Show(func() bool { return u.Get().st.UpdateAvailable() }, func() {
						ui.Text(func() string { return "Latest Web Shell release: " + u.Get().st.Available }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
					})
				})
				ui.Show(func() bool { return u.Get().canRepair() }, func() {
					theme.HDivider(p.BorderSubtle)
					uikit.SettingRow("Reinstall Web Shell", "Use this if browser access stops working.", nil, p, func() {
						uikit.Button("Repair Web Shell", p, uikit.ButtonProps{Disabled: func() bool { return u.Get().st.Busy }}).
							OnClick(func() { v.runHelper("install") })
					})
				})
			})
		})
	})
}
