package ptyhost

import (
	"strings"
	"testing"
)

func TestSGRPenSwitchesAttributesOff(t *testing.T) {
	for _, tc := range []struct{ name, feed, want string }{
		{"inverse off", "\x1b[7m\x1b[27m", ""},
		{"bold and dim off", "\x1b[1m\x1b[2m\x1b[22m", ""},
		{"background off", "\x1b[48;2;10;44;99m\x1b[49m", ""},
		{"foreground replaced", "\x1b[31m\x1b[38;5;200m", "38;5;200"},
		{"bright colors", "\x1b[91;104m", "91;104"},
		{"underline style", "\x1b[4:3m", "4:3"},
		{"underline off", "\x1b[4:3m\x1b[24m", ""},
		{"colon truecolor", "\x1b[38:2::1:2:3m", "38;2;1;2;3"},
		{"order is canonical", "\x1b[38;2;1;2;3;7;1m", "1;7;38;2;1;2;3"},
		{"full reset", "\x1b[1;31;44m\x1b[m", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(20, 2, "")
			v.Feed([]byte(tc.feed))
			if v.curSGR != tc.want {
				t.Fatalf("pen = %q; want %q", v.curSGR, tc.want)
			}
		})
	}
}

// Claude Code styles text with truecolor and closes each style on its own,
// never sending a full reset. No cell may end up with a background or inverse
// the program never set, which on a reattached phone showed as solid blocks.
func TestSGRPenNeverInventsBackgroundOrInverse(t *testing.T) {
	v := newVTState(80, 24, "")
	colors := []string{"177;185;249", "255;193;7", "153;153;153", "78;186;101", "215;119;87"}
	for line := 0; line < 300; line++ {
		var b strings.Builder
		for i, c := range colors {
			b.WriteString("\x1b[38;2;" + c + "mword\x1b[39m ")
			if i%2 == 0 {
				b.WriteString("\x1b[1mB\x1b[22m \x1b[2mdim\x1b[22m ")
			}
		}
		b.WriteString("\r\n")
		v.Feed([]byte(b.String()))
	}
	for r, row := range v.primary.cells {
		for c, cell := range row {
			sgr := v.cellSGR(cell)
			if pen := parseSGRPen(sgr); pen.bg != "" || pen.attrs&(1<<7) != 0 {
				t.Fatalf("cell %d,%d has pen %q", r, c, sgr)
			}
		}
	}
	if v.curSGR != "" {
		t.Fatalf("pen after closing every style = %q; want default", v.curSGR)
	}
}

func TestRenderedSnapshotPreservesForegroundAndBackgroundColors(t *testing.T) {
	v := newVTState(80, 24, "")
	// The foreground RGB components also spell a valid indexed background
	// command if a replay drops the leading 38;2.
	v.Feed([]byte("\x1b[38;2;48;5;149mseed" +
		"\x1b[39m\x1b[1m\x1b[22m\x1b[2m\x1b[22m\x1b[3m\x1b[23m\x1b[4m\x1b[24mstatus" +
		"\r\n\x1b[48;5;24mbackground\x1b[49m plain"))
	v.Resize(41, 24) // Mobile resize forces the rendered grid, not raw replay.

	got := v.snapshot(0, false).SnapshotANSI
	const want = "\x1b[0;38;2;48;5;149mseed\x1b[0mstatus" +
		"\r\n\x1b[0;48;5;24mbackground\x1b[0m plain"
	if !strings.Contains(got, want) {
		t.Fatalf("rendered frame lost foreground, background, or reset:\n got %q\nwant %q", got, want)
	}
}
