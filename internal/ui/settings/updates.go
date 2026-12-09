package settings

import (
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

func updatesPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Helpers
	managed := st.Managed && cb.OnHelperAction != nil
	title, detail := "Helper release not checked", "Terminal host, file watcher, and mobile web client."
	label, action := "Check for helper updates", "check"
	urgent := false
	switch {
	case !managed:
		title, detail, action = "Managed externally", "This configuration does not manage local runtime helpers.", ""
	case st.RestartRequired:
		title, label, action = "Restart required", "Restart local runtime to apply", "restart"
		detail = "Finish active agent turns first. Verified terminal sessions reconnect after the restart."
		if !s.CanRestartHelpers {
			detail, action = "Restart local Orcad manually to apply the update.", ""
		}
		urgent = action != ""
	case st.Installed == "":
		title, label, action, urgent = "Helpers not installed", "Install helpers", "install", true
	case helperUpdateAvailable(st):
		title, label, action, urgent = "Helper update available", "Download helper update", "install", true
		detail = "Download " + st.Available + ". If the runtime is running, apply it separately after downloading."
	case st.Available != "":
		title = "Up to date"
	}
	if managed && st.Busy {
		switch st.Operation {
		case "check":
			label = "Checking for helper updates…"
		case "download":
			label = "Downloading helper update…"
		case "repair":
			label = "Repairing helpers…"
		case "restart":
			label = "Restarting local runtime…"
		case "force-restart":
			label = "Force restarting local runtime…"
		default:
			label = "Installing helpers…"
		}
		urgent = false
	}
	variant := uikit.BtnDefault
	if urgent {
		variant = uikit.BtnPrimary
	}
	uikit.SectionGroup(c, "Runtime Helpers", "", p, func() {
		ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
			ui.Text(c, title).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			ui.Text(c, detail).TextColor(p.TextSecondary).Wrap()
			if st.Error != "" {
				uikit.Alert(c, "Runtime helper action failed", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: st.Error})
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
			// A guarded restart can stay refused while Orcad is never idle. Offer
			// to stop it regardless once that has happened, so the update can
			// still be applied without quitting anything by hand.
			if action == "restart" && st.Error != "" && !st.Busy {
				ui.Text(c, "Force restart stops Orcad even while it is busy. Terminal sessions stay open and reconnect; a running agent turn is interrupted.").TextColor(p.TextSecondary).Wrap()
				if uikit.Button(c.Key("helper-force-restart"), "Force restart local runtime", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Block: true}).Clicked() {
					cb.OnHelperAction("force-restart")
				}
			}
		})
	})
	uikit.SectionGroup(c, "GOrca desktop", "", p, func() {
		ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
			ui.Text(c, "Update the desktop app separately. Local terminals and agents keep running.").TextColor(p.TextSecondary).Wrap()
			variant := uikit.BtnPrimary
			if urgent {
				variant = uikit.BtnDefault
			}
			if uikit.Button(c, "Check for desktop updates…", p, uikit.ButtonProps{Variant: variant, Block: true, Disabled: cb.OnCheckAppUpdates == nil}).Clicked() && cb.OnCheckAppUpdates != nil {
				cb.OnCheckAppUpdates()
			}
		})
	})

	if managed && st.Installed != "" {
		uikit.SectionGroup(c, "", "", p, func() {
			ui.Column(c).FillWidth().Padding(theme.Space3).Gap(theme.Space2).Children(func() {
				label := "Show runtime helper details"
				if s.helperDetails {
					label = "Hide runtime helper details"
				}
				button := uikit.Button(c.Key("helper-details"), label, p, uikit.ButtonProps{Block: true})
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
				if !st.RestartRequired && !helperUpdateAvailable(st) {
					ui.Text(c, "Repair downloads the latest available helper release again.").TextColor(p.TextSecondary).Wrap()
					if uikit.Button(c, "Repair helpers", p, uikit.ButtonProps{Block: true, Disabled: st.Busy}).Clicked() && !st.Busy {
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
