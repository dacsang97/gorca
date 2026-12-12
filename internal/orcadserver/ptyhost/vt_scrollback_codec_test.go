package ptyhost

import (
	"slices"
	"testing"
)

func TestScrollbackCellWireRoundTrip(t *testing.T) {
	var ring scrollbackRing
	want := []vtCell{
		{ch: 'a', sgrID: 17, linkID: 3},
		{ch: '世', sgrID: 42},
		{ch: -9, sgrID: 7, linkID: 11}, // interned grapheme cluster id
		{ch: ' ', wideCont: true},
	}
	encoded := encodeVTCells(want, ring.encodeScratch)
	if len(encoded) != len(want)*vtCellWireBytes {
		t.Fatalf("encoded len = %d, want %d", len(encoded), len(want)*vtCellWireBytes)
	}
	got := decodeVTCells(encoded, len(want))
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

func TestScrollbackReplaceRowCellsPersistsMutation(t *testing.T) {
	var ring scrollbackRing
	row := makeBlankRow(4, 0)
	row[0].sgrID = 9
	ring.Push(row, false)
	got := ring.At(0).cells
	got[0].sgrID = 12
	ring.replaceRowCells(0, got)
	if reread := ring.At(0).cells; reread[0].sgrID != 12 {
		t.Fatalf("pending mutation sgrID = %d, want 12", reread[0].sgrID)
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

	row := ring.At(10).cells
	row[2].sgrID = 77
	ring.replaceRowCells(10, row)
	if got := ring.At(10).cells; got[2].sgrID != 77 {
		t.Fatalf("compressed mutation sgrID = %d, want 77", got[2].sgrID)
	}
	if got := ring.At(11).cells; got[2].sgrID != 12 {
		t.Fatalf("neighbor row changed by mutation: sgrID = %d, want 12", got[2].sgrID)
	}
}

func TestScrollbackReplaceRoundTripsPages(t *testing.T) {
	var ring scrollbackRing
	rows := make([][]vtCell, scrollbackPageRows+5)
	wrapped := make([]bool, len(rows))
	for i := range rows {
		rows[i] = makeBlankRow(6, 0)
		rows[i][0].ch = rune('A' + i%26)
		wrapped[i] = i%4 == 0
	}
	ring.Replace(rows, wrapped)
	if ring.Len() != len(rows) {
		t.Fatalf("ring len = %d, want %d", ring.Len(), len(rows))
	}
	for i := range rows {
		got := ring.At(i)
		if !slices.Equal(got.cells, rows[i]) || got.wrapped != wrapped[i] {
			t.Fatalf("row %d mismatch after replace", i)
		}
	}
}
