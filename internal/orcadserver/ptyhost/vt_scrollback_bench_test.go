package ptyhost

import (
	"bytes"
	"compress/flate"
	"fmt"
	"math/rand/v2"
	"runtime"
	"testing"
	"unsafe"

	"github.com/pierrec/lz4/v4"
)

// scrollbackMeasureCorpora covers realistic terminal histories that reach the
// 50,000-row retention ceiling without alt-screen suppression.
var scrollbackMeasureCorpora = []struct {
	name string
	gen  func(r *rand.Rand, buf *bytes.Buffer)
}{
	{"lines", func(r *rand.Rand, buf *bytes.Buffer) {
		for range 40 + r.IntN(80) {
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
		for range 8 {
			fmt.Fprintf(buf, "\x1b[%d;38;5;%dmword%d\x1b[0m ", 1+r.IntN(4), r.IntN(256), r.IntN(100))
		}
		buf.WriteString("\r\n")
	}},
	{"truecolor-log", func(r *rand.Rand, buf *bytes.Buffer) {
		fmt.Fprintf(buf, "\x1b[38;2;%d;%d;%dm[%05d]\x1b[0m gorca-worker-%02d: status=ok latency=%dms path=/internal/orcadserver/ptyhost/vt.go\r\n",
			r.IntN(255), r.IntN(255), r.IntN(255), r.IntN(99999), r.IntN(16), r.IntN(500))
	}},
	{"cjk", func(r *rand.Rand, buf *bytes.Buffer) {
		for range 20 + r.IntN(40) {
			buf.WriteRune(rune(0x4e00 + r.IntN(0x5000)))
		}
		buf.WriteString("\r\n")
	}},
	{"osc8", func(r *rand.Rand, buf *bytes.Buffer) {
		for range 4 {
			fmt.Fprintf(buf, "\x1b]8;;https://example.com/%d\x1b\\file%d.go\x1b]8;;\x1b\\  ", r.IntN(500), r.IntN(500))
		}
		buf.WriteString("\r\n")
	}},
	{"compiler-out", func(r *rand.Rand, buf *bytes.Buffer) {
		switch r.IntN(4) {
		case 0:
			fmt.Fprintf(buf, "internal/orcadserver/ptyhost/vt.go:%d:%d: undefined: helper%d\r\n", 1+r.IntN(1800), 1+r.IntN(80), r.IntN(50))
		case 1:
			fmt.Fprintf(buf, "=== RUN   TestScrollbackCase%d\r\n", r.IntN(200))
		case 2:
			fmt.Fprintf(buf, "--- PASS: TestScrollbackCase%d (0.%02ds)\r\n", r.IntN(200), r.IntN(99))
		default:
			fmt.Fprintf(buf, "go test -count=1 -tags=mygo_nowebview ./internal/orcadserver/ptyhost/... # run %d\r\n", r.IntN(999))
		}
	}},
}

func buildMeasureHistory(gen func(*rand.Rand, *bytes.Buffer), rows, cols int) *vtState {
	r := rand.New(rand.NewPCG(42, 7))
	var buf bytes.Buffer
	v := newVTState(cols, 57, "")
	for v.scrollback.Len() < rows {
		buf.Reset()
		for range 256 {
			gen(r, &buf)
		}
		v.Feed(buf.Bytes())
	}
	return v
}

func ringStorageBytes(r *scrollbackRing) (rawCellBytes, packedBytes, storedBytes, pageStructBytes int64) {
	cellSize := int64(unsafe.Sizeof(vtCell{}))
	pageSize := int64(unsafe.Sizeof(scrollbackPage{}))
	for i := r.pageHead; i < len(r.pages); i++ {
		p := &r.pages[i]
		live := p.rows
		if i == r.pageHead {
			live -= r.firstSkip
		}
		rawCellBytes += int64(live*p.cols) * cellSize
		packedBytes += int64(p.encodedLen)
		storedBytes += int64(len(p.packed))
		pageStructBytes += pageSize
	}
	rawCellBytes += int64(r.pending.rows*r.pending.cols) * cellSize
	packedBytes += int64(len(r.pending.packed))
	storedBytes += int64(len(r.pending.packed))
	return
}

func recompressPages(r *scrollbackRing, pageRows int, codec string) (stored int64, ratio float64) {
	var rawTotal int64
	var pageBuf []byte
	rowsInPage := 0
	var comp lz4.Compressor
	var scratch []byte
	flush := func() {
		if len(pageBuf) == 0 {
			return
		}
		rawTotal += int64(len(pageBuf))
		switch codec {
		case "packed":
			stored += int64(len(pageBuf))
		case "lz4":
			bound := lz4.CompressBlockBound(len(pageBuf))
			if cap(scratch) < bound {
				scratch = make([]byte, bound)
			}
			n, err := comp.CompressBlock(pageBuf, scratch[:bound])
			if err == nil && n > 0 && n < len(pageBuf) {
				stored += int64(n)
			} else {
				stored += int64(len(pageBuf))
			}
		case "flate-fast", "flate-default":
			level := flate.BestSpeed
			if codec == "flate-default" {
				level = flate.DefaultCompression
			}
			var out bytes.Buffer
			w, _ := flate.NewWriter(&out, level)
			_, _ = w.Write(pageBuf)
			_ = w.Close()
			if out.Len() < len(pageBuf) {
				stored += int64(out.Len())
			} else {
				stored += int64(len(pageBuf))
			}
		}
		pageBuf = pageBuf[:0]
		rowsInPage = 0
	}
	var rowScratch []vtCell
	for i := range r.Len() {
		row := r.atInto(i, rowScratch)
		rowScratch = row.cells
		used := usedCells(row.cells)
		pageBuf = appendVTRow(pageBuf, row.cells[:used])
		rowsInPage++
		if rowsInPage == pageRows {
			flush()
		}
	}
	flush()
	if rawTotal == 0 {
		return stored, 1
	}
	return stored, float64(rawTotal) / float64(stored)
}

// TestMeasureScrollbackCompression reports realistic memory and ratio metrics
// across corpora, page sizes, and codecs without modifying production behavior.
func TestMeasureScrollbackCompression(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scrollback measurement in -short mode")
	}
	const cols = 146
	t.Logf("vtCell=%dB scrollbackPage=%dB scrollbackPageRows=%d maxRetained=%d",
		unsafe.Sizeof(vtCell{}), unsafe.Sizeof(scrollbackPage{}), scrollbackPageRows, maxRetainedScrollback)
	t.Logf("%-14s %7s %8s %8s %8s %8s %8s %8s %8s %8s",
		"corpus", "rows", "raw_MiB", "pack_MiB", "lz4_64", "lz4_128", "fltF_64", "fltD_64", "fltD_128", "heap_MiB")
	for _, c := range scrollbackMeasureCorpora {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		v := buildMeasureHistory(c.gen, maxRetainedScrollback, cols)
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		rawB, packedB, storedB, metaB := ringStorageBytes(&v.scrollback)
		lz4_128, _ := recompressPages(&v.scrollback, 128, "lz4")
		fltF64, _ := recompressPages(&v.scrollback, 64, "flate-fast")
		fltD64, _ := recompressPages(&v.scrollback, 64, "flate-default")
		fltD128, _ := recompressPages(&v.scrollback, 128, "flate-default")
		heapDiff := float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / (1024 * 1024)
		t.Logf("%-14s %7d %8.2f %8.2f %8.2f %8.2f %8.2f %8.2f %8.2f %8.2f (meta=%.2fMiB)",
			c.name, v.scrollback.Len(),
			float64(rawB)/(1024*1024),
			float64(packedB)/(1024*1024),
			float64(storedB)/(1024*1024),
			float64(lz4_128)/(1024*1024),
			float64(fltF64)/(1024*1024),
			float64(fltD64)/(1024*1024),
			float64(fltD128)/(1024*1024),
			heapDiff,
			float64(metaB)/(1024*1024))
	}
}

// BenchmarkScrollbackPageAccess compares sequential vs alternating multi-page
// reads (simulating scroll back-and-forth across cold pages) with the current
// 1-page decode cache.
func BenchmarkScrollbackPageAccess(b *testing.B) {
	v := buildMeasureHistory(scrollbackMeasureCorpora[1].gen, maxRetainedScrollback, 146)
	var scratch []vtCell
	total := v.scrollback.Len()
	b.Run("sequential-5000", func(b *testing.B) {
		b.ReportAllocs()
		start := total - 5000
		for b.Loop() {
			for i := start; i < total; i++ {
				scratch = v.scrollback.atInto(i, scratch).cells
			}
		}
	})
	b.Run("bounce-2pages", func(b *testing.B) {
		b.ReportAllocs()
		pA := total - 200
		pB := pA - scrollbackPageRows*2
		for b.Loop() {
			for range 500 {
				scratch = v.scrollback.atInto(pA, scratch).cells
				scratch = v.scrollback.atInto(pB, scratch).cells
			}
		}
	})
	b.Run("bounce-8pages", func(b *testing.B) {
		b.ReportAllocs()
		var rows [8]int
		for i := range rows {
			rows[i] = total - 200 - i*scrollbackPageRows*2
		}
		for b.Loop() {
			for range 125 {
				for _, idx := range rows {
					scratch = v.scrollback.atInto(idx, scratch).cells
				}
			}
		}
	})
	b.Run("rewriteCells-full", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			v.scrollback.rewriteCells(func([]vtCell) {})
		}
	})
}

func BenchmarkScrollbackRecompress(b *testing.B) {
	v := buildMeasureHistory(scrollbackMeasureCorpora[1].gen, maxRetainedScrollback, 146)
	for _, pageRows := range []int{64, 128} {
		for _, codec := range []string{"packed", "lz4", "flate-fast", "flate-default"} {
			b.Run(fmt.Sprintf("%s-%d", codec, pageRows), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					_, _ = recompressPages(&v.scrollback, pageRows, codec)
				}
			})
		}
	}
}
