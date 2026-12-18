package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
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

func updatesPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Helpers
	managed := st.Managed && cb.OnHelperAction != nil
	title, detail := "Up to date", "Local runtime and desktop components are in sync."
	label, action := "Check for Web Shell updates", "check"
	urgent := false

	switch {
	case !managed:
		title, detail, action = "Managed externally", "This configuration does not manage the local Orca Web Shell.", ""
	case st.Installed == "":
		title, label, action, urgent = "Web Shell not installed", "Install Web Shell", "install", true
		detail = "Install the Orca Web Shell bundle for mobile and remote web access."
	case st.RestartFailed && !st.RestartRequired:
		title, detail, label, action = "Runtime update failed", "Retry the update to reconnect to local Orcad.", "Retry local runtime update", "restart"
		if !s.CanRestartHelpers {
			detail, action = "Restart local Orcad manually to apply the update.", ""
		}
	case st.RestartRequired && st.CoreOutdated && !st.HelpersOutdated:
		title, label, action = "Orcad restart required", "Restart local runtime to apply", "restart"
		detail = "A newer Orcad build is ready. Active terminal sessions stay open and reconnect."
		if !s.CanRestartHelpers {
			detail, action = "Restart local Orcad manually to apply the update.", ""
		}
		urgent = action != ""
	case st.RestartRequired:
		title, label, action = "Restart required", "Restart local runtime to apply", "restart"
		detail = "Finish active agent turns first. Verified terminal sessions reconnect after the restart."
		if !s.CanRestartHelpers {
			detail, action = "Restart local Orcad manually to apply the update.", ""
		}
		urgent = action != ""
	case helperUpdateAvailable(st):
		title, label, action, urgent = "Web Shell update available", "Download Web Shell update", "install", true
		detail = "Download " + st.Available + " and apply automatically when Orcad is idle."
	case st.Available == "":
		title, detail = "Web Shell release not checked", "Static mobile and browser web client served by local Orcad."
	}

	if managed && st.Busy {
		switch st.Operation {
		case "check":
			label = "Checking for Web Shell updates…"
		case "download":
			label = "Downloading Web Shell update…"
		case "repair":
			label = "Repairing Web Shell…"
		case "restart", "auto-restart":
			label = "Restarting local runtime…"
		case "force-restart":
			label = "Force restarting local runtime…"
		default:
			label = "Installing Web Shell…"
		}
		urgent = false
	}

	// 1. Compact System Status overview card: Desktop + Orcad Core + Orca Web Shell.
	statusRow := func(name, detail, badge string, tone uikit.Tone) {
		ui.Row(c).FillWidth().Padding(theme.Space2, theme.Space3).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(theme.Space2).Children(func() {
				ui.Text(c, name).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Shrink(0)
				ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextSecondary).SingleLine().MinWidth(0)
			})
			uikit.StatusBadge(c, badge, tone, p).Shrink(0)
		})
	}
	uikit.SectionGroup(c, "System Status", "", p, func() {
		desktopVer := st.DesktopVersion
		if desktopVer == "" {
			desktopVer = "Development build"
		}
		statusRow("GOrca desktop", desktopVer, "Installed", uikit.ToneSuccess)
		theme.HDivider(c, p.BorderSubtle)

		pid := st.CorePID
		if pid == 0 {
			pid = rt.PID
		}
		coreDetail := "Not running"
		coreBadge, coreTone := "Offline", uikit.ToneNeutral
		if pid > 0 {
			if st.CoreVersion != "" {
				coreDetail = fmt.Sprintf("Build %s · PID %d", st.CoreVersion, pid)
			} else {
				coreDetail = fmt.Sprintf("PID %d", pid)
			}
			if st.CoreOutdated {
				coreBadge, coreTone = "Update pending", uikit.ToneWarning
			} else {
				coreBadge, coreTone = "Synced", uikit.ToneSuccess
			}
		}
		statusRow("Orcad core", coreDetail, coreBadge, coreTone)

		if managed {
			theme.HDivider(c, p.BorderSubtle)
			helperDetail := "Not installed"
			helperBadge, helperTone := "Missing", uikit.ToneWarning
			switch {
			case st.Installed == "":
			case helperUpdateAvailable(st):
				helperDetail = st.Installed + " → " + st.Available
				helperBadge, helperTone = "Update available", uikit.ToneWarning
			case st.HelpersOutdated:
				helperDetail = st.Installed
				helperBadge, helperTone = "Restart pending", uikit.ToneWarning
			default:
				helperDetail = st.Installed
				helperBadge, helperTone = "Synced", uikit.ToneSuccess
			}
			statusRow("Orca Web Shell", helperDetail, helperBadge, helperTone)
		}
	})

	// 2. Primary Orca Web Shell / Core Update Action card.
	variant := uikit.BtnDefault
	if urgent {
		variant = uikit.BtnPrimary
	}
	section := "Orca Web Shell"
	if st.Installed != "" && (st.RestartRequired || st.RestartFailed || action == "restart") {
		section = "Local runtime"
	}
	uikit.SectionGroup(c, section, "", p, func() {
		ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
			ui.Text(c, title).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			ui.Text(c, detail).TextColor(p.TextSecondary).Wrap()
			if st.BusyRefused && !st.Busy {
				uikit.Alert(c, "Waiting for a safe restart", p, uikit.AlertProps{
					Tone:        uikit.ToneWarning,
					Description: "GOrca will retry automatically. Finish active agent turns and pending approvals, and keep terminals connected.",
				})
			} else if st.Error != "" {
				uikit.Alert(c, "Local update failed", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: st.Error})
			}
			if st.Busy || action != "" {
				button := uikit.Button(c.Key("helper-next"), label, p, uikit.ButtonProps{Variant: variant, Block: true, Disabled: st.Busy, Loading: st.Busy})
				if s.focusHelperAction && !st.Busy {
					button.Focus()
					s.focusHelperAction = false
				}
				if button.Clicked() && action != "" && !st.Busy {
					cb.OnHelperAction(action)
				}
			}
			if managed && st.Installed != "" && s.CanRestartHelpers && st.ForceTargetPID > 0 && !st.Busy {
				ui.Text(c, fmt.Sprintf("Force restart stops local Orcad (PID %d) and can interrupt running agent turns. Terminal workers stay open.", st.ForceTargetPID)).TextColor(p.TextSecondary).Wrap()
				if uikit.Button(c.Key("helper-force-restart"), "Force restart local runtime", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Block: true}).Clicked() {
					cb.OnHelperAction("force-restart")
				}
			}
		})
	})

	// 3. Desktop App Update card.
	uikit.SectionGroup(c, "Desktop App", "", p, func() {
		ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
			ui.Text(c, "Update the desktop app separately. Local terminals and agents keep running; Orcad upgrades automatically when idle.").TextColor(p.TextSecondary).Wrap()
			desktopVariant := uikit.BtnPrimary
			if urgent {
				desktopVariant = uikit.BtnDefault
			}
			if uikit.Button(c, "Check for desktop updates…", p, uikit.ButtonProps{Variant: desktopVariant, Block: true, Disabled: cb.OnCheckAppUpdates == nil}).Clicked() && cb.OnCheckAppUpdates != nil {
				cb.OnCheckAppUpdates()
			}
		})
	})

	// 4. Recovery & Diagnostics collapsible section.
	if managed && st.Installed != "" {
		uikit.SectionGroup(c, "", "", p, func() {
			ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
				detailsLabel := "Show Web Shell details"
				if s.helperDetails {
					detailsLabel = "Hide Web Shell details"
				}
				button := uikit.Button(c.Key("helper-details"), detailsLabel, p, uikit.ButtonProps{Block: true})
				if s.focusHelperAction && (st.Busy || action == "") {
					button.Focus()
					s.focusHelperAction = false
				}
				if button.Clicked() || (s.helperDetails && button.Shortcut(0, ui.KeyEscape)) {
					s.helperDetails = !s.helperDetails
					button.Focus()
					c.Invalidate()
				}
				if !s.helperDetails {
					return
				}
				ui.Text(c, "Installed on disk: "+st.Installed).TextColor(p.TextSecondary).Wrap()
				if st.Available != "" {
					ui.Text(c, "Latest checked release: "+st.Available).TextColor(p.TextSecondary).Wrap()
				}
				if cb.OnCopyText != nil {
					if uikit.Button(c.Key("copy-version-info"), "Copy version info", p, uikit.ButtonProps{Block: true}).Clicked() {
						cb.OnCopyText("version info", formatVersionSummary(st, rt))
					}
				}
				if !st.RestartRequired && !helperUpdateAvailable(st) {
					ui.Text(c, "Repair downloads the latest available Orca Web Shell release again.").TextColor(p.TextSecondary).Wrap()
					if uikit.Button(c, "Repair Web Shell", p, uikit.ButtonProps{Block: true, Disabled: st.Busy}).Clicked() && !st.Busy {
						cb.OnHelperAction("install")
					}
				}
			})
		})
	}
	if s.focusHelperAction && (!managed || st.Installed == "") {
		s.focusHelperAction = false
	}
}
