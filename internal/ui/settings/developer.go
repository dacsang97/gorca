package settings

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// DebugSkillPrompt is how a user asks an agent to use the gorca-debug skill.
const DebugSkillPrompt = "Use the gorca-debug skill to find out why …"

func (v *view) configureDeveloper(patch orcarpc.DeveloperPatch) {
	if v.cb.OnConfigureDeveloper != nil {
		v.cb.OnConfigureDeveloper(patch)
	}
}

func (v *view) developerPage() {
	s, p := v.s, v.p
	st, known := status(v, func() *orcarpc.DeveloperStatus { return s.Developer })
	busy := follow(v, func() bool { return s.DeveloperBusy })
	uikit.SectionGroup("Developer", "", p, func() {
		ui.Show(known, func() {
			uikit.SettingRow("Developer Mode", "Expose settings for development and debugging.", nil, p, func() {
				on, changed := choice(v, func() bool { return st.Get().DeveloperMode }, func(on bool) {
					v.configureDeveloper(orcarpc.DeveloperPatch{DeveloperMode: &on})
				})
				uikit.Switch(on, p, uikit.SwitchProps{Label: "Toggle Developer Mode", Disabled: busy, OnChange: changed})
			})
		}, func() {
			uikit.SettingRow("Developer Mode", func() string {
				if v.connected() {
					return "Developer Mode is not available from this runtime. Update GOrca's runtime helpers."
				}
				return "Connect to the local runtime to manage Developer Mode."
			}, nil, p, nil)
		})
	})
	ui.Show(func() bool { return st.Get().DeveloperMode }, func() {
		v.debugSkill(st, busy)
		uikit.SectionGroup("Remote Debugging", "", p, func() {
			uikit.SettingRow("Paired desktops can debug this computer",
				"While Developer Mode is on, GOrca desktops paired with this computer can read its logs and runtime state with gorca debug --environment. Phones cannot. Turn Developer Mode off to stop it.",
				nil, p, nil)
		})
		v.developerLogs(st)
	})
}

func (v *view) debugSkill(st *ui.Memo[orcarpc.DeveloperStatus], busy func() bool) {
	p := v.p
	skill := rx.DeriveDeep(func() (out orcaskills.Status) {
		if installed := st.Get().DebugSkill; installed != nil {
			out = *installed
		}
		return out
	})
	install := func(on bool) { v.configureDeveloper(orcarpc.DeveloperPatch{DebugSkillInstalled: &on}) }
	uikit.SectionGroup("Debug Skill", "", p, func() {
		uikit.SettingRow("gorca-debug skill", func() string {
			build := "production"
			if st.Get().Build == "development" {
				build = "ns dev"
			}
			return "Installs the gorca-debug skill so coding agents read GOrca's logs and runtime state with gorca debug, on this computer (" +
				build + " or the other build) or on a paired remote server whose Developer Mode is on. Read-only."
		}, nil, p, func() {
			ui.Show(busy, func() { uikit.Spinner(14, p.TextMuted) })
			ui.Show(func() bool { return skill.Get().Installed && !skill.Get().Current }, func() {
				uikit.Button("Update", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: busy, Label: "Update debug skill"}).
					OnClick(func() { install(true) })
			})
			on, changed := choice(v, func() bool { return skill.Get().Installed }, install)
			uikit.Switch(on, p, uikit.SwitchProps{Label: "Install debug skill", Disabled: busy, OnChange: changed})
		})
		folders := rx.DeriveDeep(func() []string {
			var out []string
			for _, root := range skill.Get().Roots {
				if root.Installed {
					out = append(out, root.Path)
				}
			}
			return out
		})
		ui.For(folders, func(path string) string { return path }, func(path string) {
			theme.HDivider(p.Border)
			uikit.SettingRow("Installed", path, nil, p, nil)
		})
		theme.HDivider(p.Border)
		uikit.SettingRow("Ask an agent", DebugSkillPrompt, nil, p, func() {
			uikit.Button("", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy debug prompt", Tooltip: "Copy prompt",
			}).OnClick(func() { v.copyText("debug prompt", DebugSkillPrompt) })
		})
	})
}

func (v *view) developerLogs(st *ui.Memo[orcarpc.DeveloperStatus]) {
	p := v.p
	logs := rx.DeriveDeep(func() []orcarpc.DeveloperLogFile { return slices.Clone(st.Get().Logs) })
	uikit.SectionGroup("Logs", "", p, func() {
		ui.Show(func() bool { return len(logs.Get()) == 0 }, func() {
			uikit.SettingRow("No logs yet", "Orcad and the desktop app write their logs in this profile.", nil, p, nil)
		})
		eachRow(logs, func(f orcarpc.DeveloperLogFile) string { return f.Name }, p.Border, false, func(file func() orcarpc.DeveloperLogFile) {
			name := ui.Untrack(file).Name
			settingRow(p, func() string { return name + " · " + formatLogSize(file().Size) }, func() string { return file().Path }, func() {
				uikit.Button("", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy " + name + " log path", Tooltip: "Copy path",
				}).OnClick(func() { v.copyText(name+" log path", ui.Untrack(file).Path) })
			})
		})
	})
}

func formatLogSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return strconv.FormatInt(n, 10) + " B"
}
