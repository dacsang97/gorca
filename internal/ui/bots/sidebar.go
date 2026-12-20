package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderSidebar shares the workspace column with Projects. Long bot lists scroll independently.
func RenderSidebar(c *ui.Context, s *State, cb Callbacks, active bool) {
	p := cb.Palette
	cb.Embedded = true
	create := func() {
		s.Folded = false
		s.StartNewBot()
	}
	count := len(s.Bots) + len(s.Groups)
	uikit.SectionHeader(c, "Bots", count, p, func() {
		if count > 0 && uikit.ActionIcon(c.Key("bots-search"), icons.Search, p, uikit.ActionIconProps{Title: "Search bots", BoxSize: theme.ControlSM, GlyphSize: 14, Active: s.SearchOpen}).Clicked() {
			s.SearchOpen = !s.SearchOpen
			s.Search = ""
			s.Folded = false
		}
		if s.Unavailable == "" && uikit.ActionIcon(c.Key("browse-bot-templates"), icons.Layers, p, uikit.ActionIconProps{Title: "Bot templates", BoxSize: theme.ControlSM, GlyphSize: 14}).Clicked() {
			create()
			if s.NewBot != nil {
				s.NewBot.Panel = "template"
			}
		}
		if s.Unavailable == "" && uikit.ActionIcon(c.Key("bots-add"), icons.Plus, p, uikit.ActionIconProps{Title: "Create a bot", BoxSize: theme.ControlSM, GlyphSize: 16}).Clicked() {
			create()
		}
		icon, title := icons.ChevronDown, "Collapse bots"
		if s.Folded {
			icon, title = icons.ChevronRight, "Expand bots"
		}
		if uikit.ActionIcon(c.Key("bots-fold"), icon, p, uikit.ActionIconProps{Title: title, BoxSize: theme.ControlSM, GlyphSize: 14}).Clicked() {
			s.Folded = !s.Folded
		}
	})
	if !s.Folded {
		switch {
		case s.Unavailable != "":
			if action(c, "enable-bots", "Enable Bots", p, s.Busy["enable"]) {
				cb.OnEnable()
			}
		case count == 0:
			ui.Column(c).FillWidth().Padding(4, 8, 8, 8).Children(func() {
				ui.Column(c).FillWidth().Radius(theme.RadiusMD).Padding(10).Gap(6).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Your AI teammate").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						for _, id := range []string{"A1", "E1", "M1"} {
							if pic := Picture("mascot:" + id); pic != nil {
								ui.Image(c, pic).Size(19, 19)
							}
						}
					})
					ui.Text(c, "Assign tasks or schedule work.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
					if uikit.Button(c.Key("sidebar-new-bot"), "New bot", p, uikit.ButtonProps{Icon: icons.Plus, Size: theme.SizeSM, Block: true}).Clicked() {
						create()
					}
				})
			})
		default:
			ui.Scroll(c.Key("sidebar-bots")).FillWidth().MaxHeight(252).Shrink(0).Children(func() { renderList(c, s, p, cb, active) })
		}
	}
	theme.HDivider(c, p.BorderSubtle)
}
