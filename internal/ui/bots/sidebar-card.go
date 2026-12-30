package bots

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sidebarCardH    = 48
	sidebarPicture  = 32
	sidebarLineH    = 24
	sidebarLineIcon = 13
	// sidebarRowEnd is every row's right inset, and sidebarTimeW the least width of its time spot,
	// so times, marks and controls share one edge whichever row they are on.
	sidebarRowEnd = 8
	sidebarTimeW  = 30
	// sidebarChatIndent and sidebarWorkerIndent nest a bot's chats and a chat's workers.
	sidebarChatIndent   = 16
	sidebarWorkerIndent = 12
)

// sidebarCard is a bot or a group in the list: its picture, its name with a time or a mark, then its
// newest line. Both are drawn by it, so they line up.
type sidebarCard struct {
	key, buttonKey   string
	name, host, line func() string
	at               func() int64
	current          func() bool
	pinned           func() bool
	standing         func() standing
	asks             func() string // the tooltip of what waits for the owner
	waiting          func() int    // how many things wait for the owner; nil shows the mark alone
	picture          func()
	open             func()
	// openAsks opens what waits for the owner, from the line that says so. nil leaves the line to open.
	openAsks func()
	// controls makes the buttons that lie over the row's end while it is hovered or the keyboard is
	// on one of them, for as long as controlled holds. nil has none.
	controls   func() []ui.Element
	controlled func() bool
}

func (v *view) sidebarCard(c sidebarCard, ago clock) ui.Element {
	p := v.p
	active := style.Background(p.BgActive)
	card := ui.Row().Group().Key(c.key).Style(fill, style.Height(sidebarCardH), style.Align(style.Center), style.Radius(theme.RadiusMD), theme.MenuItemTransition, v.hoverFill(),
		style.When(c.current, active, style.Hover(active)))
	waiting := func() int {
		if c.waiting == nil {
			return 0
		}
		return c.waiting()
	}
	// A count says what waits by itself, so the mark leaves the time in place.
	mark := func() standing {
		if at := c.standing(); at != botAsking || waiting() == 0 {
			return at
		}
		return botIdle
	}
	card.Children(func() {
		ui.ButtonBase().Key(c.buttonKey).Label(c.name).
			Style(grow, style.Height(sidebarCardH), style.Radius(theme.RadiusMD), style.Padding(0, sidebarRowEnd, 0, uikit.SidebarTextInset-uikit.SidebarInset), style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(c.open) }).
			Children(func() {
				ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
					c.picture()
					ui.Column().Style(grow).Children(func() {
						ui.Row().Style(fill, style.Height(20), style.Align(style.Center), style.Gap(6)).Children(func() {
							if c.pinned != nil {
								ui.Show(c.pinned, func() { ui.Icon(icons.Pin).Style(square(11), style.TextColor(p.TextMuted)) })
							}
							ui.Text(c.name).Style(grow, oneLine, style.FontSize(theme.FontBase), medium, style.TextColor(p.TextSecondary),
								style.When(c.current, semibold, style.TextColor(p.TextPrimary)), style.GroupHover(style.TextColor(p.TextPrimary)))
							timeSpot(func() {
								ui.Show(func() bool { return mark() != botIdle }, func() { v.standingMark(mark, c.asks) }, func() { v.age(ago, c.at) })
							})
						})
						ui.Row().Style(fill, style.Height(18), style.Align(style.Center), style.Gap(6)).Children(func() {
							ui.Show(func() bool { return c.host() != "" }, func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(3), style.Shrink(1), style.MinWidth(0), style.MaxWidth(style.Percent(50))).Children(func() {
									ui.Icon(icons.Server).Style(square(11), style.NoShrink(true), style.TextColor(p.TextMuted))
									ui.Text(c.host).Style(v.small(p.TextMuted), oneLine, style.MinWidth(0))
								})
							})
							asking := func() bool { return c.standing() == botAsking }
							ui.Show(func() bool { return c.openAsks != nil && asking() }, func() {
								ui.ButtonBase().Key(c.buttonKey+"-asks").Label(c.line).Style(style.MinWidth(0), style.Shrink(1), style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), style.Hover(style.Background(p.WarningSoft))).
									OnClick(func() { v.change(c.openAsks) }).
									Children(func() { ui.Text(c.line).Style(v.small(p.Warning), oneLine) })
							}, func() {
								ui.Text(c.line).Style(v.small(p.TextMuted), oneLine, grow,
									style.When(c.current, style.TextColor(p.TextSecondary)),
									style.When(func() bool { return asking() && waiting() == 0 }, style.TextColor(p.Warning)))
							})
							ui.Show(func() bool { return waiting() > 0 }, func() {
								ui.Row().Style(style.Height(16), style.MinWidth(18), style.PaddingX(5), style.NoShrink(true), centered, style.Radius(theme.RadiusXS), style.Background(p.WarningSoft)).
									Tooltip(c.asks).Children(func() {
									ui.Text(countText(waiting)).Style(style.FontSize(11), semibold, style.FontFeatures("tnum"), style.TextColor(p.Warning), style.SingleLine(true))
								})
							})
						})
					})
				})
			})
		if c.controls != nil {
			ui.Show(c.controlled, func() { v.cardControls(c) })
		}
	})
	return card
}

// cardControls cover the ends of both lines instead of pushing them, so nothing moves on hover.
func (v *view) cardControls(c sidebarCard) {
	p := v.p
	under := func(fill style.Color) style.Attr {
		fill = fill.Over(p.BgSidebar)
		return style.Of(style.Background(fill), style.GroupHover(style.Background(fill)))
	}
	over := ui.Row().Style(style.Position(style.Absolute), style.Right(sidebarRowEnd-5), style.Top(4), style.Height(sidebarCardH-8),
		style.PaddingLeft(4), style.Align(style.Center), under(p.FillTertiary), style.When(c.current, under(p.BgActive)))
	var buttons []ui.Element
	over.Children(func() {
		buttons = c.controls()
		if c.waiting != nil {
			ui.Show(func() bool { return c.waiting() > 0 }, func() {
				ui.Text(countText(c.waiting)).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.Warning),
					style.Background(p.WarningSoft), style.Padding(2, 5), style.Radius(theme.RadiusXS))
			})
		}
	})
	over.Style(uikit.HeaderReveal(func() bool { return slices.ContainsFunc(buttons, ui.Element.FocusVisible) }))
}

// timeSpot is the right-aligned end of a sidebar row, for its time or what stands in for it.
func timeSpot(body func()) ui.Element {
	return ui.Row().Style(style.MinWidth(sidebarTimeW), style.NoShrink(true), style.Align(style.Center), style.Justify(style.End)).Children(body)
}

// sidebarLine gives b the look of a line under a bot: a chat, a worker or the older chats' fold.
func (v *view) sidebarLine(b ui.Element, active func() bool) ui.Element {
	lit := style.Background(v.p.BgActive)
	b.Style(fill, style.Height(sidebarLineH), style.Padding(0, sidebarRowEnd, 0, 6), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), theme.MenuItemTransition, v.hoverFill())
	if active != nil {
		b.Style(style.When(active, lit, style.Hover(lit)))
	}
	return b
}

// lineIcon is the fixed spot of a line's icon, so the texts after it start together.
func lineIcon(body func()) {
	ui.Row().Style(square(sidebarLineIcon), style.NoShrink(true), centered).Children(body)
}
