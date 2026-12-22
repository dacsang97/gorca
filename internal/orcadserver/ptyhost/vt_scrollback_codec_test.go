package ptyhost

import (
	"slices"
	"testing"
)

func TestScrollbackRowRoundTrip(t *testing.T) {
	want := []vtCell{
		{ch: 'a', sgrID: 17, linkID: 3},
		{ch: '世', sgrID: 42},
		{sgrID: 42, wideCont: true},
		{ch: -9, sgrID: 7, linkID: 11}, // interned grapheme cluster id
		{ch: 0x10ffff},
		{ch: 0x7f},
		{ch: 0x80},
		{ch: ' '},
		{ch: ' ', sgrID: 1 << 20, linkID: 1 << 20}, // a styled blank is content
		{ch: ' '},
		{ch: ' '},
	}
	used := usedCells(want)
	if used != len(want)-2 {
		t.Fatalf("used cells = %d, want %d", used, len(want)-2)
	}
	got := decodeVTRowInto(appendVTRow(nil, want[:used]), len(want), nil)
	if !slices.Equal(got, want) {
		t.Fatalf("round trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestScrollbackPushCopiesBeforeRecyclingBacking(t *testing.T) {
	var ring scrollbackRing
	row := makeBlankRow(8, 0)
	row[0].ch = 'a'
	recycled := ring.Push(row, false)
	if len(recycled) != len(row) {
		t.Fatalf("recycled row len = %d, want %d", len(recycled), len(row))
	}
	recycled[0].ch = 'z'
	got := ring.At(0).cells
	if got[0].ch != 'a' {
		t.Fatalf("stored row changed with recycled backing: got %q", got[0].ch)
	}
}

func TestScrollbackCompressedRingKeepsEvictionOrder(t *testing.T) {
	var ring scrollbackRing
	const total = maxRetainedScrollback + 7
	for i := range total {
		row := makeBlankRow(4, 0)
		row[0].ch = rune('a' + i%26)
		row[1].ch = rune('0' + i%10)
		ring.Push(row, i%3 == 0)
	}
	if ring.Len() != maxRetainedScrollback {
		t.Fatalf("ring len = %d, want %d", ring.Len(), maxRetainedScrollback)
	}
	first := ring.At(0).cells
	wantFirst := total - maxRetainedScrollback
	if first[0].ch != rune('a'+wantFirst%26) || first[1].ch != rune('0'+wantFirst%10) {
		t.Fatalf("oldest row after eviction = %q%c, want row %d", first[0].ch, first[1].ch, wantFirst)
	}
	last := ring.At(ring.Len() - 1).cells
	wantLast := total - 1
	if last[0].ch != rune('a'+wantLast%26) || last[1].ch != rune('0'+wantLast%10) {
		t.Fatalf("newest row after eviction = %q%c, want row %d", last[0].ch, last[1].ch, wantLast)
	}
}

func TestScrollbackCompressedPageAccessAndMutation(t *testing.T) {
	var ring scrollbackRing
	for i := range scrollbackPageRows + 3 {
		row := makeBlankRow(5, 0)
		row[0].ch = rune('a' + i%26)
		row[1].ch = rune('0' + i%10)
		row[2].sgrID = uint32(i + 1)
		ring.Push(row, i%2 == 0)
	}
	if ring.compressedRows != scrollbackPageRows {
		t.Fatalf("compressed rows = %d, want %d", ring.compressedRows, scrollbackPageRows)
	}
	for i := range scrollbackPageRows + 3 {
		got := ring.At(i)
		if got.cells[0].ch != rune('a'+i%26) || got.cells[1].ch != rune('0'+i%10) {
			t.Fatalf("row %d = %q%c", i, got.cells[0].ch, got.cells[1].ch)
		}
		if got.wrapped != (i%2 == 0) {
			t.Fatalf("row %d wrapped = %v", i, got.wrapped)
		}
	}

	ring.rewriteCells(func(row []vtCell) { row[2].sgrID += 100 })
	if ring.Len() != scrollbackPageRows+3 {
		t.Fatalf("rows after rewrite = %d", ring.Len())
	}
	for i := range ring.Len() {
		got := ring.At(i)
		if got.cells[2].sgrID != uint32(i+101) || got.wrapped != (i%2 == 0) {
			t.Fatalf("row %d after rewrite: sgrID = %d wrapped = %v", i, got.cells[2].sgrID, got.wrapped)
		}
	}
}

func TestScrollbackDropNewest(t *testing.T) {
	const total = 3*scrollbackPageRows + 10
	for _, evicted := range []int{0, 5, scrollbackPageRows, 2*scrollbackPageRows + 1} {
		for drop := 0; drop <= total-evicted; drop++ {
			var ring scrollbackRing
			for i := range total {
				row := makeBlankRow(3, 0)
				row[0].ch = rune('A' + i)
				ring.add(row, i%5 == 0)
			}
			for range evicted {
				ring.dropOldest()
			}
			ring.dropNewest(drop)
			// Rows added afterwards must follow the ones that are left.
			row := makeBlankRow(3, 0)
			row[0].ch = '!'
			ring.add(row, false)
			left := total - evicted - drop
			if ring.Len() != left+1 {
				t.Fatalf("evicted %d dropped %d: len = %d, want %d", evicted, drop, ring.Len(), left+1)
			}
			for _, i := range []int{0, left / 2, left - 1} {
				if i < 0 || i >= left {
					continue
				}
				got := ring.At(i)
				if n := evicted + i; got.cells[0].ch != rune('A'+n) || got.wrapped != (n%5 == 0) {
					t.Fatalf("evicted %d dropped %d: row %d = %q wrapped %v", evicted, drop, i, got.cells[0].ch, got.wrapped)
				}
			}
			if got := ring.At(left).cells[0].ch; got != '!' {
				t.Fatalf("evicted %d dropped %d: added row = %q", evicted, drop, got)
			}
		}
	}
}
