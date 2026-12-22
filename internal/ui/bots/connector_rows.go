package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// connectorRow is a connection. An account, whose open is nil, opens app settings; a service
// expands in place.
func (v *view) connectorRow(icon *ui.SVG, title string, caption func() string, connected, open func() bool, run func()) {
	p := v.p
	ui.ButtonBase().Key("connector-"+title).Label(title).
		Style(fill, style.Direction(style.Horizontal), style.Align(style.Center), style.Padding(10), style.Gap(10), style.Cursor(style.CursorPointer), v.hoverFill()).
		OnClick(func() { v.change(run) }).
		Children(func() {
			ui.Box().Style(square(32), centered, style.Radius(7), style.Background(markFill)).Children(func() {
				ui.Icon(icon).Style(style.Width(17), style.Height(17), style.TextColor(p.TextPrimary))
			})
			ui.Column().Style(grow, style.Gap(2)).Children(func() {
				ui.Text(title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), style.SingleLine(true))
				ui.Text(caption).Style(v.small(p.TextSecondary), oneLine).Tooltip(caption)
			})
			if connected != nil {
				ui.Show(connected, func() { ui.Icon(icons.CircleCheck).Style(square(15), style.TextColor(p.Success)) })
			}
			arrow := func() *ui.SVG { return icons.ChevronRight }
			if open != nil {
				arrow = upDown(open)
			}
			ui.Icon(arrow).Style(square(14), style.TextColor(p.TextMuted))
		})
}

// upDown points down while closed and up while open.
func upDown(open func() bool) func() *ui.SVG {
	return func() *ui.SVG { return choose(open(), icons.ChevronUp, icons.ChevronDown) }
}

// WebhookEndpoint keeps local and Cloud controls aligned in a narrow sidebar. A state that
// changes while it shows is given as a function.
func WebhookEndpoint[S string | func() string](p theme.Palette, label string, state S, actions func()) {
	now, follows := any(state).(func() string)
	if !follows {
		now = rx.Const(any(state).(string))
	}
	ui.Row().Style(fill, style.MinHeight(32), style.Align(style.Center), style.Gap(4)).Children(func() {
		ui.Text(label).Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary), style.NoShrink(true))
		ui.Show(func() bool { return now() != "" }, func() {
			ui.Box().Style(square(6), style.Radius(3), style.Background(func() style.Color { return choose(now() == "live", p.Success, p.TextMuted) }))
			ui.Text(now).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), oneLine, style.MinWidth(0), style.Shrink(1)).Tooltip(now)
		})
		ui.Box().Style(grow)
		actions()
	})
}
