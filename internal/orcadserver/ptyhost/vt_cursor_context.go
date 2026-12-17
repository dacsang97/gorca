package ptyhost

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// The caller holds the VT lock and asks for this only for rule-engine probes.
func (v *vtState) cursorContext(g *vtGrid, radius int) *orcarpc.TerminalCursorContext {
	row, col := g.curRow, g.curCol
	if row < 0 || row >= g.rows || col < 0 || col > g.cols {
		return nil
	}
	start, end := max(0, row-radius), min(g.rows-1, row+radius)
	ctx := &orcarpc.TerminalCursorContext{
		Rows: make([]string, 0, row-start+1), TypedRows: make([]string, 0, row-start+1),
		PromptGlyphBoldRows: make([]bool, 0, row-start+1), RowsWrapped: make([]bool, 0, row-start+1),
		RowsBelow: make([]string, 0, end-row), TypedRowsBelow: make([]string, 0, end-row),
		RowsBelowWrapped: make([]bool, 0, end-row), RowsBelowCustomForeground: make([]bool, 0, end-row),
		CursorHidden: v.cursorHidden, CursorViewportRow: row,
	}
	if v.cursorHidden {
		ctx.ActiveBuffer = "normal"
		if v.altScreen {
			ctx.ActiveBuffer = "alternate"
		}
		if col < g.cols {
			ctx.CursorInverse = parseSGRPen(v.sgrString(g.cells[row][col].sgrID)).attrs&(1<<7) != 0
		}
	}
	styles := make(map[uint32]sgrPen)
	for r := start; r <= end; r++ {
		trim := !g.wrapped[r]
		raw, typed, first := v.composerRow(g.cells[r], trim, styles)
		// The native VT stores a wrap on the source row. Orca's context
		// stores it on the continuation, like xterm's isWrapped.
		wrapped := r > 0 && g.wrapped[r-1]
		if r <= row {
			ctx.Rows = append(ctx.Rows, raw)
			ctx.TypedRows = append(ctx.TypedRows, typed)
			ctx.PromptGlyphBoldRows = append(ctx.PromptGlyphBoldRows, first.attrs&(1<<1) != 0)
			ctx.RowsWrapped = append(ctx.RowsWrapped, wrapped)
		} else {
			ctx.RowsBelow = append(ctx.RowsBelow, raw)
			ctx.TypedRowsBelow = append(ctx.TypedRowsBelow, typed)
			ctx.RowsBelowWrapped = append(ctx.RowsBelowWrapped, wrapped)
			ctx.RowsBelowCustomForeground = append(ctx.RowsBelowCustomForeground, first.fg != "")
		}
	}
	ctx.BeforeCursor = v.renderRowPlain(g.cells[row][:col])
	ctx.RawAfterCursor, ctx.AfterCursor, _ = v.composerRow(g.cells[row][col:], !g.wrapped[row], styles)
	return ctx
}

func (v *vtState) composerRow(cells []vtCell, trim bool, styles map[uint32]sgrPen) (string, string, sgrPen) {
	var raw, typed strings.Builder
	var first sgrPen
	found := false
	for _, cell := range cells {
		if cell.wideCont {
			continue
		}
		style, ok := styles[cell.sgrID]
		if !ok {
			style = parseSGRPen(v.sgrString(cell.sgrID))
			styles[cell.sgrID] = style
		}
		if !found && cell.ch != 0 && !strings.ContainsRune(" \t", cell.ch) {
			first, found = style, true
		}
		v.writeCellText(&raw, cell.ch)
		if style.attrs&(1<<2) == 0 {
			v.writeCellText(&typed, cell.ch)
		}
	}
	if trim {
		return strings.TrimRight(raw.String(), " "), strings.TrimRight(typed.String(), " "), first
	}
	return raw.String(), typed.String(), first
}
