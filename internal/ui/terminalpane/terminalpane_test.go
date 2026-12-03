package terminalpane

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type fakeMuxSender struct {
	mu           sync.Mutex
	inputs       []uint64
	acks         []int
	pauses       []bool
	resizes      [][2]int
	claims       [][2]int
	unsubscribed bool
	failWrites   bool
}

func (f *fakeMuxSender) SendInput(_ uint32, seq uint64, _ []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWrites {
		return io.ErrClosedPipe
	}
	f.inputs = append(f.inputs, seq)
	return nil
}

func (f *fakeMuxSender) SendResize(_ uint32, cols, rows int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, [2]int{cols, rows})
	return nil
}

func (f *fakeMuxSender) SendClaimViewport(_ uint32, cols, rows int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims = append(f.claims, [2]int{cols, rows})
	return nil
}

func (f *fakeMuxSender) SendAck(_ uint32, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acks = append(f.acks, n)
	return nil
}

func (f *fakeMuxSender) SendSetOutputPaused(_ uint32, paused bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauses = append(f.pauses, paused)
	return nil
}

func (f *fakeMuxSender) Unsubscribe(_ uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsubscribed = true
	return nil
}

func TestOrcadTermConnSnapshotResizeBeforeChunkAndOutputSpan(t *testing.T) {
	sender := &fakeMuxSender{}
	var events []string
	var evMu sync.Mutex

	conn := NewOrcadTermConn(sender, 1, func(cols, rows int) {
		evMu.Lock()
		events = append(events, "resize")
		evMu.Unlock()
	}, nil)
	defer conn.Close()

	readDone := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 256)
		n, _ := conn.Read(buf)
		evMu.Lock()
		events = append(events, "read")
		evMu.Unlock()
		readDone <- buf[:n]
	}()

	time.Sleep(15 * time.Millisecond)

	spPayload, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 140, Rows: 40})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: spPayload})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, StreamID: 1, Payload: []byte("snap-data")})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})

	got := <-readDone
	if !bytes.Contains(got, []byte("snap-data")) {
		t.Fatalf("expected snap-data, got %q", string(got))
	}
	evMu.Lock()
	if len(events) < 2 || events[0] != "resize" || events[1] != "read" {
		t.Fatalf("SnapshotStart must resize BEFORE chunk delivery, got order: %v", events)
	}
	evMu.Unlock()

	// Verify OutputSpan (opcode 15) decodes .data and emits Ack(rawLength).
	spanJSON := []byte(`{"data":"hello-span","rawLength":10,"transformed":true}`)
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutputSpan, StreamID: 1, Payload: spanJSON})
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "hello-span" {
		t.Fatalf("OutputSpan read failed: n=%d got=%q err=%v", n, string(buf[:n]), err)
	}
	sender.mu.Lock()
	if len(sender.acks) != 1 || sender.acks[0] != 10 {
		t.Fatalf("expected Ack(10), got %v", sender.acks)
	}
	sender.mu.Unlock()
}

func TestOrcadTermConnReconnectTransparentWriteAndBackpressure(t *testing.T) {
	sender := &fakeMuxSender{failWrites: true}
	conn := NewOrcadTermConn(sender, 1, nil, nil)
	defer conn.Close()

	// Transient WS write error MUST NOT return error from Write (keeps *terminal.Terminal alive).
	n, err := conn.Write([]byte("ls\r"))
	if err != nil || n != 3 {
		t.Fatalf("expected Write to absorb transient WS error, got n=%d err=%v", n, err)
	}

	// Reconnect succeeds -> SnapshotEnd replays buffered pending input!
	sender.mu.Lock()
	sender.failWrites = false
	sender.mu.Unlock()
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})

	sender.mu.Lock()
	gotInputs := append([]uint64(nil), sender.inputs...)
	sender.mu.Unlock()
	if len(gotInputs) != 1 || gotInputs[0] != 1 {
		t.Fatalf("expected unsent pending input seq=1 flushed on SnapshotEnd, got %v", gotInputs)
	}

	// Verify an already-sent input (`sent == true`) is NEVER replayed on a subsequent SnapshotEnd (e.g. Go orcad restart)!
	if _, err := conn.Write([]byte("echo once\r")); err != nil {
		t.Fatalf("second Write failed: %v", err)
	}
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})
	sender.mu.Lock()
	gotAfterRestart := append([]uint64(nil), sender.inputs...)
	sender.mu.Unlock()
	if len(gotAfterRestart) != 2 || gotAfterRestart[1] != 2 {
		t.Fatalf("already-sent input must not replay on SnapshotEnd: got %v", gotAfterRestart)
	}

	// High watermark triggers SetOutputPaused(true)
	big := bytes.Repeat([]byte("A"), pauseHighWatermark+1024)
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, StreamID: 1, Payload: big})
	sender.mu.Lock()
	if len(sender.pauses) == 0 || !sender.pauses[0] {
		t.Fatalf("expected SetOutputPaused(true) at high watermark, got %v", sender.pauses)
	}
	sender.mu.Unlock()
}

func TestHandleOpenLinkFailClosedSecurity(t *testing.T) {
	var openedURLs []string
	var openedFiles []string
	var rejected []string

	cb := LinkCallbacks{
		OpenSafeURL:    func(u string) { openedURLs = append(openedURLs, u) },
		OpenFilePath:   func(p string) { openedFiles = append(openedFiles, p) },
		OnRejectedLink: func(l, r string) { rejected = append(rejected, l+" ("+r+")") },
	}

	blocked := []string{
		"file:///etc/passwd",
		"smb://evil.host/share/payload.exe",
		"ms-msdt:id PCWDiagnostic",
		"ssh://attacker@host",
		"javascript:alert(1)",
		"https://user:secret@evil.com/path",
		"https://ok.dev/bad\x00byte",
	}
	for _, b := range blocked {
		if !HandleOpenLink(b, cb) {
			t.Fatalf("HandleOpenLink(%q) returned false — MUST ALWAYS return true (fail-closed)!", b)
		}
	}
	if len(openedURLs) != 0 || len(openedFiles) != 0 {
		t.Fatalf("blocked links leaked into openers: urls=%v files=%v", openedURLs, openedFiles)
	}
	if len(rejected) != len(blocked) {
		t.Fatalf("expected %d rejections, got %d: %v", len(blocked), len(rejected), rejected)
	}

	if !HandleOpenLink("https://docs.orca.dev/guide", cb) {
		t.Fatalf("must return true for safe https")
	}
	if len(openedURLs) != 1 || openedURLs[0] != "https://docs.orca.dev/guide" {
		t.Fatalf("safe https URL not opened: %v", openedURLs)
	}

	if !HandleOpenLink("internal/ui/shell/app_view.go:42:10", cb) {
		t.Fatalf("must return true for workspace path")
	}
	if len(openedFiles) != 1 || !strings.Contains(openedFiles[0], "app_view.go:42:10") {
		t.Fatalf("workspace path not routed to editor: %v", openedFiles)
	}
}
