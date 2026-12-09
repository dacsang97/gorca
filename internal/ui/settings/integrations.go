package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// integrationsPage groups how coding agents on this computer connect to GOrca:
// the Orchestrator skill, then managed agent hooks.
func integrationsPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	orchestratorSection(c, s, rt, p, cb)
	agentHooksPage(c, s, rt, p, cb)
}

// orchestratorAgents are shown when no agent CLI was detected yet.
var orchestratorAgents = []string{"claude", "codex", "opencode", "pi"}

func orchestratorSection(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.OrchestrationSkill
	busy := s.OrchestrationSkillBusy || !rt.Connected
	installed := st != nil && st.Installed
	caption := "Ask an agent to “use orchestration” to split work across worker agents in their own tabs and worktrees; each worker reports back to the agent that started it."

	uikit.SectionGroup(c, "Orchestrator", caption, p, func() {
		ui.Row(c).FillWidth().MinHeight(64).Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					for _, agent := range orchestratorIconAgents(s) {
						icons.RenderAgent(c, agent, 14, p.TextSecondary)
					}
				})
				ui.Text(c, "Orchestration skill").FontSize(13.5).TextColor(p.TextPrimary)
				ui.Text(c, "Installs the orchestration and orca-cli skills so agents can start GOrca workers and get their results back.").
					FontSize(12).TextColor(p.TextMuted).Wrap().Pretty()
			})
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
				if s.OrchestrationSkillBusy {
					uikit.Spinner(c, 14, p.TextMuted)
				}
				if installed && !st.Current {
					if uikit.Button(c, "Update", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: busy}).Clicked() &&
						!busy && cb.OnSetOrchestrationSkill != nil {
						cb.OnSetOrchestrationSkill(true)
					}
				}
				on := installed
				if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Install orchestration skill", Disabled: busy}) &&
					!busy && cb.OnSetOrchestrationSkill != nil {
					cb.OnSetOrchestrationSkill(on)
				}
			})
		})
		if st != nil && strings.TrimSpace(st.Detail) != "" {
			theme.HDivider(c, p.Border)
			ui.Box(c).FillWidth().Padding(10, 16).Children(func() {
				uikit.Alert(c, "Some skill folders were left unchanged", p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: st.Detail})
			})
		}
		if st == nil {
			theme.HDivider(c, p.Border)
			msg := "Connect to the local runtime to check which agents have the skill."
			if rt.Connected {
				msg = "Checking agent skill folders…"
			}
			uikit.SettingRow(c, "Skill status unavailable", msg, nil, p, func() {
				refreshOrchestratorButton(c, busy, p, cb)
			})
			return
		}
		for _, agent := range st.Agents {
			theme.HDivider(c, p.Border)
			a := agent
			ui.Row(c).FillWidth().MinHeight(44).Padding(10, 16).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					icons.RenderAgent(c, a.Agent, 15, p.TextSecondary)
					ui.Text(c, orcarpc.AgentCLIName(a.Agent)).FontSize(13.5).TextColor(p.TextPrimary).SingleLine()
					if a.Path != "" {
						ui.Text(c, a.Path).FontSize(12).TextColor(p.TextMuted).SingleLine()
					}
				})
				switch {
				case a.Unsupported:
					uikit.StatusBadge(c, "No skills support", uikit.ToneNeutral, p)
				case a.Installed:
					uikit.StatusBadge(c, "Ready", uikit.ToneSuccess, p)
				default:
					uikit.StatusBadge(c, "Missing", uikit.ToneNeutral, p)
				}
			})
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Re-check skill folders", "Re-scan agent CLIs and their skill folders.", nil, p, func() {
			refreshOrchestratorButton(c, busy, p, cb)
		})
	})
}

func refreshOrchestratorButton(c *ui.Context, busy bool, p theme.Palette, cb Callbacks) {
	if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
		Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Refresh, Disabled: busy,
	}).Clicked() && !busy && cb.OnRefreshOrchestrationSkill != nil {
		cb.OnRefreshOrchestrationSkill()
	}
}

// orchestratorIconAgents shows the detected agents that can load the skill.
func orchestratorIconAgents(s *State) []string {
	if s.OrchestrationSkill == nil {
		return orchestratorAgents
	}
	var out []string
	for _, a := range s.OrchestrationSkill.Agents {
		if !a.Unsupported {
			out = append(out, a.Agent)
		}
	}
	if len(out) == 0 {
		return orchestratorAgents
	}
	return out
}
