package ptyhost

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
)

// vtCorpora are the kinds of output a terminal engine is usually timed on:
// plain text, wrapped text, styled text, wide text, cursor-heavy redraws,
// links and true color. Each is deterministic, so two revisions of the engine
// can be compared over the same bytes.
var vtCorpora = []struct {
	name string
	gen  func(r *rand.Rand, buf *bytes.Buffer)
}{
	{"ascii", func(r *rand.Rand, buf *bytes.Buffer) {
		buf.WriteByte(byte(0x20 + r.IntN(0x5f)))
	}},
	{"lines", func(r *rand.Rand, buf *bytes.Buffer) {
		for range 20 + r.IntN(100) {
			buf.WriteByte(byte(0x20 + r.IntN(0x5f)))
		}
		buf.WriteString("\r\n")
	}},
	{"gitlog", func(r *rand.Rand, buf *bytes.Buffer) {
		switch r.IntN(12) {
		case 0:
			fmt.Fprintf(buf, "\x1b[33mcommit %016x%016x\x1b[m\r\n", r.Uint64(), r.Uint64())
		case 1:
			fmt.Fprintf(buf, "\x1b[36m@@ -%d,7 +%d,9 @@\x1b[m func (v *vtState) feed()\r\n", r.IntN(999), r.IntN(999))
		case 2, 3, 4:
			fmt.Fprintf(buf, "\x1b[32m+\x1b[m\x1b[32m\tvalue := compute(%d, %q)\x1b[m\r\n", r.IntN(9999), "input")
		case 5, 6:
			fmt.Fprintf(buf, "\x1b[31m-\tvalue := previous(%d)\x1b[m\r\n", r.IntN(9999))
		default:
			fmt.Fprintf(buf, " \tif err := store.Save(ctx, item%d); err != nil {\r\n", r.IntN(9999))
		}
	}},
	{"styled", func(r *rand.Rand, buf *bytes.Buffer) {
		fmt.Fprintf(buf, "\x1b[%d;38;5;%dmword%d\x1b[0m ", 1+r.IntN(4), r.IntN(256), r.IntN(100))
		if r.IntN(12) == 0 {
			buf.WriteString("\r\n")
		}
	}},
	{"truecolor", func(r *rand.Rand, buf *bytes.Buffer) {
		fmt.Fprintf(buf, "\x1b[38;2;%d;%d;%dm#", r.IntN(256), r.IntN(256), r.IntN(256))
	}},
	{"cjk", func(r *rand.Rand, buf *bytes.Buffer) {
		for range 10 + r.IntN(50) {
			buf.WriteRune(rune(0x4e00 + r.IntN(0x5000)))
		}
		buf.WriteString("\r\n")
	}},
	{"emoji", func(r *rand.Rand, buf *bytes.Buffer) {
		buf.WriteString([]string{"👩‍💻 ", "🇻🇳", "é", "❤️", "👍🏽", "ok ", "→", "\r\n"}[r.IntN(8)])
	}},
	{"agent-tui", func(r *rand.Rand, buf *bytes.Buffer) {
		buf.WriteString("\x1b[?2026h\x1b[6A\r")
		fmt.Fprintf(buf, "\x1b[2K\x1b[38;2;215;119;87m✻\x1b[39m \x1b[1mThinking…\x1b[22m \x1b[2m(%ds · ↑ %d tokens)\x1b[22m\r\n", r.IntN(60), r.IntN(9999))
		buf.WriteString("\x1b[2K\r\n\x1b[2K\x1b[38;5;244m╭────────────────────────────────────────────────────────────╮\x1b[39m\r\n")
		fmt.Fprintf(buf, "\x1b[2K\x1b[38;5;244m│\x1b[39m > run the tests for package %-32d\x1b[38;5;244m│\x1b[39m\r\n", r.IntN(9999))
		buf.WriteString("\x1b[2K\x1b[38;5;244m╰────────────────────────────────────────────────────────────╯\x1b[39m\r\n\x1b[2K\x1b[2m  ? for shortcuts\x1b[22m\r\n\x1b[?2026l")
	}},
	{"csi", func(r *rand.Rand, buf *bytes.Buffer) {
		fmt.Fprintf(buf, "\x1b[%d;%dH\x1b[%dm%c\x1b[K", 1+r.IntN(80), 1+r.IntN(120), 30+r.IntN(8), 'a'+r.IntN(26))
	}},
	{"osc8", func(r *rand.Rand, buf *bytes.Buffer) {
		fmt.Fprintf(buf, "\x1b]8;;https://example.com/%d\x1b\\file%d.go\x1b]8;;\x1b\\  ", r.IntN(500), r.IntN(500))
		if r.IntN(8) == 0 {
			buf.WriteString("\r\n")
		}
	}},
}

func vtCorpus(gen func(*rand.Rand, *bytes.Buffer), size int) []byte {
	r := rand.New(rand.NewPCG(42, 7))
	var buf bytes.Buffer
	for buf.Len() < size {
		gen(r, &buf)
	}
	return buf.Bytes()
}

// BenchmarkVTStream feeds each corpus in the 32 KiB chunks the PTY pump reads.
func BenchmarkVTStream(b *testing.B) {
	for _, c := range vtCorpora {
		b.Run(c.name, func(b *testing.B) {
			data := vtCorpus(c.gen, 4<<20)
			v := newVTState(120, 80, "")
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				for rest := data; len(rest) > 0; {
					n := min(len(rest), 32*1024)
					v.Feed(rest[:n])
					rest = rest[n:]
				}
			}
		})
	}
}

func fullHistoryVT() *vtState {
	r := rand.New(rand.NewPCG(1, 2))
	var buf bytes.Buffer
	for range maxRetainedScrollback + 200 {
		fmt.Fprintf(&buf, "\x1b[%dm%0*d\x1b[0m\r\n", 31+r.IntN(6), 10+r.IntN(130), r.IntN(1e9))
	}
	v := newVTState(146, 57, "")
	v.Feed(buf.Bytes())
	return v
}

// BenchmarkVTResizeFullHistory is one step of a window drag over full history.
func BenchmarkVTResizeFullHistory(b *testing.B) {
	for _, tc := range []struct {
		name       string
		cols, rows int
	}{{"rows", 146, 50}, {"wider", 160, 57}, {"narrower", 100, 57}} {
		b.Run(tc.name, func(b *testing.B) {
			v := fullHistoryVT()
			b.ReportAllocs()
			for b.Loop() {
				v.Resize(tc.cols, tc.rows)
				v.Resize(146, 57)
			}
		})
	}
}

func BenchmarkVTSnapshot5000Rows(b *testing.B) {
	v := fullHistoryVT()
	b.ReportAllocs()
	for b.Loop() {
		v.snapshot(5000, false)
	}
}
