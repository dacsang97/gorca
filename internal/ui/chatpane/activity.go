package chatpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A run uses its first member's list position, but has its own disclosure
// key so opening a command never changes the state of the whole run.
type workRun struct {
	key    string
	counts foldCount
	last   *orcarpc.ChatItem
}

// A failed or still-running command needs its own line. A settled turn
// already has a disclosure: opening it should show all its steps directly.
func (t *timeline) activityMember(it *orcarpc.ChatItem) bool {
	b := &it.Body
	if b.State != "completed" || t.foldable[it.TurnItemID()] || it.ParentItemID != "" {
		return false
	}
	if b.Kind == "message" {
		return b.Role == "reasoning"
	}
	if b.Kind != "tool-call" || (b.ExitCode != nil && *b.ExitCode != 0) || len(t.children[it.ItemID]) > 0 {
		return false
	}
	kind := toolKinds[strings.ToLower(b.Name)]
	return kind != toolAgent && kind != toolPlan
}

// Compact in place before assigning list indexes. Expanded members stay
// individual virtualized rows, even for runs containing hundreds of calls.
func (t *timeline) groupActivity(expanded map[string]bool) {
	rows := t.rows
	t.rows = rows[:0]
	for len(rows) > 0 {
		first := rows[0]
		var counts foldCount
		var last *orcarpc.ChatItem
		n := 0
		for n < len(rows) && rows[n].TurnItemID() == first.TurnItemID() && t.activityMember(rows[n]) {
			it := rows[n]
			counts.add(it)
			if it.Body.Kind == "tool-call" {
				last = it
			}
			n++
		}
		if n < 2 || last == nil {
			n = max(n, 1)
			t.rows = append(t.rows, rows[:n]...)
		} else {
			if t.activity == nil {
				t.activity = make(map[string]*workRun)
			}
			run := &workRun{key: first.ItemID + "\x00activity", counts: counts, last: last}
			t.foldable[run.key] = true
			for _, member := range rows[:n] {
				t.activity[member.ItemID] = run
			}
			if expanded[run.key] {
				t.rows = append(t.rows, rows[:n]...)
			} else {
				t.rows = append(t.rows, first)
			}
		}
		rows = rows[n:]
	}
}

func (v *view) renderTimelineItem(id string) {
	s := v.s
	if v.cb.BotName == nil {
		v.renderItem(id, false)
		return
	}
	// A previously lone row can become a run head when the next call lands.
	ui.DynamicOn(follow(s, func() string {
		if run := s.tl.activity[id]; run != nil {
			return run.key
		}
		return ""
	}).Get, func(key string) {
		if key == "" {
			ui.DynamicOn(follow(s, func() botUpdate { return s.tl.updates[id] }).Get, func(u botUpdate) {
				if u.number != 0 {
					v.renderUpdate(u)
				} else {
					v.renderItem(id, false)
				}
			})
			return
		}
		member := func() {
			ui.Column().Style(style.Width(style.Fill), style.PaddingLeft(rowIndent)).Children(func() { v.renderItem(id, false) })
		}
		if foldRow(key) != id {
			member()
			return
		}
		open := follow(s, func() bool { return s.open(key, false) })
		v.renderActivityHeader(id, key, open)
		ui.Show(open, member)
	})
}

func (v *view) renderActivityHeader(id, key string, open *ui.Memo[bool]) {
	s, p := v.s, v.p
	counts := follow(s, func() foldCount {
		if run := s.tl.activity[id]; run != nil {
			return run.counts
		}
		return foldCount{}
	})
	label := ui.NewMemo(func() string { return counts.Get().summary() })
	rowLine(label.Get, true).Style(style.MinHeight(theme.ControlMD), style.FocusVisible(style.Background(p.FillTertiary))).
		OnClick(func() { s.toggle(key, false) }).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(rowGap)).Children(func() {
			ui.Icon(icons.Layers).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.SingleLine(true), rowInk(p.TextSecondary, p.TextPrimary))
			chevron(open, p)
			ui.Show(func() bool { return !open.Get() }, func() {
				preview := follow(s, func() string {
					run := s.tl.activity[id]
					if run == nil {
						return ""
					}
					tool := s.derive(run.last).tool
					if tool.kind == toolShell && tool.target != "" {
						return firstLine(tool.target)
					}
					return firstLine(tool.verb("completed") + " " + tool.target)
				})
				ui.Text(preview).Style(style.FontSize(theme.FontSM), style.SingleLine(true), style.MinWidth(0), style.Shrink(1),
					style.Ellipsis("…"), rowInk(p.TextMuted, p.TextSecondary)).Tooltip(preview.Get)
			})
		})
	})
}
