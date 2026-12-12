package terminalpane

import (
	"bytes"
	"runtime"
)

const snapshotParseChunkBytes = 64 * 1024

var (
	synchronizedOutputBegin = []byte("\x1b[?2026h")
	synchronizedOutputEnd   = []byte("\x1b[?2026l")
	snapshotResetPrefix     = []byte("\x18\x1b\\\x1b[?2026l\x1bc")
	snapshotResetNoRelease  = []byte("\x18\x1b\\\x1bc")
)

// feedRenderedSnapshotHeld parses a renderer-generated replacement snapshot in
// bounded writes while synchronized output hides every intermediate state.
//
// A single megabyte-sized Feed is atomic, but it holds the terminal mutex for
// the whole native parse and starves the UI thread. Chunking alone would expose
// the reset/scrollback/screen intermediate states. Renderer snapshots release
// mode 2026 only as a synthetic prelude (they never need to preserve a program
// hold), so this helper removes those release bytes, re-establishes the hold
// after the client's full reset, and releases once at the end. Raw exact-byte
// replays must not use this helper: their 2026 sequences are application state.
func feedRenderedSnapshotHeld(feed func([]byte), replay []byte) {
	if len(replay) <= snapshotParseChunkBytes {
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

	if bytes.HasPrefix(replay, snapshotResetPrefix) {
		// RIS can clear synchronized-output mode in the middle of the synthetic
		// reset prelude, so the hold starts only after that reset completes.
		feed(snapshotResetNoRelease)
		replay = replay[len(snapshotResetPrefix):]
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
