package settings

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// integrationsPage groups how coding agents on this computer connect to GOrca:
// the Orchestrator skill, then managed agent hooks.
func (v *view) integrationsPage() {
	v.orchestratorSection()
	v.agentHooksPage()
}

// orchestratorAgents are shown when no agent CLI was detected yet.
var orchestratorAgents = []string{"claude", "codex", "opencode", "pi"}

func (v *view) orchestratorSection() {
	s, p, cb := v.s, v.p, v.cb
	st, known := status(v, func() *orcaskills.Status { return s.OrchestrationSkill })
	working := follow(v, func() bool { return s.OrchestrationSkillBusy })
	busy := func() bool { return working() || !v.connected() }
	install := func(on bool) {
		if cb.OnSetOrchestrationSkill != nil {
			cb.OnSetOrchestrationSkill(on)
		}
	}
	refresh := func() { v.refreshButton(busy, cb.OnRefreshOrchestrationSkill) }
	caption := "Ask an agent to “use orchestration” to split work across worker agents in their own tabs and worktrees; each worker reports back to the agent that started it."

	uikit.SectionGroup("Orchestrator", caption, p, func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(64), style.Padding(12, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					marks := rx.DeriveDeep(func() []string { return orchestratorIconAgents(s) }, &s.Rev)
					ui.For(marks, func(agent string) string { return agent }, func(agent string) { icons.RenderAgent(agent, 14, p.TextSecondary) })
				})
				ui.Text("Orchestration skill").Style(style.FontSize(13.5), style.TextColor(p.TextPrimary))
				ui.Text("Installs the orchestration and orca-cli skills so agents can start GOrca workers and get their results back.").
					Style(style.FontSize(12), style.TextColor(p.TextMuted), style.Pretty(true))
			})
			ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Show(working, func() { uikit.Spinner(14, p.TextMuted) })
				ui.Show(func() bool { return st.Get().Installed && !st.Get().Current }, func() {
					uikit.Button("Update", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: busy}).OnClick(func() { install(true) })
				})
				on, changed := choice(v, func() bool { return st.Get().Installed }, install)
				uikit.Switch(on, p, uikit.SwitchProps{Label: "Install orchestration skill", Disabled: busy, OnChange: changed})
			})
		})
		detail := func() string { return st.Get().Detail }
		ui.Show(func() bool { return strings.TrimSpace(detail()) != "" }, func() {
			theme.HDivider(p.Border)
			ui.Box().Style(style.Width(style.Fill), style.Padding(10, 16)).Children(func() {
				uikit.Alert("Some skill folders were left unchanged", p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: detail})
			})
		})
		ui.Show(known, func() {
			agents := rx.DeriveDeep(func() []orcaskills.AgentStatus { return slices.Clone(st.Get().Agents) })
			eachRow(agents, func(a orcaskills.AgentStatus) string { return a.Agent }, p.Border, true, func(agent func() orcaskills.AgentStatus) {
				v.skillAgentRow(ui.Untrack(agent).Agent, agent)
			})
			theme.HDivider(p.Border)
			uikit.SettingRow("Re-check skill folders", "Re-scan agent CLIs and their skill folders.", nil, p, refresh)
		}, func() {
			theme.HDivider(p.Border)
			uikit.SettingRow("Skill status unavailable", func() string {
				if v.connected() {
					return "Checking agent skill folders…"
				}
				return "Connect to the local runtime to check which agents have the skill."
			}, nil, p, refresh)
		})
	})
}

func (v *view) skillAgentRow(id string, agent func() orcaskills.AgentStatus) {
	p := v.p
	path := func() string { return agent().Path }
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(44), style.Padding(10, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
			icons.RenderAgent(id, 15, p.TextSecondary)
			ui.Text(orcarpc.AgentCLIName(id)).Style(style.FontSize(13.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
			ui.Show(func() bool { return path() != "" }, func() {
				ui.Text(path).Style(style.FontSize(12), style.TextColor(p.TextMuted), style.SingleLine(true))
			})
		})
		statusBadge(p, func() badge {
			switch a := agent(); {
			case a.Unsupported:
				return badge{"No skills support", uikit.ToneNeutral}
			case a.Installed:
				return badge{"Ready", uikit.ToneSuccess}
			}
			return badge{"Missing", uikit.ToneNeutral}
		})
	})
}

func (v *view) refreshButton(busy func() bool, refresh func()) {
	uikit.Button("Refresh", v.p, uikit.ButtonProps{
		Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Refresh, Disabled: busy,
	}).OnClick(func() {
		if refresh != nil {
			refresh()
		}
	})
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

func (v *view) agentHooksPage() {
	s, p, cb := v.s, v.p, v.cb
	st, _ := status(v, func() *agenthooks.SetupStatus { return s.AgentHooks })
	enabled := func() bool { return st.Get().Enabled }
	busy := follow(v, func() bool { return s.AgentHooksBusy || !v.connected() })
	toggle := func(text string, variant uikit.ButtonVariant, on bool) {
		uikit.Button(text, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: busy}).OnClick(func() {
			if cb.OnToggleHooks != nil {
				cb.OnToggleHooks(on)
			}
		})
	}

	uikit.SectionGroup("Agent hooks", "", p, func() {
		uikit.SettingRow("Report agent status and titles", func() string {
			if enabled() && !st.Get().ReceiverActive {
				return "Local hook receiver is offline; terminal sessions continue normally with native fallback."
			}
			return "Installs GOrca hooks without replacing your existing hooks."
		}, nil, p, func() {
			ui.Show(enabled, func() {
				uikit.StatusBadge("Enabled", uikit.ToneSuccess, p)
				toggle("Repair", uikit.BtnDefault, true)
				toggle("Disable", uikit.BtnDefault, false)
			}, func() {
				uikit.StatusBadge("Off", uikit.ToneNeutral, p)
				toggle("Enable", uikit.BtnPrimary, true)
			})
		})
		optionalRow(p, p.Border, "Session notice", func() string {
			if strings.TrimSpace(st.Get().Notice) == "" {
				return ""
			}
			return st.Get().Notice
		}, func() {
			ui.Show(func() bool { return st.Get().ReopenRequired }, func() { uikit.StatusBadge("Reopen existing tabs", uikit.ToneWarning, p) })
		})
	})

	refresh := func() { v.refreshButton(busy, cb.OnRefreshHooks) }
	providers := rx.DeriveDeep(func() []agenthooks.ProviderStatus { return slices.Clone(st.Get().Providers) })
	uikit.SectionGroup("Installed agents", "", p, func() {
		ui.Show(func() bool { return len(providers.Get()) == 0 }, func() {
			uikit.SettingRow("Agent status unavailable", func() string {
				if v.connected() {
					return "Inspecting local agent CLIs…"
				}
				return "Connect to the local runtime to inspect installed agent CLIs."
			}, nil, p, refresh)
		}, func() {
			eachRow(providers, func(pr agenthooks.ProviderStatus) string { return pr.Provider }, p.Border, false, func(provider func() agenthooks.ProviderStatus) {
				v.hookProviderRow(ui.Untrack(provider).Provider, provider, enabled)
			})
			theme.HDivider(p.Border)
			uikit.SettingRow("Re-check CLI & approval status", "Re-scan PATH and provider configuration files.", nil, p, refresh)
		})
	})
}

func (v *view) hookProviderRow(id string, provider func() agenthooks.ProviderStatus, enabled func() bool) {
	p := v.p
	detail := func() string {
		pr := provider()
		var parts []string
		if pr.Version != "" {
			parts = append(parts, "v"+pr.Version)
		}
		if pr.Detail != "" {
			parts = append(parts, pr.Detail)
		} else if pr.ConfigPath != "" && enabled() && pr.State == "ready" {
			parts = append(parts, pr.ConfigPath)
		}
		return strings.Join(parts, " · ")
	}
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(12, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				icons.RenderAgent(id, 15, p.TextSecondary)
				ui.Text(func() string { return provider().DisplayName }).Style(style.FontSize(13.5), style.TextColor(p.TextPrimary))
			})
			ui.Show(func() bool { return detail() != "" }, func() {
				ui.Text(detail).Style(style.FontSize(12), style.TextColor(p.TextMuted))
			})
		})
		ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(func() {
			statusBadge(p, func() badge { return providerBadge(provider().State) })
		})
	})
}

func providerBadge(state string) badge {
	switch state {
	case "ready":
		return badge{"Ready", uikit.ToneSuccess}
	case "approval_required":
		return badge{"Approval required", uikit.ToneWarning}
	case "not_installed":
		return badge{"Not installed", uikit.ToneNeutral}
	case "unsupported":
		return badge{"Unsupported", uikit.ToneDanger}
	case "error":
		return badge{"Needs attention", uikit.ToneDanger}
	}
	return badge{"Off", uikit.ToneNeutral}
}
