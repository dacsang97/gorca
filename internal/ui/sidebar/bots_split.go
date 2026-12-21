package sidebar

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

const (
	// botsMinHeight keeps the Bots header and about one bot row when the seam is dragged up.
	botsMinHeight = 88
	// projectsMinListHeight keeps about three project rows under the Projects header.
	projectsMinListHeight = 120
	// botsMaxStoredHeight bounds a saved Bots height, so a bad value cannot hide Projects.
	botsMaxStoredHeight = 4000
	// botsDefaultCapPercent is the Bots section's share of the sidebar until the seam is dragged.
	botsDefaultCapPercent = 40
	sectionHeaderHeight   = 30
	// botsKeyStep is how far one arrow key press moves the focused seam.
	botsKeyStep = 8
)

// botsDrag is a drag of the Bots/Projects seam in progress.
type botsDrag struct {
	active bool
	// target follows the pointer unclamped, so the seam catches up with it after a limit.
	target float32
}

// botsHeightLimit is the tallest Bots section now: its height plus what the Projects list can give
// up above its minimum.
func botsHeightLimit(botsHeight, projectsListHeight float32) float32 {
	return max(botsMinHeight, botsHeight+projectsListHeight-projectsMinListHeight)
}

// clampBotsHeight keeps a dragged Bots height between its minimum and what Projects can give up.
func clampBotsHeight(want, botsHeight, projectsListHeight float32) float32 {
	return min(max(want, botsMinHeight), botsHeightLimit(botsHeight, projectsListHeight), botsMaxStoredHeight)
}

// botsShown reports whether the Bots section shares the column with Projects.
func botsShown(cb Callbacks) bool { return cb.RenderBots != nil }

// projectsFolded reports a folded Projects section. Projects folds only while Bots shows, so the
// list always comes back when bots go away.
func (s *State) projectsFolded(cb Callbacks) bool { return botsShown(cb) && s.ProjectsFolded }

// renderBotsSplit wraps the Bots section so the seam under it drags to split the column's height.
// Until it is dragged the section takes its content's height, up to a share of the sidebar; a
// saved height is a cap, never a fixed size. Folded Projects leaves Bots the whole height, and
// either fold leaves no seam to drag.
func renderBotsSplit(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	projectsFolded := s.projectsFolded(cb)
	wrap := ui.Column(c.Key("bots-split")).FillWidth().MinWidth(0).Clip()
	switch {
	case cb.BotsFolded:
		wrap.Shrink(0)
	case projectsFolded:
		wrap.Grow(1).MinHeight(0)
	case s.BotsHeight > 0:
		wrap.MaxHeight(min(max(s.BotsHeight, botsMinHeight), botsMaxStoredHeight)).MinHeight(sectionHeaderHeight)
	default:
		wrap.MaxHeightPercent(botsDefaultCapPercent).MinHeight(sectionHeaderHeight)
	}
	height := wrap.Bounds().H
	wrap.Children(func() {
		cb.RenderBots(c)
		if cb.BotsFolded || projectsFolded {
			s.botsDrag = botsDrag{}
			theme.HDivider(c, p.BorderSubtle)
			return
		}
		handle := ui.Column(c.Key("bots-resize")).FillWidth().Height(7).Shrink(0).Justify(ui.End).
			Cursor(ui.CursorResizeRow).Label("Resize bots and projects").Role(ui.RoleSeparator).
			Value(fmt.Sprint(int(height))).Focusable().FocusRing(false).
			Tooltip("Drag to resize · double-click to reset")
		// Up and Down move the focused seam a step, as a drag would, within the same limits.
		step := func(d float32) {
			s.BotsHeight = clampBotsHeight(height+d, height, s.projectsListHeight)
			saveOptions(cb)
		}
		handle.OnShortcut(0, ui.KeyUp, func() { step(-botsKeyStep) })
		handle.OnShortcut(0, ui.KeyDown, func() { step(botsKeyStep) })
		_, dy, pressed := handle.Dragged()
		switch {
		case pressed:
			if !s.botsDrag.active {
				s.botsDrag = botsDrag{active: true, target: height}
			}
			if dy != 0 {
				s.botsDrag.target += dy
				s.BotsHeight = clampBotsHeight(s.botsDrag.target, height, s.projectsListHeight)
			}
		case s.botsDrag.active:
			s.botsDrag = botsDrag{}
			saveOptions(cb)
		}
		if handle.DoubleClicked() {
			// Back to the content-sized default share.
			s.BotsHeight = 0
			s.botsDrag = botsDrag{}
			saveOptions(cb)
		}
		line := p.BorderSubtle
		if pressed || handle.Hovered() || handle.FocusVisible() {
			line = p.Accent.Alpha(0.45)
		}
		handle.Children(func() { ui.Box(c).FillWidth().Height(1).Background(line) })
	})
}
