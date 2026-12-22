package settings

import (
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (v *view) experimentalPage() {
	s, p := v.s, v.p
	uikit.SectionGroup("Sidebar", "", p, func() {
		uikit.SettingRow("Threads", "Browse agent conversations across workspaces and reopen chats from session history.", nil, p, func() {
			on, changed := choice(v, func() bool { return s.ExperimentalThreads }, func(on bool) {
				s.ExperimentalThreads = on
				if v.cb.OnChangeExperimentalThreads != nil {
					v.cb.OnChangeExperimentalThreads(on)
				}
			})
			uikit.Switch(on, p, uikit.SwitchProps{Label: "Show Threads in the sidebar", ShowState: true, OnChange: changed})
		})
	})

	supported := orcad.ProgramResumeSupported()
	profile := ui.NewMemo(func() string { return v.rt.Get().UserDataDir })
	// The setting is a file: it is read as the page opens and after a change.
	saves := ui.NewSignal(0)
	enabled := ui.NewMemo(func() bool { saves.Get(); return orcad.ProgramResumeEnabled(profile.Get()) })
	unavailable := func() bool { return !supported || !v.connected() || profile.Get() == "" }
	saveError := follow(v, func() string { return s.ProgramResumeError })
	summary := "Let trusted local programs restart in their saved panes if the terminal host is lost. Applies to new terminals."
	if !supported {
		summary = "Available only on macOS and Linux without elevated privileges."
	}
	uikit.SectionGroup("Terminal", "", p, func() {
		uikit.SettingRow("Program Resume (OSC 7577)", summary, nil, p, func() {
			ui.Show(enabled, func() { uikit.StatusBadge("Enabled", uikit.ToneSuccess, p) })
			uikit.Button(func() string {
				if enabled.Get() {
					return "Disable"
				}
				return "Enable"
			}, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: unavailable}).OnClick(v.do(func() {
				s.ProgramResumeError = ""
				if err := orcad.SetProgramResumeEnabled(profile.Peek(), !enabled.Peek()); err != nil {
					s.ProgramResumeError = err.Error()
				}
				saves.Set(saves.Peek() + 1)
			}))
		})
		ui.Show(func() bool { return saveError() != "" }, func() {
			uikit.Alert("Could not save Program Resume", p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: saveError})
		})
	})
}
