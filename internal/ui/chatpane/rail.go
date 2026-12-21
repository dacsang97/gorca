package chatpane

import (
	"fmt"
	"sort"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Sample long conversations evenly, keeping both ends and the prompt being read.
func railIndices(total, capacity, active int) []int {
	n := min(total, capacity, 20)
	if n < 2 {
		return nil
	}
	marks := make([]int, n)
	for i := range marks {
		marks[i] = (i*(total-1) + (n-1)/2) / (n - 1)
	}
	if n > 2 && active > 0 && active < total-1 {
		nearest := (active*(n-1) + (total-1)/2) / (total - 1)
		marks[min(n-2, max(1, nearest))] = active
	}
	return marks
}

func (s *SessionState) renderRail(c *ui.Context, first, height int, p theme.Palette) {
	prompts := s.tl.prompts
	if s.outline.open || len(prompts) < 2 || height < 140 {
		return
	}
	active := max(0, sort.SearchInts(prompts, first+1)-1)
	if s.list.AtEnd() {
		active = len(prompts) - 1
	}
	const pitch = 14
	marks := railIndices(len(prompts), max(3, (height-96)/pitch), active)
	ui.Column(c.Key("prompt-rail")).Absolute().Right(2).Top(0).Bottom(0).Justify(ui.Center).PassThrough().Children(func() {
		for _, idx := range marks {
			row := prompts[idx]
			it := s.tl.rows[row]
			b := ui.ButtonBase(c.Key(it.ItemID)).Size(14, pitch).Label(fmt.Sprintf("Go to prompt %d", idx+1)).Tooltip(messageLine(&it.Body)).Cursor(ui.CursorPointer)
			width, ink := float32(6), p.TextMuted.Alpha(.5)
			if idx == active || b.Hovered() || b.Focused() {
				width, ink = 10, p.TextPrimary
			}
			b.Children(func() { ui.Box(c).Size(width, 2).Radius(theme.RadiusPill).Background(ink) })
			if b.Clicked() {
				s.list.ScrollTo(row, ui.Start)
			}
		}
	})
}
