package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BotsStatus is what Settings knows of the bots on the machines it can reach, this computer first.
type BotsStatus struct{ Machines []BotsMachine }

// BotsMachine is one computer's bots. This computer's ID is "".
type BotsMachine struct {
	ID, Name string
	// Failed: the machine did not answer, so nothing below is known.
	Failed  bool
	Enabled bool
	// Cleanup is whether finished bot workspaces are deleted there; nil when its runtime cannot.
	Cleanup             *bool
	CodeWork, Questions string
	Bots                []BotSummary
	// Connectors is nil until they were read.
	Connectors []BotConnector
}

type BotSummary struct{ ID, Name, Detail string }

// BotConnector is one way to reach a machine's bots. BotID is the bot whose settings manage it.
type BotConnector struct {
	Kind, Name, State, Detail, BotID string
	Live                             bool
}

// What BotsBusy names a machine's switches.
const (
	BotsEnabledSwitch   = "enabled"
	BotsCleanupSwitch   = "cleanup"
	BotsCodeWorkSwitch  = "botCodeWork"
	BotsQuestionsSwitch = "botQuestions"
)

// BotsBusyKey names a machine's switch in State.BotsBusy.
func BotsBusyKey(machineID, name string) string { return machineID + "/" + name }

// botsFold is whether a machine's group on the Bots page is folded.
func (s *State) botsFold(machineID string) *ui.Signal[bool] {
	fold := s.botsFolded[machineID]
	if fold == nil {
		fold = ui.NewSignal(false)
		s.botsFolded[machineID] = fold
	}
	return fold
}

func machineKey(m BotsMachine) string { return m.ID }

func (v *view) botsPage() {
	s, p, cb := v.s, v.p, v.cb
	st, known := status(v, func() *BotsStatus { return s.Bots })
	ui.Show(known, func() {
		pick := func(keep func(BotsMachine) bool) *ui.Memo[[]BotsMachine] {
			return rx.DeriveDeep(func() (out []BotsMachine) {
				for _, m := range st.Get().Machines {
					if keep(m) {
						out = append(out, m)
					}
				}
				return out
			})
		}
		reached := pick(func(m BotsMachine) bool { return !m.Failed })
		enabled := pick(func(m BotsMachine) bool { return !m.Failed && m.Enabled })
		cleaned := pick(func(m BotsMachine) bool { return !m.Failed && m.Cleanup != nil })
		work := pick(func(m BotsMachine) bool { return !m.Failed && m.Enabled && m.CodeWork != "" && m.Questions != "" })
		failed := pick(func(m BotsMachine) bool { return m.Failed })

		uikit.SectionGroup("", "", p, func() {
			eachRow(reached, machineKey, p.Border, false, func(m func() BotsMachine) {
				v.botSwitch(m, BotsEnabledSwitch, "Enable bots", func(on string) string {
					if on == "" {
						return "Let bots on this computer receive messages and run automations. Turning this off hides them but keeps their files, memory and chats."
					}
					return "Allow bot messages and automations on " + on + ". Turning this off hides its bots on every paired device but keeps their files, memory and chats."
				}, func() bool { return m().Enabled }, cb.OnSetBots)
			})
			eachRow(failed, machineKey, p.Border, true, func(m func() BotsMachine) {
				settingRow(p, func() string { return m().Name }, rx.Const("Its bots could not be read."), func() {
					uikit.Button("Retry", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Refresh, Label: "Retry " + ui.Untrack(m).Name}).OnClick(func() {
						if cb.OnRefreshBots != nil {
							cb.OnRefreshBots()
						}
					})
				})
			})
			ui.Show(func() bool { return len(enabled.Get()) > 0 }, func() {
				theme.HDivider(p.Border)
				uikit.SettingRow("Ask before switching a bot’s agent", "Bots keep their chats, which start new sessions with the new agent.", nil, p, func() {
					on, changed := choice(v, func() bool { return s.AskBotAgentSwitch }, func(on bool) {
						if cb.OnAskBotAgentSwitch != nil {
							cb.OnAskBotAgentSwitch(on)
						}
					})
					uikit.Switch(on, p, uikit.SwitchProps{Label: "Ask before switching a bot’s agent", OnChange: changed})
				})
			})
		})
		ui.Show(func() bool { return len(work.Get()) > 0 }, func() {
			uikit.SectionGroup("How bots work", "Each bot can override these defaults in its own settings.", p, func() {
				eachRow(work, machineKey, p.Border, false, func(m func() BotsMachine) {
					v.botSwitch(m, BotsCodeWorkSwitch, "Use worker agents", func(string) string {
						return "Bots hand code work to other agents, so several tasks can run at once. When off, they do it themselves."
					}, func() bool { return m().CodeWork == "workers" }, cb.OnSetBotWorkers)
					theme.HDivider(p.Border)
					v.botSwitch(m, BotsQuestionsSwitch, "Track tasks and questions", func(string) string {
						return "Bots list them under Needs you and In progress. When off, they are only in the chat."
					}, func() bool { return m().Questions == "needs-you" }, cb.OnSetBotQuestions)
				})
			})
		})
		ui.Show(func() bool { return len(cleaned.Get()) > 0 }, func() {
			uikit.SectionGroup("Automatic cleanup", "", p, func() {
				eachRow(cleaned, machineKey, p.Border, false, func(m func() BotsMachine) {
					v.botSwitch(m, BotsCleanupSwitch, "Delete finished bot workspaces", func(string) string {
						return "Delete a workspace a bot’s worker made once its work lands, or after 7 idle days. Workspaces with uncommitted changes, or a pull request that is open or can’t be checked, stay, and branches are always kept. Files Git ignores are deleted with the workspace."
					}, func() bool { on := m().Cleanup; return on != nil && *on }, cb.OnSetBotCleanup)
				})
			})
		})
		ids := rx.DeriveDeep(func() (out []string) {
			for _, m := range enabled.Get() {
				out = append(out, m.ID)
			}
			return out
		})
		ui.For(ids, func(id string) string { return id }, func(id string) {
			var last BotsMachine
			machine := rx.DeriveDeep(func() BotsMachine {
				for _, m := range enabled.Get() {
					if m.ID == id {
						last = m
					}
				}
				return last
			})
			v.botsOfMachine(id, machine)
		})
	}, func() {
		uikit.SectionGroup("", "", p, func() {
			ui.Show(follow(v, func() bool { return s.BotsFailed }), func() {
				uikit.SettingRow("Couldn’t read bots", "Check the local runtime and try again.", nil, p, func() {
					uikit.Button("Retry", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Refresh}).OnClick(func() {
						if cb.OnRefreshBots != nil {
							cb.OnRefreshBots()
						}
					})
				})
			}, func() {
				uikit.SettingRow("Loading bots…", "", nil, p, func() { uikit.Spinner(14, p.TextMuted) })
			})
		})
	})
}

// botSwitch is a machine's row with a switch; another computer's names it. detail is given that
// name, "" for this computer.
func (v *view) botSwitch(m func() BotsMachine, name, title string, detail func(on string) string, get func() bool, set func(string, bool)) {
	id := ui.Untrack(m).ID
	other := func() string {
		if id == "" {
			return ""
		}
		return m().Name
	}
	label := func() string {
		if on := other(); on != "" {
			return title + " on " + on
		}
		return title
	}
	row := settingRow(v.p, label, func() string { return detail(other()) }, func() {
		on, changed := choice(v, get, func(on bool) {
			if set != nil {
				set(id, on)
			}
		})
		uikit.Switch(on, v.p, uikit.SwitchProps{
			Label: ui.Untrack(label), OnChange: changed,
			Disabled: follow(v, func() bool { return v.s.BotsBusy[BotsBusyKey(id, name)] }),
		})
	})
	if name == BotsCodeWorkSwitch || name == BotsQuestionsSwitch {
		uikit.SettingsTarget(row, v.p, follow(v, func() bool {
			return v.s.BotWorkTarget == BotsBusyKey(id, name) || v.s.BotWorkTarget == BotsBusyKey(id, "both")
		}))
	}
}

// botsOfMachine is a machine's group: its bots and what they are reached through.
func (v *view) botsOfMachine(id string, machine *ui.Memo[BotsMachine]) {
	p, cb := v.p, v.cb
	name := func() string { return machine.Get().Name }
	folded := v.s.botsFold(id)
	open := func(bot string, connectors bool) {
		if cb.OnOpenBot != nil && bot != "" {
			cb.OnOpenBot(id, bot, connectors)
		}
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space4)).Children(func() {
		ui.ButtonBase().Label(name).Expanded(rx.Not(folded.Get)).Style(
			style.AlignSelf(style.Start), style.Gap(theme.Space2), style.Padding(4, 2), style.Align(style.Center), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer),
			style.Focused(style.Background(p.FillTertiary)),
		).OnClick(func() { folded.Set(!folded.Peek()) }).Children(func() {
			ui.Icon(icons.Desktop).Style(style.Width(15), style.Height(15), style.TextColor(p.TextMuted))
			ui.Text(name).Style(style.FontSize(theme.FontSettingsHeading), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
			uikit.Chevron(rx.Not(folded.Get), 13, p.TextMuted)
		})
		ui.Show(rx.Not(folded.Get), func() {
			bots := rx.DeriveDeep(func() []BotSummary { return machine.Get().Bots })
			uikit.SectionGroup("Bots", "", p, func() {
				ui.Show(func() bool { return len(bots.Get()) == 0 }, func() {
					uikit.SettingRow("No bots yet", "Create one from Bots in the sidebar.", nil, p, nil)
				})
				eachRow(bots, func(b BotSummary) string { return b.ID }, p.Border, false, func(b func() BotSummary) {
					bot := ui.Untrack(b).ID
					v.openRow(func() string { return b().Name }, func() string { return b().Detail }, nil, func() {
						if cb.RenderBotFace != nil {
							cb.RenderBotFace(id, bot, 28)
						}
					}, func() { open(bot, false) })
				})
			})
			connectors := rx.DeriveDeep(func() []BotConnector { return machine.Get().Connectors })
			ui.Show(func() bool { return len(bots.Get()) > 0 }, func() {
				uikit.SectionGroup("Connectors", "", p, func() {
					ui.Show(func() bool { return len(connectors.Get()) == 0 }, func() {
						uikit.SettingRow("Checking connectors…", "", nil, p, func() { uikit.Spinner(14, p.TextMuted) })
					})
					eachRow(connectors, func(c BotConnector) string { return c.Kind }, p.Border, false, func(c func() BotConnector) {
						v.openRow(func() string { return c().Name }, func() string { return c().Detail }, c, func() {
							ui.Icon(connectorIcon(ui.Untrack(c).Kind)).Style(style.Width(16), style.Height(16), style.TextColor(p.TextSecondary))
						}, func() { open(ui.Untrack(c).BotID, true) })
					})
				})
			})
		})
	})
}

func connectorIcon(kind string) *ui.SVG {
	switch kind {
	case "github":
		return icons.GitHub
	case "webhooks":
		return icons.Webhook
	}
	return icons.MessageSquare
}

// openRow is a row that opens what it names. connector, when set, gives the state at its end.
func (v *view) openRow(title, detail func() string, connector func() BotConnector, lead, click func()) {
	p := v.p
	says := func() string {
		out := detail()
		if connector != nil {
			out = strings.Trim(connector().State+". "+out, ". ")
		}
		return out
	}
	ui.ButtonBase().Label(title).Description(says).Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(10, 16), style.Cursor(style.CursorPointer),
		style.Hover(style.Background(p.FillTertiary)), style.Focused(style.Background(p.FillTertiary))).OnClick(click).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Width(28), style.Height(28), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(lead)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Text(title).Style(style.FontSize(theme.FontMD), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Ellipsis("…"))
				ui.Show(func() bool { return detail() != "" }, func() {
					ui.Text(detail).Style(style.FontSize(theme.FontSettingsDetail), style.TextColor(p.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
				})
			})
			if connector != nil {
				ui.Text(func() string { return connector().State }).Style(style.FontSize(theme.FontSettingsDetail), style.NoShrink(true), style.TextColor(func() style.Color {
					if connector().Live {
						return p.Success
					}
					return p.TextMuted
				}))
			}
			ui.Icon(icons.ChevronRight).Style(style.Width(14), style.Height(14), style.TextColor(p.TextMuted), style.NoShrink(true))
		})
	})
}
