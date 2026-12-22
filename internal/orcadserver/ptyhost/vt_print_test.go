package ptyhost

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// feedByteAtATime parses data without the fast paths for whole runs and
// sequences, which must only ever be faster, never different.
func feedByteAtATime(v *vtState, data []byte) {
	for _, r := range string(data) {
		if v.escMode != 0 {
			for _, b := range []byte(string(r)) {
				v.feedEscapeByte(b)
			}
			continue
		}
		if r == 0x1b {
			v.escMode = 1
			v.escBuf = append(v.escBuf[:0], 0x1b)
			continue
		}
		v.feedRune(r)
	}
}

func gridDump(v *vtState) string {
	var sb strings.Builder
	row := func(cells []vtCell, wrapped bool) {
		for _, c := range cells {
			fmt.Fprintf(&sb, "%s|%s|%s|%v ", v.appendCellText(nil, c.ch), v.sgrString(c.sgrID), v.linkString(c.linkID), c.wideCont)
		}
		fmt.Fprintln(&sb, wrapped)
	}
	for i := range v.scrollback.Len() {
		r := v.scrollback.At(i)
		row(r.cells, r.wrapped)
	}
	for _, g := range []*vtGrid{v.primary, v.alt} {
		for r := range g.cells {
			row(g.cells[r], g.wrapped[r])
		}
		fmt.Fprintln(&sb, g.curRow, g.curCol, g.savedRow, g.savedCol, g.scrollTop, g.scrollBot, g.pendingWrap)
	}
	fmt.Fprintln(&sb, v.curSGR, v.curLink, v.lastCellRow, v.lastCellCol, v.joinNext)
	return sb.String()
}

func TestFastPathsMatchByteAtATimeParsing(t *testing.T) {
	pieces := []string{
		"plain text ", "a line that is longer than the screen is wide, so it wraps", "\r\n", "\r", "\b\b", "\t",
		"世界你好", "👩‍💻", "e\u0301", "❤️", "🇻🇳", "\x1b[m", "\x1b[1;31m", "\x1b[38;5;12;4m", "\x1b[48;2;1;2;3m",
		"\x1b[4:3m", "\x1b[22;39m", "\x1b[;7m", "\x1b[38;5m", "\x1b[3D", "\x1b[2A", "\x1b[4C", "\x1b[K", "\x1b[1K",
		"\x1b[J", "\x1b[2;4H", "\x1b[2;5r", "\x1b[r", "\x1b[3P", "\x1b[2@", "\x1b[2X", "\x1b[L", "\x1b[M", "\x1b[2S",
		"\x1b[T", "\x1b[5b", "\x1b[?7l", "\x1b[?7h", "\x1b[?1049h", "\x1b[?1049l", "\x1b7", "\x1b8", "\x1bM",
		"\x1b[3\n1m", "\x1b[1\x18", "\x1b]8;;http://a/1\x07", "\x1b]8;;\x1b\\", "\x1b[1$x",
	}
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 5))
		cols, rows := 1+r.IntN(30), 1+r.IntN(8)
		fast, slow := newVTState(cols, rows, ""), newVTState(cols, rows, "")
		var sent []byte
		for range 60 {
			piece := []byte(pieces[r.IntN(len(pieces))])
			sent = append(sent, piece...)
			feedByteAtATime(slow, piece)
			cut := r.IntN(len(piece) + 1)
			fast.Feed(piece[:cut])
			fast.Feed(piece[cut:])
		}
		if got, want := gridDump(fast), gridDump(slow); got != want {
			t.Fatalf("seed %d, %dx%d: screens differ after %q\ngot:\n%s\nwant:\n%s", seed, cols, rows, sent, got, want)
		}
	}
}

func TestRuneWidthTableMatchesRanges(t *testing.T) {
	for r := rune(0x300); r <= 0x10ffff; r++ {
		want := 1
		if inRuneRanges(ghosttyZeroWidthRanges, r) {
			want = 0
		} else if inRuneRanges(ghosttyWideRanges, r) {
			want = 2
		}
		if got := runeDisplayWidth(r); got != want {
			t.Fatalf("width of U+%04X = %d, want %d", r, got, want)
		}
	}
}

// Every color of a true-color image can be its own style. Once more were live
// than the table's usual size, each new one used to reread the whole history.
func TestManyLiveStylesDoNotCompactEveryTime(t *testing.T) {
	v := newVTState(120, 40, "")
	var buf bytes.Buffer
	const styles = 3 * maxInternedSGRStyles
	for i := range styles {
		fmt.Fprintf(&buf, "\x1b[38;2;%d;%d;%dm#", i>>16, i>>8&0xff, i&0xff)
	}
	start := time.Now()
	v.Feed(buf.Bytes())
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("feeding %d styles took %v", styles, took)
	}
	for _, i := range []int{0, styles / 2, styles - 1} {
		row, col := i/120, i%120
		var cells []vtCell
		if n := v.scrollback.Len(); row < n {
			cells = v.scrollback.At(row).cells
		} else {
			cells = v.primary.cells[row-n]
		}
		want := fmt.Sprintf("38;2;%d;%d;%d", i>>16, i>>8&0xff, i&0xff)
		if got := v.sgrString(cells[col].sgrID); got != want {
			t.Fatalf("style of cell %d = %q, want %q", i, got, want)
		}
	}
}

func TestHugeScrollCountReturns(t *testing.T) {
	v := newVTState(20, 5, "")
	start := time.Now()
	v.Feed([]byte("top\x1b[2000000000S\x1b[2000000000Tend"))
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("scrolling took %v", took)
	}
	if n := v.scrollback.Len(); n != maxRetainedScrollback {
		t.Fatalf("history = %d rows, want %d", n, maxRetainedScrollback)
	}
}

// Pages that need no rewrap move to the resized history as they are; the text
// must be the same as if every row had been rewrapped.
func TestResizeKeepsHistory(t *testing.T) {
	v := newVTState(40, 6, "")
	var want []string
	for i := range 1000 {
		line := fmt.Sprintf("%d %s", i, strings.Repeat("ab ", i%7))
		if i%300 == 299 {
			line = fmt.Sprintf("%d %s", i, strings.Repeat("世界", 60))
		}
		want = append(want, strings.TrimRight(line, " "))
		v.Feed([]byte(line + "\r\n"))
	}
	for _, size := range [][2]int{{60, 6}, {40, 20}, {25, 3}, {9, 4}, {200, 50}, {40, 6}} {
		v.Resize(size[0], size[1])
		var got []string
		var line strings.Builder
		in := rowReader{history: &v.scrollback, grid: v.primary}
		for i := range v.scrollback.Len() + v.primary.rows {
			row := in.row(i)
			if in.wrapped(i) && i+1 < v.scrollback.Len()+v.primary.rows {
				if next := in.row(i + 1); softWrapTargetCols(row, next, len(row)) < len(row) {
					row = row[:len(row)-1]
				}
			}
			for _, c := range row {
				if !c.wideCont {
					line.Write(v.appendCellText(nil, c.ch))
				}
			}
			if !in.wrapped(i) {
				got = append(got, strings.TrimRight(line.String(), " "))
				line.Reset()
			}
		}
		for len(got) > 0 && got[len(got)-1] == "" {
			got = got[:len(got)-1]
		}
		if !slices.Equal(got, want) {
			t.Fatalf("history after resize to %v: %d lines, want %d", size, len(got), len(want))
		}
	}
}

func TestHugeCSIParametersStayOnTheScreen(t *testing.T) {
	for _, final := range "ABCDEFGHILMPSTXZ@adefr`" {
		v := newVTState(20, 5, "")
		v.Feed(fmt.Appendf(nil, "a\r\n\x1b[9223372036854775807%c", final))
		v.Feed([]byte("text\r\n"))
	}
}
