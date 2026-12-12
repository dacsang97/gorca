package ptyhost

import (
	"encoding/binary"
	"fmt"
	"sort"
	"sync"

	"github.com/pierrec/lz4/v4"
)

// vtCellWireBytes is the encoded size of one vtCell: rune, SGR ID, and a
// link ID word whose top bit stores the wide-continuation flag. Link IDs are
// capped far below that bit by maxInternedLinks. Keeping the at-rest format
// explicit avoids depending on Go struct layout and saves the 4 bytes of
// alignment/flag overhead in vtCell before LZ4 sees the row.
const (
	vtCellWireBytes       = 12
	vtCellWideContWireBit = uint32(1 << 31)
)

// scrollbackPageRows is the compression quantum. It is large enough for LZ4
// to exploit repetition across lines and small enough that decoding one page
// for a snapshot or reflow is cheap.
const scrollbackPageRows = 64

var vtCompressorPool = sync.Pool{New: func() any { return new(lz4.Compressor) }}

func encodeVTCells(cells []vtCell, dst []byte) []byte {
	need := len(cells) * vtCellWireBytes
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	for i, c := range cells {
		o := i * vtCellWireBytes
		linkID := c.linkID
		if c.wideCont {
			linkID |= vtCellWideContWireBit
		}
		binary.LittleEndian.PutUint32(dst[o:o+4], uint32(c.ch))
		binary.LittleEndian.PutUint32(dst[o+4:o+8], c.sgrID)
		binary.LittleEndian.PutUint32(dst[o+8:o+12], linkID)
	}
	return dst
}

func decodeVTCellsInto(encoded []byte, width int, cells []vtCell) []vtCell {
	if cap(cells) < width {
		cells = make([]vtCell, width)
	} else {
		cells = cells[:width]
	}
	if len(encoded) < width*vtCellWireBytes {
		return cells
	}
	for i := range cells {
		o := i * vtCellWireBytes
		linkID := binary.LittleEndian.Uint32(encoded[o+8 : o+12])
		cells[i] = vtCell{
			ch:       int32(binary.LittleEndian.Uint32(encoded[o : o+4])),
			sgrID:    binary.LittleEndian.Uint32(encoded[o+4 : o+8]),
			linkID:   linkID &^ vtCellWideContWireBit,
			wideCont: linkID&vtCellWideContWireBit != 0,
		}
	}
	return cells
}

func decodeVTCells(encoded []byte, width int) []vtCell {
	return decodeVTCellsInto(encoded, width, nil)
}

// scrollbackRow is a decoded logical row returned by scrollbackRing.At.
// Rows at rest in the ring are packed into pages; cells here never aliases
// live or compressed ring state.
type scrollbackRow struct {
	cells   []vtCell
	wrapped bool
}

type scrollbackPage struct {
	packed     []byte
	rows       int
	encodedLen int
	compressed bool
	widths     [scrollbackPageRows]uint32
	wrapped    [scrollbackPageRows]bool
}

// scrollbackRing stores old rows newest-last as full compressed pages plus a
// small uncompressed pending tail. Rows enter through Push, are copied into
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

	pending        []vtCell
	pendingWidths  [scrollbackPageRows]uint32
	pendingWrapped [scrollbackPageRows]bool
	pendingRows    int

	encodeScratch   []byte
	compressScratch []byte
	decodeScratch   []byte
	cachedPage      int
	cachedPageValid bool
}

func (r *scrollbackRing) Len() int {
	return r.count
}

func (r *scrollbackRing) Clear() {
	for i := range r.pages {
		r.pages[i] = scrollbackPage{}
	}
	r.pages = r.pages[:0]
	r.pageHead = 0
	r.firstSkip = 0
	r.compressedRows = 0
	r.count = 0
	r.pageStarts = r.pageStarts[:0]
	r.pageIndexDirty = false
	r.pending = r.pending[:0]
	r.pendingRows = 0
	r.cachedPageValid = false
}

func (r *scrollbackRing) invalidatePageCache() {
	r.cachedPageValid = false
}

func (r *scrollbackRing) packEncoded(encoded []byte) ([]byte, bool) {
	if len(encoded) == 0 {
		return nil, false
	}
	bound := lz4.CompressBlockBound(len(encoded))
	if cap(r.compressScratch) < bound {
		r.compressScratch = make([]byte, bound)
	}
	compressor := vtCompressorPool.Get().(*lz4.Compressor)
	compressed, err := compressor.CompressBlock(encoded, r.compressScratch[:bound])
	vtCompressorPool.Put(compressor)
	if err == nil && compressed > 0 && compressed < len(encoded) {
		return append([]byte(nil), r.compressScratch[:compressed]...), true
	}
	// Incompressible pages stay in the compact wire encoding rather than paying
	// for both compression output and the original cell backing arrays.
	return append([]byte(nil), encoded...), false
}

func (r *scrollbackRing) packPageFromRows(rows [][]vtCell, wrapped []bool) scrollbackPage {
	var page scrollbackPage
	if len(rows) == 0 {
		return page
	}
	total := 0
	for i, row := range rows {
		width := len(row)
		page.widths[i] = uint32(width)
		page.wrapped[i] = i < len(wrapped) && wrapped[i]
		total += width * vtCellWireBytes
	}
	if cap(r.encodeScratch) < total {
		r.encodeScratch = make([]byte, total)
	}
	encoded := r.encodeScratch[:total]
	off := 0
	for _, row := range rows {
		need := len(row) * vtCellWireBytes
		encodeVTCells(row, encoded[off:off+need])
		off += need
	}
	page.rows = len(rows)
	page.encodedLen = total
	page.packed, page.compressed = r.packEncoded(encoded)
	return page
}

func (r *scrollbackRing) appendPage(page scrollbackPage) {
	if r.pageHead > 0 && r.pageHead*2 >= len(r.pages) {
		copy(r.pages, r.pages[r.pageHead:])
		r.pages = r.pages[:len(r.pages)-r.pageHead]
		r.pageHead = 0
	}
	r.pages = append(r.pages, page)
	r.compressedRows += page.rows
	r.pageIndexDirty = true
	r.invalidatePageCache()
}

func (r *scrollbackRing) flushPending() {
	if r.pendingRows == 0 {
		return
	}
	var rowRefs [scrollbackPageRows][]vtCell
	off := 0
	for i := range r.pendingRows {
		width := int(r.pendingWidths[i])
		rowRefs[i] = r.pending[off : off+width]
		off += width
	}
	page := r.packPageFromRows(rowRefs[:r.pendingRows], r.pendingWrapped[:r.pendingRows])
	r.appendPage(page)
	r.pending = r.pending[:0]
	r.pendingRows = 0
}

func (r *scrollbackRing) dropPendingOldest() {
	if r.pendingRows == 0 {
		return
	}
	width := int(r.pendingWidths[0])
	copy(r.pending, r.pending[width:])
	r.pending = r.pending[:len(r.pending)-width]
	copy(r.pendingWidths[:], r.pendingWidths[1:])
	copy(r.pendingWrapped[:], r.pendingWrapped[1:])
	r.pendingRows--
}

func (r *scrollbackRing) dropOldest() {
	if r.count == 0 {
		return
	}
	r.count--
	if r.compressedRows > 0 {
		r.compressedRows--
		page := &r.pages[r.pageHead]
		available := page.rows - r.firstSkip
		if available <= 1 {
			r.pages[r.pageHead] = scrollbackPage{}
			r.pageHead++
			r.firstSkip = 0
			if r.pageHead == len(r.pages) {
				r.pages = r.pages[:0]
				r.pageHead = 0
			}
			r.invalidatePageCache()
		} else {
			r.firstSkip++
		}
		r.pageIndexDirty = true
		return
	}
	r.dropPendingOldest()
}

// Push stores one immutable row and returns its live backing for immediate
// reuse by the grid. The row content is copied into the pending page tail, so
// mutating the returned backing cannot corrupt history.
func (r *scrollbackRing) Push(cells []vtCell, wrapped bool) []vtCell {
	if r.count >= maxRetainedScrollback {
		r.dropOldest()
	}
	idx := r.pendingRows
	r.pending = append(r.pending, cells...)
	r.pendingWidths[idx] = uint32(len(cells))
	r.pendingWrapped[idx] = wrapped
	r.pendingRows++
	r.count++
	if r.pendingRows == scrollbackPageRows {
		r.flushPending()
	}
	return cells
}

func (r *scrollbackRing) Replace(cells [][]vtCell, wrapped []bool) {
	r.Clear()
	r.count = len(cells)
	full := len(cells) / scrollbackPageRows * scrollbackPageRows
	for start := 0; start < full; start += scrollbackPageRows {
		end := start + scrollbackPageRows
		page := r.packPageFromRows(cells[start:end], wrapped[start:end])
		r.appendPage(page)
	}
	for i := full; i < len(cells); i++ {
		idx := r.pendingRows
		row := cells[i]
		r.pending = append(r.pending, row...)
		r.pendingWidths[idx] = uint32(len(row))
		r.pendingWrapped[idx] = i < len(wrapped) && wrapped[i]
		r.pendingRows++
	}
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

func (r *scrollbackRing) encodedPage(pageIdx int) []byte {
	page := &r.pages[pageIdx]
	if !page.compressed {
		return page.packed[:page.encodedLen]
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

func pageRowByteOffset(page *scrollbackPage, row int) (offset, width int) {
	for i := range row {
		offset += int(page.widths[i]) * vtCellWireBytes
	}
	return offset, int(page.widths[row])
}

func (r *scrollbackRing) pendingRowInto(logical int, cells []vtCell) scrollbackRow {
	off := 0
	for i := range logical {
		off += int(r.pendingWidths[i])
	}
	width := int(r.pendingWidths[logical])
	if cap(cells) < width {
		cells = make([]vtCell, width)
	} else {
		cells = cells[:width]
	}
	copy(cells, r.pending[off:off+width])
	return scrollbackRow{cells: cells, wrapped: r.pendingWrapped[logical]}
}

// atInto decodes one row into caller-owned scratch. The returned row must be
// consumed before the scratch is reused; At remains the allocating safe API.
func (r *scrollbackRing) atInto(i int, cells []vtCell) scrollbackRow {
	if i < 0 || i >= r.count {
		panic(fmt.Sprintf("ptyhost: scrollback row %d outside count=%d", i, r.count))
	}
	if i >= r.compressedRows {
		return r.pendingRowInto(i-r.compressedRows, cells)
	}
	pageIdx, rowInPage := r.locateCompressed(i)
	page := &r.pages[pageIdx]
	encoded := r.encodedPage(pageIdx)
	offset, width := pageRowByteOffset(page, rowInPage)
	return scrollbackRow{
		cells:   decodeVTCellsInto(encoded[offset:offset+width*vtCellWireBytes], width, cells),
		wrapped: page.wrapped[rowInPage],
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
		return r.pendingWrapped[i-r.compressedRows]
	}
	pageIdx, rowInPage := r.locateCompressed(i)
	return r.pages[pageIdx].wrapped[rowInPage]
}

// replaceRowCells writes back a same-width decoded row after a rare
// whole-history mutation such as style, link, or grapheme table compaction.
func (r *scrollbackRing) replaceRowCells(i int, cells []vtCell) {
	if i >= r.compressedRows {
		logical := i - r.compressedRows
		off := 0
		for j := range logical {
			off += int(r.pendingWidths[j])
		}
		copy(r.pending[off:off+len(cells)], cells)
		return
	}
	pageIdx, rowInPage := r.locateCompressed(i)
	page := &r.pages[pageIdx]
	offset, width := pageRowByteOffset(page, rowInPage)
	if len(cells) != width {
		panic(fmt.Sprintf("ptyhost: replacement scrollback row width=%d want=%d", len(cells), width))
	}
	encoded := append([]byte(nil), r.encodedPage(pageIdx)...)
	replacement := encodeVTCells(cells, r.encodeScratch)
	copy(encoded[offset:offset+width*vtCellWireBytes], replacement)
	page.packed, page.compressed = r.packEncoded(encoded)
	r.invalidatePageCache()
}
