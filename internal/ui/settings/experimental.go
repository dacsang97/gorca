package settings

import (
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (v *view) experimentalPage() {
	s, p := v.s, v.p
	uikit.SectionGroup("Navigation", "", p, func() {
		uikit.SettingRow("Unified sidebar", "Threads and workspaces share one sidebar list, and New opens a start page instead of the create dialog. Replaces the Threads section. Thread history stays on this computer.", nil, p, func() {
			unified, changed := choice(v, func() bool { return !s.LegacySidebar }, func(on bool) {
				s.LegacySidebar = !on
				if v.cb.OnUnifiedSidebar != nil {
					v.cb.OnUnifiedSidebar(on)
				}
			})
			uikit.Switch(unified, p, uikit.SwitchProps{Label: "Unified sidebar", ShowState: true, OnChange: changed})
		})
		if v.cb.ChatStart != nil && v.cb.OnChatStart != nil {
			ui.Show(follow(v, func() bool { return !s.LegacySidebar }), func() {
				uikit.SettingRow("New chats start in", "Last workspace opens where you were. New workspace always starts with its own copy.", nil, p, func() {
					selected, change := choice(v, v.cb.ChatStart, v.cb.OnChatStart)
					options := []uikit.Option[string]{{Value: "last", Label: "Last workspace"}, {Value: "new", Label: "New workspace"}}
					uikit.Select(selected, func() []uikit.Option[string] { return options }, p, uikit.SelectProps[string]{Label: "New chats start in", Size: theme.SizeSM, OnChange: change})
				})
			})
		}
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
