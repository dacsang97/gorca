package terminalpane

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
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

func TestPairedTerminalFocusResizeAndTakeover(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	p := &pairedViewportPeer{frames: make(chan string, 16)}
	var term *terminal.Terminal
	var services ui.Services
	conn := NewOrcadTermConn(p, 1, func(cols, rows int) {
		term.Resize(cols, rows)
		services.Invalidate()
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
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, Payload: []byte(`{"cols":30,"rows":10}`)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd})
	tt := ui.NewTester(func(c *ui.Context) {
		services = c.Services()
		Render(c, sess, theme.Dark)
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
	waitFrame("passive ")
	tt.SetSize(440, 300)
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
	tt.SetSize(620, 400)
	resized := waitFrame("claim ")
	var cols, rows int
	if _, err := fmt.Sscanf(resized, "claim %dx%d", &cols, &rows); err != nil || cols <= 30 || rows <= 10 {
		t.Fatalf("bad resize: %q (%v)", resized, err)
	}
	conn.HandleFrame(orcarpc.TerminalStreamFrame{
		Opcode: orcarpc.OpResized, Payload: fmt.Appendf(nil, `{"cols":%d,"rows":%d}`, cols, rows),
	})
	if c, r := term.Size(); c != cols || r != rows {
		t.Fatalf("confirmed resize did not reach the emulator: %dx%d, want %dx%d", c, r, cols, rows)
	}
}
