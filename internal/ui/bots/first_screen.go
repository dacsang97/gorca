package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderFirstScreen is a new bot's Home before its first turn spoke: who it is, its setup steps,
// and Try again (bots.kickoff.retry) when the kickoff did not finish.
func renderFirstScreen(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Grow(1).Padding(28, 24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Row(c).Size(72, 72).Radius(theme.RadiusLG).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				renderBotAvatar(c, s, b, 56, p)
			})
			ui.Text(c, b.Name).FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).TextAlign(ui.Center)
			agent := b.Agent
			if agent == "" {
				agent = "agent"
			}
			ui.Text(c, "Your new bot · runs your "+agent).FontSize(theme.FontSM).TextColor(p.TextMuted)
			ui.Column(c).FillWidth().MaxWidth(340).Gap(6).Padding(12, 0).Children(func() {
				for _, step := range []string{"Create bot", "Start " + agent, "First message"} {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Radius(theme.RadiusPill).Background(p.Accent)
						ui.Text(c, step).FontSize(theme.FontSM).TextColor(p.TextPrimary)
					})
				}
			})
			ui.Text(c, "Getting to know your setup…").FontSize(theme.FontXS).TextColor(p.TextMuted)
			if uikit.Button(c.Key("first-screen-try-again-"+b.ID), "Try again", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Loading: s.Phase6().KickoffBusy[b.ID], Disabled: s.Phase6().KickoffBusy[b.ID]}).Clicked() && cb.OnKickoffRetry != nil {
				s.Phase6().KickoffBusy[b.ID] = true
				cb.OnKickoffRetry(b)
			}
		})
	})
}
