package sidebar

import (
	"strconv"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// botsMinHeight keeps the Bots header and about one bot row when the seam is dragged up.
	botsMinHeight = 98
	// projectsMinListHeight keeps about three project rows under the Projects header.
	projectsMinListHeight = 120
	// botsMaxStoredHeight bounds a saved Bots height, so a bad value cannot hide Projects.
	botsMaxStoredHeight = 4000
	// botsDefaultCapPercent is the Bots section's share of the sidebar until the seam is dragged.
	botsDefaultCapPercent = 40
	sectionHeaderHeight   = uikit.SidebarHeaderH
	// botsKeyStep is how far one arrow key press moves the focused seam.
	botsKeyStep = 8
)

// botsDrag is a drag of the Bots/Projects seam in progress.

// up above its minimum.
func botsHeightLimit(botsHeight, projectsListHeight float32) float32 {
	return max(botsMinHeight, botsHeight+projectsListHeight-projectsMinListHeight)
}

// clampBotsHeight keeps a dragged Bots height between its minimum and what Projects can give up.
func clampBotsHeight(want, botsHeight, projectsListHeight float32) float32 {
	return min(max(want, botsMinHeight), botsHeightLimit(botsHeight, projectsListHeight), botsMaxStoredHeight)
}

// botsShown reports whether the Bots section shares the column with Projects.

// botsSplit wraps the Bots section so the seam under it drags to split the column's height. Until
// it is dragged the section takes its content's height, up to a share of the sidebar; a saved
// height is a cap, never a fixed size. Folded Projects leaves Bots the whole height, and either
// fold leaves no seam to drag.
func (v *view) botsSplit() {
	st, p := v.s, v.p
	wrap := ui.Column().Style(fillWidth, style.MinWidth(0), style.Overflow(style.Clip), style.Dynamic(func() style.Attr {
		switch {
		case v.botsFolded():
			return style.NoShrink(true)
		case v.projectsFolded():
			return style.Of(style.Grow(1), style.MinHeight(0))
		case st.BotsHeight > 0:
			return style.Of(style.MaxHeight(min(max(st.BotsHeight, botsMinHeight), botsMaxStoredHeight)), style.MinHeight(sectionHeaderHeight))
		}
		return style.Of(style.MaxHeight(style.Percent(botsDefaultCapPercent)), style.MinHeight(sectionHeaderHeight))
	}))
	wrap.Children(func() {
		v.cb.RenderBots()
		ui.Show(func() bool { return v.botsFolded() || v.projectsFolded() }, func() { theme.HDivider(p.BorderSubtle) }, func() { v.sectionSeam(wrap, "Resize bots and projects", 1, &st.BotsHeight) })
	})
}

// seamLine is the seam under the pointer or with the focus.
var seamLine = theme.Colors.Accent.Alpha(0.45)

// sectionSeam is the line between wrap, a section whose height is capped, and Projects: dragging it
// moves height between the two. dir is 1 for a section above Projects, whose seam is its lower edge,
// and -1 for one below. saved is the cap it sets; 0 is the content-sized default.
func (v *view) sectionSeam(wrap ui.Element, label string, dir float32, saved *float32) {
	st, p := v.s, v.p
	height := func() float32 { return wrap.Bounds().H }
	resize := func(want float32) {
		list := float32(0)
		if v.projectsBody != (ui.Element{}) {
			list = max(v.projectsBody.Bounds().H-sectionHeaderHeight, 0)
		}
		*saved = clampBotsHeight(want, height(), list)
		st.Rev.Touch()
	}
	// Up and Down move the focused seam a step, as a drag would, within the same limits.
	step := func(d float32) {
		resize(height() + dir*d)
		saveOptions(v.cb)
	}
	dragging := ui.NewSignal(false)
	// start is where the pointer took the seam and the height it took it at, so
	// the seam catches up with the pointer after a limit.
	var startY, startHeight float32
	moved := false
	extent := wrap.Size()
	edge := style.End
	if dir < 0 {
		edge = style.Start
	}
	handle := ui.Column().Group().Style(fillWidth, style.Height(7), style.NoShrink(true), style.Justify(edge), style.Cursor(style.CursorResizeRow)).
		Label(label).Role(ui.RoleSeparator).Value(func() string { return strconv.Itoa(int(extent.Get().Height)) }).
		Focusable().FocusRing(false).Tooltip("Drag to resize · double-click to reset").
		OnShortcut(0, ui.KeyUp, func() { step(-botsKeyStep) }).OnShortcut(0, ui.KeyDown, func() { step(botsKeyStep) })
	handle.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			if e.Button != 0 {
				return
			}
			if e.Clicks == 2 {
				// Back to the content-sized default share.
				dragging.Set(false)
				*saved = 0
				st.Rev.Touch()
				saveOptions(v.cb)
				return
			}
			startY, startHeight, moved = e.Window.Y, height(), false
			dragging.Set(true)
		case ui.PointerMove:
			if moved = moved || e.Window.Y != startY; moved && dragging.Peek() {
				resize(startHeight + dir*(e.Window.Y-startY))
			}
		case ui.PointerRelease, ui.PointerCancel:
			if dragging.Peek() {
				dragging.Set(false)
				saveOptions(v.cb)
			}
		}
	})
	handle.Children(func() {
		ui.Box().Style(fillWidth, style.Height(1), style.Background(p.BorderSubtle), style.GroupHover(style.Background(seamLine)),
			style.When(func() bool { return dragging.Get() || handle.FocusVisible() }, style.Background(seamLine)))
	})
}
