package splittree

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// paneViews makes the panes of one workbench and holds what they share.
type paneViews struct {
	layout         *Layout
	cb             RenderCallbacks
	split, movable *ui.Memo[bool]
	zoomed         *ui.Memo[string]
	focused        *ui.Selector[string]
}

func newPaneViews(layout *Layout, arranged *ui.Memo[arrangement], cb RenderCallbacks) *paneViews {
	split := func() bool { root := arranged.Get().root; return root != nil && root.axis != "" }
	return &paneViews{
		layout: layout, cb: cb,
		split:   ui.NewMemo(split),
		movable: ui.NewMemo(func() bool { return split() && arranged.Get().zoomed == "" }),
		zoomed:  ui.NewMemo(func() string { return arranged.Get().zoomed }),
		focused: ui.NewSelector(rx.Derive(func() string {
			layout.Lock()
			defer layout.Unlock()
			return layout.FocusedPaneID
		}, &layout.Rev)),
	}
}

// changed runs a callback that may change the layout.
func (v *paneViews) changed(fn func()) {
	fn()
	v.layout.Rev.Touch()
}

// paneContent is what a pane holds.
type paneContent struct {
	tab    Tab
	hasTab bool // tab is the active one
	tabs   bool // it has any
	index  int
	copyID string
}

func (l *Layout) paneContent(id string) (paneContent, bool) {
	l.Lock()
	defer l.Unlock()
	n := l.FindPane(id)
	if n == nil {
		return paneContent{}, false
	}
	out := paneContent{copyID: n.CopyID(), index: n.ActiveTab, tabs: len(n.Tabs) > 0}
	if n.ActiveTab >= 0 && n.ActiveTab < len(n.Tabs) {
		out.tab, out.hasTab = n.Tabs[n.ActiveTab], true
		out.tab.BrowserPages = append([]BrowserPage(nil), out.tab.BrowserPages...)
	}
	return out, true
}

func (v *paneViews) render(id string) ui.Element {
	c, cb, p := ui.Current(), v.cb, v.cb.Palette
	var last paneContent
	content := rx.DeriveDeep(func() paneContent {
		// A pane that goes keeps what it showed until its elements go.
		if now, ok := v.layout.paneContent(id); ok {
			last = now
		}
		return last
	}, &v.layout.Rev)
	focused := func() bool { return v.focused.Is(id) }
	focus := func() {
		if cb.OnFocus != nil && !focused() {
			v.changed(func() { cb.OnFocus(id) })
		}
	}

	var box ui.Element
	preview := ui.NewSignal(noZone)
	box = ui.Column().Style(fill, s.Background(p.BgPanel)).
		PopoverMenu(func(menu *ui.Menu) {
			now, _ := v.layout.paneContent(id)
			if cb.ContinueInChat != nil && now.hasTab {
				if handOff := cb.ContinueInChat(now.tab); handOff != nil {
					menu.Item("Continue in chat").OnClick(handOff)
				}
			}
			menu.Item("Copy ID").OnClick(func() {
				if now, ok := v.layout.paneContent(id); ok {
					c.WriteClipboard(now.copyID)
				}
			})
		}).
		OnDragMove(func(drag paneDrag, at ui.Point) {
			if drag.source != id {
				preview.Set(paneDropZone(box, at))
			}
		}).
		OnDragOver(func(_ paneDrag, over bool) {
			if !over {
				preview.Set(noZone)
			}
		}).
		OnDrop(func(drag paneDrag, at ui.Point) {
			zone := paneDropZone(box, at)
			if drag.source == id || zone == noZone || !v.layout.movePane(paneDrop{source: drag.source, target: id, zone: zone}) {
				return
			}
			v.layout.Rev.Touch()
			if cb.OnChanged != nil {
				cb.OnChanged()
			}
		}).
		OnDrop(func(drag TabDrag, _ ui.Point) {
			if drag.SourcePaneID != id && cb.OnDropTab != nil {
				v.changed(func() { cb.OnDropTab(drag, id) })
			}
		})
	box.Children(func() {
		// The workspace tab strip already holds the launcher. Only split
		// panes need grip and zoom controls when they have no tabs.
		ui.Show(func() bool { return content.Get().tabs || v.split.Get() }, func() {
			v.header(id, content, focused, focus)
		})
		// Terminal and editor handlers take the press before a click can
		// propagate. Observe it without consuming their input.
		ui.Column().Style(fill).ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				focus()
			}
		}).Children(func() {
			if cb.RenderLeaf != nil {
				cb.RenderLeaf(Pane{ID: id, Focused: focused, Tab: func() (Tab, bool) {
					now := content.Get()
					return now.tab, now.hasTab
				}})
			}
		})
		ui.Show(func() bool { return preview.Get() != noZone }, func() {
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.Accent),
				s.Dynamic(func() s.Attr { return previewPlaces[preview.Get()] }))
		})
	})
	return box
}

var previewPlaces = map[paneZone]s.Attr{
	noZone:     {},
	paneCenter: s.Of(s.Left(0), s.Top(0), s.Right(0), s.Bottom(0)),
	paneLeft:   s.Of(s.Left(0), s.Top(0), s.Bottom(0), s.Width(s.Percent(50))),
	paneRight:  s.Of(s.Right(0), s.Top(0), s.Bottom(0), s.Width(s.Percent(50))),
	paneTop:    s.Of(s.Top(0), s.Left(0), s.Right(0), s.Height(s.Percent(50))),
	paneBottom: s.Of(s.Bottom(0), s.Left(0), s.Right(0), s.Height(s.Percent(50))),
}

// Choose the closest edge only in the outer quarter; the center swaps panes.
func paneDropZone(box ui.Element, at ui.Point) paneZone {
	x, y, ok := box.WindowToLocal(at.X, at.Y)
	bounds := box.LayoutBounds()
	if !ok || bounds.W <= 0 || bounds.H <= 0 || x < 0 || y < 0 || x >= bounds.W || y >= bounds.H {
		return noZone
	}
	x, y = x/bounds.W, y/bounds.H
	zone, nearest := paneCenter, float32(0.25)
	for i, distance := range [...]float32{x, 1 - x, y, 1 - y} {
		if distance < nearest {
			zone, nearest = paneLeft+paneZone(i), distance
		}
	}
	return zone
}

// revealed is attributes an element of a pane header shows while the pointer is
// over the header or the focus inside it.
func revealed(attrs ...s.Attr) s.Attr {
	return s.Of(s.GroupHover(attrs...), s.GroupFocusWithin(attrs...))
}

var (
	captionStyle = s.Of(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center), s.Padding(0, theme.Space2, 0, theme.Space2), s.Gap(theme.Space1))
	// The caption makes room for the grip at the center, or gives way to the
	// actions around it in a narrow pane.
	captionWide    = revealed(s.MaxWidth(s.Percent(50)), s.PaddingRight(theme.ControlSM/2+theme.Space1))
	captionCompact = revealed(s.Opacity(0))

	// The buttons stay in the tab order at rest, without reserving their width.
	actionsStyle   = s.Of(s.Height(theme.ControlSM-1), s.NoShrink(true), s.Align(s.Center), s.Position(s.Absolute), s.Right(0), s.Top(0), s.Opacity(0))
	actionsWide    = revealed(s.Position(s.Relative), s.Opacity(1))
	actionsCompact = revealed(s.Left(0), s.Justify(s.SpaceBetween), s.Opacity(1))
)

func (v *paneViews) header(id string, content *ui.Memo[paneContent], focused func() bool, focus func()) {
	cb, p := v.cb, v.cb.Palette
	hovered := ui.NewSignal(false)
	header := ui.Row().Group().Style(s.Height(theme.ControlSM), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Overflow(s.Clip),
		s.Background(p.BgPanel), s.TextColor(p.TextSecondary), s.BorderColor(p.BorderSubtle), s.BorderWidth(0, 0, 1, 0),
		s.When(focused, s.Background(p.BgSurface), s.TextColor(p.TextPrimary))).
		KeepFocus().OnHover(hovered.Set).OnClick(focus)
	size := header.Size()
	compact := ui.NewMemo(func() bool {
		return v.movable.Get() && size.Get().Width < 2*(4*theme.Space5+theme.ControlSM/2)
	})
	wide := func() bool { return v.movable.Get() && !compact.Get() }
	hasTab := func() bool { return content.Get().hasTab }

	header.Children(func() {
		ui.Row().Style(captionStyle, s.When(compact, captionCompact), s.When(wide, captionWide)).Children(func() {
			ui.Show(hasTab, func() {
				tab := func() Tab { return content.Get().tab }
				TabIcon{
					Palette: p, Tab: tab, Ink: rx.Const(p.TextMuted), Active: focused, Agent: cb.Agent, Shell: cb.Shell,
					Opacity: func() float32 {
						if focused() {
							return 1
						}
						return .76
					},
				}.Render()
				ui.Text(func() string {
					if title := tab().DisplayTitle(); title != "" {
						return title
					}
					return paneTabCaption(tab().Kind)
				}).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		})
		ui.Box().Style(s.When(wide, revealed(s.Grow(1))))
		v.actions(id, hasTab, compact)
		ui.Show(v.movable, func() { renderPaneGrip(p, id, hovered) })
	})
}

func paneTabCaption(kind TabKind) string {
	switch kind {
	case TabTerminal:
		return "Terminal"
	case TabChat:
		return "Agent Chat"
	case TabEditor:
		return "Editor"
	case TabDiff:
		return "Diff"
	case TabBrowser:
		return "Browser"
	default:
		return "Pane"
	}
}

func renderPaneGrip(p theme.Palette, paneID string, hovered *ui.Signal[bool]) {
	const height = theme.Space5
	dragging := ui.NewSignal(false)
	ui.Show(func() bool { return hovered.Get() || dragging.Get() }, func() {
		ui.Row().Style(s.Position(s.Absolute), s.Left(s.Percent(50)), s.Margin(0, 0, 0, -theme.ControlSM/2), s.Top((theme.ControlSM-1-height)/2), s.ZIndex(1),
			s.Width(theme.ControlSM), s.Height(height), s.Radius(theme.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
			s.Cursor(s.CursorGrab), s.TextColor(p.TextMuted), s.Hover(s.Background(p.BgHover), s.TextColor(p.TextPrimary)),
			s.When(dragging, s.Cursor(s.CursorGrabbing), s.Background(p.BgActive), s.TextColor(p.TextPrimary), s.Hover(s.Background(p.BgActive)))).
			Drag(paneDrag{source: paneID}).OnDragging(dragging.Set).Label("Move pane").Tooltip("Drag to move pane").
			Children(func() { ui.Icon(icons.Grip).Style(s.Width(14), s.Height(14)) })
	})
}

func (v *paneViews) actions(id string, hasTab func() bool, compact *ui.Memo[bool]) {
	cb, p := v.cb, v.cb.Palette
	button := func(icon *ui.SVG, props uikit.ActionIconProps, onClick func()) ui.Element {
		props.BoxSize, props.GlyphSize = theme.Space5, 14
		return uikit.StyleActionIcon(ui.ButtonBase().KeepFocus().FocusRing(true), icon, p, props).
			OnClick(func() { v.changed(onClick) })
	}
	ui.Row().Style(actionsStyle, s.When(compact, actionsCompact), s.When(rx.Not(compact.Get), actionsWide)).Children(func() {
		ui.Row().Children(func() {
			if cb.OnSplit != nil {
				button(icons.SplitRight, uikit.ActionIconProps{Title: "Split pane right"}, func() { cb.OnSplit(id, AxisHorizontal) })
				button(icons.SplitDown, uikit.ActionIconProps{Title: "Split pane down"}, func() { cb.OnSplit(id, AxisVertical) })
			}
		})
		ui.Row().Children(func() {
			if cb.OnZoom != nil {
				zoomed := func() bool { return v.zoomed.Get() == id }
				ui.Show(v.split, func() {
					button(nil, uikit.ActionIconProps{
						TitleFunc: func() string {
							if zoomed() {
								return "Restore pane layout"
							}
							return "Expand pane"
						},
						Glyph: func() *ui.SVG {
							if zoomed() {
								return icons.Unzoom
							}
							return icons.Zoom
						},
					}, func() { cb.OnZoom(id) })
				})
			}
			if cb.OnCloseTab != nil {
				ui.Show(hasTab, func() {
					button(icons.Close, uikit.ActionIconProps{Title: "Close active tab in pane"}, func() {
						if now, ok := v.layout.paneContent(id); ok && now.hasTab {
							cb.OnCloseTab(id, now.index)
						}
					}).Style(s.Focused(s.TextColor(p.Danger.Alpha(.75))), s.Hover(s.TextColor(p.Danger)), s.Pressed(s.TextColor(p.Danger)))
				})
			}
		})
	})
}
