package tabstrip

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	tabItemGap = 6
	// Close keeps a full-height target around a 16px pill.
	closeBox      = 16
	closeRightPad = 6
)

var unreadHover = theme.Colors.Warning.Alpha(0.20)

// tab draws the tab id and its Close button.
func (v *strip) tab(id string) ui.Element {
	c, cb, p := ui.Current(), v.cb, v.cb.Palette
	var last tabView
	view := rx.DeriveDeep(func() tabView {
		// A tab that goes keeps what it showed until its elements go.
		if now, ok := v.view.Get().tab(id); ok {
			last = now
		}
		return last
	})
	is := func(what func(tabView) bool) *ui.Memo[bool] {
		return ui.NewMemo(func() bool { return what(view.Get()) })
	}
	active, unread, lit := is(func(t tabView) bool { return t.active }), is(func(t tabView) bool { return t.unread }), is(tabView.lit)
	tab := func() splittree.Tab { return view.Get().tab }
	name := func() string { return view.Get().label.accessible }
	closeName := func() string { return "Close " + name() }

	over := func(attrs ...s.Attr) s.Attr { return s.Of(s.Hover(attrs...), s.FocusWithin(attrs...)) }
	inGroup := func(attrs ...s.Attr) s.Attr { return s.Of(s.GroupHover(attrs...), s.GroupFocusWithin(attrs...)) }
	pointed := ui.NewSignal(false)
	row := ui.Row().Group().Role(ui.RoleNone).OnHover(pointed.Set).
		Style(s.Height(theme.TabH), s.NoShrink(true), s.Radius(theme.RadiusMD),
			s.When(active, s.Background(p.BgTabActive)),
			s.When(unread, s.Background(p.WarningSoft), over(s.Background(unreadHover))),
			s.When(rx.Not(lit.Get), over(s.Background(p.FillTertiary)))).
		PopoverMenu(func(menu *ui.Menu) {
			now := view.Peek().tab
			if cb.ContinueInChat != nil {
				if handOff := cb.ContinueInChat(now); handOff != nil {
					menu.Item("Continue in chat").OnClick(handOff)
				}
			}
			menu.Item("Copy ID").OnClick(func() { c.WriteClipboard(now.CopyID()) })
		}).
		OnDrop(func(dropped splittree.TabDrag, _ ui.Point) {
			now := v.view.Peek()
			if to, ok := now.tab(id); ok && dropped.SourcePaneID == now.paneID && cb.OnReorder != nil {
				cb.OnReorder(now.paneID, dropped.TabIndex, to.index)
			}
		})
	row.Children(func() {
		ui.Show(func() bool { return view.Get().separated }, func() {
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Right(0), s.Top((theme.TabH-12)/2), s.Width(1), s.Height(12),
				s.Background(p.BorderSubtle), inGroup(s.Opacity(0)))
		})

		v.tabs.Tab().Label(name).
			Style(s.Height(theme.TabH), s.Padding(0, 2, 0, 10), s.Gap(tabItemGap), s.Align(s.Center), s.Cursor(s.CursorPointer)).
			DragFrom(func() any {
				now := v.view.Peek()
				t, _ := now.tab(id)
				return splittree.TabDrag{SourcePaneID: now.paneID, TabIndex: t.index, TabID: id}
			}).
			OnClick(func() { v.choose(id) }).
			Children(func() {
				hovered := ui.NewMemo(func() bool { return pointed.Get() || row.FocusWithin() })
				splittree.TabIcon{
					Palette: p, Tab: tab, Active: active.Get, Agent: cb.Agent, Shell: cb.Shell,
					Ink: func() s.Color {
						switch {
						case lit.Get():
							return p.TextPrimary
						case hovered.Get():
							return p.TextSecondary
						}
						return p.TextMuted
					},
					Opacity: func() float32 {
						switch {
						case lit.Get():
							return 1
						case hovered.Get():
							return 0.9
						}
						return 0.76
					},
				}.Render()
				ui.Show(unread, func() {
					ui.Icon(icons.BellFilled).Style(s.Width(12), s.Height(12), s.TextColor(p.Warning), s.NoShrink(true))
				}, func() {
					urgency := func(u state.Urgency) func() bool { return func() bool { return view.Get().urgency == u } }
					ui.Show(urgency(state.UrgencyWorking), func() { uikit.Spinner(11, p.UrgencyWorking) })
					ui.Show(urgency(state.UrgencyBlocked), func() { dot(p.UrgencyBlocked) })
				})
				ui.Show(func() bool { return tab().Dirty }, func() { dot(p.Warning) })
				ui.Text(func() string { return view.Get().label.display }).Style(s.FontSize(theme.FontSM+0.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.MaxWidth(172), s.Ellipsis("…"),
					s.When(lit, s.TextColor(p.TextPrimary), s.FontWeight(s.Weight(theme.WeightMedium))),
					s.When(rx.Not(lit.Get), inGroup(s.TextColor(p.TextSecondary))))
				ui.Show(func() bool { return active.Get() && rx.On(cb.Zoomed) }, func() {
					ui.Icon(icons.Unzoom).Style(s.Width(12), s.Height(12), s.TextColor(p.Accent), s.NoShrink(true))
				})
			})

		ui.Show(func() bool { return view.Get().closable }, func() {
			// A tab is a leaf in MyGo's accessibility tree. Its Close
			// button stays discoverable as a sibling even when its ink is hidden,
			// while painting only a concentric 16×16 inner hover pill.
			// Its own look follows the tab, being in its group, and the pill's
			// follows the button, the nearest group around it.
			lift := s.TextColor(p.TextPrimary)
			ui.ButtonBase().Group().Label(closeName).Tooltip(closeName).FocusRing(true).FocusRingOffset(-3).
				Style(s.Width(closeBox+closeRightPad), s.Height(theme.TabH), s.Padding(0, closeRightPad, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
					s.Opacity(0), inGroup(s.Opacity(1)), s.When(active, s.Opacity(1))).
				OnClick(func() {
					now := v.view.Peek()
					if t, ok := now.tab(id); ok && cb.OnClose != nil {
						cb.OnClose(now.paneID, t.index)
					}
				}).
				Children(func() {
					ui.Row().Style(s.Width(closeBox), s.Height(closeBox), s.Radius(theme.RadiusXS), s.Align(s.Center), s.Justify(s.Center), theme.ButtonTransition,
						s.TextColor(p.TextMuted), s.When(active, s.TextColor(p.TextSecondary)),
						inGroup(s.Background(p.FillSecondary), lift), s.GroupPressed(s.Background(p.Fill), lift)).
						Children(func() { ui.Icon(icons.Close).Style(s.Width(10.5), s.Height(10.5)) })
				})
		}, func() { ui.Box().Style(s.Width(8)) })
	})
	return row
}

func dot(ink s.Color) {
	ui.Box().Style(s.Width(6), s.Height(6), s.Radius(theme.RadiusPill), s.NoShrink(true), s.Background(ink))
}
