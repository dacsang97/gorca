package settings

import (
	"fmt"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// DebugSkillPrompt is how a user asks an agent to use the gorca-debug skill.
const DebugSkillPrompt = "Use the gorca-debug skill to find out why …"

func developerPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Developer
	configure := func(patch orcarpc.DeveloperPatch) {
		if cb.OnConfigureDeveloper != nil {
			cb.OnConfigureDeveloper(patch)
		}
	}
	copyText := func(what, text string) {
		if cb.OnCopyText != nil && text != "" {
			cb.OnCopyText(what, text)
		}
	}
	disabled := s.DeveloperBusy || st == nil
	uikit.SectionGroup(c, "Developer", "", p, func() {
		if st == nil {
			detail := "Connect to the local runtime to manage Developer Mode."
			if rt.Connected {
				detail = "Developer Mode is not available from this runtime. Update GOrca's runtime helpers."
			}
			uikit.SettingRow(c, "Developer Mode", detail, nil, p, nil)
			return
		}
		uikit.SettingRow(c, "Developer Mode", "Expose settings for development and debugging.", nil, p, func() {
			on := st.DeveloperMode
			if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Toggle Developer Mode", Disabled: disabled}) && !disabled {
				configure(orcarpc.DeveloperPatch{DeveloperMode: &on})
			}
		})
	})
	if st == nil || !st.DeveloperMode {
		return
	}

	uikit.SectionGroup(c, "Debug Skill", "", p, func() {
		buildLabel := "production"
		if st.Build == "development" {
			buildLabel = "ns dev"
		}
		skill := st.DebugSkill
		installed := skill != nil && skill.Installed
		detail := "Installs the gorca-debug skill so coding agents read GOrca's logs and runtime state with gorca debug, on this computer (" +
			buildLabel + " or the other build) or on a paired remote server whose Developer Mode is on. Read-only."
		uikit.SettingRow(c, "gorca-debug skill", detail, nil, p, func() {
			if s.DeveloperBusy {
				uikit.Spinner(c, 14, p.TextMuted)
			}
			if installed && !skill.Current {
				if uikit.Button(c, "Update", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: disabled, Label: "Update debug skill"}).Clicked() && !disabled {
					on := true
					configure(orcarpc.DeveloperPatch{DebugSkillInstalled: &on})
				}
			}
			on := installed
			if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Install debug skill", Disabled: disabled}) && !disabled {
				configure(orcarpc.DeveloperPatch{DebugSkillInstalled: &on})
			}
		})
		if skill != nil {
			for _, root := range skill.Roots {
				if !root.Installed {
					continue
				}
				theme.HDivider(c, p.Border)
				uikit.SettingRow(c.Key("debug-skill-"+root.Path), "Installed", root.Path, nil, p, nil)
			}
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Ask an agent", DebugSkillPrompt, nil, p, func() {
			if uikit.Button(c, "", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy debug prompt", Tooltip: "Copy prompt",
			}).Clicked() {
				copyText("debug prompt", DebugSkillPrompt)
			}
		})
	})

	uikit.SectionGroup(c, "Remote Debugging", "", p, func() {
		uikit.SettingRow(c, "Paired desktops can debug this computer",
			"While Developer Mode is on, GOrca desktops paired with this computer can read its logs and runtime state with gorca debug --environment. Phones cannot. Turn Developer Mode off to stop it.",
			nil, p, nil)
	})

	uikit.SectionGroup(c, "Logs", "", p, func() {
		if len(st.Logs) == 0 {
			uikit.SettingRow(c, "No logs yet", "Orcad and the desktop app write their logs in this profile.", nil, p, nil)
			return
		}
		for i, lf := range st.Logs {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			ui.Box(c.Key("log-" + lf.Name)).FillWidth().Children(func() {
				uikit.SettingRow(c, lf.Name+" · "+formatLogSize(lf.Size), lf.Path, nil, p, func() {
					if uikit.Button(c, "", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy " + lf.Name + " log path", Tooltip: "Copy path",
					}).Clicked() {
						copyText(lf.Name+" log path", lf.Path)
					}
				})
			})
		}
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
