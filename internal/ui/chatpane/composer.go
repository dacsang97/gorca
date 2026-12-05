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

			ta := uikit.TextAreaBuffer(c, s.Composer, p, uikit.TextAreaProps{
				Variant:     uikit.FieldBorderless,
				Placeholder: "Ask the agent…",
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
				ui.Box(c).FillWidth()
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
