package chatpane

import (
	"fmt"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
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

// railMark is a mark of the rail: the prompt it goes to, by its place among the prompts.
type railMark struct {
	at int
	id string
}

// railInk is a mark's at rest.
var railInk = theme.Colors.TextMuted.Alpha(.5)

// renderRail marks the user's prompts down the edge of the timeline, the one being read longer.
func (v *view) renderRail(first *ui.Memo[int], viewport ui.Reader[ui.Size]) {
	s, p := v.s, v.p
	const pitch = 14
	active := ui.NewMemo(func() int {
		prompts := v.prompts.Get()
		if s.list == nil {
			return 0
		}
		if s.list.AtEnd() {
			return len(prompts) - 1
		}
		v.ids.Get()
		row, before := first.Get(), 0
		for before < len(prompts) && s.tl.at[prompts[before]] <= row {
			before++
		}
		return max(0, before-1)
	})
	ui.Show(func() bool {
		return !s.outline.open.Get() && len(v.prompts.Get()) > 1 && viewport.Get().Height >= 140
	}, func() {
		marks := ui.NewMemoFunc(func() []railMark {
			prompts := v.prompts.Get()
			var out []railMark
			for _, at := range railIndices(len(prompts), max(3, (int(viewport.Get().Height)-96)/pitch), active.Get()) {
				out = append(out, railMark{at, prompts[at]})
			}
			return out
		}, slices.Equal)
		ui.Column().Style(style.Position(style.Absolute), style.Right(2), style.Top(0), style.Bottom(0), style.Justify(style.Center)).PassThrough(true).Children(func() {
			ui.For(marks, func(m railMark) string { return m.id }, func(m railMark) {
				line := follow(s, func() string {
					if it := s.tl.byID[m.id]; it != nil {
						return messageLine(&it.Body)
					}
					return ""
				})
				lit := style.Of(style.Width(10), style.Background(p.TextPrimary))
				ui.ButtonBase().Style(style.Width(14), style.Height(pitch), style.Cursor(style.CursorPointer)).Group().
					Label(fmt.Sprintf("Go to prompt %d", m.at+1)).Tooltip(line).
					Children(func() {
						ui.Box().Style(style.Width(6), style.Height(2), style.Radius(theme.RadiusPill), style.Background(railInk),
							style.GroupHover(lit), style.GroupFocusWithin(lit), style.When(func() bool { return active.Get() == m.at }, lit))
					}).
					OnClick(func() { s.scrollToRow(m.id, style.Start) })
			})
		})
	})
}
