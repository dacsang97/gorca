package ptyhost

import (
	"strings"
	"testing"
)

// cellSGRs returns the pen of each cell of a row up to n columns.
func cellSGRs(v *vtState, row, n int) []string {
	out := make([]string, n)
	for c := 0; c < n; c++ {
		out[c] = v.cellSGR(v.primary.cells[row][c])
	}
	return out
}

func TestRestoreCursorRestoresThePen(t *testing.T) {
	for _, tc := range []struct{ name, save, restore string }{
		{"DECSC/DECRC", "\x1b7", "\x1b8"},
		{"SCOSC/SCORC", "\x1b[s", "\x1b[u"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(20, 4, "")
			// Save with the default pen, draw a highlighted item, restore,
			// then write plain text over the same row.
			v.Feed([]byte(tc.save + "\x1b[38;2;177;185;249;7mpick" + tc.restore + "done"))
			for c, sgr := range cellSGRs(v, 0, 4) {
				if sgr != "" {
					t.Fatalf("cell %d keeps pen %q after restore; want the saved default pen", c, sgr)
				}
			}
			// A resize drops the raw replay buffer, so reattaching rebuilds the
			// screen from the grid: the path both desktops took.
			v.Resize(20, 4)
			v.Resize(21, 4)
			if snap := v.snapshot(0, false); snap.SnapshotANSI == "" || strings.Contains(snap.SnapshotANSI, ";7m") {
				t.Fatalf("snapshot replays inverse text: %q", snap.SnapshotANSI)
			}
		})
	}
}

func TestRestoreCursorRestoresASavedStyledPen(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[2m\x1b7\x1b[0;7mx\x1b8y"))
	if got := v.cellSGR(v.primary.cells[0][0]); got != "2" {
		t.Fatalf("pen after DECRC = %q, want the saved faint pen %q", got, "2")
	}
}

func TestAltScreen1049RestoresThePrimaryPen(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[?1049h\x1b[7malt\x1b[?1049lz"))
	if got := v.cellSGR(v.primary.cells[0][0]); got != "" {
		t.Fatalf("pen after leaving 1049 = %q, want the default pen", got)
	}
}

func TestVTEscapeIntermediates(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		row, col    int
	}{
		{"charset", "\x1b(Bx", 0, 1},
		{"multiple intermediates", "\x1b$(Cx", 0, 1},
		{"interrupting escape", "\x1b(\x1b[3;4Hx", 2, 4},
		{"interrupting control", "a\x1b(\rx", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for split := 0; split <= len(tc.input); split++ {
				v := newVTState(20, 4, "")
				v.Feed([]byte(tc.input[:split]))
				v.Feed([]byte(tc.input[split:]))
				if g := v.primary; g.curRow != tc.row || g.curCol != tc.col {
					t.Fatalf("split %d: cursor at %d,%d, want %d,%d", split, g.curRow, g.curCol, tc.row, tc.col)
				}
			}
		})
	}
}

func TestCSISWithParametersIsNotASave(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[3;3H\x1b7\x1b[1;1H\x1b[1;10s\x1b8"))
	if g := v.primary; g.curRow != 2 || g.curCol != 2 {
		t.Fatalf("DECSLRM overwrote the saved cursor: at %d,%d, want 2,2", g.curRow, g.curCol)
	}
}

func TestSnapshotAfterAlternateScreenExitRestoresPrimary(t *testing.T) {
	v := newVTState(24, 4, "")
	// Separate PTY reads: the raw replay used to keep the entry and screen
	// clear, but drop the exit and new prompt in the next (alternate) read.
	v.Feed([]byte("first prompt\x1b[?1049h\x1b[2J"))
	v.Feed([]byte("editor content\x1b[?1049l\r\nsecond prompt"))

	restored := replayVTSnapshot(v.snapshot(10, false))
	if restored.altScreen {
		t.Fatal("hydrated into an empty alternate screen after the application exited")
	}
	if got := renderRowPlain(restored.primary.cells[1]); got != "second prompt" {
		t.Fatalf("hydrated primary screen lost the shell prompt: %q", got)
	}
}

func TestRenderedSnapshotRestoresSavedCursorAndPen(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[2;3H\x1b[38;2;177;185;249m\x1b7\x1b[3;5H\x1b[0;7mselected"))
	v.Resize(21, 4)

	restored := replayVTSnapshot(v.snapshot(0, false))
	if restored.curSGR != "7" {
		t.Fatalf("replay changed the live pen before DECRC: %q", restored.curSGR)
	}
	restored.Feed([]byte("\x1b8next"))
	if got := renderRowPlain(restored.primary.cells[1]); got != "  next" {
		t.Fatalf("live DECRC after replay wrote to the wrong row or column: %q", got)
	}
	if got := restored.cellSGR(restored.primary.cells[1][2]); got != "38;2;177;185;249" {
		t.Fatalf("live DECRC after replay used pen %q; want the saved foreground", got)
	}
}

func replayVTSnapshot(snap vtSnapshotPayload) *vtState {
	v := newVTState(snap.Cols, snap.Rows, "")
	v.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences + snap.FrameRestoreANSI + snap.PendingEscapeTailANSI))
	return v
}
