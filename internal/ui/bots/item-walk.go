package bots

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// Only mounted rows participate; folded sections and clipped tails are skipped.
type itemRowFocus struct {
	groups map[string]func() []Item
	rows   map[int]ui.Element
}

var itemGroupOrder = [...]string{"needs_you", "working", "waiting", "planned", "snoozed", "stale", "closed"}

func (f *itemRowFocus) edge(start, dir int) int {
	for i := start; i >= 0 && i < len(itemGroupOrder); i += dir {
		if get := f.groups[itemGroupOrder[i]]; get != nil {
			if rows := get(); len(rows) > 0 {
				return rows[choose(dir > 0, 0, len(rows)-1)].Number
			}
		}
	}
	return 0
}

func (f *itemRowFocus) focus(number int) bool {
	if row, ok := f.rows[number]; ok {
		row.Focus()
		return true
	}
	return false
}

func (f *itemRowFocus) restore(number int, walk *itemWalk) {
	if f.focus(number) {
		return
	}
	if at := walk.position(number)[0]; at > 0 {
		for _, n := range walk.numbers[at:] {
			if f.focus(n) {
				return
			}
		}
		for i := at - 2; i >= 0; i-- {
			if f.focus(walk.numbers[i]) {
				return
			}
		}
	}
	f.focus(f.edge(len(itemGroupOrder)-1, -1))
}

func (f *itemRowFocus) move(group string, number int, key ui.Key, search bool) bool {
	if key != ui.KeyHome && key != ui.KeyEnd && key != ui.KeyUp && key != ui.KeyDown {
		return false
	}
	rows := f.groups[group]()
	switch key {
	case ui.KeyHome:
		return f.focus(rows[0].Number)
	case ui.KeyEnd:
		return f.focus(rows[len(rows)-1].Number)
	}
	dir := choose(key == ui.KeyDown, 1, -1)
	at := slices.IndexFunc(rows, func(it Item) bool { return it.Number == number }) + dir
	if at >= 0 && at < len(rows) {
		return f.focus(rows[at].Number)
	}
	return search && f.focus(f.edge(slices.Index(itemGroupOrder[:], group)+dir, dir))
}

// The list may reorder or change status while the owner is answering.
type itemWalk struct {
	numbers  []int
	total    int
	focus    string
	announce int
}

func (d *Detail) orderedItems(group, query string, now int64) []Item {
	var list []Item
	for _, it := range d.Items {
		if classifyPanelItem(it, now) == group && (query == "" || matchesItemQuery(it, query)) {
			list = append(list, it)
		}
	}
	slices.SortFunc(list, func(a, b Item) int {
		if group == "snoozed" {
			return cmp.Or(cmp.Compare(*a.SnoozedUntil, *b.SnoozedUntil), cmp.Compare(b.Number, a.Number))
		}
		if itemIsUnseen(a) != itemIsUnseen(b) {
			if itemIsUnseen(a) {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(itemActivityAt(b), itemActivityAt(a)), cmp.Compare(b.Number, a.Number))
	})
	return list
}

func (d *Detail) groupTotal(group, query string, loaded int) int {
	if group == "closed" && query == "" {
		return max(loaded, d.ClosedTotal)
	}
	return loaded
}

func (d *Detail) newWalk(it Item, query string) *itemWalk {
	now := time.Now().UnixMilli()
	group := classifyPanelItem(it, now)
	rows := d.orderedItems(group, query, now)
	w := &itemWalk{numbers: make([]int, len(rows)), total: d.groupTotal(group, query, len(rows))}
	for i, row := range rows {
		w.numbers[i] = row.Number
	}
	return w
}

func (w *itemWalk) position(number int) [2]int {
	if w == nil {
		return [2]int{}
	}
	return [2]int{slices.Index(w.numbers, number) + 1, w.total}
}

func (v *view) stepItem(number, delta int) {
	d := &v.s.Panel
	w := d.walk
	pos := w.position(number)
	at := pos[0] - 1 + delta
	if pos[0] == 0 || d.item != number {
		return
	}
	if at < 0 || at >= pos[1] {
		ui.Current().Announce(choose(at < 0, "First item", "Last item"))
		return
	}
	if v.walkPending(w) {
		return
	}
	if at == len(w.numbers) {
		v.moreClosed(w)
		return
	}
	if p := v.detail().closedPages; p != nil && p.walk == w {
		p.failed = false
	}
	d.item, d.activity = w.numbers[at], nil
	w.announce = d.item
}

// Announce only committed steps, not the first open or a background refresh.
func (v *view) announceItem(number int, item func() Item) {
	w := v.s.Panel.walk
	if w == nil {
		return
	}
	ctx := ui.Current()
	if w.announce == number {
		w.announce = 0
		pos := w.position(number)
		ctx.Announce(fmt.Sprintf("Item %d of %d: %s", pos[0], pos[1], ui.Untrack(item).Title))
	}
}

func (v *view) walkPending(w *itemWalk) bool {
	p := v.detail().closedPages
	return p != nil && p.walk == w && p.loading
}

type closedPages struct {
	loading, failed bool
	walk            *itemWalk
}

// Keep loaded history across an ordinary poll, without duplicating reopened items.
func (d *Detail) refreshItems(next *Detail) {
	old := d.Items
	d.Items = next.Items
	if d.closedPages == nil || next.ClosedTotal <= lenClosed(next.Items) {
		d.closedPages = nil
		d.ClosedTotal, d.ClosedCursor = next.ClosedTotal, next.ClosedCursor
		return
	}
	d.ClosedTotal = next.ClosedTotal
	known := make(map[int]bool, len(next.Items))
	for _, it := range next.Items {
		known[it.Number] = true
	}
	for _, it := range old {
		if !known[it.Number] && classifyPanelItem(it, 0) == "closed" {
			d.Items = append(d.Items, it)
		}
	}
}

func lenClosed(items []Item) int {
	n := 0
	for _, it := range items {
		if classifyPanelItem(it, 0) == "closed" {
			n++
		}
	}
	return n
}

func (v *view) closedPageStatus() {
	ui.Show(func() bool { p := v.detail().closedPages; return p != nil && (p.loading || p.failed) }, func() {
		v.panelNote(func() string {
			if p := v.detail().closedPages; p != nil && p.failed {
				return "Could not load closed items. Try again."
			}
			return "Loading closed items…"
		})
	})
}

func (v *view) moreClosed(w *itemWalk) {
	if v.cb.LoadClosedItems == nil {
		return
	}
	b := v.bot()
	d := v.detail()
	if d.closedPages == nil {
		d.closedPages = &closedPages{}
	}
	p := d.closedPages
	if p.loading {
		return
	}
	p.loading, p.failed, p.walk = true, false, w
	from := v.s.Panel.item
	v.cb.LoadClosedItems(b, d.ClosedCursor, func(rows []Item, cursor string, err error) {
		data := v.s.Detail(b.ID)
		if data.closedPages != p {
			return
		}
		defer v.s.Rev.Touch()
		p.loading, p.failed = false, err != nil
		if err != nil {
			return
		}
		data.ClosedCursor = cursor
		for _, it := range rows {
			if it.BotID == b.ID && classifyPanelItem(it, 0) == "closed" && findItem(data, it.Number) == nil {
				data.Items = append(data.Items, it)
			}
		}
		loaded := lenClosed(data.Items)
		if cursor == "" {
			data.ClosedTotal = loaded
		}
		panel := &v.s.Panel
		if panel.walk != w || panel.item != from || (panel.owner != "" && panel.owner != b.ID && panel.itemBot != b.ID) {
			return
		}
		if panel.groupRows == nil {
			panel.groupRows = map[string]int{}
		}
		panel.groupRows["closed"] = loaded
		if w == nil {
			return
		}
		// Extend in host page order, not the live list's order after a poll.
		known := make(map[int]bool, len(w.numbers))
		for _, number := range w.numbers {
			known[number] = true
		}
		for _, it := range rows {
			if len(w.numbers) >= w.total {
				break
			}
			if !known[it.Number] && it.BotID == b.ID && classifyPanelItem(it, 0) == "closed" {
				w.numbers = append(w.numbers, it.Number)
				known[it.Number] = true
			}
		}
		if cursor == "" {
			w.total = len(w.numbers)
		}
		if w.position(from)[0] < len(w.numbers) {
			v.stepItem(from, 1)
		}
	})
}
