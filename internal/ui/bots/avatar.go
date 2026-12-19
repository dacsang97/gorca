package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// RenderBotAvatar draws a bot's avatar for callers outside the bots package (such as the shell's
// Home Chat transcript).
func RenderBotAvatar(c *ui.Context, s *State, b Bot, size float32, p theme.Palette) {
	renderBotAvatar(c, s, b, size, p)
}

// renderBotAvatar draws a bot's mascot (on its tile color, wearing its outfit), its uploaded
// picture, or its agent's glyph when it has none.
func renderBotAvatar(c *ui.Context, s *State, b Bot, size float32, p theme.Palette) {
	if id, ok := ParseMascotAvatar(b.Avatar); ok {
		if RenderMascotLook(c, id, b.AvatarColor, b.AvatarOutfit, size, MascotTileRadius(size), p) {
			return
		}
	}
	if src := s.Avatars[b.ID]; src != nil {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Clip().Children(func() {
			ui.Image(c, src).Size(size, size)
		})
		return
	}
	if b.Avatar != "" && !strings.HasPrefix(b.Avatar, "upload:") && !strings.HasPrefix(b.Avatar, "mascot:") {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
			Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, b.Avatar).FontSize(size * 0.48).TextColor(p.TextPrimary)
		})
		return
	}
	ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
		Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		icons.RenderAgentWithOpacity(c, b.Agent, size/2, p.TextSecondary, 1)
	})
}

// renderNewBotAvatar draws the New bot dialog's picture tile: the chosen mascot, the uploaded
// picture, or the selected agent's glyph.
func renderNewBotAvatar(c *ui.Context, s *State, size float32, p theme.Palette) {
	d := s.NewBot
	if id, ok := ParseMascotAvatar(d.Avatar); ok {
		if RenderMascotLook(c, id, d.AvatarColor, d.AvatarOutfit, size, MascotTileRadius(size), p) {
			return
		}
	}
	if s.NewBotAvatar != nil {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Clip().Children(func() {
			ui.Image(c, s.NewBotAvatar).Size(size, size)
		})
		return
	}
	if d.Avatar != "" && !strings.HasPrefix(d.Avatar, "upload:") && !strings.HasPrefix(d.Avatar, "mascot:") {
		ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
			Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, d.Avatar).FontSize(size * 0.48).TextColor(p.TextPrimary)
		})
		return
	}
	ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
		Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		icons.RenderAgentWithOpacity(c, d.Agent, size/2, p.TextSecondary, 1)
	})
}
