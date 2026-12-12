package terminalpane

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

func collectSnapshotFeeds(replay []byte) ([][]byte, []byte) {
	var feeds [][]byte
	feedRenderedSnapshotHeld(func(p []byte) {
		feeds = append(feeds, bytes.Clone(p))
	}, replay)
	var joined []byte
	for _, p := range feeds {
		joined = append(joined, p...)
	}
	return feeds, joined
}

func TestRenderedSnapshotHeldChunksHideIntermediateStates(t *testing.T) {
	first := strings.Repeat("a", snapshotParseChunkBytes+17)
	second := strings.Repeat("b", snapshotParseChunkBytes+19)
	replay := append(bytes.Clone(snapshotResetPrefix), first...)
	replay = append(replay, "\x18\x1b\\\x1b[?2026l"...)
	replay = append(replay, second...)

	feeds, joined := collectSnapshotFeeds(replay)
	want := append(bytes.Clone(snapshotResetNoRelease), synchronizedOutputBegin...)
	want = append(want, first...)
	want = append(want, "\x18\x1b\\"...)
	want = append(want, second...)
	want = append(want, synchronizedOutputEnd...)
	if !bytes.Equal(joined, want) {
		t.Fatalf("held replay byte order mismatch: got %d want %d", len(joined), len(want))
	}
	if bytes.Contains(joined[:len(joined)-len(synchronizedOutputEnd)], synchronizedOutputEnd) {
		t.Fatal("an inner synchronized-output release survived chunking")
	}
	for i, feed := range feeds {
		if len(feed) > snapshotParseChunkBytes {
			t.Fatalf("feed %d len = %d, want <= %d", i, len(feed), snapshotParseChunkBytes)
		}
	}
	if len(feeds) < 4 {
		t.Fatalf("large replay was not chunked: %d feeds", len(feeds))
	}
}

func TestRenderedSnapshotSmallReplayKeepsSingleAtomicWrite(t *testing.T) {
	replay := []byte("small replacement")
	feeds, joined := collectSnapshotFeeds(replay)
	if len(feeds) != 1 || !bytes.Equal(joined, replay) {
		t.Fatalf("small replay changed: feeds=%d joined=%q", len(feeds), joined)
	}
}

func TestRenderedSnapshotHeldParsesCompleteTerminalState(t *testing.T) {
	conn := NewOrcadTermConn(nil, 1, nil, nil)
	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Skipf("requires libghostty-vt: %v", err)
	}
	defer term.Close()

	replay := append(bytes.Clone(snapshotResetPrefix), strings.Repeat("x", snapshotParseChunkBytes+101)...)
	replay = append(replay, "\x18\x1b\\\x1b[?2026l\x1b[H\x1b[2Jfinal-state"...)
	feedRenderedSnapshotHeld(term.Feed, replay)
	if snap := term.Snapshot(); !bytes.Contains(snap, []byte("final-state")) {
		t.Fatalf("terminal state after held snapshot lacks final screen; snapshot tail: %q", snap[max(0, len(snap)-200):])
	}
}
