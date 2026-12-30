package bots

import (
	"cmp"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// The list may reorder or change status while the owner is answering.
type itemWalk struct {
	numbers []int
	total   int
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
	if pos[0] == 0 || at < 0 || at >= pos[1] {
		return
	}
	if at == len(w.numbers) {
		v.moreClosed(w)
		return
	}
	d.item, d.activity = w.numbers[at], nil
}

type closedPages struct {
	loading, failed bool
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
	p.loading, p.failed = true, false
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
		loaded := data.orderedItems("closed", "", 0)
		if cursor == "" {
			data.ClosedTotal = len(loaded)
		}
		panel := &v.s.Panel
		if panel.walk != w || panel.item != from || (panel.owner != "" && panel.owner != b.ID && panel.itemBot != b.ID) {
			return
		}
		if panel.groupRows == nil {
			panel.groupRows = map[string]int{}
		}
		panel.groupRows["closed"] = len(loaded)
		if w == nil {
			return
		}
		candidates := make(map[int]bool, len(rows))
		for _, it := range rows {
			candidates[it.Number] = true
		}
		for _, number := range w.numbers {
			delete(candidates, number)
		}
		for _, it := range loaded {
			if len(w.numbers) >= w.total {
				break
			}
			if candidates[it.Number] {
				w.numbers = append(w.numbers, it.Number)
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
