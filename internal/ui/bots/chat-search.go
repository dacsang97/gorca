package bots

import (
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const historyQueryMax = 200

type historySearch struct {
	query            string
	matches          map[string]bool
	waiting, loading bool // waiting is before the request, while the owner may still type
	more             int
	err              error
}

// historyMatches are the chats the host found for q.
func (d *DetailPanel) historyMatches(q string) map[string]bool {
	if h := d.history; h != nil && h.query == q {
		return h.matches
	}
	return nil
}

// searchHistory asks the host for the chats whose history has the query, once typing pauses,
// and notes how that goes. Each request owns its result: a late reply never replaces a newer
// query or another bot.
func (v *view) searchHistory(query func() string) {
	d := &v.s.Panel
	if v.cb.SearchChats == nil {
		d.history = nil
		return
	}
	c, cancel := ui.Current(), func() {}
	ui.OnCleanup(func() { cancel() })
	search := func(q string) {
		cancel()
		h := &historySearch{query: q, waiting: true}
		v.change(func() { d.history = h })
		cancel = c.After(220*time.Millisecond, func() {
			v.change(func() { h.waiting, h.loading = false, true })
			v.cb.SearchChats(v.bot(), q, func(ids []string, more int, err error) {
				matches := make(map[string]bool, len(ids))
				for _, id := range ids {
					matches[id] = true
				}
				v.change(func() { h.loading, h.err, h.more, h.matches = false, err, more, matches })
			})
		})
	}
	tooLong := func(q string) bool { return utf8.RuneCountInString(q) > historyQueryMax }
	ui.Watch(query, func(q, _ string) {
		switch h := d.history; {
		case q == "" || tooLong(q):
			cancel()
			if h != nil {
				v.change(func() { d.history = nil })
			}
		case h == nil || h.query != q || h.waiting:
			search(q)
		}
	})

	type status struct {
		note, problem string
	}
	ui.DynamicOn(v.read(func() status {
		h := d.history
		switch {
		case tooLong(query()):
			return status{note: fmt.Sprintf("Use up to %d characters to search history.", historyQueryMax)}
		case h == nil:
		case h.loading:
			return status{note: "Searching history…"}
		case h.err != nil:
			return status{problem: h.err.Error()}
		case h.more > 0:
			return status{note: fmt.Sprintf("%d more matches. Narrow your search.", h.more)}
		}
		return status{}
	}), func(at status) {
		switch {
		case at.problem != "":
			uikit.Button("Retry history search", v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Tooltip: at.problem}).
				Key("retry-history").OnClick(func() { search(ui.Untrack(query)) })
		case at.note != "":
			v.panelNote(at.note)
		}
	})
}
