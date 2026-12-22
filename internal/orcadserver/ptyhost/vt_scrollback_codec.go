package ptyhost

import (
	"encoding/binary"
	"fmt"
	"slices"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/pierrec/lz4/v4"
)

// A row at rest is its content up to the last cell that is not a default
// blank, written as:
//
//	uvarint cells, uvarint style runs,
//	per run: uvarint length, uvarint SGR ID, uvarint link ID,
//	per cell: uvarint glyph
//
// A glyph is the cell's code point (so ASCII is one byte), glyphWideCont for
// the second half of a wide character, or glyphClusterBase plus the ID of an
// interned cluster. Trimming and packing before compression matters more than
// the compressor: an 80-character line is about 90 bytes here and 1.7 KB as
// cells, all of which LZ4 would have to read for every line of output.
const (
	glyphWideCont    = 0
	glyphClusterBase = utf8.MaxRune + 1
)

// scrollbackPageRows is the compression quantum. It is large enough for LZ4
// to exploit repetition across lines and small enough that decoding one page
// for a snapshot or reflow is cheap.
const scrollbackPageRows = 64

var vtCompressorPool = sync.Pool{New: func() any { return new(lz4.Compressor) }}

func isDefaultBlank(c vtCell) bool {
	return (c.ch == ' ' || c.ch == 0) && c.sgrID == 0 && c.linkID == 0 && !c.wideCont
}

// usedCells is the length of row without its trailing default blanks.
func usedCells(row []vtCell) int {
	n := len(row)
	for n > 0 && isDefaultBlank(row[n-1]) {
		n--
	}
	return n
}

// appendVTRow appends the packed form of cells, which must already be trimmed.
func appendVTRow(dst []byte, cells []vtCell) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(cells)))
	runs := 0
	for i := range cells {
		if i == 0 || cells[i].sgrID != cells[i-1].sgrID || cells[i].linkID != cells[i-1].linkID {
			runs++
		}
	}
	dst = binary.AppendUvarint(dst, uint64(runs))
	for start := 0; start < len(cells); {
		end := start + 1
		for end < len(cells) && cells[end].sgrID == cells[start].sgrID && cells[end].linkID == cells[start].linkID {
			end++
		}
		dst = binary.AppendUvarint(dst, uint64(end-start))
		dst = binary.AppendUvarint(dst, uint64(cells[start].sgrID))
		dst = binary.AppendUvarint(dst, uint64(cells[start].linkID))
		start = end
	}
	// Text is mostly ASCII: write that part in place.
	start := len(dst)
	dst = slices.Grow(dst, len(cells))[:start+len(cells)]
	ascii := 0
	for text := dst[start:]; ascii < len(cells) && ascii < len(text); ascii++ {
		ch := cells[ascii].ch
		if ch <= 0 || ch >= 0x80 {
			break
		}
		text[ascii] = byte(ch)
	}
	dst = dst[:start+ascii]
	for _, c := range cells[ascii:] {
		switch {
		case c.wideCont:
			dst = append(dst, glyphWideCont)
		case c.ch > 0 && c.ch < 0x80:
			dst = append(dst, byte(c.ch))
		case c.ch == 0:
			dst = append(dst, ' ')
		case c.ch < 0:
			dst = binary.AppendUvarint(dst, glyphClusterBase+uint64(-int64(c.ch)))
		default:
			dst = binary.AppendUvarint(dst, uint64(c.ch))
		}
	}
	return dst
}

// decodeVTRowInto unpacks one row, padded with default blanks to width cells.
func decodeVTRowInto(encoded []byte, width int, cells []vtCell) []vtCell {
	if cap(cells) < width {
		cells = make([]vtCell, width)
	} else {
		cells = cells[:width]
	}
	next := func() int {
		x, n := binary.Uvarint(encoded)
		if n <= 0 {
			panic("ptyhost: corrupt scrollback row")
		}
		encoded = encoded[n:]
		return int(x)
	}
	used, runs := next(), next()
	if used > width {
		panic(fmt.Sprintf("ptyhost: scrollback row holds %d cells, width %d", used, width))
	}
	at := 0
	for range runs {
		n := next()
		style := vtCell{sgrID: uint32(next()), linkID: uint32(next())}
		for i := range cells[at : at+n] {
			cells[at+i] = style
		}
		at += n
	}
	for i := range used {
		glyph := int(encoded[0])
		if glyph < 0x80 {
			encoded = encoded[1:]
		} else {
			glyph = next()
		}
		switch {
		case glyph == glyphWideCont:
			cells[i].wideCont = true
		case glyph >= glyphClusterBase:
			cells[i].ch = -rune(glyph - glyphClusterBase)
		default:
			cells[i].ch = rune(glyph)
		}
	}
	fillBlankRow(cells[used:], 0)
	return cells
}

// scrollbackRow is a decoded logical row returned by scrollbackRing.At.
// Rows at rest in the ring are packed into pages; cells here never aliases
// live or compressed ring state.
type scrollbackRow struct {
	cells   []vtCell
	wrapped bool
}

// scrollbackPage is up to scrollbackPageRows rows of one width.
type scrollbackPage struct {
	packed     []byte
	encodedLen int
	compressed bool
	rows       int
	cols       int
	offsets    [scrollbackPageRows]uint32 // where each row starts in the encoded page
	wrapped    uint64                     // bit n: row n continues on the next one
	maxUsed    int                        // cells of the longest row
	// irregular marks rows a rewrap changes even at the width they have: a
	// wide cluster squeezed into the last column, or a wrap onto an empty row.
	irregular bool
}

func (p *scrollbackPage) rowWrapped(row int) bool { return p.wrapped&(1<<row) != 0 }

// survivesResize reports whether rewrapping the page to cols leaves every row
// as it is, given that the page starts a logical line.
func (p *scrollbackPage) survivesResize(cols int) bool {
	if p.irregular || p.rowWrapped(p.rows-1) {
		return false
	}
	return p.cols == cols || p.wrapped == 0 && cols >= 2 && p.maxUsed <= cols
}

// scrollbackRing stores old rows newest-last as full compressed pages plus a
// small uncompressed pending tail. Rows enter through Push, are packed into
// the pending tail so the grid backing can be recycled immediately, and are
// compressed once per page rather than once per row.
//
// The ring itself is not synchronized; vtState.mu serializes every caller.
type scrollbackRing struct {
	pages          []scrollbackPage
	pageHead       int
	firstSkip      int
	compressedRows int
	count          int

	pageStarts     []int
	pageIndexDirty bool

	// pending is the page being filled; its packed bytes are not compressed
	// and its backing array is reused from page to page.
	pending scrollbackPage

	compressScratch []byte
	decodeScratch   []byte
	cachedPage      int
	cachedPageValid bool
}

func (r *scrollbackRing) Len() int {
	return r.count
}

func (r *scrollbackRing) Clear() {
	clear(r.pages)
	r.pages = r.pages[:0]
	r.pageHead = 0
	r.firstSkip = 0
	r.compressedRows = 0
	r.count = 0
	r.pageStarts = r.pageStarts[:0]
	r.pageIndexDirty = false
	r.resetPending()
	r.cachedPageValid = false
}

func (r *scrollbackRing) resetPending() {
	r.pending = scrollbackPage{packed: r.pending.packed[:0]}
}

// compressPage returns page with its packed bytes moved into their own
// allocation, compressed when that is smaller.
func (r *scrollbackRing) compressPage(page scrollbackPage) scrollbackPage {
	encoded := page.packed
	page.encodedLen = len(encoded)
	page.compressed = false
	bound := lz4.CompressBlockBound(len(encoded))
	if cap(r.compressScratch) < bound {
		r.compressScratch = make([]byte, bound)
	}
	compressor := vtCompressorPool.Get().(*lz4.Compressor)
	n, err := compressor.CompressBlock(encoded, r.compressScratch[:bound])
	vtCompressorPool.Put(compressor)
	if err == nil && n > 0 && n < len(encoded) {
		encoded = r.compressScratch[:n]
		page.compressed = true
	}
	page.packed = append(make([]byte, 0, len(encoded)), encoded...)
	return page
}

func (r *scrollbackRing) appendPage(page scrollbackPage) {
	if r.pageHead > 0 && r.pageHead*2 >= len(r.pages) {
		n := copy(r.pages, r.pages[r.pageHead:])
		clear(r.pages[n:])
		r.pages = r.pages[:n]
		r.pageHead = 0
	}
	r.pages = append(r.pages, page)
	r.compressedRows += page.rows
	r.pageIndexDirty = true
	r.cachedPageValid = false
}

func (r *scrollbackRing) flushPending() {
	if r.pending.rows == 0 {
		return
	}
	r.appendPage(r.compressPage(r.pending))
	r.resetPending()
}

func (r *scrollbackRing) dropOldest() {
	if r.count == 0 {
		return
	}
	if r.compressedRows == 0 {
		r.flushPending()
	}
	r.count--
	r.compressedRows--
	r.pageIndexDirty = true
	r.firstSkip++
	if r.firstSkip < r.pages[r.pageHead].rows {
		return
	}
	r.pages[r.pageHead] = scrollbackPage{}
	r.pageHead++
	r.firstSkip = 0
	if r.pageHead == len(r.pages) {
		r.pages = r.pages[:0]
		r.pageHead = 0
	}
	r.cachedPageValid = false
}

// appendRow adds one row to page's uncompressed bytes.
func (p *scrollbackPage) appendRow(cells []vtCell, wrapped bool) {
	used := usedCells(cells)
	n := p.rows
	p.cols = len(cells)
	p.offsets[n] = uint32(len(p.packed))
	p.packed = appendVTRow(p.packed, cells[:used])
	p.maxUsed = max(p.maxUsed, used)
	if wrapped {
		p.wrapped |= 1 << n
	}
	if used == 0 && n > 0 && p.rowWrapped(n-1) {
		p.irregular = true
	}
	if used == len(cells) && used > 0 {
		// Only the last column can hold a wide glyph without its second half.
		if last := cells[used-1]; !last.wideCont && (last.ch < 0 || last.ch >= 0x300) {
			p.irregular = true
		}
	}
	p.rows++
}

// add stores one row without evicting any.
func (r *scrollbackRing) add(cells []vtCell, wrapped bool) {
	if r.pending.rows > 0 && r.pending.cols != len(cells) {
		r.flushPending()
	}
	r.pending.appendRow(cells, wrapped)
	r.count++
	if r.pending.rows == scrollbackPageRows {
		r.flushPending()
	}
}

// addPage stores a whole page of another ring, whose bytes are immutable.
func (r *scrollbackRing) addPage(page scrollbackPage) {
	r.flushPending()
	r.appendPage(page)
	r.count += page.rows
}

func (r *scrollbackRing) evictExcess() {
	for r.count > maxRetainedScrollback {
		r.dropOldest()
	}
}

// Push stores one immutable row and returns its live backing for immediate
// reuse by the grid. The row content is packed into the pending page, so
// mutating the returned backing cannot corrupt history.
func (r *scrollbackRing) Push(cells []vtCell, wrapped bool) []vtCell {
	r.add(cells, wrapped)
	r.evictExcess()
	return cells
}

// dropNewest forgets the last n rows.
func (r *scrollbackRing) dropNewest(n int) {
	n = min(n, r.count)
	if n <= 0 {
		return
	}
	r.count -= n
	r.pageIndexDirty = true
	r.cachedPageValid = false
	if n < r.pending.rows {
		r.pending.truncate(r.pending.rows - n)
		r.pending.packed = r.pending.packed[:r.pending.offsets[r.pending.rows]]
		return
	}
	n -= r.pending.rows
	r.resetPending()
	r.compressedRows -= n
	for n > 0 {
		last := len(r.pages) - 1
		page := &r.pages[last]
		live := page.rows
		if last == r.pageHead {
			live -= r.firstSkip
		}
		if n < live {
			page.truncate(page.rows - n)
			return
		}
		n -= live
		*page = scrollbackPage{}
		r.pages = r.pages[:last]
		if last == r.pageHead {
			r.pages, r.pageHead, r.firstSkip = r.pages[:0], 0, 0
		}
	}
}

func (p *scrollbackPage) truncate(rows int) {
	p.rows = rows
	p.wrapped &= 1<<rows - 1
}

func (r *scrollbackRing) ensurePageIndex() {
	if !r.pageIndexDirty {
		return
	}
	r.pageStarts = r.pageStarts[:0]
	total := 0
	for pi := r.pageHead; pi < len(r.pages); pi++ {
		rows := r.pages[pi].rows
		if pi == r.pageHead {
			rows -= r.firstSkip
		}
		total += rows
		r.pageStarts = append(r.pageStarts, total)
	}
	if total != r.compressedRows {
		panic(fmt.Sprintf("ptyhost: scrollback page index rows=%d want=%d", total, r.compressedRows))
	}
	r.pageIndexDirty = false
}

func (r *scrollbackRing) locateCompressed(i int) (pageIdx, rowInPage int) {
	r.ensurePageIndex()
	pos := sort.Search(len(r.pageStarts), func(j int) bool { return i < r.pageStarts[j] })
	if pos == len(r.pageStarts) {
		panic(fmt.Sprintf("ptyhost: scrollback row %d outside compressed rows=%d", i, r.compressedRows))
	}
	prior := 0
	if pos > 0 {
		prior = r.pageStarts[pos-1]
	}
	pageIdx = r.pageHead + pos
	skip := 0
	if pageIdx == r.pageHead {
		skip = r.firstSkip
	}
	rowInPage = skip + i - prior
	return pageIdx, rowInPage
}

// pageStartingAt returns the page whose first row is row i, if that is a
// page boundary and none of the page has been evicted.
func (r *scrollbackRing) pageStartingAt(i int) *scrollbackPage {
	if i >= r.compressedRows {
		return nil
	}
	pageIdx, rowInPage := r.locateCompressed(i)
	if rowInPage != 0 {
		return nil
	}
	return &r.pages[pageIdx]
}

func (r *scrollbackRing) encodedPage(pageIdx int) []byte {
	page := &r.pages[pageIdx]
	if !page.compressed {
		return page.packed
	}
	if r.cachedPageValid && r.cachedPage == pageIdx {
		return r.decodeScratch[:page.encodedLen]
	}
	if cap(r.decodeScratch) < page.encodedLen {
		r.decodeScratch = make([]byte, page.encodedLen)
	}
	n, err := lz4.UncompressBlock(page.packed, r.decodeScratch[:page.encodedLen])
	if err != nil || n != page.encodedLen {
		panic(fmt.Sprintf("ptyhost: corrupt compressed scrollback page: n=%d want=%d err=%v", n, page.encodedLen, err))
	}
	r.cachedPage = pageIdx
	r.cachedPageValid = true
	return r.decodeScratch[:page.encodedLen]
}

// atInto decodes one row into caller-owned scratch. The returned row must be
// consumed before the scratch is reused; At remains the allocating safe API.
func (r *scrollbackRing) atInto(i int, cells []vtCell) scrollbackRow {
	if i < 0 || i >= r.count {
		panic(fmt.Sprintf("ptyhost: scrollback row %d outside count=%d", i, r.count))
	}
	page, row, encoded := &r.pending, i-r.compressedRows, r.pending.packed
	if row < 0 {
		var pageIdx int
		pageIdx, row = r.locateCompressed(i)
		page, encoded = &r.pages[pageIdx], r.encodedPage(pageIdx)
	}
	return scrollbackRow{
		cells:   decodeVTRowInto(encoded[page.offsets[row]:], page.cols, cells),
		wrapped: page.rowWrapped(row),
	}
}

func (r *scrollbackRing) At(i int) scrollbackRow {
	return r.atInto(i, nil)
}

// Wrapped reads row metadata without decoding or copying the row cells.
func (r *scrollbackRing) Wrapped(i int) bool {
	if i < 0 || i >= r.count {
		panic(fmt.Sprintf("ptyhost: scrollback row %d outside count=%d", i, r.count))
	}
	if i >= r.compressedRows {
		return r.pending.rowWrapped(i - r.compressedRows)
	}
	pageIdx, rowInPage := r.locateCompressed(i)
	return r.pages[pageIdx].rowWrapped(rowInPage)
}

// rewriteCells applies mutate to every retained row, for a rare whole-history
// change such as style, link, or grapheme table compaction.
func (r *scrollbackRing) rewriteCells(mutate func(row []vtCell)) {
	var next scrollbackRing
	next.compressScratch, next.decodeScratch = r.compressScratch, nil
	var scratch []vtCell
	for i := range r.count {
		row := r.atInto(i, scratch)
		scratch = row.cells
		mutate(row.cells)
		next.add(row.cells, row.wrapped)
	}
	*r = next
}
