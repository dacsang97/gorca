package ptyhost

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Cell text and widths follow the client terminal, libghostty-vt with
// grapheme clustering (mode 2027) on. A snapshot rebuilt from this grid
// must draw every cell where the client drew it during live output, so a
// combining mark, variation selector or joined emoji stays in the cell of
// the character before it, and each code point takes as many columns as it
// does on the client. The ranges come from vt_width_table.go, generated
// from libghostty-vt itself.

const (
	maxInternedGraphemes = 65_536
	// A cluster longer than this keeps its cell but drops the rest, so
	// combining-mark floods cannot grow the table without bound.
	maxGraphemeBytes = 64
)

type runeRange struct {
	lo, hi rune
}

func inRuneRanges(ranges []runeRange, r rune) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].hi >= r })
	return i < len(ranges) && ranges[i].lo <= r
}

func runeDisplayWidth(r rune) int {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
		return 0
	}
	if r < 0x300 {
		return 1
	}
	if r > utf8.MaxRune {
		return 1
	}
	return int(runeWidths.pages[runeWidths.index[r>>8]][r&0xff])
}

// runeWidths is the zero-width and wide code point ranges as a table: a
// page of 256 widths per block of code points. Blocks of a single width share one.
var runeWidths = buildRuneWidths()

type runeWidthTable struct {
	index [(utf8.MaxRune + 1) >> 8]uint8
	pages [][256]uint8
}

func buildRuneWidths() *runeWidthTable {
	uniform := func(w uint8) (page [256]uint8) {
		for i := range page {
			page[i] = w
		}
		return page
	}
	t := &runeWidthTable{pages: [][256]uint8{uniform(1), uniform(2), uniform(0)}}
	set := func(ranges []runeRange, width, uniformPage uint8) {
		for _, rg := range ranges {
			for lo := rg.lo; lo <= rg.hi; {
				block := lo >> 8
				hi := min(rg.hi, block<<8|0xff)
				if hi-lo == 0xff {
					t.index[block] = uniformPage
				} else {
					if t.index[block] <= 2 {
						t.pages = append(t.pages, t.pages[t.index[block]])
						t.index[block] = uint8(len(t.pages) - 1)
					}
					for r := lo; r <= hi; r++ {
						t.pages[t.index[block]][r&0xff] = width
					}
				}
				lo = hi + 1
			}
		}
	}
	// Zero width wins where the ranges overlap.
	set(ghosttyWideRanges, 2, 1)
	set(ghosttyZeroWidthRanges, 0, 2)
	return t
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1f1e6 && r <= 0x1f1ff
}

func isEmojiModifier(r rune) bool {
	return r >= 0x1f3fb && r <= 0x1f3ff
}

// isExtendedPictographic approximates the Unicode property a ZWJ joins.
func isExtendedPictographic(r rune) bool {
	return r == 0xa9 || r == 0xae || (r >= 0x203c && r <= 0x3299) || (r >= 0x1f000 && r <= 0x1fffd)
}

// clusterDisplayWidth is the number of cells a grapheme cluster takes:
// its first code point's width, changed by an emoji or text presentation
// selector after it, and two for a regional-indicator pair (a flag).
func clusterDisplayWidth(s string) int {
	base, size := utf8.DecodeRuneInString(s)
	w := runeDisplayWidth(base)
	rest := s[size:]
	if isRegionalIndicator(base) {
		if next, _ := utf8.DecodeRuneInString(rest); isRegionalIndicator(next) {
			return 2
		}
	}
	switch {
	case w == 1 && strings.ContainsRune(rest, 0xfe0f) && inRuneRanges(ghosttyVS16WideRanges, base):
		return 2
	case w == 2 && strings.ContainsRune(rest, 0xfe0e) && inRuneRanges(ghosttyVS15NarrowRanges, base):
		return 1
	}
	return w
}

// A cell's ch is its code point, or the negated ID of an interned cluster
// when the cell holds more than one code point.

func (v *vtState) graphemeString(ch rune) string {
	id := int(-ch)
	if id <= 0 || id >= len(v.graphemeTable) {
		return " "
	}
	return v.graphemeTable[id]
}

func (v *vtState) appendCellText(dst []byte, ch rune) []byte {
	switch {
	case ch < 0:
		return append(dst, v.graphemeString(ch)...)
	case ch == 0:
		return append(dst, ' ')
	}
	return utf8.AppendRune(dst, ch)
}

func (v *vtState) writeCellText(sb *strings.Builder, ch rune) {
	switch {
	case ch < 0:
		sb.WriteString(v.graphemeString(ch))
	case ch == 0:
		sb.WriteByte(' ')
	default:
		sb.WriteRune(ch)
	}
}

func (v *vtState) cellWidth(ch rune) int {
	if ch < 0 {
		return clusterDisplayWidth(v.graphemeString(ch))
	}
	if ch == 0 {
		return 1
	}
	return max(1, runeDisplayWidth(ch))
}

func (v *vtState) internGraphemeLocked(s string) rune {
	if id, ok := v.graphemeIndex[s]; ok {
		return -id
	}
	if len(v.graphemeTable) >= max(v.graphemeLimit, maxInternedGraphemes) {
		v.compactGraphemeTableLocked()
		if id, ok := v.graphemeIndex[s]; ok {
			return -id
		}
	}
	if v.graphemeTable == nil {
		v.graphemeTable = []string{""}
	}
	if v.graphemeIndex == nil {
		v.graphemeIndex = make(map[string]rune)
	}
	id := rune(len(v.graphemeTable))
	v.graphemeTable = append(v.graphemeTable, s)
	v.graphemeIndex[s] = id
	return -id
}

// compactGraphemeTableLocked drops clusters no cell refers to any more.
func (v *vtState) compactGraphemeTableLocked() {
	nextTable := []string{""}
	nextIndex := make(map[string]rune)
	translate := func(ch rune) rune {
		if ch >= 0 {
			return ch
		}
		s := v.graphemeString(ch)
		if id, ok := nextIndex[s]; ok {
			return -id
		}
		id := rune(len(nextTable))
		nextTable = append(nextTable, s)
		nextIndex[s] = id
		return -id
	}
	translateRow := func(row []vtCell) {
		for i := range row {
			if row[i].ch < 0 {
				row[i].ch = translate(row[i].ch)
			}
		}
	}
	v.lastGraphicRune = translate(v.lastGraphicRune)
	for _, g := range []*vtGrid{v.primary, v.alt} {
		if g == nil {
			continue
		}
		for _, row := range g.cells {
			translateRow(row)
		}
	}
	v.scrollback.rewriteCells(translateRow)
	v.graphemeTable = nextTable
	v.graphemeIndex = nextIndex
	v.graphemeLimit = nextInternLimit(len(nextTable))
}

// joinGrapheme adds r to the cluster in the cell drawn last when the client
// would draw it there, and reports whether r was consumed.
func (v *vtState) joinGrapheme(g *vtGrid, r rune) bool {
	zeroWidth := runeDisplayWidth(r) == 0
	if v.lastGraphicRune == 0 || v.lastCellGrid != g ||
		v.lastCellRow < 0 || v.lastCellRow >= g.rows || v.lastCellCol < 0 || v.lastCellCol >= g.cols {
		v.joinNext = false
		// A zero-width code point with no cell to join draws nothing.
		return zeroWidth
	}
	row := g.cells[v.lastCellRow]
	col := v.lastCellCol
	join := zeroWidth
	switch {
	case join:
	case v.joinNext:
		join = isExtendedPictographic(r)
	case isRegionalIndicator(r):
		join = isRegionalIndicator(row[col].ch) // a pair is a cluster, so negative
	case isEmojiModifier(r):
		base := row[col].ch
		if base < 0 {
			base, _ = utf8.DecodeRuneInString(v.graphemeString(base))
		}
		join = isExtendedPictographic(base)
	}
	v.joinNext = join && r == 0x200d
	if !join {
		return false
	}
	var buf [maxGraphemeBytes + utf8.UTFMax]byte
	next := v.appendCellText(buf[:0], row[col].ch)
	if len(next)+utf8.RuneLen(r) > maxGraphemeBytes {
		return true
	}
	next = utf8.AppendRune(next, r)
	oldW := v.cellWidth(row[col].ch)
	if id, ok := v.graphemeIndex[string(next)]; ok {
		row[col].ch = -id
	} else {
		row[col].ch = v.internGraphemeLocked(string(next))
	}
	v.lastGraphicRune = row[col].ch
	newW := v.cellWidth(row[col].ch)
	switch {
	case newW == 2 && oldW == 1 && col+1 < g.cols && !g.pendingWrap:
		clearWideOverlap(row, col+1)
		row[col+1] = vtCell{sgrID: row[col].sgrID, linkID: row[col].linkID, wideCont: true}
		if col+2 >= g.cols {
			g.curCol = g.cols - 1
			g.pendingWrap = g.autoWrap
		} else {
			g.curCol = col + 2
		}
	case newW == 1 && oldW == 2 && col+1 < g.cols:
		row[col+1] = vtCell{ch: ' ', sgrID: row[col].sgrID, linkID: row[col].linkID}
		g.curCol = col + 1
		g.pendingWrap = false
	}
	return true
}
