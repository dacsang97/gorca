package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// An account opens app settings. A service expands in place.
func connectorRow(c *ui.Context, p theme.Palette, icon *ui.SVG, title, caption string, connected bool, open *bool) bool {
	row := ui.ButtonBase(c.Key("connector-" + title)).Row().Label(title).FillWidth().AlignItems(ui.Center).Padding(10).Gap(10).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Box(c).Size(32, 32).Radius(7).Shrink(0).Background(p.TextPrimary.Alpha(.065)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(17, 17).TextColor(p.TextPrimary)
		})
		ui.Column(c).MinWidth(0).Grow(1).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine()
			ui.Text(c, caption).FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").Tooltip(caption)
		})
		if connected {
			ui.Icon(c, icons.CircleCheck).Size(15, 15).Shrink(0).TextColor(p.Success)
		}
		arrow := icons.ChevronRight
		if open != nil {
			arrow = icons.ChevronDown
			if *open {
				arrow = icons.ChevronUp
			}
		}
		ui.Icon(c, arrow).Size(14, 14).Shrink(0).TextColor(p.TextMuted)
	})
	clicked := row.Clicked()
	if clicked && open != nil {
		*open = !*open
	}
	return clicked
}

// WebhookEndpoint keeps local and Cloud controls aligned in a narrow sidebar.
func WebhookEndpoint(c *ui.Context, p theme.Palette, label, state string, actions func()) {
	ui.Row(c).FillWidth().MinHeight(32).AlignItems(ui.Center).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Shrink(0)
		if state != "" {
			color := p.TextMuted
			if state == "live" {
				color = p.Success
			}
			ui.Box(c).Size(6, 6).Shrink(0).Radius(3).Background(color)
			ui.Text(c, state).FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Tooltip(state)
		}
		ui.Box(c).Grow(1).MinWidth(0)
		actions()
	})
}
