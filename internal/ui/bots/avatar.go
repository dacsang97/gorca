package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// renderBotAvatar draws a bot's uploaded picture, or its agent's glyph when it has none.
func renderBotAvatar(c *ui.Context, s *State, b Bot, size float32, p theme.Palette) {
	src := s.Avatars[b.ID]
	if src != nil {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Clip().Children(func() {
			ui.Image(c, src).Size(size, size)
		})
		return
	}
	ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
		Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		icons.RenderAgentWithOpacity(c, b.Agent, size/2, p.TextSecondary, 1)
	})
}

// renderNewBotAvatar draws the New bot dialog's picture tile: the chosen picture, else the
// selected agent's glyph.
func renderNewBotAvatar(c *ui.Context, s *State, size float32, p theme.Palette) {
	if s.NewBotAvatar != nil {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Clip().Children(func() {
			ui.Image(c, s.NewBotAvatar).Size(size, size)
		})
		return
	}
	ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
		Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		icons.RenderAgentWithOpacity(c, s.NewBot.Agent, size/2, p.TextSecondary, 1)
	})
}
