package ptyhost

import (
	"strings"
	"testing"
)

func TestVTResizeReflowPreservesRightEdgeWitnessFromCursorPositioning(t *testing.T) {
	v := newVTState(146, 57, "")
	prefix := strings.Repeat("A", 64)
	witness := "RIGHT_EDGE_WITNESS"
	v.Feed([]byte("\x1b[3;1H" + prefix + witness))

	before := v.snapshot(100, true)
	if !strings.Contains(strings.Join(before.VisibleProjection.Lines, "\n"), prefix+witness) {
		t.Fatalf("precondition failed: witness missing before resize")
	}

	// Narrow to 60 cols: content should wrap rather than clip, and remain in order.
	v.Resize(60, 57)
	narrow := v.snapshot(100, true)
	narrowJoined := strings.ReplaceAll(strings.Join(narrow.VisibleProjection.Lines, ""), " ", "")
	if !strings.Contains(narrowJoined, prefix+witness) {
		t.Fatalf("narrow visible projection lost witness or order: %q", narrow.VisibleProjection.Lines)
	}
	narrowReplayed := replayVTSnapshot(narrow)
	narrowReplayedText := renderGridPlain(narrowReplayed.primary)
	if !strings.Contains(strings.ReplaceAll(narrowReplayedText, "\n", ""), prefix+witness) {
		t.Fatalf("narrow replay lost witness: %q", narrowReplayedText)
	}

	// Widen back to 146 cols without feeding any more bytes.
	v.Resize(146, 57)
	wide := v.snapshot(100, true)
	if !strings.Contains(strings.Join(wide.VisibleProjection.Lines, "\n"), prefix+witness) {
		t.Fatalf("widened visible projection lost witness: %q", wide.VisibleProjection.Lines)
	}
	wideReplayed := replayVTSnapshot(wide)
	wideReplayedText := renderGridPlain(wideReplayed.primary)
	if !strings.Contains(wideReplayedText, prefix+witness) {
		t.Fatalf("widened replay lost witness: %q", wideReplayedText)
	}
}

func TestVTResizeReflowPreservesSoftWrappedLineAndHardBreaks(t *testing.T) {
	v := newVTState(20, 6, "")
	// Line 1: naturally soft-wraps across 20 cols (30 chars = 20 + 10)
	line1 := "0123456789abcdefghijKLMNOPQRST"
	// Line 2: hard break after line1, then short line
	line2 := "HARD_BREAK_NEXT"
	v.Feed([]byte(line1 + "\r\n" + line2))

	// Narrow to 12 cols -> widen to 40 cols.
	v.Resize(12, 6)
	v.Resize(40, 6)

	snap := v.snapshot(100, true)
	replayed := replayVTSnapshot(snap)
	lines := nonEmptyGridLines(replayed.primary)
	if len(lines) != 2 {
		t.Fatalf("expected 2 logical lines after reflow, got %d: %q", len(lines), lines)
	}
	if lines[0] != line1 {
		t.Fatalf("line 0 = %q, want %q", lines[0], line1)
	}
	if lines[1] != line2 {
		t.Fatalf("line 1 = %q, want %q (hard break must not merge)", lines[1], line2)
	}
}

func TestVTResizeReflowPreservesSGRWideGlyphsCursorAndScrollback(t *testing.T) {
	v := newVTState(16, 4, "")
	// Styled wide glyphs + ASCII tail + cursor at end of line.
	v.Feed([]byte("\x1b[38;2;10;20;30m你好世界ABCD123456\x1b[0m"))
	// Narrow to 8 cols and reduce height to 3 rows so top wraps into scrollback,
	// then widen to 20 cols and restore height to 4.
	v.Resize(8, 3)
	narrowSnap := v.snapshot(100, true)
	narrowReplayed := replayVTSnapshot(narrowSnap)
	combinedNarrow := renderAllPlain(narrowReplayed)
	if !strings.Contains(strings.ReplaceAll(combinedNarrow, "\n", ""), "你好世界ABCD123456") {
		t.Fatalf("narrowed scrollback+screen lost wide/ASCII content: %q", combinedNarrow)
	}

	v.Resize(20, 4)
	wideSnap := v.snapshot(100, true)
	wideReplayed := replayVTSnapshot(wideSnap)
	combinedWide := renderAllPlain(wideReplayed)
	if !strings.Contains(combinedWide, "你好世界ABCD123456") {
		t.Fatalf("widened scrollback+screen lost wide/ASCII content: %q", combinedWide)
	}
	// Verify SGR color survived reflow.
	if !strings.Contains(wideSnap.SnapshotANSI+wideSnap.ScrollbackANSI, "38;2;10;20;30") {
		t.Fatalf("SGR lost across reflow: scrollback=%q snap=%q", wideSnap.ScrollbackANSI, wideSnap.SnapshotANSI)
	}
	// Feed new output after resize and verify it appends at the cursor without duplicating replayed content.
	v.Feed([]byte("TAIL"))
	afterFeed := replayVTSnapshot(v.snapshot(100, true))
	combinedAfter := renderAllPlain(afterFeed)
	if strings.Count(strings.ReplaceAll(combinedAfter, "\n", ""), "你好世界ABCD123456TAIL") != 1 {
		t.Fatalf("unexpected content after post-resize feed: %q", combinedAfter)
	}
}

func TestVTResizeAltScreenDoesNotPollutePrimaryOrReflow(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("primary-line-1234567890"))
	v.Feed([]byte("\x1b[?1049h\x1b[2Jalt-content"))
	v.Resize(10, 4)
	v.Resize(20, 4)
	if v.scrollback.Len() != 0 {
		t.Fatalf("alt screen resize polluted primary scrollback: %d lines", v.scrollback.Len())
	}
	v.Feed([]byte("\x1b[?1049l"))
	snap := v.snapshot(100, true)
	replayed := replayVTSnapshot(snap)
	if got := strings.ReplaceAll(renderAllPlain(replayed), "\n", ""); !strings.Contains(got, "primary-line-1234567890") {
		t.Fatalf("primary content lost after alt-screen resize: %q", got)
	}
}

func renderGridPlain(g *vtGrid) string {
	var lines []string
	for r := 0; r < g.rows; r++ {
		lines = append(lines, renderRowPlain(g.cells[r]))
	}
	return strings.Join(lines, "\n")
}

func renderAllPlain(v *vtState) string {
	var lines []string
	for i := 0; i < v.scrollback.Len(); i++ {
		lines = append(lines, renderRowPlain(v.scrollback.At(i).cells))
	}
	for r := 0; r < v.primary.rows; r++ {
		lines = append(lines, renderRowPlain(v.primary.cells[r]))
	}
	return strings.Join(lines, "\n")
}

func nonEmptyGridLines(g *vtGrid) []string {
	var out []string
	for r := 0; r < g.rows; r++ {
		if s := renderRowPlain(g.cells[r]); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func TestVTResizeReflowPreservesContentBelowCursorOnShrink(t *testing.T) {
	v := newVTState(80, 30, "")
	var sb strings.Builder
	for i := 0; i < 25; i++ {
		sb.WriteString("CONTENT-LINE-" + strings.Repeat(string(rune('a'+i)), 10) + "\r\n")
	}
	v.Feed([]byte(sb.String()))
	// TUI-style absolute cursor positioning leaves the cursor above trailing content.
	v.Feed([]byte("\x1b[3;1H"))

	check := func(stage string) {
		t.Helper()
		after := renderAllPlain(replayVTSnapshot(v.snapshot(500, true)))
		for i := 0; i < 25; i++ {
			want := "CONTENT-LINE-" + strings.Repeat(string(rune('a'+i)), 10)
			if !strings.Contains(after, want) {
				t.Fatalf("%s: lost %q", stage, want)
			}
		}
		if v.primary.curRow < 0 || v.primary.curRow >= v.primary.rows {
			t.Fatalf("%s: cursor row %d outside %d rows", stage, v.primary.curRow, v.primary.rows)
		}
	}

	// Rows pushed past the bottom edge must move through the grid/scrollback rather
	// than vanish, even though the cursor cannot remain visible at the new height.
	v.Resize(80, 10)
	check("shrink rows")
	v.Resize(80, 30)
	check("restore rows")
	v.Resize(40, 8)
	check("shrink cols+rows")
	v.Resize(80, 30)
	check("restore cols+rows")
}

// renderRowPlain renders a row of plain code points (no interned clusters).
func renderRowPlain(row []vtCell) string {
	return (&vtState{}).renderRowPlain(row)
}
