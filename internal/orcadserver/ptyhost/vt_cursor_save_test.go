package ptyhost

import (
	"strings"
	"testing"
)

// cellSGRs returns the pen of each cell of a row up to n columns.
func cellSGRs(v *vtState, row, n int) []string {
	out := make([]string, n)
	for c := 0; c < n; c++ {
		out[c] = v.primary.cells[row][c].sgr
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
	if got := v.primary.cells[0][0].sgr; got != "2" {
		t.Fatalf("pen after DECRC = %q, want the saved faint pen %q", got, "2")
	}
}

func TestAltScreen1049RestoresThePrimaryPen(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[?1049h\x1b[7malt\x1b[?1049lz"))
	if got := v.primary.cells[0][0].sgr; got != "" {
		t.Fatalf("pen after leaving 1049 = %q, want the default pen", got)
	}
}

func TestCSISWithParametersIsNotASave(t *testing.T) {
	v := newVTState(20, 4, "")
	v.Feed([]byte("\x1b[3;3H\x1b7\x1b[1;1H\x1b[1;10s\x1b8"))
	if g := v.primary; g.curRow != 2 || g.curCol != 2 {
		t.Fatalf("DECSLRM overwrote the saved cursor: at %d,%d, want 2,2", g.curRow, g.curCol)
	}
}
