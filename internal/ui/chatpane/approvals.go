package chatpane

import (
	"github.com/egoist/mygo/ui"
)

func renderApprovalCard(c *ui.Context, s *SessionState, item *ChatItem, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Padding(10).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.UrgencyBlocked).Gap(8).Children(func() {
		ui.Text(c, "Approval Required: "+item.Title).FontSize(12).FontWeight(600).TextColor(p.UrgencyBlocked)
		if item.Text != "" {
			ui.Text(c, item.Text).FontSize(12).TextColor(p.TextSecondary)
		}
		if item.Answered {
			ui.Text(c, "Response sent").FontSize(11).TextColor(p.Success)
			return
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.PrimaryButton(c, "Approve").Clicked() {
				item.Answered = true
				if cb.OnRespondApprove != nil {
					cb.OnRespondApprove(s.SessionID, item.RequestID, "approve")
				}
			}
			if ui.Button(c, "Always Allow").Clicked() {
				item.Answered = true
				if cb.OnRespondApprove != nil {
					cb.OnRespondApprove(s.SessionID, item.RequestID, "allow_always")
				}
			}
			if ui.Button(c, "Deny").Clicked() {
				item.Answered = true
				if cb.OnRespondApprove != nil {
					cb.OnRespondApprove(s.SessionID, item.RequestID, "deny")
				}
			}
		})
	})
}

func renderQuestionCard(c *ui.Context, s *SessionState, item *ChatItem, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Padding(10).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.Accent).Gap(8).Children(func() {
		ui.Text(c, "Agent Question: "+item.Title).FontSize(12).FontWeight(600).TextColor(p.Accent)
		if item.Text != "" {
			ui.Text(c, item.Text).FontSize(12).TextColor(p.TextPrimary)
		}
		if item.Answered {
			ui.Text(c, "Answer submitted").FontSize(11).TextColor(p.Success)
			return
		}
		ui.Row(c).Gap(6).Children(func() {
			for _, opt := range item.Options {
				choice := opt
				if ui.Button(c, choice).Clicked() {
					item.Answered = true
					if cb.OnRespondAnswer != nil {
						cb.OnRespondAnswer(s.SessionID, item.RequestID, choice)
					}
				}
			}
		})
	})
}
