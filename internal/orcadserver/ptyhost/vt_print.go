package ptyhost

// The parser handles output a byte at a time. The two shapes nearly all of it
// comes in, runs of printable ASCII and CSI sequences that arrive whole, are
// recognized here and handled in one step, with the same result.

// printableRun is the length of the printable ASCII prefix of data.
func printableRun(data []byte) int {
	i := 0
	for i < len(data) && data[i]-0x20 < 0x5f {
		i++
	}
	return i
}

// maxWholeCSI bounds the scan for a final byte; longer ones take the slow path.
const maxWholeCSI = 256

// completeCSI is the length of the CSI sequence data starts with, or 0 when
// it is something else, is cut off, or holds a control the parser must act on.
func completeCSI(data []byte) int {
	if len(data) < 3 || data[1] != '[' {
		return 0
	}
	for i := 2; i < min(len(data), maxWholeCSI); i++ {
		switch b := data[i]; {
		case b >= 0x40 && b <= 0x7e:
			return i + 1
		case b < 0x20 || b > 0x3f:
			return 0
		}
	}
	return 0
}

// printASCII draws a run of printable ASCII as printGraphicRune would draw
// each byte of it.
func (v *vtState) printASCII(run []byte) {
	if v.commandAtMS > 0 && !v.atPrompt && !v.commandPainted {
		for _, b := range run {
			if b > ' ' {
				v.commandPainted = true
				break
			}
		}
	}
	g := v.activeGrid()
	for len(run) > 0 {
		if g.pendingWrap && g.autoWrap {
			g.wrapped[g.curRow] = true
			g.curCol = 0
			v.lineFeed(g)
		}
		g.pendingWrap = false
		row := g.cells[g.curRow]
		start := g.curCol
		end := min(start+len(run), g.cols)
		// Half of a wide character left beside the run becomes a blank.
		if start > 0 && row[start].wideCont {
			row[start-1].ch = ' '
		}
		if end < g.cols && row[end].wideCont {
			row[end].ch, row[end].wideCont = ' ', false
		}
		cells := row[start:end]
		text := run[:len(cells)]
		cell := vtCell{sgrID: v.curSGRID, linkID: v.curLinkID}
		for i, b := range text {
			cell.ch = rune(b)
			cells[i] = cell
		}
		run = run[len(cells):]
		if end == g.cols {
			g.curCol = end - 1
			g.pendingWrap = g.autoWrap
		} else {
			g.curCol = end
		}
		v.lastGraphicRune = cell.ch
		v.lastCellGrid, v.lastCellRow, v.lastCellCol = g, g.curRow, end-1
	}
	v.joinNext = false
}
