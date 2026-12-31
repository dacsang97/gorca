package automations

import (
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (d *EditorDraft) isBot() bool { return d.DestinationIndex.Get() == 1 }

func botRunsIn(bot *orcarpc.AutomationBotWire) string {
	if bot.Chat != nil {
		return "chat:" + bot.Chat.SessionID
	}
	return firstNonEmptyStr(bot.RunsIn, "new")
}

func (d *EditorDraft) selectedBot(m MachineInfo) BotOption {
	id := d.BotID.Get()
	for _, bot := range m.Bots {
		if bot.ID == id {
			return bot
		}
	}
	// Keep an existing target identifiable while the host is unavailable.
	return BotOption{ID: id, Name: id}
}

func (d *EditorDraft) writeBotTarget(payload map[string]any, m MachineInfo, name, prompt string) string {
	if utf8.RuneCountInString(name) > 200 || strings.ContainsAny(name, "\r\n") {
		return "Use a single line of up to 200 characters for the automation name."
	}
	if len(prompt) > 64<<10 {
		return "The automation prompt must fit within 64 KB."
	}
	id := strings.TrimSpace(d.BotID.Get())
	if id == "" {
		return "Select a bot on this host."
	}
	if it := d.item; it != nil {
		if it.UID != "" {
			payload["item"] = it.UID
		} else {
			payload["item"] = it.Number
		}
	}
	runsIn, results, react := d.RunsIn.Get(), d.ResultsTo.Get(), d.LetBotReact.Get()
	if results == "thread" && (runsIn != "new" || !d.canReplyToEvent()) {
		return "Choose a GitHub or Discord event and a new chat per run, or change where results go."
	}
	setup, problem := d.botAgentSetup()
	if problem != "" {
		return problem
	}
	var saved *orcarpc.AutomationBotWire
	if d.original != nil {
		saved = d.original.Bot
		if saved == nil || saved.BotID != id {
			return "Create a new automation to choose a different bot."
		}
		// Reposting an unchanged target would revalidate its chat, even for
		// an unrelated rename after the chat closed.
		if runsIn == botRunsIn(saved) && results == firstNonEmptyStr(saved.ResultsTo, "chat") && react == (saved.LetBotReact != nil && *saved.LetBotReact) && setup == saved.AgentSetup {
			return ""
		}
	}
	if results != "chat" && results != "none" && results != "thread" {
		return "Select where to send the results."
	}
	target := map[string]any{"botId": id, "runsIn": runsIn, "resultsTo": results}
	switch runsIn {
	case "new":
		if setup != nil {
			target["agentSetup"] = setup
		}
		if results == "chat" && react {
			target["letBotReact"] = true
		}
	case "chat": // No session id means the bot's Home Chat.
	default:
		sid, ok := strings.CutPrefix(runsIn, "chat:")
		if !ok || sid == "" {
			return "Select a chat for this bot."
		}
		target["runsIn"] = "chat"
		if saved != nil && saved.Chat != nil && saved.Chat.SessionID == sid {
			target["chat"] = saved.Chat // Includes homeIfGone on chat-created automations.
		} else {
			for _, chat := range d.selectedBot(m).Chats {
				if chat.ID == sid {
					target["chat"] = orcarpc.AutomationBotChatWire{SessionID: sid, Title: chat.Name}
					break
				}
			}
			if target["chat"] == nil {
				return "Choose an open chat for this bot."
			}
		}
	}
	payload["bot"] = target
	return ""
}

func (v *view) editorBot() BotOption {
	d := &v.s.Editor
	return d.selectedBot(findMachineInfo(v.machines.Get(), d.MachineID.Get()))
}

func (v *view) botSettings() {
	d, p := &v.s.Editor, v.p
	bots := func() []BotOption { return findMachineInfo(v.machines.Get(), d.MachineID.Get()).Bots }
	v.field("Bot", func() {
		uikit.Select(d.BotID, func() []uikit.Option[string] {
			list := bots()
			options := make([]uikit.Option[string], len(list))
			for i, bot := range list {
				options[i] = uikit.Option[string]{Value: bot.ID, Label: firstNonEmptyStr(bot.Name, bot.ID)}
			}
			return options
		}, p, uikit.SelectProps[string]{
			Size: theme.SizeSM, Block: true, Disabled: func() bool { return d.item != nil || d.IsEdit.Get() || d.Submitting.Get() },
			Text: func() string {
				bot := v.editorBot()
				return firstNonEmptyStr(bot.Name, bot.ID, "Select a bot…")
			},
			OnChange: func(string) {
				d.setBotAgent(nil)
				d.RunsIn.Set("new")
				d.LetBotReact.Set(false)
			},
		}).Key("ed-bot")
	})
	if it := d.item; it != nil {
		v.field("Linked item", func() {
			ui.Text(it.label()).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), style.MaxLines(2), style.Ellipsis("…")).Tooltip(it.Title)
			ui.Show(func() bool { return d.Preset.Get() != "once" }, func() {
				v.editorHint("A recurring automation keeps running after the item closes.")
			})
		})
	}
	ui.Show(func() bool { return len(bots()) == 0 && d.BotID.Get() == "" }, func() {
		v.editorHint("No bots on this host. Create a bot or choose another host.")
	})
	ui.Show(func() bool { return v.editorBot().Paused }, func() {
		v.editorHint("This bot is paused. Resume it to run automations.")
	})
	v.field("Runs in", func() {
		uikit.Select(d.RunsIn, func() []uikit.Option[string] {
			options := []uikit.Option[string]{{Value: "new", Label: "A new chat each run"}, {Value: "chat", Label: "Home Chat"}}
			var saved *orcarpc.AutomationBotChatWire
			if d.original != nil && d.original.Bot != nil {
				saved = d.original.Bot.Chat
			}
			for _, chat := range v.editorBot().Chats {
				options = append(options, uikit.Option[string]{Value: "chat:" + chat.ID, Label: firstNonEmptyStr(chat.Name, chat.ID)})
				if saved != nil && saved.SessionID == chat.ID {
					saved = nil
				}
			}
			if saved != nil {
				options = append(options, uikit.Option[string]{Value: "chat:" + saved.SessionID, Label: firstNonEmptyStr(saved.Title, saved.SessionID)})
			}
			return options
		}, p, uikit.SelectProps[string]{
			Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get,
			OnChange: func(runsIn string) {
				if runsIn != "new" {
					d.setBotAgent(nil)
					if d.ResultsTo.Get() == "thread" {
						d.ResultsTo.Set("chat")
					}
				}
			},
		}).Key("ed-runs-in")
	})
	v.botAgentSettings()
	ui.Show(func() bool { return d.RunsIn.Get() == "new" }, func() {
		v.field("Send results to", func() {
			uikit.Select(d.ResultsTo, func() []uikit.Option[string] {
				options := []uikit.Option[string]{{Value: "chat", Label: "Home Chat"}, {Value: "none", Label: "Run history only"}}
				if d.canReplyToEvent() || d.ResultsTo.Get() == "thread" {
					options = append(options, uikit.Option[string]{Value: "thread", Label: "Reply to the source conversation"})
				}
				return options
			}, p, uikit.SelectProps[string]{Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get}).Key("ed-results-to")
		})
		ui.Show(func() bool { return d.ResultsTo.Get() == "thread" }, func() {
			ui.DynamicOn(d.canReplyToEvent, func(available bool) {
				if !available {
					v.editorHint("Add a GitHub or Discord event, or choose another destination.")
					return
				}
				v.editorHint("Posts the final answer as your GitHub account or Discord bot. Scheduled, manual and webhook runs stay private.")
			})
		})
		ui.Show(func() bool { return d.ResultsTo.Get() == "chat" }, func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Text("Let the bot react").Style(v.value, style.Grow(1))
				uikit.Switch(d.LetBotReact, p, uikit.SwitchProps{Label: "Let the bot react", Size: theme.SizeSM, Disabled: d.Submitting.Get}).Key("ed-react")
			})
			v.editorHint("When on, each result starts a turn in Home Chat instead of leaving a note.")
		})
	}, func() {
		v.editorHint("Results stay in the chat where the bot runs.")
	})
}

func (v *view) editorHint(text string) {
	ui.Text(text).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(v.p.TextMuted), style.Width(style.Fill))
}
