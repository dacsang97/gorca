package terminalpane

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pairedViewportPeer struct {
	fakeMuxSender
	frames chan string
}

func (p *pairedViewportPeer) SendClaimViewport(_ uint32, cols, rows int) error {
	p.frames <- fmt.Sprintf("claim %dx%d", cols, rows)
	return nil
}

func (p *pairedViewportPeer) SendResize(_ uint32, cols, rows int) error {
	p.frames <- fmt.Sprintf("passive %dx%d", cols, rows)
	return nil
}

func (p *pairedViewportPeer) SendInput(_ uint32, _ uint64, text []byte) error {
	p.frames <- "input " + string(text)
	return nil
}

func TestPairedReconnectDoesNotTakePhoneViewport(t *testing.T) {
	peer := &pairedViewportPeer{frames: make(chan string, 4)}
	conn := NewOrcadTermConn(peer, 1, nil, nil)
	conn.remoteViewport = true
	defer conn.Close()
	conn.setDesktopActive(true, true)
	_ = conn.Resize(100, 32)
	snapshot := func() {
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":80,"rows":24,"displayMode":"auto"}`)})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
	}
	fit := func(mode string) {
		conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: mode})
	}
	driver := func(kind string) {
		conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", Driver: &orcarpc.MultiplexDriverInfo{Kind: kind}})
	}
	snapshot()
	fit("desktop-fit")
	driver("idle")
	select {
	case frame := <-peer.frames:
		if frame != "claim 100x32" {
			t.Fatalf("initial desktop claim = %q", frame)
		}
	default:
		t.Fatal("no claim once desktop ownership is known")
	}
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: orcarpc.MultiplexResubscribing})
	snapshot()
	fit("mobile-fit")
	driver("mobile")
	_ = conn.Resize(110, 34)
	select {
	case frame := <-peer.frames:
		t.Fatalf("reconnecting desktop sent %q while the phone owned the PTY", frame)
	default:
	}
}

func TestPairedTerminalFocusResizeAndTakeover(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	p := &pairedViewportPeer{frames: make(chan string, 16)}
	var term *terminal.Terminal
	applied := make(chan struct{}, 1)
	conn := NewOrcadTermConn(p, 1, func(cols, rows int) {
		term.Resize(cols, rows)
		applied <- struct{}{}
	}, nil)
	conn.remoteViewport = true
	defer conn.Close()
	var err error
	term, err = terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Font: terminalFont(14)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess := &PaneSession{Conn: conn, Term: term, onRestore: func() {
		if err := conn.claimDesktopViewport(false); err != nil {
			t.Error(err)
		}
	}}
	// Start from a passive stream before the first paint. Draining that
	// paint's measurement keeps it from being mistaken for the larger window.
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: "remote-desktop-fit"})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", Driver: &orcarpc.MultiplexDriverInfo{Kind: "idle"}})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":30,"rows":10}`)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
	waitViewportResize(t, applied)
	tt := ui.NewTester(func() {
		showSession(sess)
	}, 400, 260)
	waitFrame := func(prefix string) string {
		t.Helper()
		select {
		case frame := <-p.frames:
			if len(frame) < len(prefix) || frame[:len(prefix)] != prefix {
				t.Fatalf("got %q, want %q", frame, prefix)
			}
			return frame
		case <-time.After(time.Second):
			t.Fatalf("no frame for %q", prefix)
			return ""
		}
	}
	fitMode := func(mode string) {
		conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: mode})
	}
	tt.SetWindowActive(false)
	settle(tt)
	waitFrame("passive ")
	tt.Resize(440, 300)
	settle(tt)
	initial := waitFrame("passive ")
	if c, r := term.Size(); c != 30 || r != 10 {
		t.Fatalf("background resize changed the shared grid to %dx%d", c, r)
	}
	tt.SetWindowActive(true)
	if err := tt.Click("Fit this window"); err != nil {
		t.Fatal(err)
	}
	waitFrame("claim " + initial[len("passive "):])
	fitMode("desktop-fit")
	tt.Frame()
	// Another desktop takes control while this pane stays focused.
	fitMode("remote-desktop-fit")
	tt.Frame()
	tt.Type("a")
	for {
		// Focusing via the overlay can also have queued a claim at the old size.
		if waitFrame("") == "input a" {
			break
		}
	}
	fitMode("desktop-fit")
	tt.Resize(620, 400)
	settle(tt)
	resized := waitFrame("claim ")
	var cols, rows int
	if _, err := fmt.Sscanf(resized, "claim %dx%d", &cols, &rows); err != nil || cols <= 30 || rows <= 10 {
		t.Fatalf("bad resize: %q (%v)", resized, err)
	}
	conn.HandleFrame(orcarpc.TerminalStreamFrame{
		Opcode: orcarpc.OpResized, Payload: fmt.Appendf(nil, `{"cols":%d,"rows":%d}`, cols, rows),
	})
	waitViewportResize(t, applied)
	if c, r := term.Size(); c != cols || r != rows {
		t.Fatalf("confirmed resize did not reach the emulator: %dx%d, want %dx%d", c, r, cols, rows)
	}
}

func TestPairedTerminalRefitsUnfocusedSplitDown(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	peer := &pairedViewportPeer{frames: make(chan string, 4)}
	var term *terminal.Terminal
	applied := make(chan struct{}, 1)
	conn := NewOrcadTermConn(peer, 1, func(cols, rows int) {
		term.Resize(cols, rows)
		applied <- struct{}{}
	}, nil)
	conn.remoteViewport = true
	defer conn.Close()
	var err error
	term, err = terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Font: terminalFont(14)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":40,"rows":15}`)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
	waitViewportResize(t, applied)
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: "desktop-fit"})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", Driver: &orcarpc.MultiplexDriverInfo{Kind: "idle"}})

	sess := &PaneSession{Conn: conn, Term: term}
	split := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("existing").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { showSession(sess) })
			ui.Show(split, func() {
				ui.Box().Key("new-sibling").Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
	}, 640, 480)
	tt.SetWindowActive(true)
	applyHostResize := func() (int, int) {
		t.Helper()
		select {
		case frame := <-peer.frames:
			var cols, rows int
			if _, err := fmt.Sscanf(frame, "passive %dx%d", &cols, &rows); err != nil {
				t.Fatalf("expected unfocused pane resize, got %q", frame)
			}
			conn.HandleFrame(orcarpc.TerminalStreamFrame{
				Opcode: orcarpc.OpResized, Payload: fmt.Appendf(nil, `{"cols":%d,"rows":%d}`, cols, rows),
			})
			waitViewportResize(t, applied)
			return term.Size()
		case <-time.After(time.Second):
			t.Fatal("visible unfocused terminal did not resize")
			return 0, 0
		}
	}
	settle(tt)
	fullCols, fullRows := applyHostResize()

	split.Set(true)
	settle(tt)
	splitCols, splitRows := applyHostResize()
	if splitCols != fullCols || splitRows < fullRows/2-1 || splitRows > fullRows/2+1 {
		t.Fatalf("split-down grid = %dx%d, want full width and half height of %dx%d", splitCols, splitRows, fullCols, fullRows)
	}

	// A background window measures the new layout without resizing the
	// shared PTY. Bringing it back must apply that measurement immediately.
	tt.SetWindowActive(false)
	split.Set(false)
	tt.Frame()
	select {
	case frame := <-peer.frames:
		t.Fatalf("background window resized shared PTY: %q", frame)
	default:
	}
	tt.SetWindowActive(true)
	if cols, rows := applyHostResize(); cols != fullCols || rows != fullRows {
		t.Fatalf("restored grid = %dx%d, want %dx%d without resizing the window", cols, rows, fullCols, fullRows)
	}
}

func TestPairedTerminalShowsFitChipAndClaimsOnTypingWhenGridSmallerEvenUnderDesktopFit(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	p := &pairedViewportPeer{frames: make(chan string, 16)}
	var term *terminal.Terminal
	applied := make(chan struct{}, 1)
	conn := NewOrcadTermConn(p, 1, func(cols, rows int) {
		term.Resize(cols, rows)
		applied <- struct{}{}
	}, nil)
	conn.remoteViewport = true
	defer conn.Close()
	var err error
	term, err = terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Font: terminalFont(14)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess := &PaneSession{Conn: conn, Term: term, onRestore: func() {
		if err := conn.claimDesktopViewport(false); err != nil {
			t.Error(err)
		}
	}}
	// Simulate a host whose PTY is smaller (40x12) while reporting desktop-fit.
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: "desktop-fit"})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", Driver: &orcarpc.MultiplexDriverInfo{Kind: "idle"}})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":40,"rows":12}`)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
	waitViewportResize(t, applied)

	tt := ui.NewTester(func() {
		showSession(sess)
	}, 640, 420)
	tt.SetWindowActive(false)
	// The frame measures desktopCols/desktopRows (>40x12); whether that
	// measurement was also sent depends on window activation timing.
	tt.Frame()
	// The terminal tells Conn its measured grid from a goroutine; the chip
	// reads it, so wait for it before looking for the chip.
	measured := time.After(time.Second)
	for conn.MobileState().DesktopCols == 0 {
		select {
		case <-measured:
			t.Fatal("measured grid did not reach the connection")
		case <-time.After(time.Millisecond):
		}
	}
	for len(p.frames) > 0 {
		<-p.frames
	}
	// Grid differs from PTY (40x12), so "Fit this window" chip must be clickable.
	tt.SetWindowActive(true)
	if err := tt.Click("Fit this window"); err != nil {
		t.Fatalf("Fit this window chip missing when remote grid differs: %v", err)
	}
	// Drain click claim, then keep PTY at 40x12 and verify typing auto-claims too.
	for len(p.frames) > 0 {
		<-p.frames
	}
	tt.Type("x")
	gotClaim := false
	gotInput := false
	deadline := time.After(time.Second)
	for !gotClaim || !gotInput {
		select {
		case frame := <-p.frames:
			if len(frame) >= 6 && frame[:6] == "claim " {
				gotClaim = true
			}
			if frame == "input x" {
				gotInput = true
			}
		case <-deadline:
			t.Fatalf("typing did not auto-claim smaller remote viewport: claim=%v input=%v", gotClaim, gotInput)
		}
	}
}

func waitViewportResize(t *testing.T, applied <-chan struct{}) {
	t.Helper()
	select {
	case <-applied:
	case <-time.After(time.Second):
		t.Fatal("confirmed viewport size did not reach the emulator")
	}
}
