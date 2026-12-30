package settings

import (
	"fmt"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) appearancePage() {
	s, p := v.s, v.p
	uikit.SectionGroup("Theme", "", p, func() {
		uikit.SettingRow("Color mode", "Apply a theme now or follow your system.", nil, p, v.appearancePicker)
	})

	uikit.SectionGroup("Navigation", "", p, func() {
		uikit.SettingRow("Show left app rail", "Display the 40px navigation rail for switching between Workspaces and Automations.", nil, p, func() {
			show, changed := choice(v, func() bool { return s.ShowAppRail }, func(on bool) {
				s.ShowAppRail = on
				if v.cb.OnChangeShowAppRail != nil {
					v.cb.OnChangeShowAppRail(on)
				}
			})
			uikit.Switch(show, p, uikit.SwitchProps{Label: "Show left app rail", ShowState: true, OnChange: changed})
		})
	})

	uikit.SectionGroup("Typography", "", p, func() {
		uikit.SettingRow("Terminal & editor font size", "Also applies to diff views.", nil, p, func() {
			size := follow(v, func() int { return s.FontSize })
			change := func(next func() int) func() {
				return v.do(func() {
					n := next()
					if v.cb.OnChangeFontSize != nil {
						v.cb.OnChangeFontSize(n)
					}
					s.FontSize = n
				})
			}
			uikit.Stepper(func() string { return fmt.Sprintf("%d pt", size()) }, p, uikit.StepperProps{
				DecLabel: "Decrease font size",
				IncLabel: "Increase font size",
				CanDec:   func() bool { return size() > 10 },
				CanInc:   func() bool { return size() < 24 },
				OnDec:    change(func() int { return max(10, s.FontSize-1) }),
				OnInc:    change(func() int { return min(24, s.FontSize+1) }),
			})
			ui.Show(func() bool { return size() != theme.DefaultCodeFontSize }, func() {
				uikit.Button("Reset", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
					OnClick(change(func() int { return theme.DefaultCodeFontSize }))
			})
		})
	})
}

func (v *view) appearancePicker() {
	modes := []theme.Mode{theme.ModeSystem, theme.ModeLight, theme.ModeDark}
	chosen, changed := choice(v, func() int { return max(0, slices.Index(modes, v.s.ThemeMode)) }, func(i int) {
		if v.cb.OnChangeTheme != nil {
			v.cb.OnChangeTheme(modes[i])
		}
	})
	uikit.Segmented(chosen, []string{"System", "Light", "Dark"}, v.p, uikit.SegmentedProps{OnChange: changed})
}

func (v *view) keyboardPage() {
	p := v.p
	uikit.SectionGroup("Bot items", "Select a shortcut and press new keys. Escape always returns to the list.", p, func() {
		keys := v.s.BotItemKeys
		titles := [...]string{bots.ItemBack: "Back to items", bots.ItemPrevious: "Previous item", bots.ItemNext: "Next item"}
		var fields [len(titles)]*ui.Signal[ui.KeyShortcut]
		save := func() {
			v.s.BotItemKeys = keys
			if v.cb.OnBotItemKeys != nil {
				v.cb.OnBotItemKeys(keys)
			}
		}
		for action, title := range titles {
			if action > 0 {
				theme.HDivider(p.BorderSubtle)
			}
			value := ui.NewSignal(keys[action])
			fields[action] = value
			uikit.SettingRow(title, "", nil, p, func() {
				ui.ShortcutRecorder(value).Label(title + " shortcut").Validate(func(k ui.KeyShortcut) error {
					if v.cb.WorkspaceShortcut != nil && v.cb.WorkspaceShortcut(k) {
						return fmt.Errorf("Already used by the workspace")
					}
					for other, chord := range keys {
						if other != action && chord == k {
							return fmt.Errorf("Used by %s", titles[other])
						}
					}
					return nil
				}).OnChange(func() {
					keys[action] = value.Peek()
					save()
				})
			})
		}
		uikit.Button("Reset bot shortcuts", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
			keys = bots.DefaultItemKeys()
			for i, field := range fields {
				field.Set(keys[i])
			}
			save()
		})
	})
	type shortcut struct {
		title string
		keys  []string
	}
	for _, group := range []struct {
		title string
		items []shortcut
	}{
		{"App", []shortcut{
			{"Command palette", []string{"mod+k", "mod+shift+p"}},
			{"Open Settings", []string{"mod+comma"}},
		}},
		{"Workspace & files", []shortcut{
			{"Open project folder", []string{"mod+o"}},
			{"Quick open file", []string{"mod+p"}},
			{"Search in workspace", []string{"mod+shift+f"}},
			{"Save active file", []string{"mod+s"}},
			{"Toggle sidebar", []string{"mod+b", "mod+backslash"}},
		}},
		{"Terminal & panes", []shortcut{
			{"New terminal tab", []string{"mod+t"}},
			{"Close active tab", []string{"mod+w"}},
			{"Split pane right / down", []string{"mod+d", "mod+shift+d"}},
			{"Toggle pane zoom", []string{"mod+shift+enter"}},
			{"Find in terminal", []string{"mod+f"}},
		}},
	} {
		uikit.SectionGroup(group.title, "", p, func() {
			for i, item := range group.items {
				if i > 0 {
					theme.HDivider(p.BorderSubtle)
				}
				uikit.SettingRow(item.title, "", nil, p, func() {
					for j, key := range item.keys {
						if j > 0 {
							ui.Text("or").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary))
						}
						uikit.Hotkey(key, false, p)
					}
				})
			}
		})
	}
}
