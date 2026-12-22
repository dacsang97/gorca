package tabstrip

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// flyout is a panel that opens beside a row of the popover. It is a popover
// of its own rather than a submenu: a menu takes the letters typed in it to
// find its items, and the panel's fields need them.
type flyout struct {
	open *ui.Signal[bool]
	// panel and focus are set while it shows; focus gives it the keys.
	panel ui.Element
	focus func()
	// keys says the keyboard opened it, so it takes the focus.
	keys bool
}

// flyouts opens and closes the flyouts of a menu as the pointer goes over its rows.
type flyouts struct {
	c     *ui.Context
	shown *flyout
	// at is where the pointer last was over the rows.
	at     ui.Point
	cancel func()
}

// aimGrace is how long a flyout stays open while the pointer heading for it
// rests on another row.
const aimGrace = 300 * time.Millisecond

func (f *flyouts) init() {
	f.c = ui.Current()
	ui.OnCleanup(f.stopAim)
}

// row makes a row of the menu; panel is its flyout, nil for a row without.
func (f *flyouts) row(panel *flyout, content func()) {
	box := ui.Column().Style(s.Width(s.Fill)).Children(content)
	box.OnPointerMove(func(x, y float32) {
		r := box.LayoutBounds()
		f.over(panel, ui.Point{X: r.X + x, Y: r.Y + y})
	}).OnHover(func(in bool) {
		if !in {
			f.stopAim()
		}
	})
}

func (f *flyouts) over(panel *flyout, at ui.Point) {
	from := f.at
	f.at = at
	f.stopAim()
	if panel == f.shown {
		return
	}
	if f.shown != nil && f.shown.open.Peek() && headsFor(f.shown.panel.LayoutBounds(), from, at) {
		f.cancel = f.c.After(aimGrace, func() {
			f.cancel = nil
			f.show(panel)
		})
		return
	}
	f.show(panel)
}

func (f *flyouts) stopAim() {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
}

func (f *flyouts) show(panel *flyout) {
	if f.shown != nil && f.shown != panel {
		f.shown.open.Set(false)
	}
	f.shown = panel
	if panel != nil {
		panel.open.Set(true)
	}
}

// enter opens panel for the keyboard, which goes on in it.
func (f *flyouts) enter(panel *flyout) {
	f.stopAim()
	if panel.open.Peek() {
		panel.focus()
		return
	}
	panel.keys = true
	f.show(panel)
}

// headsFor reports whether the pointer going from from to to heads for r: to
// is between the lines from from to the ends of r's edge facing it.
func headsFor(r ui.Rect, from, to ui.Point) bool {
	edge := r.X
	if from.X > r.X+r.W {
		edge = r.X + r.W
	} else if from.X >= r.X {
		return false
	}
	along := (to.X - from.X) / (edge - from.X)
	if along <= 0 || along > 1 {
		return false
	}
	return to.Y >= from.Y+(r.Y-from.Y)*along && to.Y <= from.Y+(r.Y+r.H-from.Y)*along
}
