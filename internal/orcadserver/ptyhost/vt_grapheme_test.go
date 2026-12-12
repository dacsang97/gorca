package ptyhost

import (
	"os"
	"strings"
	"testing"
)

// TestVTRenderedSnapshotKeepsGraphemeClustersLikeGhostty replays a rendered
// snapshot (the path every tab switch, mobile attach and resize takes once
// raw history is gone) and checks the client sees what live output showed:
// decomposed Vietnamese keeps its marks, emoji sequences keep their width,
// and text written after them lands in the same column.
func TestVTRenderedSnapshotKeepsGraphemeClustersLikeGhostty(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	for _, tc := range []struct{ name, output string }{
		{"decomposed vietnamese", "Tiếng Việt có dấu|"},
		{"emoji presentation selector", "❤️ love ☺️|"},
		{"zwj sequence", "dev \U0001f469‍\U0001f4bb done|"},
		{"skin tone modifier", "ok \U0001f44d\U0001f3fd yes|"},
		{"flag pair", "vn \U0001f1fb\U0001f1f3 flag|"},
		{"keycap", "key 1️⃣ two|"},
		{"hangul jamo", "각 jamo|"},
		{"claude tool bullet", "⏺ Bash(ls)\r\n  ⎿  done|"},
		{"cursor addressed overwrite", "⏺ Reading\x1b[1;3HWrit|"},
		{"wrap after wide cluster", strings.Repeat("ab", 9) + "\U0001f469‍\U0001f4bbtail|"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const cols, rows = 20, 6
			v := newVTState(cols, rows, "")
			live := newGhosttyTestTerm(t, cols, rows)
			v.Feed([]byte(tc.output))
			live.Feed([]byte(tc.output))
			v.invalidateRawReplay()

			snap := v.snapshot(100, false)
			resumed := newGhosttyTestTerm(t, cols, rows)
			resumed.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences + snap.FrameRestoreANSI + snap.PendingEscapeTailANSI))

			// Text written after the snapshot must land where live output puts it.
			const after = "#after"
			live.Feed([]byte(after))
			resumed.Feed([]byte(after))

			if got, want := resumed.Text(), live.Text(); got != want {
				t.Fatalf("resumed screen differs from live output\n got: %q\nwant: %q\nsnapshot: %q", got, want, snap.SnapshotANSI)
			}
		})
	}
}
