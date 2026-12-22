package ptyhost

// rowReader reads the rows of the scrollback followed by those of the grid.
// It holds the two latest scrollback rows, so a row stays valid while the
// one after it is read.
type rowReader struct {
	history *scrollbackRing
	grid    *vtGrid
	scratch [2][]vtCell
	held    [2]int // row number + 1 in each scratch slot
}

func (rr *rowReader) row(i int) []vtCell {
	n := rr.history.Len()
	if i >= n {
		return rr.grid.cells[i-n]
	}
	slot := i & 1
	if rr.held[slot] != i+1 {
		rr.scratch[slot] = rr.history.atInto(i, rr.scratch[slot]).cells
		rr.held[slot] = i + 1
	}
	return rr.scratch[slot]
}

func (rr *rowReader) wrapped(i int) bool {
	if n := rr.history.Len(); i >= n {
		return rr.grid.wrapped[i-n]
	}
	return rr.history.Wrapped(i)
}

// reflowPrimary rewraps the primary screen and its history to a new size.
//
// Most history is lines that were never wrapped and still fit. Pages of only
// such rows move over still compressed, so dragging a window edge does not
// unpack and repack the whole history at every step.
func (v *vtState) reflowPrimary(cols, rows int) {
	g := v.primary
	lastActive := g.curRow
	for r := g.rows - 1; r > lastActive; r-- {
		if rowHasContent(g.cells[r]) || g.wrapped[r] {
			lastActive = r
			break
		}
	}

	in := rowReader{history: &v.scrollback, grid: g}
	sbLen := v.scrollback.Len()
	totalIn := sbLen + lastActive + 1
	curAbsRow := sbLen + g.curRow
	savedAbsRow := sbLen + g.savedRow
	promptAbsRow := -1
	if v.atPrompt && !v.altScreen {
		promptAbsRow = sbLen + v.promptRow
	}

	// Lines that end in the scrollback go straight to the new scrollback; the
	// rest, which hold the cursor, are kept as rows until the split is known.
	var history scrollbackRing
	var outCells [][]vtCell
	var outWrapped []bool
	outLen := func() int { return history.Len() + len(outCells) }
	histRow := makeBlankRow(cols, 0)

	newCurRow, newCurCol := 0, 0
	newPendingWrap := false
	newSavedRow, newSavedCol := 0, 0
	newPromptRow := 0

	var logical []vtCell
	for i := 0; i < totalIn; {
		if page := v.scrollback.pageStartingAt(i); page != nil && page.survivesResize(cols) {
			kept := *page
			kept.cols = cols
			history.addPage(kept)
			i += kept.rows
			continue
		}

		j := i
		for j < totalIn-1 && in.wrapped(j) {
			j++
		}

		logical = logical[:0]
		curIdx := -1
		savedIdx := -1
		hasPrompt := false

		for k := i; k <= j; k++ {
			row := in.row(k)
			rowEnd := len(row)
			if k == j {
				rowEnd = usedCells(row)
			} else if rowEnd > 0 && isDefaultBlank(row[rowEnd-1]) {
				// Skip the blank left where a wide character did not fit.
				if nextRow := in.row(k + 1); len(nextRow) >= 2 && nextRow[1].wideCont {
					if !(k == curAbsRow && g.curCol == rowEnd-1) && !(k == savedAbsRow && g.savedCol == rowEnd-1) {
						rowEnd--
					}
				}
			}

			for col, c := range row[:rowEnd] {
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

		toHistory := j < sbLen
		lineStartRow := outLen()
		rowIdx := lineStartRow
		newRow := func() []vtCell {
			if toHistory {
				fillBlankRow(histRow, 0)
				return histRow
			}
			return makeBlankRow(cols, 0)
		}
		emit := func(row []vtCell, wrapped bool) {
			if toHistory {
				history.add(row, wrapped)
				return
			}
			outCells = append(outCells, row)
			outWrapped = append(outWrapped, wrapped)
		}
		curOut := newRow()
		outCol := 0

		for idx, c := range logical {
			w := 1
			if c.ch < 0 || c.ch >= 0x300 {
				w = v.cellWidth(c.ch)
			}
			if (w == 2 && cols >= 2 && outCol >= cols-1) || outCol >= cols {
				emit(curOut, true)
				curOut = newRow()
				outCol = 0
				rowIdx++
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
		emit(curOut, false)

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

	// Never shrink the split to keep the cursor visible: rows pushed past the
	// bottom edge would be dropped from both the grid and the scrollback,
	// permanently losing text. Keeping every content row means the cursor may
	// clamp to the screen edge until the application repaints after SIGWINCH,
	// which is transient; lost text is not.
	split := max(0, outLen()-rows)

	nextCells := make([][]vtCell, 0, rows)
	nextWrapped := make([]bool, 0, rows)
	pulled := max(0, history.Len()-split)
	for i := history.Len() - pulled; i < history.Len(); i++ {
		row := history.At(i)
		nextCells = append(nextCells, row.cells)
		nextWrapped = append(nextWrapped, row.wrapped)
	}
	history.dropNewest(pulled)
	pushed := split - history.Len()
	for i := range pushed {
		history.add(outCells[i], outWrapped[i])
	}
	nextCells = append(nextCells, outCells[pushed:]...)
	nextWrapped = append(nextWrapped, outWrapped[pushed:]...)
	for len(nextCells) < rows {
		nextCells = append(nextCells, makeBlankRow(cols, 0))
		nextWrapped = append(nextWrapped, false)
	}
	history.evictExcess()
	v.scrollback = history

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
