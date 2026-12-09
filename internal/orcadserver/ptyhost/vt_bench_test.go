package ptyhost

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func buildSyntheticVTPrefill(lines int) []byte {
	var buf bytes.Buffer
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&buf, "\x1b[38;2;%d;%d;%dm[%05d] gorca-bench-line-%s-你好世界-END\x1b[0m\r\n",
			(i*37)%255, (i*73)%255, (i*113)%255, i, strings.Repeat("x", 92))
	}
	return buf.Bytes()
}

// BenchmarkVTScrollbackEviction1Pane benchmarks steady-state PTY output ingestion once a
// 146x57 terminal pane has reached its 50,000-row scrollback retention ceiling.
func BenchmarkVTScrollbackEviction1Pane(b *testing.B) {
	prefill := buildSyntheticVTPrefill(maxRetainedScrollback + 120)
	burst := buildSyntheticVTPrefill(500)
	v := newVTState(146, 57, "")
	v.Feed(prefill)

	b.SetBytes(int64(len(burst)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v.Feed(burst)
	}
	b.StopTimer()
	cpuMsPerMiB := (float64(b.Elapsed().Nanoseconds()) / float64(b.N) / 1e6) / (float64(len(burst)) / (1024 * 1024))
	b.ReportMetric(cpuMsPerMiB, "cpu_ms/MiB")
}

// BenchmarkVTScrollbackEviction12Panes benchmarks a 12-pane multi-agent topology at full
// 50,000-row scrollback retention with interleaved bursts and a 146->60->146 resize reflow.
func BenchmarkVTScrollbackEviction12Panes(b *testing.B) {
	const paneCount = 12
	prefill := buildSyntheticVTPrefill(maxRetainedScrollback + 60)
	burst := buildSyntheticVTPrefill(100)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	panes := make([]*vtState, paneCount)
	for p := range panes {
		panes[p] = newVTState(146, 57, "")
		panes[p].Feed(prefill)
	}

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	footprintMiB := float64(int64(after.HeapInuse)-int64(before.HeapInuse)) / (1024 * 1024)
	if footprintMiB < 0 {
		footprintMiB = float64(after.HeapAlloc) / (1024 * 1024)
	}

	b.SetBytes(int64(len(burst) * paneCount))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, p := range panes {
			p.Feed(burst)
		}
		// Exercise 146 -> 60 -> 146 resize on active pane 0 periodically without losing content.
		if i == 0 {
			panes[0].Resize(60, 57)
			panes[0].Resize(146, 57)
		}
	}
	b.StopTimer()
	b.ReportMetric(footprintMiB, "heap_inuse_MiB")
}

func BenchmarkVTResizeReflow146To60To146(b *testing.B) {
	prefill := buildSyntheticVTPrefill(2000)
	v := newVTState(146, 57, "")
	v.Feed(prefill)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v.Resize(60, 57)
		v.Resize(146, 57)
	}
}
