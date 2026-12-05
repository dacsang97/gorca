package chatpane

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderApprovalCard(c *ui.Context, s *SessionState, item *ChatItem, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Padding(12).Radius(theme.RadiusMD).
		Background(theme.Mix(p.BgPanel, p.Danger, 0.06)).Border(1, p.DangerBorder).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Shield).Size(14, 14).TextColor(p.Danger).Shrink(0)
			ui.Text(c, "Approval Required · "+item.Title).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
		})
		if item.Text != "" {
			ui.Text(c, item.Text).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		}
		if item.Answered {
			uikit.Tag(c, "Response sent", p, uikit.TagProps{Tone: uikit.ToneSuccess, Icon: icons.Check})
			return
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c, "Approve", p, uikit.ButtonProps{
				Variant: uikit.BtnPrimary,
				Size:    theme.SizeSM,
				Icon:    icons.Check,
			}).Clicked() {
				item.Answered = true
				if cb.OnRespondApprove != nil {
					cb.OnRespondApprove(s.SessionID, item.RequestID, "approve")
				}
			}
			if uikit.Button(c, "Always Allow", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
			}).Clicked() {
				item.Answered = true
				if cb.OnRespondApprove != nil {
					cb.OnRespondApprove(s.SessionID, item.RequestID, "allow_always")
				}
			}
			if uikit.Button(c, "Deny", p, uikit.ButtonProps{
				Variant: uikit.BtnDanger,
				Size:    theme.SizeSM,
			}).Clicked() {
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
	ui.Column(c).FillWidth().Padding(12).Radius(theme.RadiusMD).
		Background(theme.Mix(p.BgPanel, p.Info, 0.06)).Border(1, p.InfoBorder).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.MessageSquare).Size(14, 14).TextColor(p.Info).Shrink(0)
			ui.Text(c, "Agent Question · "+item.Title).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
		})
		if item.Text != "" {
			ui.Text(c, item.Text).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
		}
		if item.Answered {
			uikit.Tag(c, "Answer submitted", p, uikit.TagProps{Tone: uikit.ToneSuccess, Icon: icons.Check})
			return
		}
		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, opt := range item.Options {
				choice := opt
				if uikit.Button(c, choice, p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() {
					item.Answered = true
					if cb.OnRespondAnswer != nil {
						cb.OnRespondAnswer(s.SessionID, item.RequestID, choice)
					}
				}
			}
		})
	})
}
