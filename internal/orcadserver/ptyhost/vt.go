package ptyhost

import (
	"bytes"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	fastRawReplayCap      = 32 * 1024
	maxRetainedScrollback = 50_000
	maxInternedSGRStyles  = 65_536
	maxInternedLinks      = 16_384
)

type vtCell struct {
	ch       rune
	sgrID    uint32
	linkID   uint32
	wideCont bool
}

type vtGrid struct {
	cols     int
	rows     int
	cells    [][]vtCell
	wrapped  []bool
	curRow   int
	curCol   int
	savedRow int
	savedCol int
	// savedSGR is the pen DECSC saved with the cursor: DECRC restores both,
	// so text a program writes after restoring is drawn in the saved style.
	savedSGR    string
	savedSGRID  uint32
	savedLink   string
	savedLinkID uint32
	scrollTop   int
	scrollBot   int
	autoWrap    bool
	pendingWrap bool
}

func newVTGrid(cols, rows int) *vtGrid {
	cols = max(1, cols)
	rows = max(1, rows)
	g := &vtGrid{
		cols:      cols,
		rows:      rows,
		cells:     make([][]vtCell, rows),
		wrapped:   make([]bool, rows),
		scrollTop: 0,
		scrollBot: rows - 1,
		autoWrap:  true,
	}
	for r := 0; r < rows; r++ {
		g.cells[r] = makeBlankRow(cols, 0)
	}
	return g
}

func fillBlankRow(row []vtCell, sgrID uint32) {
	blank := vtCell{ch: ' ', sgrID: sgrID}
	for i := range row {
		row[i] = blank
	}
}

func makeBlankRow(cols int, sgrID uint32) []vtCell {
	row := make([]vtCell, cols)
	fillBlankRow(row, sgrID)
	return row
}

func (g *vtGrid) resize(cols, rows int) {
	cols = max(1, cols)
	rows = max(1, rows)
	if cols == g.cols && rows == g.rows {
		return
	}
	next := make([][]vtCell, rows)
	nextWrapped := make([]bool, rows)
	copyRows := min(rows, g.rows)
	srcStart := 0
	if g.rows > rows && g.curRow >= rows {
		srcStart = min(g.rows-rows, g.curRow-rows+1)
	}
	for r := 0; r < copyRows; r++ {
		dstRow := makeBlankRow(cols, 0)
		srcRow := g.cells[srcStart+r]
		copy(dstRow, srcRow[:min(cols, len(srcRow))])
		next[r] = dstRow
		if srcStart+r < len(g.wrapped) {
			nextWrapped[r] = g.wrapped[srcStart+r] && cols >= g.cols
		}
	}
	for r := copyRows; r < rows; r++ {
		next[r] = makeBlankRow(cols, 0)
	}
	g.cells = next
	g.wrapped = nextWrapped
	g.curRow = max(0, min(rows-1, g.curRow-srcStart))
	g.curCol = max(0, min(cols-1, g.curCol))
	g.savedRow = max(0, min(rows-1, g.savedRow))
	g.savedCol = max(0, min(cols-1, g.savedCol))
	g.cols = cols
	g.rows = rows
	g.scrollTop = 0
	g.scrollBot = rows - 1
	g.pendingWrap = false
}

func (v *vtState) renderRowANSI(row []vtCell) string {
	return v.renderRowANSIWidth(row, 0)
}

// renderRowANSIWidth renders row as ANSI text, padding with default-style spaces
// up to minCols display columns when minCols > 0 (used to preserve soft-wrapped rows).
func (v *vtState) renderRowANSIWidth(row []vtCell, minCols int) string {
	lastNonSpace := -1
	for i := len(row) - 1; i >= 0; i-- {
		ch := row[i].ch
		if (ch != 0 && ch != ' ') || row[i].sgrID != 0 || row[i].linkID != 0 {
			lastNonSpace = i
			break
		}
	}
	limit := lastNonSpace
	if minCols > 0 && minCols-1 > limit {
		limit = min(len(row)-1, minCols-1)
	}
	if limit < 0 {
		return ""
	}
	var sb strings.Builder
	curSGRID := uint32(0)
	curLinkID := uint32(0)
	for i := 0; i <= limit; i++ {
		cell := row[i]
		if cell.wideCont {
			continue
		}
		if cell.linkID != curLinkID {
			writeOSC8ANSI(&sb, v.linkString(cell.linkID))
			curLinkID = cell.linkID
		}
		if cell.sgrID != curSGRID {
			writeSGRANSI(&sb, v.sgrString(cell.sgrID))
			curSGRID = cell.sgrID
		}
		v.writeCellText(&sb, cell.ch)
	}
	if curSGRID != 0 {
		writeSGRANSI(&sb, "")
	}
	if curLinkID != 0 {
		writeOSC8ANSI(&sb, "")
	}
	return sb.String()
}

func writeOSC8ANSI(sb *strings.Builder, uri string) {
	sb.WriteString("\x1b]8;;")
	sb.WriteString(uri)
	sb.WriteString("\x1b\\")
}

func softWrapTargetCols(row, nextRow []vtCell, cols int) int {
	if cols >= 2 && len(row) >= cols && len(nextRow) >= 2 && nextRow[1].wideCont {
		last := row[cols-1]
		if (last.ch == 0 || last.ch == ' ') && last.sgrID == 0 && last.linkID == 0 && !last.wideCont {
			return cols - 1
		}
	}
	return cols
}

func writeSGRANSI(sb *strings.Builder, sgr string) {
	sb.WriteString("\x1b[0")
	if sgr != "" {
		sb.WriteByte(';')
		sb.WriteString(sgr)
	}
	sb.WriteByte('m')
}

func (v *vtState) renderRowPlain(row []vtCell) string {
	var sb strings.Builder
	for _, c := range row {
		if c.wideCont {
			continue
		}
		v.writeCellText(&sb, c.ch)
	}
	return strings.TrimRight(sb.String(), " ")
}

// vtState is a pure-Go (`CGO_ENABLED=0`) headless VT emulator + ANSI replay ring
// backing `getSnapshot` and `terminal.read --screen` when `orca-terminal-host` runs in `pty-bridge-v1` mode.
type vtState struct {
	mu              sync.Mutex
	cols            int
	rows            int
	cwd             string
	lastTitle       string
	lastAgentStatus string
	lastOutputAtMS  int64
	lastTitleAtMS   int64
	lastStatusAtMS  int64
	cursorHidden    bool
	commandAtMS     int64
	commandPainted  bool
	statusQuery     bool
	altScreen       bool
	bracketedPaste  bool
	mouseTracking   int
	mouseEncoding   int
	altScroll       int8 // mode 1007 as last set: 0 untouched, 1 set, -1 reset
	focusEvents     bool
	atPrompt        bool
	promptRow       int
	kittyStack      []uint
	curSGR          string
	curSGRID        uint32
	curPen          sgrPen
	sgrTable        []string
	sgrIndex        map[string]uint32
	curLink         string
	curLinkID       uint32
	linkTable       []string
	linkIndex       map[string]uint32
	// lastGraphicRune is what REP repeats: the code point or cluster drawn
	// last, with lastCell* its cell, while nothing has moved the cursor since.
	lastGraphicRune rune
	lastCellGrid    *vtGrid
	lastCellRow     int
	lastCellCol     int
	joinNext        bool // the last cluster ends in a ZWJ
	graphemeTable   []string
	graphemeIndex   map[string]rune
	primary         *vtGrid
	alt             *vtGrid
	scrollback      scrollbackRing
	rawPrimary      []byte
	rawReplayLost   bool
	utf8Carry       []byte
	escBuf          []byte
	escMode         uint8 // 0=normal, 1=ESC, 2=CSI, 3=OSC, 4=OSC-ESC, 5=DCS/APC/PM, 6=DCS-ESC
	resumeOSC       resumeOSCStream
	seq             uint64
}

func newVTState(cols, rows int, cwd string) *vtState {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return &vtState{
		cols:      cols,
		rows:      rows,
		cwd:       cwd,
		sgrTable:  []string{""},
		sgrIndex:  make(map[string]uint32),
		linkTable: []string{""},
		linkIndex: make(map[string]uint32),
		primary:   newVTGrid(cols, rows),
		alt:       newVTGrid(cols, rows),
	}
}

func (v *vtState) sgrString(id uint32) string {
	if id == 0 || int(id) >= len(v.sgrTable) {
		return ""
	}
	return v.sgrTable[id]
}

func (v *vtState) cellSGR(c vtCell) string {
	return v.sgrString(c.sgrID)
}

func (v *vtState) internSGRLocked(s string) uint32 {
	if s == "" {
		return 0
	}
	if id, ok := v.sgrIndex[s]; ok {
		return id
	}
	if len(v.sgrTable) >= maxInternedSGRStyles {
		v.compactSGRTableLocked()
		if id, ok := v.sgrIndex[s]; ok {
			return id
		}
	}
	if v.sgrTable == nil {
		v.sgrTable = []string{""}
	}
	if v.sgrIndex == nil {
		v.sgrIndex = make(map[string]uint32)
	}
	id := uint32(len(v.sgrTable))
	v.sgrTable = append(v.sgrTable, s)
	v.sgrIndex[s] = id
	return id
}

func (v *vtState) compactSGRTableLocked() {
	nextTable := []string{""}
	nextIndex := make(map[string]uint32)
	remap := make(map[uint32]uint32)
	remap[0] = 0
	translate := func(old uint32) uint32 {
		if old == 0 || int(old) >= len(v.sgrTable) {
			return 0
		}
		if id, ok := remap[old]; ok {
			return id
		}
		s := v.sgrTable[old]
		if s == "" {
			remap[old] = 0
			return 0
		}
		if id, ok := nextIndex[s]; ok {
			remap[old] = id
			return id
		}
		id := uint32(len(nextTable))
		nextTable = append(nextTable, s)
		nextIndex[s] = id
		remap[old] = id
		return id
	}
	v.curSGRID = translate(v.curSGRID)
	for _, g := range []*vtGrid{v.primary, v.alt} {
		if g == nil {
			continue
		}
		g.savedSGRID = translate(g.savedSGRID)
		for _, row := range g.cells {
			for i := range row {
				if row[i].sgrID != 0 {
					row[i].sgrID = translate(row[i].sgrID)
				}
			}
		}
	}
	for i := range v.scrollback.Len() {
		row := v.scrollback.At(i).cells
		for j := range row {
			if row[j].sgrID != 0 {
				row[j].sgrID = translate(row[j].sgrID)
			}
		}
		v.scrollback.replaceRowCells(i, row)
	}
	v.sgrTable = nextTable
	v.sgrIndex = nextIndex
}

func (v *vtState) linkString(id uint32) string {
	if id == 0 || int(id) >= len(v.linkTable) {
		return ""
	}
	return v.linkTable[id]
}

func (v *vtState) internLinkLocked(uri string) uint32 {
	if uri == "" {
		return 0
	}
	if id, ok := v.linkIndex[uri]; ok {
		return id
	}
	if len(v.linkTable) >= maxInternedLinks {
		v.compactLinkTableLocked()
		if id, ok := v.linkIndex[uri]; ok {
			return id
		}
	}
	if v.linkTable == nil {
		v.linkTable = []string{""}
	}
	if v.linkIndex == nil {
		v.linkIndex = make(map[string]uint32)
	}
	id := uint32(len(v.linkTable))
	v.linkTable = append(v.linkTable, uri)
	v.linkIndex[uri] = id
	return id
}

func (v *vtState) compactLinkTableLocked() {
	nextTable := []string{""}
	nextIndex := make(map[string]uint32)
	remap := map[uint32]uint32{0: 0}
	translate := func(old uint32) uint32 {
		if old == 0 || int(old) >= len(v.linkTable) {
			return 0
		}
		if id, ok := remap[old]; ok {
			return id
		}
		s := v.linkTable[old]
		if s == "" {
			remap[old] = 0
			return 0
		}
		if id, ok := nextIndex[s]; ok {
			remap[old] = id
			return id
		}
		id := uint32(len(nextTable))
		nextTable = append(nextTable, s)
		nextIndex[s] = id
		remap[old] = id
		return id
	}
	v.curLinkID = translate(v.curLinkID)
	for _, g := range []*vtGrid{v.primary, v.alt} {
		if g == nil {
			continue
		}
		g.savedLinkID = translate(g.savedLinkID)
		for _, row := range g.cells {
			for i := range row {
				if row[i].linkID != 0 {
					row[i].linkID = translate(row[i].linkID)
				}
			}
		}
	}
	for i := range v.scrollback.Len() {
		row := v.scrollback.At(i).cells
		for j := range row {
			if row[j].linkID != 0 {
				row[j].linkID = translate(row[j].linkID)
			}
		}
		v.scrollback.replaceRowCells(i, row)
	}
	v.linkTable = nextTable
	v.linkIndex = nextIndex
}

func (v *vtState) Resize(cols, rows int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if cols <= 0 || rows <= 0 {
		return
	}
	if cols == v.cols && rows == v.rows {
		return
	}
	// Raw cursor-movement ANSI bytes recorded at the previous geometry would corrupt
	// a resized viewport; switch snapshots cleanly to the reflowed VT grid + scrollback.
	v.invalidateRawReplay()
	v.lastGraphicRune = 0
	v.cols = cols
	v.rows = rows
	v.reflowPrimary(cols, rows)
	v.alt.resize(cols, rows)
}

func (v *vtState) ClearScrollback() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.scrollback.Clear()
	v.invalidateRawReplay()
}

func rowHasContent(row []vtCell) bool {
	for _, c := range row {
		if (c.ch != 0 && c.ch != ' ') || c.sgrID != 0 || c.linkID != 0 || c.wideCont {
			return true
		}
	}
	return false
}

func (v *vtState) reflowPrimary(cols, rows int) {
	g := v.primary
	lastActive := g.curRow
	for r := g.rows - 1; r > lastActive; r-- {
		if rowHasContent(g.cells[r]) || g.wrapped[r] {
			lastActive = r
			break
		}
	}

	sbLen := v.scrollback.Len()
	totalIn := sbLen + lastActive + 1
	// Reflow reads every historical row exactly once and copies the cells it
	// keeps into logical lines. Alternate two decode scratch buffers so packed
	// rows do not allocate one 146-cell backing per row during a resize.
	var rowScratch [2][]vtCell
	inRow := func(idx int) []vtCell {
		if idx < sbLen {
			slot := idx & 1
			rowScratch[slot] = v.scrollback.atInto(idx, rowScratch[slot]).cells
			return rowScratch[slot]
		}
		return g.cells[idx-sbLen]
	}
	inWrapped := func(idx int) bool {
		if idx < sbLen {
			return v.scrollback.Wrapped(idx)
		}
		return g.wrapped[idx-sbLen]
	}

	curAbsRow := sbLen + g.curRow
	savedAbsRow := sbLen + g.savedRow
	promptAbsRow := -1
	if v.atPrompt && !v.altScreen {
		promptAbsRow = sbLen + v.promptRow
	}

	outCells := make([][]vtCell, 0, totalIn)
	outWrapped := make([]bool, 0, totalIn)
	newCurRow, newCurCol := 0, 0
	newPendingWrap := false
	newSavedRow, newSavedCol := 0, 0
	newPromptRow := 0

	for i := 0; i < totalIn; {
		j := i
		for j < totalIn-1 && inWrapped(j) {
			j++
		}

		var logical []vtCell
		curIdx := -1
		savedIdx := -1
		hasPrompt := false

		for k := i; k <= j; k++ {
			row := inRow(k)
			rowEnd := len(row)
			if k == j {
				for rowEnd > 0 {
					c := row[rowEnd-1]
					if (c.ch == 0 || c.ch == ' ') && c.sgrID == 0 && c.linkID == 0 && !c.wideCont {
						rowEnd--
					} else {
						break
					}
				}
			} else if rowEnd > 0 {
				nextRow := inRow(k + 1)
				last := row[rowEnd-1]
				if (last.ch == 0 || last.ch == ' ') && last.sgrID == 0 && last.linkID == 0 && !last.wideCont && len(nextRow) >= 2 && nextRow[1].wideCont {
					if !(k == curAbsRow && g.curCol == rowEnd-1) && !(k == savedAbsRow && g.savedCol == rowEnd-1) {
						rowEnd--
					}
				}
			}

			for col := 0; col < rowEnd; col++ {
				c := row[col]
				if c.wideCont {
					if k == curAbsRow && g.curCol == col && curIdx < 0 && len(logical) > 0 {
						curIdx = len(logical) - 1
					}
					if k == savedAbsRow && g.savedCol == col && savedIdx < 0 && len(logical) > 0 {
						savedIdx = len(logical) - 1
					}
					continue
				}
				if k == curAbsRow && g.curCol == col {
					curIdx = len(logical)
				}
				if k == savedAbsRow && g.savedCol == col {
					savedIdx = len(logical)
				}
				logical = append(logical, c)
			}

			if k == curAbsRow && curIdx < 0 {
				if g.pendingWrap && k == j {
					curIdx = len(logical)
				} else {
					curIdx = len(logical) + max(0, g.curCol-rowEnd)
				}
			}
			if k == savedAbsRow && savedIdx < 0 {
				savedIdx = len(logical) + max(0, g.savedCol-rowEnd)
			}
			if k == promptAbsRow {
				hasPrompt = true
			}
		}

		lineStartRow := len(outCells)
		rowIdx := len(outCells)
		curOut := makeBlankRow(cols, 0)
		outCells = append(outCells, curOut)
		outWrapped = append(outWrapped, false)
		outCol := 0

		for idx, c := range logical {
			w := v.cellWidth(c.ch)
			if (w == 2 && cols >= 2 && outCol >= cols-1) || outCol >= cols {
				outWrapped[rowIdx] = true
				curOut = makeBlankRow(cols, 0)
				outCol = 0
				rowIdx = len(outCells)
				outCells = append(outCells, curOut)
				outWrapped = append(outWrapped, false)
			}
			if idx == curIdx {
				newCurRow = rowIdx
				newCurCol = outCol
				newPendingWrap = false
			}
			if idx == savedIdx {
				newSavedRow = rowIdx
				newSavedCol = outCol
			}
			curOut[outCol] = c
			if w == 2 && outCol+1 < cols {
				curOut[outCol+1] = vtCell{sgrID: c.sgrID, linkID: c.linkID, wideCont: true}
				outCol += 2
			} else {
				outCol++
			}
		}

		if curIdx >= len(logical) {
			if outCol >= cols {
				newCurRow = rowIdx
				newCurCol = cols - 1
				newPendingWrap = true
			} else {
				newCurRow = rowIdx
				newCurCol = min(cols-1, outCol+(curIdx-len(logical)))
				newPendingWrap = false
			}
		}
		if savedIdx >= len(logical) {
			newSavedRow = rowIdx
			newSavedCol = min(cols-1, outCol+(savedIdx-len(logical)))
		}
		if hasPrompt {
			newPromptRow = lineStartRow
		}

		i = j + 1
	}

	split := 0
	if len(outCells) > rows {
		// Never shrink the split to keep the cursor visible: rows pushed past the
		// bottom edge would be dropped from both the grid and the scrollback,
		// permanently losing text. Keeping every content row means the cursor may
		// clamp to the screen edge until the application repaints after SIGWINCH,
		// which is transient; lost text is not.
		split = len(outCells) - rows
	}

	if split > 0 {
		sbStart := 0
		if split > maxRetainedScrollback {
			sbStart = split - maxRetainedScrollback
		}
		v.scrollback.Replace(outCells[sbStart:split], outWrapped[sbStart:split])
	} else {
		v.scrollback.Clear()
	}

	nextCells := make([][]vtCell, rows)
	nextWrapped := make([]bool, rows)
	copyCount := min(rows, len(outCells)-split)
	for r := 0; r < copyCount; r++ {
		nextCells[r] = outCells[split+r]
		nextWrapped[r] = outWrapped[split+r]
	}
	for r := copyCount; r < rows; r++ {
		nextCells[r] = makeBlankRow(cols, 0)
	}

	g.cells = nextCells
	g.wrapped = nextWrapped
	g.cols = cols
	g.rows = rows
	g.scrollTop = 0
	g.scrollBot = rows - 1
	g.curRow = max(0, min(rows-1, newCurRow-split))
	g.curCol = max(0, min(cols-1, newCurCol))
	g.pendingWrap = newPendingWrap
	g.savedRow = max(0, min(rows-1, newSavedRow-split))
	g.savedCol = max(0, min(cols-1, newSavedCol))
	if v.atPrompt && !v.altScreen {
		v.promptRow = max(0, min(rows-1, newPromptRow-split))
	}
}

func (v *vtState) invalidateRawReplay() {
	v.rawPrimary = nil
	v.rawReplayLost = true
}

// Feed ingests raw PTY output bytes, updates the VT grid/modes/title/cwd, and returns the monotonic `outputSequence`.
func (v *vtState) Feed(chunk []byte) uint64 {
	seq, _, _, _, _, _ := v.feedWithMeta(chunk)
	return seq
}

// feedWithMeta projects live terminal metadata and detects program-status probes.
func (v *vtState) feedWithMeta(chunk []byte) (seq uint64, titleChanged bool, statusChanged bool, title string, agentStatus string, statusQuery bool) {
	return v.feedWithResume(chunk, nil)
}

// feedWithResume consumes live OSC 7577 in addition to ordinary VT metadata.
// The report callback is synchronous under v.mu and must not reenter the VT.
func (v *vtState) feedWithResume(chunk []byte, report func(string)) (seq uint64, titleChanged bool, statusChanged bool, title string, agentStatus string, statusQuery bool) {
	seq, titleChanged, statusChanged, title, agentStatus, statusQuery, _, _ = v.feedWithResumeOutput(chunk, report)
	return
}

// feedWithResumeOutput removes private OSC 7577 and answers live cursor probes
// at the position they were issued, before any renderer can see or reply to them.
func (v *vtState) feedWithResumeOutput(chunk []byte, report func(string)) (seq uint64, titleChanged bool, statusChanged bool, title string, agentStatus string, statusQuery bool, output, cursorReplies []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(chunk) == 0 {
		return v.seq, false, false, v.lastTitle, v.lastAgentStatus, false, nil, nil
	}
	v.statusQuery = false
	prevTitle := v.lastTitle
	prevStatus := v.lastAgentStatus
	v.seq++
	output = v.resumeOSC.filter(chunk, report)

	data := output
	if len(data) > 0 && len(v.utf8Carry) > 0 {
		combined := make([]byte, 0, len(v.utf8Carry)+len(data))
		combined = append(combined, v.utf8Carry...)
		combined = append(combined, data...)
		v.utf8Carry = v.utf8Carry[:0]
		data = combined
	}

	for len(data) > 0 {
		if v.escMode != 0 {
			b := data[0]
			data = data[1:]
			if b == 'n' && v.escMode == 2 && len(v.escBuf) == 3 && v.escBuf[2] == '6' {
				g := v.activeGrid()
				if cursorReplies == nil {
					output = bytes.Clone(output)
				}
				cursorReplies = fmt.Appendf(cursorReplies, "\x1b[%d;%dR", g.curRow+1, g.curCol+1)
				// Cancel the CSI in viewer output, even if its prefix was
				// already sent in an earlier chunk. Keep all other bytes.
				output[len(output)-len(data)-1] = 0x18
			}
			v.feedEscapeByte(b)
			continue
		}
		b := data[0]
		if b == 0x1b {
			v.escMode = 1
			v.escBuf = append(v.escBuf[:0], 0x1b)
			data = data[1:]
			continue
		}
		if b < 0x80 {
			data = data[1:]
			v.feedRune(rune(b))
			continue
		}
		if !utf8.FullRune(data) {
			if len(data) < utf8.UTFMax {
				v.utf8Carry = append(v.utf8Carry[:0], data...)
				break
			}
		}
		r, width := utf8.DecodeRune(data)
		if r == utf8.RuneError && width == 1 {
			data = data[1:]
			continue
		}
		data = data[width:]
		v.feedRune(r)
	}
	if !v.rawReplayLost {
		// Fall back to the VT grid for long-running sessions rather than replaying old frames.
		sanitized := stripTerminalQueries(output)
		if len(sanitized) > fastRawReplayCap-len(v.rawPrimary) {
			v.invalidateRawReplay()
		} else {
			v.rawPrimary = append(v.rawPrimary, sanitized...)
		}
	}
	if len(output) > 0 {
		v.lastOutputAtMS = time.Now().UnixMilli()
	}
	if v.lastTitle != prevTitle {
		v.lastTitleAtMS = v.lastOutputAtMS
	}
	if v.lastAgentStatus != prevStatus {
		v.lastStatusAtMS = v.lastOutputAtMS
	}
	return v.seq, v.lastTitle != prevTitle, v.lastAgentStatus != prevStatus, v.lastTitle, v.lastAgentStatus, v.statusQuery, output, cursorReplies
}

// saveCursor is DECSC: the cursor's place and its pen.
func (v *vtState) saveCursor(g *vtGrid) {
	g.savedRow, g.savedCol = g.curRow, g.curCol
	g.savedSGR, g.savedSGRID = v.curSGR, v.curSGRID
	g.savedLink, g.savedLinkID = v.curLink, v.curLinkID
}

// restoreCursor is DECRC: the saved place and pen, as a real terminal
// restores them. Keeping the current pen instead paints the text written
// after the restore in whatever style was active, such as a selected
// item's inverse highlight, until the next full redraw.
func (v *vtState) restoreCursor(g *vtGrid) {
	g.curRow = max(0, min(g.rows-1, g.savedRow))
	g.curCol = max(0, min(g.cols-1, g.savedCol))
	g.pendingWrap = false
	v.curSGR = g.savedSGR
	v.curSGRID = g.savedSGRID
	v.curPen = parseSGRPen(v.curSGR)
	v.curLink = g.savedLink
	v.curLinkID = g.savedLinkID
}

func (v *vtState) activeGrid() *vtGrid {
	if v.altScreen {
		return v.alt
	}
	return v.primary
}

func (v *vtState) scrollUp(g *vtGrid, lines int) {
	top, bot := g.scrollTop, g.scrollBot
	if top < 0 || bot >= g.rows || top >= bot {
		top, bot = 0, g.rows-1
	}
	for n := 0; n < lines; n++ {
		var recycled []vtCell
		if g == v.primary && top == 0 {
			recycled = v.scrollback.Push(g.cells[0], g.wrapped[0])
		}
		for r := top; r < bot; r++ {
			g.cells[r] = g.cells[r+1]
			g.wrapped[r] = g.wrapped[r+1]
		}
		if cap(recycled) >= g.cols {
			row := recycled[:g.cols]
			fillBlankRow(row, v.curSGRID)
			g.cells[bot] = row
		} else {
			g.cells[bot] = makeBlankRow(g.cols, v.curSGRID)
		}
		g.wrapped[bot] = false
	}
}

func (v *vtState) scrollDown(g *vtGrid, lines int) {
	top, bot := g.scrollTop, g.scrollBot
	if top < 0 || bot >= g.rows || top >= bot {
		top, bot = 0, g.rows-1
	}
	for n := 0; n < lines; n++ {
		for r := bot; r > top; r-- {
			g.cells[r] = g.cells[r-1]
			g.wrapped[r] = g.wrapped[r-1]
		}
		g.cells[top] = makeBlankRow(g.cols, v.curSGRID)
		g.wrapped[top] = false
	}
}

func (v *vtState) lineFeed(g *vtGrid) {
	g.pendingWrap = false
	if g.curRow == g.scrollBot {
		v.scrollUp(g, 1)
	} else if g.curRow < g.rows-1 {
		g.curRow++
	}
}

func clearWideOverlap(row []vtCell, col int) {
	if col < 0 || col >= len(row) {
		return
	}
	if row[col].wideCont {
		row[col] = vtCell{ch: ' ', sgrID: row[col].sgrID, linkID: row[col].linkID}
		if col > 0 {
			row[col-1] = vtCell{ch: ' ', sgrID: row[col-1].sgrID, linkID: row[col-1].linkID}
		}
		return
	}
	if col+1 < len(row) && row[col+1].wideCont {
		row[col] = vtCell{ch: ' ', sgrID: row[col].sgrID, linkID: row[col].linkID}
		row[col+1] = vtCell{ch: ' ', sgrID: row[col+1].sgrID, linkID: row[col+1].linkID}
	}
}

// printGraphicRune draws a code point, or an interned cluster (r < 0) for REP.
func (v *vtState) printGraphicRune(g *vtGrid, r rune) {
	w := 0
	if r < 0 {
		w = clusterDisplayWidth(v.graphemeString(r))
	} else {
		w = runeDisplayWidth(r)
	}
	if w == 0 {
		return
	}
	if !g.autoWrap {
		g.pendingWrap = false
		if w == 2 && g.curCol >= g.cols-1 && g.cols >= 2 {
			g.curCol = g.cols - 2
		}
	} else if g.pendingWrap || (w == 2 && g.curCol >= g.cols-1 && g.cols >= 2) {
		g.wrapped[g.curRow] = true
		g.curCol = 0
		v.lineFeed(g)
	}
	row := g.cells[g.curRow]
	clearWideOverlap(row, g.curCol)
	if w == 2 && g.curCol+1 < g.cols {
		clearWideOverlap(row, g.curCol+1)
	}
	row[g.curCol] = vtCell{ch: r, sgrID: v.curSGRID, linkID: v.curLinkID}
	v.lastGraphicRune = r
	v.lastCellGrid, v.lastCellRow, v.lastCellCol = g, g.curRow, g.curCol
	v.joinNext = false
	if w == 2 && g.curCol+1 < g.cols {
		row[g.curCol+1] = vtCell{sgrID: v.curSGRID, linkID: v.curLinkID, wideCont: true}
		if g.curCol+2 >= g.cols {
			g.curCol = g.cols - 1
			g.pendingWrap = g.autoWrap
		} else {
			g.curCol += 2
		}
	} else if g.curCol >= g.cols-1 {
		g.pendingWrap = g.autoWrap
	} else {
		g.curCol++
	}
}

func (v *vtState) feedRune(r rune) {
	if v.commandAtMS > 0 && !v.atPrompt && r > ' ' && r != 0x7f {
		v.commandPainted = true
	}
	g := v.activeGrid()
	switch r {
	case 0x00, 0x07:
		return
	case '\r':
		v.lastGraphicRune = 0
		g.curCol = 0
		g.pendingWrap = false
		g.wrapped[g.curRow] = false
	case '\n', '\v', '\f':
		v.lastGraphicRune = 0
		g.wrapped[g.curRow] = false
		v.lineFeed(g)
	case '\b':
		v.lastGraphicRune = 0
		g.pendingWrap = false
		if g.curCol > 0 {
			g.curCol--
		}
	case '\t':
		v.lastGraphicRune = 0
		g.pendingWrap = false
		next := ((g.curCol / 8) + 1) * 8
		g.curCol = min(g.cols-1, next)
	default:
		if r < 0x20 || r == 0x7f {
			return
		}
		// Nothing below U+0300 extends a cluster, which keeps plain text cheap.
		if (r >= 0x300 || v.joinNext) && v.joinGrapheme(g, r) {
			return
		}
		v.printGraphicRune(g, r)
	}
}

func (v *vtState) feedEscapeByte(b byte) {
	if b == 0x18 || b == 0x1a {
		// CAN / SUB abort any in-progress escape or control string immediately.
		v.escMode = 0
		v.escBuf = v.escBuf[:0]
		v.lastGraphicRune = 0
		return
	}
	v.escBuf = append(v.escBuf, b)
	if len(v.escBuf) > 16384 {
		v.escMode = 0
		v.escBuf = v.escBuf[:0]
		return
	}
	switch v.escMode {
	case 1: // Saw ESC
		if b >= 0x20 && b <= 0x2f {
			v.escMode = 7
			return
		}
		if b == 0x1b {
			v.escBuf = append(v.escBuf[:0], 0x1b)
			return
		}
		if b < 0x20 {
			v.escBuf = v.escBuf[:len(v.escBuf)-1]
			v.feedRune(rune(b))
			return
		}
		switch b {
		case '[':
			v.escMode = 2 // CSI
		case ']':
			v.escMode = 3 // OSC
		case 'P', '^', '_':
			v.escMode = 5 // DCS / PM / APC
		case '7':
			v.lastGraphicRune = 0
			v.saveCursor(v.activeGrid())
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		case '8':
			v.lastGraphicRune = 0
			v.restoreCursor(v.activeGrid())
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		case 'D':
			v.lastGraphicRune = 0
			g := v.activeGrid()
			g.wrapped[g.curRow] = false
			v.lineFeed(g)
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		case 'E':
			v.lastGraphicRune = 0
			g := v.activeGrid()
			g.wrapped[g.curRow] = false
			g.curCol = 0
			v.lineFeed(g)
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		case 'M':
			v.lastGraphicRune = 0
			g := v.activeGrid()
			g.pendingWrap = false
			if g.curRow == g.scrollTop {
				v.scrollDown(g, 1)
			} else if g.curRow > 0 {
				g.curRow--
			}
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		case 'c':
			v.curSGR = ""
			v.curSGRID = 0
			v.curPen = sgrPen{}
			v.curLink = ""
			v.curLinkID = 0
			v.lastGraphicRune = 0
			v.altScreen = false
			v.cursorHidden = false
			v.bracketedPaste = false
			v.mouseTracking = 0
			v.mouseEncoding = 0
			v.altScroll = 0
			v.focusEvents = false
			v.kittyStack = nil
			v.primary = newVTGrid(v.cols, v.rows)
			v.alt = newVTGrid(v.cols, v.rows)
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		default:
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		}
	case 7: // ESC intermediates (e.g. charset designation)
		if b >= 0x20 && b <= 0x2f {
			return
		}
		v.escBuf = v.escBuf[:0]
		switch {
		case b == 0x1b:
			v.escMode = 1
			v.escBuf = append(v.escBuf, b)
		case b < 0x20:
			v.escMode = 0
			v.feedRune(rune(b))
		default:
			v.escMode = 0
		}
	case 2: // CSI
		if b == 0x1b {
			v.escMode = 1
			v.escBuf = append(v.escBuf[:0], 0x1b)
			return
		}
		if b < 0x20 {
			// VT100/Ghostty execute C0 controls mid-CSI without aborting the CSI sequence.
			v.escBuf = v.escBuf[:len(v.escBuf)-1]
			v.feedRune(rune(b))
			return
		}
		if b >= 0x40 && b <= 0x7e {
			body := string(v.escBuf[2 : len(v.escBuf)-1])
			v.handleCSI(body, b)
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		}
	case 3: // OSC
		if b == 0x07 {
			v.handleOSC(string(v.escBuf[2 : len(v.escBuf)-1]))
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		} else if b == 0x1b {
			v.escMode = 4
		}
	case 4: // OSC + ESC
		if b == '\\' {
			v.handleOSC(string(v.escBuf[2 : len(v.escBuf)-2]))
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
			return
		}
		// ESC followed by anything other than '\' aborted the OSC and started a new ESC sequence.
		v.escMode = 1
		v.escBuf = append(v.escBuf[:0], 0x1b)
		v.feedEscapeByte(b)
	case 5: // DCS / PM / APC
		if b == 0x07 {
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		} else if b == 0x1b {
			v.escMode = 6
		}
	case 6:
		if b == '\\' {
			v.escMode = 0
			v.escBuf = v.escBuf[:0]
		} else if b != 0x1b {
			v.escMode = 5
		}
	}
}

func parseCSIIntsInto(s string, buf *[16]int) []int {
	if s == "" {
		return nil
	}
	count := 0
	val := 0
	inColon := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == ';' {
			if count < len(buf) {
				buf[count] = val
				count++
			}
			val = 0
			inColon = false
			continue
		}
		if b == ':' {
			inColon = true
			continue
		}
		if !inColon && b >= '0' && b <= '9' {
			val = val*10 + int(b-'0')
		}
	}
	if count < len(buf) {
		buf[count] = val
		count++
	}
	return buf[:count]
}

func csiParam(nums []int, idx, def int) int {
	if idx < len(nums) && nums[idx] > 0 {
		return nums[idx]
	}
	return def
}

func (v *vtState) handleCSI(params string, final byte) {
	if final != 'b' {
		v.lastGraphicRune = 0
	}
	g := v.activeGrid()
	intermediateStart := len(params)
	for i := 0; i < len(params); i++ {
		b := params[i]
		if b >= 0x20 && b <= 0x2f {
			intermediateStart = i
			break
		}
		if b < 0x30 || b > 0x3f {
			return
		}
	}
	paramPart := params[:intermediateStart]
	intermediate := params[intermediateStart:]
	for i := 0; i < len(intermediate); i++ {
		if intermediate[i] < 0x20 || intermediate[i] > 0x2f {
			return
		}
	}
	prefix := byte(0)
	clean := paramPart
	if len(clean) > 0 && (clean[0] == '?' || clean[0] == '>' || clean[0] == '<' || clean[0] == '=') {
		prefix = clean[0]
		clean = clean[1:]
	}
	for i := 0; i < len(clean); i++ {
		if clean[i] >= '<' && clean[i] <= '?' {
			return
		}
	}
	if intermediate != "" {
		if intermediate == "!" && prefix == 0 && final == 'p' {
			// DECSTR: soft terminal reset.
			v.cursorHidden = false
			v.curSGR = ""
			v.curSGRID = 0
			v.curPen = sgrPen{}
			v.curLink = ""
			v.curLinkID = 0
			g.autoWrap = true
			g.pendingWrap = false
			g.scrollTop = 0
			g.scrollBot = g.rows - 1
			g.savedRow, g.savedCol = 0, 0
			g.savedSGR, g.savedSGRID = "", 0
			g.savedLink, g.savedLinkID = "", 0
		}
		return
	}
	var numBuf [16]int
	nums := parseCSIIntsInto(clean, &numBuf)

	// Kitty keyboard protocol (`CSI > flags u`, `CSI = flags u`, `CSI < count u`)
	if final == 'u' && (prefix == '>' || prefix == '=' || prefix == '<') {
		switch prefix {
		case '>':
			flags := uint(0)
			if len(nums) > 0 && nums[0] >= 0 {
				flags = uint(nums[0])
			}
			v.kittyStack = append(v.kittyStack, flags)
			if len(v.kittyStack) > 16 {
				v.kittyStack = v.kittyStack[len(v.kittyStack)-16:]
			}
		case '=':
			flags := uint(0)
			if len(nums) > 0 && nums[0] >= 0 {
				flags = uint(nums[0])
			}
			if len(v.kittyStack) == 0 {
				v.kittyStack = []uint{flags}
			} else {
				v.kittyStack[len(v.kittyStack)-1] = flags
			}
		case '<':
			pop := csiParam(nums, 0, 1)
			if pop >= len(v.kittyStack) {
				v.kittyStack = nil
			} else {
				v.kittyStack = v.kittyStack[:len(v.kittyStack)-pop]
			}
		}
		return
	}

	if prefix == '?' && (final == 'h' || final == 'l') {
		enable := final == 'h'
		for _, mode := range nums {
			switch mode {
			case 7:
				ag := v.activeGrid()
				ag.autoWrap = enable
				if !enable {
					ag.pendingWrap = false
				}
			case 25:
				v.cursorHidden = !enable
			case 47, 1047, 1049:
				if enable && !v.altScreen {
					// A PTY read can straddle the buffer switch. Replaying only
					// primary reads could re-enter alt without its matching exit.
					v.invalidateRawReplay()
					if mode == 1049 {
						v.saveCursor(v.primary)
					}
					v.alt = newVTGrid(v.cols, v.rows)
					v.altScreen = true
				} else if !enable && v.altScreen {
					v.altScreen = false
					if mode == 1049 {
						v.restoreCursor(v.primary)
					}
				}
			case 2004:
				v.bracketedPaste = enable
			case 9, 1000, 1002, 1003:
				// Like the live terminal, the last SET selects a tracking
				// mode and a RESET of any tracking mode returns to none.
				v.mouseTracking = 0
				if enable {
					v.mouseTracking = mode
				}
			case 1005, 1006, 1015, 1016:
				v.mouseEncoding = 0
				if enable {
					v.mouseEncoding = mode
				}
			case 1004:
				v.focusEvents = enable
			case 1007:
				v.altScroll = -1
				if enable {
					v.altScroll = 1
				}
			}
		}
		return
	}
	if prefix != 0 {
		return
	}

	switch final {
	case 's':
		// SCOSC; with parameters it is DECSLRM, which the grid does not model.
		if len(nums) == 0 {
			v.saveCursor(g)
		}
	case 'u':
		// SCORC (kitty keyboard `CSI > u` and friends returned above).
		v.restoreCursor(g)
	case 'A':
		g.pendingWrap = false
		g.curRow = max(0, g.curRow-csiParam(nums, 0, 1))
	case 'B':
		g.pendingWrap = false
		g.curRow = min(g.rows-1, g.curRow+csiParam(nums, 0, 1))
	case 'C', 'a':
		g.pendingWrap = false
		g.curCol = min(g.cols-1, g.curCol+csiParam(nums, 0, 1))
	case 'D':
		g.pendingWrap = false
		g.curCol = max(0, g.curCol-csiParam(nums, 0, 1))
	case 'E':
		g.pendingWrap = false
		g.curRow = min(g.rows-1, g.curRow+csiParam(nums, 0, 1))
		g.curCol = 0
	case 'F':
		g.pendingWrap = false
		g.curRow = max(0, g.curRow-csiParam(nums, 0, 1))
		g.curCol = 0
	case 'G', '`':
		g.pendingWrap = false
		g.curCol = max(0, min(g.cols-1, csiParam(nums, 0, 1)-1))
	case 'I':
		// CHT: cursor horizontal forward tab (`ultraviolet` moveCursor).
		g.pendingWrap = false
		n := min(g.cols, csiParam(nums, 0, 1))
		for i := 0; i < n; i++ {
			g.curCol = min(g.cols-1, ((g.curCol/8)+1)*8)
		}
	case 'Z':
		// CBT: cursor backward tab (`ultraviolet` moveCursor).
		g.pendingWrap = false
		n := min(g.cols, csiParam(nums, 0, 1))
		for i := 0; i < n; i++ {
			if g.curCol > 0 {
				g.curCol = ((g.curCol - 1) / 8) * 8
			}
		}
	case 'b':
		// REP: repeat preceding graphic character (`ultraviolet` space/border runs).
		if v.lastGraphicRune != 0 {
			n := min(max(1, g.cols*g.rows), csiParam(nums, 0, 1))
			ch := v.lastGraphicRune
			for i := 0; i < n; i++ {
				v.printGraphicRune(g, ch)
			}
		}
	case 'd':
		g.pendingWrap = false
		g.curRow = max(0, min(g.rows-1, csiParam(nums, 0, 1)-1))
	case 'e':
		g.pendingWrap = false
		g.curRow = min(g.rows-1, g.curRow+csiParam(nums, 0, 1))
	case 'H', 'f':
		g.pendingWrap = false
		g.curRow = max(0, min(g.rows-1, csiParam(nums, 0, 1)-1))
		g.curCol = max(0, min(g.cols-1, csiParam(nums, 1, 1)-1))
	case 'J':
		g.pendingWrap = false
		mode := 0
		if len(nums) > 0 {
			mode = nums[0]
		}
		switch mode {
		case 0:
			g.wrapped[g.curRow] = false
			clearWideOverlap(g.cells[g.curRow], g.curCol)
			for c := g.curCol; c < g.cols; c++ {
				g.cells[g.curRow][c] = vtCell{ch: ' ', sgrID: v.curSGRID}
			}
			for r := g.curRow + 1; r < g.rows; r++ {
				g.cells[r] = makeBlankRow(g.cols, v.curSGRID)
				g.wrapped[r] = false
			}
		case 1:
			for r := 0; r < g.curRow; r++ {
				g.cells[r] = makeBlankRow(g.cols, v.curSGRID)
				g.wrapped[r] = false
			}
			clearWideOverlap(g.cells[g.curRow], g.curCol)
			for c := 0; c <= g.curCol && c < g.cols; c++ {
				g.cells[g.curRow][c] = vtCell{ch: ' ', sgrID: v.curSGRID}
			}
		case 2, 3:
			for r := 0; r < g.rows; r++ {
				g.cells[r] = makeBlankRow(g.cols, v.curSGRID)
				g.wrapped[r] = false
			}
			if mode == 3 && !v.altScreen {
				v.scrollback.Clear()
				v.invalidateRawReplay()
			}
		}
	case 'K':
		g.pendingWrap = false
		mode := 0
		if len(nums) > 0 {
			mode = nums[0]
		}
		switch mode {
		case 0:
			g.wrapped[g.curRow] = false
			clearWideOverlap(g.cells[g.curRow], g.curCol)
			for c := g.curCol; c < g.cols; c++ {
				g.cells[g.curRow][c] = vtCell{ch: ' ', sgrID: v.curSGRID}
			}
		case 1:
			clearWideOverlap(g.cells[g.curRow], g.curCol)
			for c := 0; c <= g.curCol && c < g.cols; c++ {
				g.cells[g.curRow][c] = vtCell{ch: ' ', sgrID: v.curSGRID}
			}
		case 2:
			g.cells[g.curRow] = makeBlankRow(g.cols, v.curSGRID)
			g.wrapped[g.curRow] = false
		}
	case 'X':
		g.pendingWrap = false
		n := csiParam(nums, 0, 1)
		end := min(g.cols, g.curCol+n)
		if end > g.curCol {
			clearWideOverlap(g.cells[g.curRow], g.curCol)
			clearWideOverlap(g.cells[g.curRow], end-1)
		}
		for c := g.curCol; c < end; c++ {
			g.cells[g.curRow][c] = vtCell{ch: ' ', sgrID: v.curSGRID}
		}
	case 'P':
		g.pendingWrap = false
		n := min(g.cols-g.curCol, csiParam(nums, 0, 1))
		row := g.cells[g.curRow]
		clearWideOverlap(row, g.curCol)
		if g.curCol+n < g.cols {
			clearWideOverlap(row, g.curCol+n)
		}
		copy(row[g.curCol:], row[g.curCol+n:])
		for c := g.cols - n; c < g.cols; c++ {
			row[c] = vtCell{ch: ' ', sgrID: v.curSGRID}
		}
	case '@':
		g.pendingWrap = false
		n := min(g.cols-g.curCol, csiParam(nums, 0, 1))
		row := g.cells[g.curRow]
		clearWideOverlap(row, g.curCol)
		if g.cols-n > g.curCol && g.cols-n < g.cols {
			clearWideOverlap(row, g.cols-n)
		}
		copy(row[g.curCol+n:], row[g.curCol:g.cols-n])
		for c := g.curCol; c < g.curCol+n; c++ {
			row[c] = vtCell{ch: ' ', sgrID: v.curSGRID}
		}
		if g.cols > 0 && v.cellWidth(row[g.cols-1].ch) == 2 {
			row[g.cols-1] = vtCell{ch: ' ', sgrID: row[g.cols-1].sgrID, linkID: row[g.cols-1].linkID}
		}
	case 'L':
		g.pendingWrap = false
		g.curCol = 0
		if g.curRow >= g.scrollTop && g.curRow <= g.scrollBot {
			n := min(g.scrollBot-g.curRow+1, csiParam(nums, 0, 1))
			for i := 0; i < n; i++ {
				for r := g.scrollBot; r > g.curRow; r-- {
					g.cells[r] = g.cells[r-1]
					g.wrapped[r] = g.wrapped[r-1]
				}
				g.cells[g.curRow] = makeBlankRow(g.cols, v.curSGRID)
				g.wrapped[g.curRow] = false
			}
		}
	case 'M':
		g.pendingWrap = false
		g.curCol = 0
		if g.curRow >= g.scrollTop && g.curRow <= g.scrollBot {
			n := min(g.scrollBot-g.curRow+1, csiParam(nums, 0, 1))
			for i := 0; i < n; i++ {
				for r := g.curRow; r < g.scrollBot; r++ {
					g.cells[r] = g.cells[r+1]
					g.wrapped[r] = g.wrapped[r+1]
				}
				g.cells[g.scrollBot] = makeBlankRow(g.cols, v.curSGRID)
				g.wrapped[g.scrollBot] = false
			}
		}
	case 'S':
		v.scrollUp(g, csiParam(nums, 0, 1))
	case 'T':
		v.scrollDown(g, csiParam(nums, 0, 1))
	case 'r':
		top := csiParam(nums, 0, 1) - 1
		bot := csiParam(nums, 1, g.rows) - 1
		if top >= 0 && bot < g.rows && top < bot {
			g.scrollTop = top
			g.scrollBot = bot
			g.curRow, g.curCol = 0, 0
			g.pendingWrap = false
		}
	case 'm':
		v.applySGR(clean)
	}
}

func (v *vtState) handleOSC(body string) {
	code, rest, ok := strings.Cut(body, ";")
	if !ok {
		return
	}
	switch code {
	case "0", "2":
		if len(rest) <= 512 {
			v.lastTitle = rest
		}
	case "7":
		if u, err := url.Parse(rest); err == nil && u.Scheme == "file" && u.Path != "" {
			p := u.Path
			if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = strings.ReplaceAll(p[1:], "/", `\`)
			}
			v.cwd = p
		}
	case "8":
		if _, uri, hasURI := strings.Cut(rest, ";"); hasURI && len(uri) <= 2048 {
			clean := true
			for i := 0; i < len(uri); i++ {
				if uri[i] < 0x20 || uri[i] == 0x7f {
					clean = false
					break
				}
			}
			if clean {
				v.curLink = uri
				v.curLinkID = v.internLinkLocked(uri)
			}
		}
	case "133":
		if rest != "" {
			switch rest[0] {
			case 'A':
				v.atPrompt = true
				v.promptRow = v.activeGrid().curRow
			case 'B', 'I', 'N', 'P':
				v.atPrompt = true
			case 'C':
				v.atPrompt = false
				v.commandAtMS = time.Now().UnixMilli()
				v.commandPainted = false
			case 'D':
				v.atPrompt = false
			}
		}
	case "7501":
		v.handleProgramStatus(rest)
	case "9999":
		if len(rest) <= 16384 && strings.HasPrefix(strings.TrimSpace(rest), "{") {
			v.lastAgentStatus = strings.TrimSpace(rest)
		}
	}
}

type vtModes struct {
	AlternateScreen    bool  `json:"alternateScreen"`
	KittyKeyboardFlags *uint `json:"kittyKeyboardFlags,omitempty"`
}

type vtVisibleProjection struct {
	Lines    []string                       `json:"lines"`
	TailRows int                            `json:"tailRows"`
	Cursor   *orcarpc.TerminalCursorContext `json:"cursor,omitempty"`
}

type vtSnapshotPayload struct {
	Exit                  *ExitCause           `json:"exit,omitempty"`
	Cols                  int                  `json:"cols"`
	Rows                  int                  `json:"rows"`
	CWD                   string               `json:"cwd,omitempty"`
	LastTitle             string               `json:"lastTitle,omitempty"`
	AgentStatus           string               `json:"agentStatus,omitempty"`
	ScrollbackANSI        string               `json:"scrollbackAnsi"`
	SnapshotANSI          string               `json:"snapshotAnsi"`
	PendingEscapeTailANSI string               `json:"pendingEscapeTailAnsi,omitempty"`
	RehydrateSequences    string               `json:"rehydrateSequences,omitempty"`
	FrameRestoreANSI      string               `json:"frameRestoreAnsi,omitempty"`
	OutputSequence        uint64               `json:"outputSequence"`
	OutputAtMS            int64                `json:"outputAtMs,omitempty"`
	TitleAtMS             int64                `json:"titleAtMs,omitempty"`
	StatusAtMS            int64                `json:"statusAtMs,omitempty"`
	CommandAtMS           int64                `json:"commandAtMs,omitempty"`
	CommandPainted        *bool                `json:"commandPainted,omitempty"`
	Modes                 vtModes              `json:"modes"`
	VisibleProjection     *vtVisibleProjection `json:"visibleProjection,omitempty"`
}

type vtMeta struct {
	OutputSequence uint64
	CWD            string
	LastTitle      string
	AgentStatus    string
	AltScreen      bool
	AtPrompt       bool
	CurRow         int
	CurCol         int
}

// meta returns O(1) VT metadata without rendering scrollback or grid ANSI.
func (v *vtState) meta() vtMeta {
	v.mu.Lock()
	defer v.mu.Unlock()
	g := v.activeGrid()
	return vtMeta{
		OutputSequence: v.seq,
		CWD:            v.cwd,
		LastTitle:      v.lastTitle,
		AgentStatus:    v.lastAgentStatus,
		AltScreen:      v.altScreen,
		AtPrompt:       v.atPrompt,
		CurRow:         g.curRow,
		CurCol:         g.curCol,
	}
}

func (v *vtState) snapshot(scrollbackRows int, includeVisible bool) vtSnapshotPayload {
	return v.snapshotWithCursor(scrollbackRows, includeVisible, 0)
}

func (v *vtState) snapshotWithCursor(scrollbackRows int, includeVisible bool, cursorRadius int) vtSnapshotPayload {
	v.mu.Lock()
	defer v.mu.Unlock()

	var modes vtModes
	modes.AlternateScreen = v.altScreen
	if len(v.kittyStack) > 0 {
		top := v.kittyStack[len(v.kittyStack)-1]
		modes.KittyKeyboardFlags = &top
	}

	out := vtSnapshotPayload{
		Cols:           v.cols,
		Rows:           v.rows,
		CWD:            v.cwd,
		LastTitle:      v.lastTitle,
		AgentStatus:    v.lastAgentStatus,
		OutputSequence: v.seq,
		OutputAtMS:     v.lastOutputAtMS,
		TitleAtMS:      v.lastTitleAtMS,
		StatusAtMS:     v.lastStatusAtMS,
		Modes:          modes,
	}

	g := v.activeGrid()
	if includeVisible {
		lines := make([]string, g.rows)
		for r := 0; r < g.rows; r++ {
			lines[r] = v.renderRowPlain(g.cells[r])
		}
		out.VisibleProjection = &vtVisibleProjection{
			Lines:    lines,
			TailRows: g.rows,
		}
		if cursorRadius > 0 {
			out.VisibleProjection.Cursor = v.cursorContext(g, min(cursorRadius, 500))
			if v.commandAtMS > 0 {
				painted := v.commandPainted
				out.CommandAtMS = v.commandAtMS
				out.CommandPainted = &painted
			}
			// Readiness consumes the native grid, not ANSI replay or scrollback.
			return out
		}
	}

	if len(v.escBuf) > 0 {
		out.PendingEscapeTailANSI = string(v.escBuf)
	}

	// Replay exact bytes only before any event that made the raw history incomplete.
	if !v.rawReplayLost && len(v.rawPrimary) > 0 {
		validLen := len(v.rawPrimary) - len(v.escBuf) - len(v.utf8Carry)
		if validLen > 0 {
			out.ScrollbackANSI = string(v.rawPrimary[:validLen])
		}
		return out
	}

	if scrollbackRows < 0 {
		scrollbackRows = 0
	}
	sbLen := v.scrollback.Len()
	if scrollbackRows > 0 && sbLen > 0 {
		start := max(0, sbLen-scrollbackRows)
		sbCount := sbLen - start
		var sb strings.Builder
		for i := start; i < sbLen; i++ {
			sr := v.scrollback.At(i)
			if sr.wrapped && i+1 < sbLen {
				next := v.scrollback.At(i + 1)
				sb.WriteString(v.renderRowANSIWidth(sr.cells, softWrapTargetCols(sr.cells, next.cells, v.cols)))
				continue
			}
			rowANSI := v.renderRowANSI(sr.cells)
			if rowANSI == "" && i > start && v.scrollback.Wrapped(i-1) {
				// Advance pendingWrap onto the blank continuation row before emitting CRLF.
				sb.WriteByte(' ')
			} else {
				sb.WriteString(rowANSI)
			}
			sb.WriteString("\r\n")
		}
		// Scrollback rows written with CRLF leave up to v.rows-1 rows sitting on the
		// visible primary screen; flush them into scrollback via IND at the bottom row
		// before SnapshotANSI runs `\x1b[H\x1b[2J` (otherwise the last screenful of
		// scrollback above the viewport is erased on every pause/resume resync).
		if onScreen := min(sbCount, max(0, v.rows-1)); onScreen > 0 {
			fmt.Fprintf(&sb, "\x1b[%d;1H", v.rows)
			sb.WriteString(strings.Repeat("\x1bD", onScreen))
		}
		out.ScrollbackANSI = sb.String()
	}

	var screenSB strings.Builder
	// Cancel any half-open APC/OSC/DCS string and release stuck DEC ?2026 synchronized output holds.
	screenSB.WriteString("\x18\x1b\\\x1b[?2026l")
	if v.altScreen {
		screenSB.WriteString("\x1b[?1049h")
	}
	screenSB.WriteString("\x1b[H\x1b[2J")
	lastContentRow := -1
	for r := g.rows - 1; r >= 0; r-- {
		if rowHasContent(g.cells[r]) || g.wrapped[r] {
			lastContentRow = r
			break
		}
	}
	maxRow := max(lastContentRow, g.curRow)
	markPromptRow := -1
	if v.atPrompt && !v.altScreen {
		markPromptRow = max(0, min(maxRow, v.promptRow))
	}
	for r := 0; r <= maxRow && r < g.rows; r++ {
		if r > 0 && !g.wrapped[r-1] {
			screenSB.WriteString("\r\n")
		}
		if r == markPromptRow {
			screenSB.WriteString("\x1b]133;A;cl=line;redraw=1\a")
		}
		if g.wrapped[r] && r < maxRow && r+1 < g.rows {
			screenSB.WriteString(v.renderRowANSIWidth(g.cells[r], softWrapTargetCols(g.cells[r], g.cells[r+1], g.cols)))
			continue
		}
		rowANSI := v.renderRowANSI(g.cells[r])
		if rowANSI == "" && r > 0 && g.wrapped[r-1] {
			screenSB.WriteByte(' ')
		} else {
			screenSB.WriteString(rowANSI)
		}
	}
	if g.scrollTop != 0 || g.scrollBot != g.rows-1 {
		fmt.Fprintf(&screenSB, "\x1b[%d;%dr", g.scrollTop+1, g.scrollBot+1)
	}
	// Restore the saved register as well as the live cursor: a subsequent
	// DECRC must use the application's saved position and pen, not home/default.
	hasSaved := g.savedRow != 0 || g.savedCol != 0 || g.savedSGR != "" || g.savedLink != ""
	if hasSaved {
		fmt.Fprintf(&screenSB, "\x1b[%d;%dH", g.savedRow+1, g.savedCol+1)
		if g.savedSGR != "" {
			writeSGRANSI(&screenSB, g.savedSGR)
		}
		if g.savedLink != "" {
			writeOSC8ANSI(&screenSB, g.savedLink)
		}
		screenSB.WriteString("\x1b7")
	}
	if g.pendingWrap && g.curCol == g.cols-1 && g.curRow >= 0 && g.curRow < g.rows {
		row := g.cells[g.curRow]
		if g.cols >= 2 && row[g.cols-1].wideCont {
			lead := row[g.cols-2]
			fmt.Fprintf(&screenSB, "\x1b[%d;%dH", g.curRow+1, g.cols-1)
			writeSGRANSI(&screenSB, v.sgrString(lead.sgrID))
			writeOSC8ANSI(&screenSB, v.linkString(lead.linkID))
			v.writeCellText(&screenSB, lead.ch)
		} else {
			last := row[g.cols-1]
			fmt.Fprintf(&screenSB, "\x1b[%d;%dH", g.curRow+1, g.cols)
			writeSGRANSI(&screenSB, v.sgrString(last.sgrID))
			writeOSC8ANSI(&screenSB, v.linkString(last.linkID))
			v.writeCellText(&screenSB, last.ch)
		}
		writeSGRANSI(&screenSB, v.curSGR)
		writeOSC8ANSI(&screenSB, v.curLink)
	} else {
		fmt.Fprintf(&screenSB, "\x1b[%d;%dH", g.curRow+1, g.curCol+1)
		if v.curSGR != g.savedSGR || !hasSaved && v.curSGR != "" {
			writeSGRANSI(&screenSB, v.curSGR)
		}
		if v.curLink != g.savedLink || !hasSaved && v.curLink != "" {
			writeOSC8ANSI(&screenSB, v.curLink)
		}
	}
	if markPromptRow >= 0 {
		screenSB.WriteString("\x1b]133;B\a")
	}
	out.SnapshotANSI = screenSB.String()

	if !g.autoWrap {
		out.RehydrateSequences += "\x1b[?7l"
	}
	// Raw replay carries DECSET itself; a rendered snapshot must restore it.
	if v.bracketedPaste {
		out.RehydrateSequences += "\x1b[?2004h"
	}
	if v.mouseTracking != 0 {
		out.RehydrateSequences += fmt.Sprintf("\x1b[?%dh", v.mouseTracking)
	}
	if v.mouseEncoding != 0 {
		out.RehydrateSequences += fmt.Sprintf("\x1b[?%dh", v.mouseEncoding)
	}
	// Alternate scroll is on by default in the client: a program that turned
	// it off (Codex) would otherwise read the wheel as arrow keys.
	switch v.altScroll {
	case 1:
		out.RehydrateSequences += "\x1b[?1007h"
	case -1:
		out.RehydrateSequences += "\x1b[?1007l"
	}
	if v.focusEvents {
		out.RehydrateSequences += "\x1b[?1004h"
	}
	if modes.KittyKeyboardFlags != nil && *modes.KittyKeyboardFlags > 0 {
		out.RehydrateSequences += fmt.Sprintf("\x1b[>%du", *modes.KittyKeyboardFlags)
	}
	return out
}

// stripTerminalQueries removes terminal query escape sequences (CSI c/n/p/q/t/u queries,
// OSC ? color queries, DCS $q/+q queries) before storing rawPrimary so snapshot replay
// never triggers stale query responses into shell stdin.
func stripTerminalQueries(chunk []byte) []byte {
	if bytes.IndexByte(chunk, 0x1b) < 0 {
		return chunk
	}
	var out []byte
	i := 0
	lastCopy := 0
	for i < len(chunk) {
		if chunk[i] != 0x1b || i+1 >= len(chunk) {
			i++
			continue
		}
		next := chunk[i+1]
		end := -1
		isQuery := false
		switch next {
		case '[': // CSI
			j := i + 2
			for j < len(chunk) && !csiFinishedOrCancelled(chunk[j]) {
				j++
			}
			if j < len(chunk) {
				final := chunk[j]
				params := chunk[i+2 : j]
				end = j + 1
				switch final {
				case 'c', 'n':
					isQuery = true
				case 'p':
					isQuery = len(params) > 0 && params[len(params)-1] == '$'
				case 'q':
					isQuery = len(params) > 0 && params[0] == '>'
				case 't':
					isQuery = bytes.Equal(params, []byte("14")) || bytes.Equal(params, []byte("16")) || bytes.Equal(params, []byte("18"))
				case 'u':
					isQuery = bytes.Equal(params, []byte("?"))
				}
			}
		case ']': // OSC
			j := i + 2
			for j < len(chunk) {
				if chunk[j] == 0x07 {
					end = j + 1
					break
				}
				if chunk[j] == 0x1b && j+1 < len(chunk) && chunk[j+1] == '\\' {
					end = j + 2
					break
				}
				j++
			}
			if end > 0 {
				bodyEnd := end - 1
				if chunk[end-1] == '\\' {
					bodyEnd = end - 2
				}
				body := chunk[i+2 : bodyEnd]
				if bytes.HasSuffix(body, []byte(";?")) {
					isQuery = true
				}
			}
		case 'P': // DCS
			j := i + 2
			for j < len(chunk) {
				if chunk[j] == 0x1b && j+1 < len(chunk) && chunk[j+1] == '\\' {
					end = j + 2
					break
				}
				j++
			}
			if end > 0 {
				body := chunk[i+2 : end-2]
				if bytes.HasPrefix(body, []byte("$q")) || bytes.HasPrefix(body, []byte("+q")) {
					isQuery = true
				}
			}
		}
		if isQuery && end > i {
			if out == nil {
				out = make([]byte, 0, len(chunk)-(end-i))
			}
			out = append(out, chunk[lastCopy:i]...)
			lastCopy = end
			i = end
			continue
		}
		i++
	}
	if out == nil {
		return chunk
	}
	out = append(out, chunk[lastCopy:]...)
	return out
}

func csiFinishedOrCancelled(b byte) bool {
	return b >= 0x40 && b <= 0x7e || b == 0x18 || b == 0x1a || b == 0x1b
}

// answerUnattachedQueries keeps DA1, status and color probes working without a
// viewer. Cursor probes are already answered by the live VT parser.
func answerUnattachedQueries(chunk []byte) [][]byte {
	if bytes.IndexByte(chunk, 0x1b) < 0 {
		return nil
	}
	var replies [][]byte
	for i := 0; i < len(chunk); i++ {
		if chunk[i] != 0x1b || i+1 >= len(chunk) {
			continue
		}
		switch chunk[i+1] {
		case '[':
			j := i + 2
			for j < len(chunk) && !csiFinishedOrCancelled(chunk[j]) {
				j++
			}
			if j >= len(chunk) {
				continue
			}
			params := chunk[i+2 : j]
			switch chunk[j] {
			case 'c':
				if len(params) == 0 || bytes.Equal(params, []byte("0")) {
					replies = append(replies, []byte("\x1b[?62;22c"))
				}
			case 'n':
				if bytes.Equal(params, []byte("5")) {
					replies = append(replies, []byte("\x1b[0n"))
				}
			case 'u':
				if bytes.Equal(params, []byte("?")) {
					replies = append(replies, []byte("\x1b[?0u"))
				}
			}
			if chunk[j] == 0x1b {
				i = j - 1 // This ESC starts a new sequence.
			} else {
				i = j
			}
		case ']':
			j := i + 2
			end := -1
			bodyEnd := -1
			for j < len(chunk) {
				if chunk[j] == 0x07 {
					end = j
					bodyEnd = j
					break
				}
				if chunk[j] == 0x1b && j+1 < len(chunk) && chunk[j+1] == '\\' {
					end = j + 1
					bodyEnd = j
					break
				}
				j++
			}
			if end < 0 {
				continue
			}
			body := chunk[i+2 : bodyEnd]
			if bytes.Equal(body, []byte("10;?")) {
				replies = append(replies, []byte("\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\"))
			} else if bytes.Equal(body, []byte("11;?")) {
				replies = append(replies, []byte("\x1b]11;rgb:0d0d/1111/1717\x1b\\"))
			}
			i = end
		}
	}
	return replies
}
