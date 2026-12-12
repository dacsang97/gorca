package terminalpane

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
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
	replay := []byte(first)
	replay = append(replay, "\x18\x1b\\\x1b[?2026l"...)
	replay = append(replay, second...)

	feeds, joined := collectSnapshotFeeds(replay)
	want := bytes.Clone(synchronizedOutputBegin)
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

func TestQueuedLiveFrameNotParsedAsSnapshot(t *testing.T) {
	for _, header := range []string{`{}`, `{"rawReplay":true}`} {
		conn := NewOrcadTermConn(nil, 1, nil, nil)
		snapshot := bytes.Repeat([]byte("a"), snapshotParseChunkBytes+1)
		live := []byte("\x1b[?2026hagent input\x1b[?2026l")
		var parsed []byte
		conn.feedSnapshot = func(p []byte) { parsed = append(parsed, p...) }
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(header)})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, Payload: snapshot})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, Payload: live})
		conn.Close()
		var buf [128]byte
		n, err := conn.Read(buf[:])
		if err != nil || !bytes.Equal(buf[:n], live) || !bytes.Contains(parsed, snapshot) || bytes.Contains(parsed, []byte("agent input")) {
			t.Fatalf("%s: live output mixed into snapshot: read %q, %v", header, buf[:n], err)
		}
		if header != "{}" && !bytes.Equal(parsed, snapshot) {
			t.Fatal("raw replay changed")
		}
	}
}

func TestAgentReplacementNeverPaintsBlankAndAcceptsInput(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	peer := &pairedViewportPeer{frames: make(chan string, 16)}
	conn := NewOrcadTermConn(peer, 1, nil, nil)
	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Font: terminalFont(14)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess := &PaneSession{Conn: conn, Term: term}
	tt := ui.NewTester(func(c *ui.Context) { Render(c, sess, theme.Dark) }, 440, 260)
	tt.SetWindowActive(true)
	tt.ClickAt(25, 25)
	term.Feed([]byte("\x1b[?25lprevious agent screen"))
	tt.Frame()
	before := bytes.Clone(tt.Image().Pix)
	replay := append(bytes.Clone(snapshotResetPrefix), strings.Repeat("history\r\n", 8000)...)
	replay = append(replay, "\x18\x1b\\\x1b[?2026l\x1b[H\x1b[2J\x1b[?25lnew agent screen"...)
	feedRenderedSnapshotHeld(func(p []byte) {
		term.Feed(p)
		tt.Frame()
		if !bytes.Equal(tt.Image().Pix, before) && !strings.Contains(term.Text(), "new agent screen") {
			t.Fatal("painted reset or intermediate history instead of previous screen")
		}
	}, replay)
	if bytes.Equal(tt.Image().Pix, before) || !strings.Contains(term.Text(), "new agent screen") {
		t.Fatal("replacement not displayed")
	}
	term.Feed([]byte("\x1b[?2026h\r\nworking..."))
	tt.Type("x")
	timeout := time.After(time.Second)
	for {
		select {
		case frame := <-peer.frames:
			if frame == "input x" {
				term.Feed(synchronizedOutputEnd)
				return
			}
		case <-timeout:
			t.Fatal("input blocked behind the agent's open output frame")
		}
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
