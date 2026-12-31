package automations

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func automationEventLabel(t orcarpc.AutomationEventTriggerWire) string {
	var b strings.Builder
	b.WriteString(eventKindLabel(t))
	appendList := func(prefix string, ids []string) {
		for i, id := range ids {
			if i == 0 {
				b.WriteString(prefix)
			} else {
				b.WriteString(", ")
			}
			b.WriteString(firstNonEmptyStr(t.Names[id], id))
		}
	}
	appendList(" in ", t.In)
	if t.Subject != "" {
		b.WriteString(" · " + t.Subject)
	}
	if t.Label != "" {
		b.WriteString(" · label: " + t.Label)
	}
	if t.Run != "" {
		b.WriteString(" · run: " + t.Run)
	}
	appendList(" · from ", t.From)
	appendList(" · except ", t.ExceptFrom)
	if t.FromOwner {
		b.WriteString(" · from you")
	}
	if t.TextContains != "" {
		b.WriteString(" · contains " + strconv.Quote(t.TextContains))
	}
	return b.String()
}

func (v *view) botBlocked(row HostAutomationRow) string {
	target := row.Automation.Bot
	if target == nil {
		return ""
	}
	if row.WaitClaimed {
		return "Already triggered"
	}
	for _, m := range v.machines.Get() {
		if m.ID != row.MachineID {
			continue
		}
		if !m.Online {
			return "Host offline"
		}
		for _, bot := range m.Bots {
			if bot.ID != target.BotID {
				continue
			}
			if bot.Paused {
				return "Bot paused"
			}
			if chat := target.Chat; chat != nil && !chat.HomeIfGone && bot.ChatsKnown {
				for _, ch := range bot.Chats {
					if ch.ID == chat.SessionID {
						return ""
					}
				}
				return "Chat unavailable"
			}
			return ""
		}
	}
	return ""
}

func (v *view) nextRunState(row HostAutomationRow) nextRunKind {
	if row.Automation.Enabled && v.botBlocked(row) != "" {
		return nextRunBlocked
	}
	return nextRun(row)
}

func (v *view) botEventActions() {
	d := &v.s.Editor
	if d.original == nil || d.original.Bot == nil {
		return
	}
	row := HostAutomationRow{MachineID: d.MachineID.Peek(), Automation: *d.original}
	v.botActions(func() HostAutomationRow { return row })
}

func (v *view) botActions(row func() HostAutomationRow) {
	ui.Row().Style(style.Align(style.Center), style.Wrap(true), style.Gap(6)).Children(func() {
		if v.cb.OnEditInChat != nil {
			label := func() string {
				if b := row().Automation.Bot; b != nil && b.ResultsTo == "thread" {
					return "Discuss in chat"
				}
				return "Edit in chat"
			}
			uikit.Button(label, v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.MessageSquare}).OnClick(func() { v.cb.OnEditInChat(row()) })
		}
		if v.cb.OnBotSettings != nil {
			ui.Show(func() bool { return len(row().Automation.On) != 0 }, func() {
				uikit.Button("Connectors", v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).OnClick(func() { v.cb.OnBotSettings(row(), "Connectors") })
			})
		}
	})
}

func (v *view) botContext() {
	row, p := v.selected.Get, v.p
	ui.Column().Style(v.card, style.Padding(12, 16), style.Gap(8)).Children(func() {
		v.linkedItems()
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Icon(icons.Bot).Style(style.Width(16), style.Height(16), style.TextColor(p.TextSecondary))
			ui.Text(func() string {
				switch v.botBlocked(row()) {
				case "Already triggered":
					return "This one-time task has already been picked up."
				case "Bot paused":
					return "Resume the bot to run this automation."
				case "Chat unavailable":
					return "Choose a different chat in Edit."
				case "Host offline":
					return "Reconnect to the host to run this automation."
				}
				if len(row().Automation.On) > 0 {
					return "Event sources"
				}
				return "Manage with your bot"
			}).Style(v.heading)
			ui.Box().Style(style.Grow(1))
			v.botActions(row)
		})
		ui.Show(func() bool { return len(row().Automation.On) > 0 }, func() {
			ui.Text(func() string {
				var labels []string
				for _, t := range row().Automation.On {
					labels = append(labels, automationEventLabel(t))
				}
				return strings.Join(labels, "\n")
			}).Style(v.value, style.Width(style.Fill)).Selectable()
			if v.cb.OnCheckEvents == nil {
				return
			}
			problem := ui.NewSignal("")
			var generation int
			ui.OnCleanup(func() { generation++ })
			ui.Watch(func() int64 { return row().Automation.UpdatedAt }, func(_, _ int64) {
				generation++
				current := generation
				problem.Set("")
				v.cb.OnCheckEvents(row(), func(message string) {
					if current == generation {
						problem.Set(message)
					}
				})
			})
			ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem.Get).Style(v.note, style.TextColor(p.Warning)) })
		})
	})
}

func (v *view) runEvent() {
	ui.Column().Style(v.card, style.Padding(12, 16), style.Gap(6)).Children(func() {
		ui.Text(func() string {
			e := v.currentRun().Event
			if e == nil {
				return ""
			}
			parts := []string{eventKindLabel(orcarpc.AutomationEventTriggerWire{Source: e.Source, Event: e.Event})}
			if e.Place != "" {
				parts = append(parts, e.Place)
			}
			if e.Actor != "" {
				parts = append(parts, e.Actor)
			}
			if e.OccurredAt > 0 {
				parts = append(parts, FormatTimestampFull(e.OccurredAt))
			}
			if e.Replayed {
				parts = append(parts, "Replayed")
			}
			return strings.Join(parts, " · ")
		}).Style(v.heading)
		text := func() string {
			if e := v.currentRun().Event; e != nil {
				return e.Text
			}
			return ""
		}
		ui.Show(func() bool { return text() != "" }, func() { ui.Text(text).Style(v.value, style.Width(style.Fill)).Selectable() })
	})
}
