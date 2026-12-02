package chatpane

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

func renderComposer(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s.Composer == nil {
		s.Composer = ui.NewTextBuffer("")
	}

	ui.Column(c).FillWidth().Padding(10).Gap(6).Background(p.BgSurface).Border(1, p.Border).Children(func() {
		if len(s.Attachments) > 0 {
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				for i, att := range s.Attachments {
					idx := i
					chip := ui.ButtonBase(c).PaddingX(8).PaddingY(3).Radius(4).Background(p.BgBadge)
					chip.Children(func() {
						ui.Text(c, fmt.Sprintf("📎 %s ×", att.Name)).FontSize(11).TextColor(p.TextSecondary)
					})
					if chip.Clicked() {
						s.Attachments = append(s.Attachments[:idx], s.Attachments[idx+1:]...)
					}
				}
			})
		}

		if len(s.QueuedMsgs) > 0 {
			ui.Row(c).FillWidth().PaddingX(6).PaddingY(3).Radius(4).Background(p.BgSurfaceAlt).Children(func() {
				ui.Text(c, fmt.Sprintf("Queued follow-ups: %d", len(s.QueuedMsgs))).
					FontSize(11).TextColor(p.TextMuted)
			})
		}

		ta := ui.TextAreaBuffer(c, s.Composer).
			Placeholder("Ask the agent... (Cmd/Ctrl+Enter to send)").
			FillWidth().
			Height(72)

		sendNow := false
		if ta.Focused() && c.Shortcut(ui.Cmd, ui.KeyEnter) {
			sendNow = true
		}

		ui.Row(c).FillWidth().Gap(8).Children(func() {
			if len(s.Available) > 0 {
				for _, ag := range s.Available {
					if !ag.Available {
						continue
					}
					agent := ag
					btn := ui.ButtonBase(c).PaddingX(6).PaddingY(3).Radius(4)
					if s.AgentID == agent.ID {
						btn.Background(p.AccentMuted)
					} else {
						btn.Background(p.BgSurfaceAlt)
					}
					btn.Children(func() {
						ui.Text(c, agent.Name).FontSize(11).TextColor(p.TextPrimary)
					})
					if btn.Clicked() {
						s.AgentID = agent.ID
						if cb.OnSetOption != nil {
							cb.OnSetOption(s.SessionID, "agent", agent.ID)
						}
					}
				}
			}
			ui.Box(c).FillWidth()
			if s.Running {
				if ui.Button(c, "Cancel").Clicked() && cb.OnCancel != nil {
					cb.OnCancel(s.SessionID)
				}
			}
			if ui.PrimaryButton(c, "Send").Clicked() {
				sendNow = true
			}
		})

		if sendNow {
			text := strings.TrimSpace(s.Composer.String())
			if text != "" {
				atts := append([]PendingAttachment(nil), s.Attachments...)
				s.Attachments = nil
				s.Composer.Set("")
				if s.Running {
					s.QueuedMsgs = append(s.QueuedMsgs, text)
				}
				if cb.OnSend != nil {
					cb.OnSend(s.SessionID, text, atts)
				}
			}
		}
	})
}
