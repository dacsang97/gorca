package terminalpane

import (
	"bytes"
	"runtime"
)

const snapshotParseChunkBytes = 64 * 1024

var (
	synchronizedOutputBegin = []byte("\x1b[?2026h")
	synchronizedOutputEnd   = []byte("\x1b[?2026l")
	snapshotResetPrefix     = []byte("\x18\x1b\\\x1b[?2026l\x1bc\x1b[3J\x1b]133;A;redraw=1\a\x1b]133;C\a")
)

// A full reset (RIS) cancels the renderer's hold. A hold *after* RIS
// captures a blank grid, so keep reset and replacement in one VT write.
// Only a fresh grid can be built incrementally under a synthetic hold;
// strip the renderer's synthetic release, never application output.
func feedRenderedSnapshotHeld(feed func([]byte), replay []byte) {
	if len(replay) <= snapshotParseChunkBytes || bytes.HasPrefix(replay, snapshotResetPrefix) {
		feed(replay)
		return
	}

	feedSegment := func(segment []byte) {
		for len(segment) > 0 {
			n := min(len(segment), snapshotParseChunkBytes)
			feed(segment[:n])
			segment = segment[n:]
			// The terminal mutex is released between writes. Yield so the UI can
			// draw the held previous frame instead of waiting for the full parse.
			runtime.Gosched()
		}
	}

	feed(synchronizedOutputBegin)

	for len(replay) > 0 {
		idx := bytes.Index(replay, synchronizedOutputEnd)
		if idx < 0 {
			feedSegment(replay)
			break
		}
		feedSegment(replay[:idx])
		replay = replay[idx+len(synchronizedOutputEnd):]
	}
	feed(synchronizedOutputEnd)
}
