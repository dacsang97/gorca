package splittree

import (
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// DisplayTitle removes terminal status decorations before showing a tab's title in chrome.
func (t Tab) DisplayTitle() string {
	return theme.NormalizeTerminalTitle(theme.CleanDisplayText(t.Title))
}

type paneDrag struct{ source string }

// TabDrag is the typed drag payload for dragging tabs within or across panes.
type TabDrag struct {
	SourcePaneID string
	TabIndex     int
	TabID        string
}

// Pane is what RenderLeaf shows. Its functions are followed, and read the pane
// as it is now, wherever it moved in the tree.
type Pane struct {
	ID      string
	Focused func() bool
	// Tab returns a copy of the active tab, or false while the pane has none.
	Tab func() (Tab, bool)
}

type RenderCallbacks struct {
	Palette theme.Palette
	// RenderLeaf makes the content of a pane, once for as long as the pane is
	// in the tree.
	RenderLeaf func(pane Pane)
	OnFocus    func(paneID string)
	OnSplit    func(paneID string, axis Axis)
	OnZoom     func(paneID string)
	OnCloseTab func(paneID string, index int)
	OnDropTab  func(drag TabDrag, dstPaneID string)
	// OnChanged runs after the user changed the tree itself: a divider was
	// dragged or a pane moved.
	OnChanged func()
	// OnDividerMove runs for each user edit, before the next layout.
	OnDividerMove func()
	// Agent and Shell are followed.
	Agent func(Tab) string
	Shell func(Tab) string
	// ContinueInChat returns what hands a terminal tab's agent conversation to
	// a chat, or nil for a tab that has no such hand-off. It is asked as the
	// menu opens.
	ContinueInChat func(Tab) func()
}

var fill = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))

// Render shows the tree of the layout and follows layout.Rev, which it touches
// after each callback that may change the layout. A pane keeps its elements for
// as long as its ID is in the tree.
func Render(layout *Layout, cb RenderCallbacks) {
	if layout == nil {
		return
	}
	c := ui.Current()
	w := newWorkbench(layout)
	drag := &dividerDrag{onMove: cb.OnDividerMove, changed: func() {
		layout.Rev.Touch()
		if cb.OnChanged != nil {
			cb.OnChanged()
		}
	}}
	v := newPaneViews(layout, w.arrangement, cb)

	ui.Box().Style(fill, s.Overflow(s.Clip)).ObserveInput(func(ev ui.InputEvent) {
		if ev.Button != 0 {
			return
		}
		switch ev.Kind {
		case ui.InputPointerDown:
			drag.held = true
		case ui.InputPointerUp:
			// The release may still move the divider: end after it.
			if drag.dirty {
				c.Post(drag.end)
			} else {
				drag.held = false
			}
		}
	}).Children(func() {
		w.tree = ui.Box().Style(fill)
		w.zoom = ui.Box().Style(fill)
		w.pool = ui.Box().Style(s.Position(s.Absolute), s.Width(0), s.Height(0))
		ui.For(func() []splitItem { return w.arrangement.Get().splits() }, func(i splitItem) string { return i.key }, func(i splitItem) {
			w.addSplit(i.key, func() (el, first, second ui.Element) { return renderSplit(layout, i, cb.Palette, drag) })
		})
		ui.For(func() []string { return w.arrangement.Get().panes() }, func(id string) string { return id }, func(id string) {
			w.addPane(id, func() ui.Element { return v.render(id) })
		})
		ui.WatchFunc(w.arrangement.Get, func(_, _ arrangement) { w.sync() }, nil)
	})
}

// dividerDrag reports a drag of a divider once, as it ends.
type dividerDrag struct {
	held, dirty bool
	onMove      func()
	changed     func()
}

func (d *dividerDrag) moved() {
	if d.onMove != nil {
		d.onMove()
	}
	if d.dirty = true; !d.held {
		d.end()
	}
}

func (d *dividerDrag) end() {
	d.held = false
	if d.dirty {
		d.dirty = false
		d.changed()
	}
}

func renderSplit(layout *Layout, item splitItem, p theme.Palette, drag *dividerDrag) (el, first, second ui.Element) {
	shown := DefaultPercent
	percent := rx.Mirror(func() float32 {
		layout.Rev.Track()
		layout.withSplit(item.key, func(n *Node) { shown = ClampPercent(n.Percent) })
		return shown
	})
	build := ui.SplitPercent
	if item.axis == AxisVertical {
		build = ui.SplitVerticalPercent
	}
	slot := func(el *ui.Element) func() { return func() { ui.Box().Style(fill).Ref(el) } }
	el = ui.Box().Style(fill).Children(func() {
		p.PaneSplitAccent(build, percent, slot(&first), slot(&second)).
			Limits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).Reset(DefaultPercent).
			OnChange(func() {
				v := ClampPercent(percent.Peek())
				percent.Set(v)
				layout.withSplit(item.key, func(n *Node) { n.Percent = v })
				drag.moved()
			})
	})
	return el, first, second
}
