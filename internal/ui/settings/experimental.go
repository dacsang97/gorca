package settings

import (
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func experimentalPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, changeThreads func(bool)) {
	uikit.SectionGroup(c, "Sidebar", "", p, func() {
		uikit.SettingRow(c, "Threads", "Browse agent conversations across workspaces and reopen chats from session history.", nil, p, func() {
			if uikit.Switch(c, &s.ExperimentalThreads, p, uikit.SwitchProps{Label: "Show Threads in the sidebar", ShowState: true}) && changeThreads != nil {
				changeThreads(s.ExperimentalThreads)
			}
		})
	})
	enabled := orcad.ProgramResumeEnabled(rt.UserDataDir)
	available := orcad.ProgramResumeSupported() && rt.Connected && rt.UserDataDir != ""
	summary := "Let trusted local programs restart in their saved panes if the terminal host is lost. Applies to new terminals."
	if !orcad.ProgramResumeSupported() {
		summary = "Available only on macOS and Linux without elevated privileges."
	}
	uikit.SectionGroup(c, "Terminal", "", p, func() {
		uikit.SettingRow(c, "Program Resume (OSC 7577)", summary, nil, p, func() {
			label := "Enable"
			if enabled {
				label = "Disable"
				uikit.StatusBadge(c, "Enabled", uikit.ToneSuccess, p)
			}
			if uikit.Button(c, label, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: !available}).Clicked() && available {
				s.ProgramResumeError = ""
				if err := orcad.SetProgramResumeEnabled(rt.UserDataDir, !enabled); err != nil {
					s.ProgramResumeError = err.Error()
				}
				c.Invalidate()
			}
		})
		if s.ProgramResumeError != "" {
			uikit.Alert(c, "Could not save Program Resume", p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: s.ProgramResumeError})
		}
	})
}
