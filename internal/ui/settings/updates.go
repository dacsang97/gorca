package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func helperUpdateAvailable(st HelperStatus) bool { return st.UpdateAvailable() }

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

// Keep the control beside the component it affects. The version line may
// wrap (for example, a prerelease build) without squeezing the action.
func updateRow(c *ui.Context, p theme.Palette, icon *ui.SVG, name, detail string, action func()) {
	ui.Row(c).FillWidth().Padding(theme.Space4).Gap(theme.Space3).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(theme.FontLG, theme.FontLG).TextColor(p.TextSecondary).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space1).Children(func() {
			ui.Text(c, name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			ui.Text(c, detail).FontSize(theme.FontSM).FontFeatures("tnum").TextColor(p.TextSecondary).Wrap()
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(action)
	})
}

func updatesPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Helpers
	managed := st.Managed && cb.OnHelperAction != nil
	restarting := st.Busy && (st.Operation == "restart" || st.Operation == "auto-restart" || st.Operation == "force-restart")
	runtimeAction := managed && st.Installed != "" && (st.RestartRequired || st.RestartFailed || restarting)
	canForce := runtimeAction && s.CanRestartHelpers && !st.Busy && st.ForceTargetPID > 0 && (st.RestartFailed || st.BusyRefused)
	if !canForce || s.ConfirmForcePID != st.ForceTargetPID {
		s.ConfirmForcePID = 0
	}
	webUpdate := managed && (st.Installed == "" || st.UpdateAvailable())
	desktopPrimary := !runtimeAction && !webUpdate && !st.Busy
	uikit.SectionGroup(c, "", "", p, func() {
		desktop := st.DesktopVersion
		if desktop == "" {
			desktop = "Development build"
		}
		label, check := "Check for updates…", cb.OnCheckAppUpdates
		if s.DesktopRelease != "" {
			desktop += " → " + s.DesktopRelease
			label = "Update GOrca…"
			if s.DesktopReady {
				label, check = "Restart GOrca", cb.OnRestartApp
			}
		}
		updateRow(c, p, icons.Desktop, "GOrca desktop", desktop, func() {
			variant := uikit.BtnDefault
			if desktopPrimary && check != nil {
				variant = uikit.BtnPrimary
			}
			// A change of intent must not inherit the previous button's
			// press or animate its old background under the new foreground.
			disabled := check == nil || (s.DesktopReady && st.Busy)
			key := struct {
				label   string
				variant uikit.ButtonVariant
			}{label, variant}
			if uikit.Button(c.Key(key), label, p, uikit.ButtonProps{Variant: variant, Disabled: disabled}).Clicked() && !disabled {
				check()
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		core, status, tone := "Updates with GOrca desktop", "Offline", uikit.ToneNeutral
		if rt.Connected || st.CorePID > 0 || rt.PID > 0 {
			status, tone = "Running", uikit.ToneSuccess
		}
		if st.CoreVersion != "" {
			core = "Build " + st.CoreVersion
		}
		if runtimeAction {
			switch {
			case restarting:
				core = "Reconnecting terminal sessions…"
			case st.RestartFailed:
				core = "Runtime update failed"
			case st.BusyRefused:
				core = "Waiting for a safe restart"
			default:
				core = "Restart required"
			}
		}
		updateRow(c, p, icons.Server, "Orcad core", core, func() {
			switch {
			case !runtimeAction:
				uikit.StatusBadge(c, status, tone, p)
			case !s.CanRestartHelpers:
				uikit.StatusBadge(c, "Manual restart", uikit.ToneWarning, p)
			case s.ConfirmForcePID == 0:
				label := "Restart Orcad"
				switch {
				case restarting && st.Operation == "force-restart":
					label = "Force restarting…"
				case restarting:
					label = "Restarting…"
				case st.RestartFailed || st.BusyRefused:
					label = "Retry restart"
				}
				s.helperButton(c, p, cb, label, "restart", true, restarting)
			}
		})
		if runtimeAction && !restarting {
			runtimeRecovery(c, s, p, cb, canForce)
		}
		theme.HDivider(c, p.BorderSubtle)

		web, label, action := st.Installed, "Check Web Shell", "check"
		switch {
		case !managed:
			web = "Managed externally"
		case st.Busy && !restarting:
			switch st.Operation {
			case "":
				label = "Preparing…"
			case "check":
				label = "Checking…"
			case "download":
				label = "Downloading…"
			case "repair":
				label = "Repairing…"
			default:
				label = "Installing…"
			}
			if web == "" {
				web = "For mobile and browser access"
			}
		case st.Installed == "":
			web, label, action = "Not installed", "Install Web Shell", "install"
		case runtimeAction:
			web += " · Installed"
		case st.UpdateAvailable():
			web += " → " + st.Available
			label, action = "Update Web Shell", "install"
		case st.Available != "" && st.Error == "":
			web += " · Up to date"
		}
		updateRow(c, p, icons.Globe, "Orca Web Shell", web, func() {
			if managed && !runtimeAction {
				s.helperButton(c, p, cb, label, action, webUpdate, st.Busy)
			} else if runtimeAction && st.HelpersOutdated {
				uikit.StatusBadge(c, "Pending restart", uikit.ToneWarning, p)
			}
		})
		if managed && !runtimeAction && !st.Busy && st.Error != "" {
			uikit.Alert(c, "Web Shell update failed", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: st.Error, Flush: true})
		}
	})

	updateDetails(c, s, rt, p, cb, managed && !runtimeAction && !webUpdate)
}

func (s *State) helperButton(c *ui.Context, p theme.Palette, cb Callbacks, label, action string, primary, loading bool) {
	variant := uikit.BtnDefault
	if primary && !s.Helpers.Busy {
		variant = uikit.BtnPrimary
	}
	b := uikit.Button(c.Key(label), label, p, uikit.ButtonProps{Variant: variant, Disabled: s.Helpers.Busy, Loading: loading})
	if s.focusHelperAction && !s.Helpers.Busy {
		b.Focus()
		s.focusHelperAction = false
	}
	if b.Clicked() && !s.Helpers.Busy {
		cb.OnHelperAction(action)
	}
}

func runtimeRecovery(c *ui.Context, s *State, p theme.Palette, cb Callbacks, canForce bool) {
	st := s.Helpers
	ui.Column(c).FillWidth().Padding(theme.Space3, theme.Space4).Gap(theme.Space2).Background(p.FillQuaternary).Children(func() {
		if s.ConfirmForcePID != 0 {
			ui.Text(c, fmt.Sprintf("Force restart Orcad (PID %d)?", s.ConfirmForcePID)).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			ui.Text(c, "This interrupts active agent turns. Terminal sessions stay open.").TextColor(p.TextSecondary).Wrap()
			cancel := func() {
				s.ConfirmForcePID = 0
				c.Invalidate()
			}
			c.OnWindowShortcut(0, ui.KeyEscape, cancel)
			// Keep the destructive target away from the disclosure's click
			// position, even when the error above it was a single line.
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
				if uikit.Button(c.Key("confirm-force"), "Force restart", p, uikit.ButtonProps{Variant: uikit.BtnDanger}).Clicked() {
					cancel()
					cb.OnHelperAction("force-restart")
				}
				b := uikit.Button(c.Key("cancel-force"), "Cancel", p, uikit.ButtonProps{})
				if s.focusHelperAction {
					b.Focus()
					s.focusHelperAction = false
				}
				if b.Clicked() {
					cancel()
				}
			})
			return
		}
		ui.Row(c).FillWidth().Gap(theme.Space3).AlignItems(ui.Center).Children(func() {
			icon, color := icons.Refresh, p.TextSecondary
			detail := "Restart Orcad to apply the update. Paired machines are not affected."
			switch {
			case !s.CanRestartHelpers:
				detail = "Restart local Orcad manually to apply the update."
			case st.BusyRefused:
				icon, color = icons.Clock, p.Warning
				detail = "GOrca will retry automatically when agents, approvals and terminals are ready."
			case st.RestartFailed:
				detail = "Retry to reconnect your terminals."
			}
			if st.Error != "" || st.RestartFailed {
				icon, color = icons.TriangleAlert, p.Danger
			}
			ui.Icon(c, icon).Size(theme.FontLG, theme.FontLG).TextColor(color).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(theme.Space1).Children(func() {
				if st.Error != "" {
					ui.Text(c, st.Error).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
				}
				if st.Error == "" || !s.CanRestartHelpers {
					ui.Text(c, detail).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap().Pretty()
				}
			})
			if canForce && uikit.Button(c.Key("force-restart"), "Force restart…", p, uikit.ButtonProps{Variant: uikit.BtnDefault}).Shrink(0).Clicked() {
				s.ConfirmForcePID, s.focusHelperAction = st.ForceTargetPID, true
				c.Invalidate()
			}
		})
	})
}

func updateDetails(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks, canRepair bool) {
	st := s.Helpers
	chevron := icons.ChevronRight
	if s.helperDetails {
		chevron = icons.ChevronDown
	}
	ui.Column(c).FillWidth().Gap(theme.Space2).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			button := uikit.Button(c.Key("helper-details"), "Version details", p, uikit.ButtonProps{Icon: chevron, Variant: uikit.BtnGhost}).Expanded(s.helperDetails)
			if s.focusHelperAction && s.ConfirmForcePID == 0 {
				button.Focus()
				s.focusHelperAction = false
			}
			if button.Clicked() || (s.helperDetails && button.Shortcut(0, ui.KeyEscape)) {
				s.helperDetails = !s.helperDetails
				button.Focus()
				c.Invalidate()
			}
			if cb.OnCopyText != nil && uikit.Button(c.Key("copy-version-info"), "Copy version info", p, uikit.ButtonProps{Icon: icons.Copy, Variant: uikit.BtnGhost}).Clicked() {
				cb.OnCopyText("version info", formatVersionSummary(st, rt))
			}
		})
		if s.helperDetails {
			uikit.SectionGroup(c, "", "", p, func() {
				ui.Column(c).FillWidth().Padding(theme.Space3, theme.Space4).Children(func() {
					ui.Text(c, formatVersionSummary(st, rt)).FontSize(theme.FontSM).FontFeatures("tnum").TextColor(p.TextSecondary).Wrap()
					if st.UpdateAvailable() {
						ui.Text(c, "Latest Web Shell release: "+st.Available).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
					}
				})
				if canRepair {
					theme.HDivider(c, p.BorderSubtle)
					uikit.SettingRow(c, "Reinstall Web Shell", "Use this if browser access stops working.", nil, p, func() {
						if uikit.Button(c.Key("repair-web-shell"), "Repair Web Shell", p, uikit.ButtonProps{Disabled: st.Busy}).Clicked() && !st.Busy {
							cb.OnHelperAction("install")
						}
					})
				}
			})
		}
	})
}
