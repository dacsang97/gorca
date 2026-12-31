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

func (v *view) eventHealthNote(get func() eventNotice) {
	notice := ui.NewMemo(get)
	ui.DynamicOn(notice.Get, func(n eventNotice) {
		if n.warning != "" {
			ui.Text(n.warning).Style(style.Width(style.Fill), style.FontSize(theme.FontSM), style.TextColor(v.p.Warning))
		}
		if n.unknown != "" {
			ui.Text(n.unknown).Style(style.Width(style.Fill), style.FontSize(theme.FontXS), style.TextColor(v.p.TextMuted))
		}
	})
}

func (v *view) botEventActions() {
	d := &v.s.Editor
	ui.Show(d.hasEvents, func() {
		v.eventHealthNote(func() eventNotice {
			return d.eventNotice(v.machines.Get())
		})
	})
	if d.original != nil && d.original.Bot != nil {
		row := HostAutomationRow{MachineID: d.MachineID.Peek(), Automation: *d.original}
		v.botActions(func() HostAutomationRow { return row }, d.hasEvents)
	} else if v.cb.OnBotSettings != nil {
		ui.Show(func() bool { return d.hasEvents() && d.BotID.Get() != "" }, func() {
			v.connectorButton(func() HostAutomationRow {
				return HostAutomationRow{
					MachineID:  d.MachineID.Peek(),
					Automation: orcarpc.AutomationItem{Bot: &orcarpc.AutomationBotWire{BotID: d.BotID.Peek()}},
				}
			})
		})
	}
}

func (v *view) connectorButton(row func() HostAutomationRow) {
	uikit.Button("Connectors", v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).
		OnClick(func() { v.cb.OnBotSettings(row(), "Connectors") })
}

func (v *view) botActions(row func() HostAutomationRow, hasEvents func() bool) {
	ui.Row().Style(style.Align(style.Center), style.Wrap(true), style.Gap(6)).Children(func() {
		if v.cb.OnCopyWebhookURL != nil {
			ui.Show(func() bool { return row().WebhookID() != "" }, func() {
				uikit.Button("Copy host URL", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy}).OnClick(func() { v.cb.OnCopyWebhookURL(row(), false) })
				ui.Show(func() bool { return v.hasCloudHook(row()) }, func() {
					uikit.Button("Copy cloud URL", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy}).OnClick(func() { v.cb.OnCopyWebhookURL(row(), true) })
				})
			})
		}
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
			ui.Show(hasEvents, func() { v.connectorButton(row) })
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
				switch v.automationBlocked(row()) {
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
			v.botActions(row, func() bool { return len(row().Automation.On) > 0 })
		})
		ui.Show(func() bool { return len(row().Automation.On) > 0 }, func() {
			ui.Text(func() string {
				var labels []string
				for _, t := range row().Automation.On {
					labels = append(labels, automationEventLabel(t))
				}
				return strings.Join(labels, "\n")
			}).Style(style.Width(style.Fill), style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary)).Selectable()
			v.eventHealthNote(func() eventNotice { return rowEventNotice(row(), v.machines.Get()) })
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
