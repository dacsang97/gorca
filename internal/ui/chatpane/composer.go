package chatpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderComposer(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s.Composer == nil {
		s.Composer = ui.NewTextBuffer("")
	}

	ui.Column(c).FillWidth().Padding(8, 14, 12, 14).Shrink(0).Background(p.BgPanel).Children(func() {
		card := ui.Column(c).FillWidth().Padding(10, 12, 9, 12).Gap(7).Radius(theme.RadiusXL).
			Background(p.BgElevated).Transition(theme.FieldTransition)
		p.Elevate(card, theme.ElevationCard)

		var composerFocused bool
		card.Children(func() {
			if len(s.Attachments) > 0 {
				ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					for i, att := range s.Attachments {
						idx := i
						uikit.Tag(c.Key(fmt.Sprintf("att-%d-%s", idx, att.Name)), att.Name, p, uikit.TagProps{
							Tone:     uikit.ToneNeutral,
							Outlined: true,
							Icon:     icons.Paperclip,
							Closable: true,
							OnClose: func() {
								if idx >= 0 && idx < len(s.Attachments) {
									s.Attachments = append(s.Attachments[:idx], s.Attachments[idx+1:]...)
								}
							},
						})
					}
				})
			}

			if len(s.QueuedMsgs) > 0 {
				ui.Row(c).FillWidth().Children(func() {
					uikit.Tag(c, fmt.Sprintf("Queued follow-ups: %d", len(s.QueuedMsgs)), p, uikit.TagProps{
						Tone:    uikit.ToneInfo,
						Icon:    icons.Clock,
						Tabular: true,
					})
				})
			}

			// @bot mention picker: while the draft ends with an @word, offer the unpaused bots whose
			// name matches; picking one opens/creates that bot's chat with the rest of the message.
			if cb.BotMentions != nil {
				if start, query, ok := botMentionQuery(s.Composer.String()); ok {
					targets := cb.BotMentions()
					shown := 0
					for _, t := range targets {
						if t.ID == "" || t.Paused {
							continue
						}
						if query != "" && !botMentionMatches(t.Name, query) {
							continue
						}
						shown++
					}
					if shown > 0 {
						ui.Column(c).FillWidth().Gap(2).Padding(2, 0).Children(func() {
							ui.Text(c, "Mention a bot").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
							for _, t := range targets {
								if t.ID == "" || t.Paused {
									continue
								}
								if query != "" && !botMentionMatches(t.Name, query) {
									continue
								}
								target := t
								btn := ui.ButtonBase(c.Key("mention-" + target.ID)).FillWidth().Height(26).PaddingX(8).
									Radius(theme.RadiusSM).Label(target.Name).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
								if btn.Hovered() || btn.Focused() {
									btn.Background(p.FillTertiary)
								}
								if btn.Clicked() {
									draft := s.Composer.String()
									rest := strings.TrimSpace(draft[:start])
									s.Composer.Set("")
									if cb.OnMentionBot != nil {
										cb.OnMentionBot(s.SessionID, target.ID, rest)
									}
								}
							}
						})
					}
				}
			}

			placeholder := cb.Placeholder
			if placeholder == "" {
				placeholder = "Ask the agent…"
			}
			ta := uikit.TextAreaBuffer(c, s.Composer, p, uikit.TextAreaProps{
				Variant:     uikit.FieldBorderless,
				Placeholder: placeholder,
				Label:       "Chat prompt",
				Height:      66,
			})
			composerFocused = ta.Focused()

			sendNow := false
			if composerFocused && c.Shortcut(ui.Cmd, ui.KeyEnter) {
				sendNow = true
			}

			hasText := strings.TrimSpace(s.Composer.String()) != ""

			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if len(s.Available) == 0 && cb.AssistantName != "" {
					agentModel := s.AgentID
					if agentModel == "" {
						agentModel = "Agent"
					}
					if s.Model != "" {
						agentModel += " · " + s.Model
					}
					pill := ui.ButtonBase(c.Key("chat-agent-pill")).Height(24).PaddingX(8).Radius(theme.RadiusPill).
						Label(agentModel).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
					pill.Background(p.FillTertiary).Border(1, p.BorderSubtle)
					pill.Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							icons.RenderAgent(c, s.AgentID, 12, p.TextSecondary)
							ui.Text(c, agentModel).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary).SingleLine()
						})
					})
				}
				if len(s.Available) > 0 {
					for _, ag := range s.Available {
						if !ag.Available {
							continue
						}
						agent := ag
						key := agent.Key()
						active := s.AgentID == key
						btn := ui.ButtonBase(c.Key("agent-" + key)).Height(24).PaddingX(8).Radius(theme.RadiusPill).
							Label(agent.Label()).Selected(active).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
						if active {
							btn.Background(p.FillSecondary).Border(1, p.Border)
						} else if btn.Hovered() || btn.Focused() {
							btn.Background(p.FillTertiary)
						}
						btn.Children(func() {
							ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
								col := p.TextSecondary
								if active {
									col = p.TextPrimary
								}
								icons.RenderAgent(c, key, 12, col)
								ui.Text(c, agent.Label()).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightMedium).TextColor(col).SingleLine()
							})
						})
						if btn.Clicked() {
							s.AgentID = key
							if cb.OnSetOption != nil {
								cb.OnSetOption(s.SessionID, "agent", key)
							}
						}
					}
				}
				if cb.AssistantName != "" && len(s.Available) > 0 && s.Model != "" {
					uikit.Tag(c, s.Model, p, uikit.TagProps{Tone: uikit.ToneNeutral})
				}
				ui.Box(c).FillWidth()
				if cb.AssistantName != "" && s.Running {
					renderStreamingStatus(c, p)
				}
				if cb.OnHandToBot != nil {
					if uikit.Button(c.Key("chat-hand-to-bot"), "Hand to bot…", p, uikit.ButtonProps{
						Variant: uikit.BtnGhost, Size: theme.SizeSM,
					}).Clicked() {
						cb.OnHandToBot(s.SessionID, s.WorktreeID)
					}
				}
				if s.Running {
					if uikit.Button(c, "Cancel", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
						Icon:    icons.StopSquare,
					}).Clicked() && cb.OnCancel != nil {
						cb.OnCancel(s.SessionID)
					}
				}
				if uikit.Button(c, "Send", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Icon:     icons.Send,
					Hotkey:   "mod+enter",
					Disabled: !hasText && len(s.Attachments) == 0,
				}).Clicked() {
					sendNow = true
				}
			})

			if sendNow {
				text := strings.TrimSpace(s.Composer.String())
				if text != "" || len(s.Attachments) > 0 {
					atts := append([]PendingAttachment(nil), s.Attachments...)
					s.Attachments = nil
					s.Composer.Set("")
					if s.Running && text != "" {
						s.QueuedMsgs = append(s.QueuedMsgs, text)
					}
					if cb.OnSend != nil {
						cb.OnSend(s.SessionID, text, atts)
					}
				}
			}
		})
		if composerFocused {
			card.Border(1, p.BorderFocus).Shadow(0, 0, 0, 2, p.AccentSoft)
		}
	})
}

// botMentionQuery finds the active @name at the end of a draft: the last '@' at the start of the
// text or after whitespace, with no whitespace after it. Returns the '@' index and lowercased query.
func botMentionQuery(text string) (start int, query string, ok bool) {
	if text == "" {
		return 0, "", false
	}
	i := strings.LastIndexByte(text, '@')
	if i < 0 {
		return 0, "", false
	}
	if i > 0 {
		prev := text[i-1]
		if prev != ' ' && prev != '\n' && prev != '\t' {
			return 0, "", false
		}
	}
	tail := text[i+1:]
	if strings.ContainsAny(tail, " \t\r\n") {
		return 0, "", false
	}
	return i, strings.ToLower(tail), true
}

func botMentionMatches(name, query string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(n, query) {
		return true
	}
	squash := func(s string) string {
		return strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s)
	}
	return strings.Contains(squash(n), squash(query))
}
