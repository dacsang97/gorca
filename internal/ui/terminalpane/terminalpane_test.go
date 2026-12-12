package terminalpane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/plugins/terminal"
)

type fakeMuxSender struct {
	mu           sync.Mutex
	inputs       []uint64
	acks         []int
	pauses       []bool
	snapshots    int
	resizes      [][2]int
	claims       [][2]int
	unsubscribed bool
	failWrites   bool
	failResizes  bool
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
	if f.failResizes {
		return io.ErrClosedPipe
	}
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

func (f *fakeMuxSender) SendSnapshotRequest(_ uint32, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshots++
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
		"file://evil.host/share/payload.exe",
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

	for _, local := range []struct{ link, want string }{
		{"file:///var/folders/x/a%20b.png", "/var/folders/x/a b.png"},
		{"file://localhost/tmp/shot.png", "/tmp/shot.png"},
	} {
		openedFiles = nil
		HandleOpenLink(local.link, cb)
		if len(openedFiles) != 1 || openedFiles[0] != local.want {
			t.Fatalf("local file URL %q not routed as path %q: %v", local.link, local.want, openedFiles)
		}
	}
	if len(rejected) != len(blocked) {
		t.Fatalf("local file URLs must not be rejected: %v", rejected)
	}
}

func TestOrcadTermConnResizeWaitsForServerConfirmation(t *testing.T) {
	var dimensions [][2]int
	conn := NewOrcadTermConn(&fakeMuxSender{}, 1, func(cols, rows int) {
		dimensions = append(dimensions, [2]int{cols, rows})
	}, nil)
	defer conn.Close()

	snapshot, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 80, Rows: 24})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: snapshot})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, StreamID: 1, Payload: []byte("before")})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})
	if err := conn.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	// This output was produced before orcad applied the resize, but it can still
	// arrive after the client's resize request. It must be consumed at 80 columns.
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, StreamID: 1, Payload: []byte("late-pre-resize")})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpResized, StreamID: 1, Payload: []byte(`{"cols":100,"rows":30}`)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, StreamID: 1, Payload: []byte("post-resize")})

	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "beforelate-pre-resize" || len(dimensions) != 1 {
		t.Fatalf("pre-resize output boundary: output=%q dimensions=%v err=%v", buf[:n], dimensions, err)
	}
	n, err = conn.Read(buf)
	if err != nil || string(buf[:n]) != "post-resize" || len(dimensions) != 2 || dimensions[1] != [2]int{100, 30} {
		t.Fatalf("post-resize output boundary: output=%q dimensions=%v err=%v", buf[:n], dimensions, err)
	}
}

func TestOrcadTermConnResizeWaitsForInProgressRead(t *testing.T) {
	for _, boundary := range []orcarpc.TerminalStreamOpcode{orcarpc.OpResized, orcarpc.OpSnapshotStart} {
		t.Run(fmt.Sprint(boundary), func(t *testing.T) {
			var grid [2]int
			conn := NewOrcadTermConn(nil, 1, func(cols, rows int) { grid = [2]int{cols, rows} }, nil)
			defer conn.Close()
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":80,"rows":24}`)})
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, Payload: []byte("old-grid")})
			var buf [256]byte
			n, err := conn.Read(buf[:])
			if err != nil || string(buf[:n]) != "old-grid" {
				t.Fatalf("pre-resize read: %q, %v", buf[:n], err)
			}

			// MyGo writes the returned chunk to the emulator before its next Read.
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: boundary, Payload: []byte(`{"cols":100,"rows":30}`)})
			if boundary == orcarpc.OpSnapshotStart {
				conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
			}
			if grid != [2]int{80, 24} {
				t.Fatalf("grid changed before parsing the pre-resize read: %v", grid)
			}
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, Payload: []byte("new-grid")})
			n, err = conn.Read(buf[:])
			if err != nil || !bytes.HasSuffix(buf[:n], []byte("new-grid")) || grid != [2]int{100, 30} {
				t.Fatalf("post-resize read: output=%q grid=%v err=%v", buf[:n], grid, err)
			}
		})
	}
}

func TestOrcadTermConnResizeRetriesFailedSend(t *testing.T) {
	sender := &fakeMuxSender{failResizes: true}
	conn := NewOrcadTermConn(sender, 1, nil, nil)
	defer conn.Close()

	_ = conn.Resize(100, 30)
	sender.failResizes = false
	conn.mu.Lock()
	conn.lastResizeSentAt = time.Now().Add(-time.Second)
	conn.mu.Unlock()
	_ = conn.Resize(100, 30)

	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.resizes) != 1 || sender.resizes[0] != [2]int{100, 30} {
		t.Fatalf("same measurement after failed send did not reach server: %v", sender.resizes)
	}
}

func TestOrcadTermConnResizeBackWhileFirstResizeIsInFlight(t *testing.T) {
	sender := &fakeMuxSender{}
	conn := NewOrcadTermConn(sender, 1, nil, nil)
	defer conn.Close()

	snapshot, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 80, Rows: 24})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: snapshot})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})
	if err := conn.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	conn.lastResizeSentAt = time.Now().Add(-time.Second)
	conn.mu.Unlock()
	if err := conn.Resize(80, 24); err != nil {
		t.Fatal(err)
	}

	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.resizes) != 2 || sender.resizes[0] != [2]int{100, 30} || sender.resizes[1] != [2]int{80, 24} {
		t.Fatalf("resize reversal while first request was in flight: %v", sender.resizes)
	}
}

func TestResubscribeDiscardsIncompleteReplayBeforeNextSnapshot(t *testing.T) {
	sender := &fakeMuxSender{}
	conn := NewOrcadTermConn(sender, 1, nil, nil)
	defer conn.Close()
	start, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 80, Rows: 24})
	frame := func(op orcarpc.TerminalStreamOpcode, payload []byte) orcarpc.TerminalStreamFrame {
		return orcarpc.TerminalStreamFrame{Opcode: op, StreamID: 1, Payload: payload}
	}

	conn.HandleFrame(frame(orcarpc.OpSnapshotStart, start))
	conn.HandleFrame(frame(orcarpc.OpSnapshotEnd, nil))
	conn.HandleFrame(frame(orcarpc.OpSnapshotStart, start))
	conn.HandleFrame(frame(orcarpc.OpSnapshotChunk, []byte("partial")))
	conn.HandleFrame(frame(orcarpc.OpOutput, []byte("live-after-partial")))

	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: orcarpc.MultiplexResubscribing})
	conn.mu.Lock()
	pending := len(conn.buf) - conn.rpos
	replaying, replayReady, unacked := conn.replaying, conn.replayBytes != 0, conn.unackedBytes
	conn.mu.Unlock()
	if pending != 0 || replaying || replayReady || unacked != 0 {
		t.Fatalf("old stream bytes survived resubscribe: pending=%d replaying=%v ready=%v unacked=%d", pending, replaying, replayReady, unacked)
	}

	conn.HandleFrame(frame(orcarpc.OpSnapshotStart, start))
	conn.HandleFrame(frame(orcarpc.OpSnapshotChunk, []byte("replacement")))
	conn.HandleFrame(frame(orcarpc.OpSnapshotEnd, nil))
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	got := string(buf[:n])
	if !strings.Contains(got, "replacement") || strings.Contains(got, "partial") || strings.Contains(got, "live-after-partial") {
		t.Fatalf("replacement replay spliced stale stream bytes: %q", got)
	}
}

func TestResubscribeReappliesResizeDiscardedBeforeReader(t *testing.T) {
	conn := NewOrcadTermConn(&fakeMuxSender{}, 1, func(_, _ int) {}, nil)
	defer conn.Close()
	conn.mu.Lock()
	conn.lastCols, conn.lastRows = 80, 24
	conn.mu.Unlock()
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpResized, StreamID: 1, Payload: []byte(`{"cols":100,"rows":30}`)})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: orcarpc.MultiplexResubscribing})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: []byte(`{"cols":100,"rows":30}`)})
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if len(conn.pendingResizes) != 1 || conn.pendingResizes[0].cols != 100 || conn.pendingResizes[0].rows != 30 {
		t.Fatalf("replacement snapshot did not reapply the discarded resize: %+v", conn.pendingResizes)
	}
}

func TestOrcadTermConnResizeRetriesAfterResubscribe(t *testing.T) {
	sender := &fakeMuxSender{}
	conn := NewOrcadTermConn(sender, 1, nil, nil)
	defer conn.Close()

	snapshot, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 80, Rows: 24})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: snapshot})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})
	if err := conn.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	conn.lastResizeSentAt = time.Now().Add(-time.Second)
	conn.mu.Unlock()

	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: orcarpc.MultiplexResubscribing})
	if err := conn.Resize(110, 32); err != nil {
		t.Fatal(err)
	}
	sender.mu.Lock()
	resizesBeforeSnapshot := len(sender.resizes)
	sender.mu.Unlock()
	if resizesBeforeSnapshot != 1 {
		t.Fatalf("sent resize before the replacement snapshot: %d sends", resizesBeforeSnapshot)
	}
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: snapshot})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})

	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.resizes) != 2 || sender.resizes[1] != [2]int{110, 32} {
		t.Fatalf("resize was not retried after resubscribe: %v", sender.resizes)
	}
}

func TestOrcadTermConnMobileFitOverlayAndRestore(t *testing.T) {
	sender := &fakeMuxSender{}
	var resizedDims [][2]int
	var stateChanges int
	var mu sync.Mutex

	conn := NewOrcadTermConn(sender, 7, func(cols, rows int) {
		mu.Lock()
		resizedDims = append(resizedDims, [2]int{cols, rows})
		mu.Unlock()
	}, nil)
	conn.SetOnMobileStateChanged(func() {
		mu.Lock()
		stateChanges++
		mu.Unlock()
	})
	defer conn.Close()

	// 1. Normal desktop layout pass sends passive SendResize ONLY (never SendClaimViewport).
	if err := conn.Resize(140, 42); err != nil {
		t.Fatal(err)
	}
	sender.mu.Lock()
	if len(sender.resizes) != 1 || sender.resizes[0] != [2]int{140, 42} || len(sender.claims) != 0 {
		t.Fatalf("expected 1 passive SendResize(140,42) and 0 claims, got resizes=%v claims=%v", sender.resizes, sender.claims)
	}
	sender.mu.Unlock()

	// 2. Mobile takes control at 48x28: fit-override-changed + driver-changed arrive.
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{
		Type:     "fit-override-changed",
		StreamID: 7,
		Mode:     "mobile-fit",
		Cols:     48,
		Rows:     28,
	})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{
		Type:     "driver-changed",
		StreamID: 7,
		Driver:   &orcarpc.MultiplexDriverInfo{Kind: "mobile", ClientID: "iphone-15"},
	})
	st := conn.MobileState()
	if !st.MobileFit || !st.MobileDriving || st.DriverClientID != "iphone-15" || st.MobileCols != 48 || st.MobileRows != 28 {
		t.Fatalf("unexpected MobileState while phone driving: %+v", st)
	}

	// 3. While phone is driving: passive Desktop Resize(150, 45) records desktop dimensions without clobbering mobile,
	//    and Desktop Write() pauses typing per stock Orca's MobileDriverOverlay contract.
	_ = conn.Resize(150, 45)
	_, _ = conn.Write([]byte("echo desktop\r"))
	sender.mu.Lock()
	if len(sender.resizes) != 1 || len(sender.claims) != 0 || len(sender.inputs) != 0 {
		t.Fatalf("desktop passive resize & typing must pause while mobile driving: resizes=%v claims=%v inputs=%v",
			sender.resizes, sender.claims, sender.inputs)
	}
	sender.mu.Unlock()

	// 4. Phone disconnects -> driver becomes idle, but mobile-fit stays held ("Still sized for your phone").
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{
		Type:     "driver-changed",
		StreamID: 7,
		Driver:   &orcarpc.MultiplexDriverInfo{Kind: "idle"},
	})
	st = conn.MobileState()
	if !st.MobileFit || st.MobileDriving || st.DesktopCols != 150 || st.DesktopRows != 45 {
		t.Fatalf("expected held mobile-fit with preserved desktop 150x45 after mobile disconnect, got %+v", st)
	}
	_ = conn.Resize(160, 48)
	sender.mu.Lock()
	if len(sender.resizes) != 1 || len(sender.claims) != 0 {
		t.Fatalf("passive resize must remain suppressed while held in mobile-fit: resizes=%v claims=%v", sender.resizes, sender.claims)
	}
	sender.mu.Unlock()

	// Sending the claim isn't confirmation; keep the hold until the host clears it.
	if err := conn.claimDesktopViewport(false); err != nil {
		t.Fatal(err)
	}
	if !conn.MobileState().MobileFit {
		t.Fatal("claim cleared phone fit before the host confirmed it")
	}
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", StreamID: 7, Mode: "desktop-fit"})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{
		Opcode: orcarpc.OpResized, StreamID: 7, Payload: []byte(`{"cols":160,"rows":48}`),
	})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpOutput, StreamID: 7, Payload: []byte("restored")})
	var output [32]byte
	if n, err := conn.Read(output[:]); err != nil || string(output[:n]) != "restored" {
		t.Fatalf("read after restoring desktop viewport: %q, %v", output[:n], err)
	}
	if conn.MobileState().MobileFit {
		t.Fatal("host did not clear phone fit")
	}
	sender.mu.Lock()
	if len(sender.claims) != 1 || sender.claims[0] != [2]int{160, 48} {
		t.Fatalf("expected SendClaimViewport(160,48), got %v", sender.claims)
	}
	sender.mu.Unlock()
	mu.Lock()
	if len(resizedDims) == 0 || resizedDims[len(resizedDims)-1] != [2]int{160, 48} || stateChanges < 3 {
		t.Fatalf("expected local terminal resized to 160x48 and state callbacks fired, dims=%v stateChanges=%d", resizedDims, stateChanges)
	}
	mu.Unlock()
}

func TestOrcadTermConnResyncClearsStaleScrollbackAndBackpressure(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	sender := &fakeMuxSender{}
	var term *terminal.Terminal
	conn := NewOrcadTermConn(sender, 9, func(cols, rows int) {
		if term != nil {
			term.Resize(cols, rows)
		}
	}, nil)
	var err error
	term, err = terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer func() {
		_ = conn.Close()
		_ = term.Close()
	}()

	startPayload, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 60, Rows: 6})
	sendSnapshot := func(scrollback, screen string) {
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 9, Payload: startPayload})
		if scrollback != "" {
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, StreamID: 9, Payload: []byte(scrollback)})
		}
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, StreamID: 9, Payload: []byte(screen)})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 9})
	}

	// 1. Initial snapshot with 3 scrollback lines + 2 screen lines.
	initialSB := "sb-old-1\r\nsb-old-2\r\nsb-old-3\r\n\x1b[6;1H\x1bD\x1bD\x1bD"
	initialScreen := "\x18\x1b\\\x1b[?2026l\x1b[H\x1b[2Jscreen-1\r\nscreen-2"
	sendSnapshot(initialSB, initialScreen)

	// 2. Drive client buffer above pauseHighWatermark to trip c.paused == true, then resync
	// (simulating switching away while noisy output was queued, then switching back).
	conn.mu.Lock()
	conn.paused = true
	conn.mu.Unlock()

	resyncSB := "sb-new-1\r\nsb-new-2\r\nsb-new-3\r\nsb-new-4\r\n\x1b[6;1H\x1bD\x1bD\x1bD\x1bD"
	resyncScreen := "\x18\x1b\\\x1b[?2026l\x1b[H\x1b[2Jactive-top\r\nactive-bottom\x1b[2;14H"
	sendSnapshot(resyncSB, resyncScreen)
	// Second resync cycle to verify scrollback is never duplicated across repeated tab switches.
	sendSnapshot(resyncSB, resyncScreen)

	deadline := time.Now().Add(2 * time.Second)
	want := "sb-new-1\nsb-new-2\nsb-new-3\nsb-new-4\nactive-top\nactive-bottom"
	for time.Now().Before(deadline) {
		if strings.TrimSpace(term.Text()) == want {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := strings.TrimSpace(term.Text()); got != want {
		t.Fatalf("resync scrollback/screen mismatch (stale or duplicated scrollback):\ngot:\n%s\nwant:\n%s", got, want)
	}

	sender.mu.Lock()
	pauses := append([]bool(nil), sender.pauses...)
	sender.mu.Unlock()
	if len(pauses) == 0 || pauses[len(pauses)-1] != false {
		t.Fatalf("expected OpSnapshotStart buffer reset to release stale client backpressure (SendSetOutputPaused(false)), got %v", fmt.Sprintf("%v", pauses))
	}
}
