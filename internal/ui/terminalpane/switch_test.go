package terminalpane

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type stalledWriter struct {
	fakeMuxSender
	unblocked chan struct{}
}

func (w *stalledWriter) Unsubscribe(uint32) error {
	<-w.unblocked
	return io.ErrClosedPipe
}

func TestDesktopExitReleasesReadersWithStalledWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := &stalledWriter{unblocked: make(chan struct{})}
		defer close(writer.unblocked)
		m := NewManager(new(orcarpc.Client), ManagerCallbacks{})
		readers := make(chan error, 2)
		attach := func(handle string) {
			conn := NewOrcadTermConn(writer, 1, nil, nil)
			m.sessions[handle] = &PaneSession{Handle: handle, Conn: conn}
			go func() {
				_, err := conn.Read(make([]byte, 1))
				readers <- err
			}()
		}
		attach("parked")
		m.SwitchClient(new(orcarpc.Client))
		attach("active")
		synctest.Wait()

		done := make(chan struct{})
		go func() {
			m.CloseAll()
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("desktop quit waited for the socket writer")
		}
		for range 2 {
			select {
			case err := <-readers:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("terminal read after quit: %v", err)
				}
			default:
				t.Fatal("terminal reader still blocked after quit")
			}
		}
	})
}

func TestMachineSwitchResumesOnlyOriginalTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := new(orcarpc.Client), new(orcarpc.Client)
		m := NewManager(a, ManagerCallbacks{})
		defer m.CloseAll()
		const handle = "same-handle"
		visible := map[string]bool{handle: true}
		peerA, peerB := new(fakeMuxSender), new(fakeMuxSender)
		first := &PaneSession{Handle: handle, Conn: NewOrcadTermConn(peerA, 1, nil, nil)}
		m.sessions[handle] = first
		m.SetVisibleHandles(visible)
		m.SwitchClient(b)
		synctest.Wait()
		if m.Get(handle) != nil || !slices.Equal(peerA.pauses, []bool{true}) || peerA.unsubscribed {
			t.Fatalf("outgoing session not parked separately: %+v", peerA)
		}

		second := &PaneSession{Handle: handle, Conn: NewOrcadTermConn(peerB, 1, nil, nil)}
		m.sessions[handle] = second
		m.SetVisibleHandles(visible)
		m.SwitchClient(a)
		m.SetVisibleHandles(visible)
		synctest.Wait()
		if m.Get(handle) != first || !slices.Equal(peerA.pauses, []bool{true, false}) || peerA.snapshots != 0 {
			t.Fatalf("warm return reloaded the pane: %+v", peerA)
		}
		m.ForgetClient(a)
		m.ForgetClient(b)
		if peerA.unsubscribed || !peerB.unsubscribed {
			t.Fatal("expiry must only unsubscribe an inactive transport")
		}
		m.SwitchClient(b)
		if m.Get(handle) != nil {
			t.Fatal("expired transport reused")
		}
		m.DetachAll()
		if !peerA.unsubscribed {
			t.Fatal("parked pane leaked after detach")
		}
	})
}

func TestMachineSwitchSharesPaneBudget(t *testing.T) {
	a, b := new(orcarpc.Client), new(orcarpc.Client)
	m := NewManager(a, ManagerCallbacks{})
	defer m.CloseAll()
	for i := range maxAttachedTerminals {
		h := fmt.Sprint(i)
		pane := &PaneSession{Handle: h, Conn: NewOrcadTermConn(nil, 1, nil, nil)}
		pane.lastUsedNano.Store(int64(i))
		m.sessions[h] = pane
	}
	m.SwitchClient(b)
	current := &PaneSession{Handle: "0", Conn: NewOrcadTermConn(nil, 1, nil, nil)}
	m.sessions["0"] = current
	m.SetVisibleHandles(map[string]bool{"0": true})
	if m.Get("0") != current {
		t.Fatal("visible pane evicted instead of parked namesake")
	}
	m.SwitchClient(a)
	if m.Get("0") != nil || m.Get("1") == nil {
		t.Fatal("least recently used parked pane not evicted")
	}
}

func TestWarmTerminalSwitchWhileAgentWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil, ManagerCallbacks{})
		defer m.CloseAll()
		peer := new(fakeMuxSender)
		conn := NewOrcadTermConn(peer, 1, nil, nil)
		conn.EnableOutputClock(m.clockWake)
		m.sessions["A"] = &PaneSession{Handle: "A", Conn: conn}
		m.ensureOutputClockLocked()
		show := func(handle string) { m.SetVisibleHandles(map[string]bool{handle: true}) }
		show("A")
		time.Sleep(time.Minute) // an established session, not a fresh attach
		show("B")
		read := make(chan string, 1)
		go func() {
			var buf [64]byte
			n, _ := conn.Read(buf[:])
			read <- string(buf[:n])
		}()
		conn.appendStreamOutput([]byte("agent update"))
		time.Sleep(hiddenPauseGrace / 2)
		synctest.Wait()
		select {
		case got := <-read:
			if got != "agent update" {
				t.Fatalf("hidden drained output = %q", got)
			}
		default:
			t.Fatal("hidden output was left for a reveal-time parse burst")
		}
		if len(peer.pauses) != 0 {
			t.Fatal("a brief switch paused its stream")
		}

		// Echo-class output is urgent when visible, but while hidden it must
		// still wake the same clock rather than wait for the reveal.
		conn.lastInteractionNano.Store(time.Now().UnixNano())
		echoRead := make(chan string, 1)
		go func() {
			var buf [64]byte
			n, _ := conn.Read(buf[:])
			echoRead <- string(buf[:n])
		}()
		conn.appendStreamOutput([]byte("echo"))
		synctest.Wait()
		select {
		case got := <-echoRead:
			if got != "echo" {
				t.Fatalf("hidden drained echo = %q", got)
			}
		default:
			t.Fatal("hidden echo output was left for a reveal-time parse burst")
		}
		show("A")
		synctest.Wait()
		time.Sleep(hiddenPauseGrace)
		synctest.Wait()
		if len(peer.pauses) != 0 {
			t.Fatalf("quick return sent pause frames: %v", peer.pauses)
		}
		show("B")
		time.Sleep(hiddenPauseGrace)
		synctest.Wait()
		show("A")
		synctest.Wait()
		m.SetWindowVisible(false)
		synctest.Wait()
		m.SetWindowVisible(true)
		synctest.Wait()
		if !slices.Equal(peer.pauses, []bool{true, false, true, false}) {
			t.Fatalf("long switch and minimize/restore sent %v", peer.pauses)
		}
	})
}

func TestPairedSwitchRestoresOnlyDroppedOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := new(fakeMuxSender)
		conn := NewOrcadTermConn(peer, 1, nil, nil)
		defer conn.Close()
		conn.remoteViewport = true
		notice := orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpPausedOutputDropped}
		for i, when := range []string{"idle", "hidden", "late"} {
			conn.setVisibility(false, true)
			time.Sleep(hiddenPauseGrace)
			synctest.Wait()
			if when == "hidden" {
				conn.HandleFrame(notice)
			}
			if peer.snapshots != max(0, i-1) {
				t.Fatalf("requested restore while hidden: %d", peer.snapshots)
			}
			conn.setVisibility(true, true)
			synctest.Wait()
			if when == "late" {
				conn.HandleFrame(notice)
			}
			if peer.snapshots != i {
				t.Fatalf("%s reveal: got %d total restores, want %d", when, peer.snapshots, i)
			}
		}
	})
}

func TestReplacementSnapshotDoesNotExposePartialFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		grid := 0
		conn := NewOrcadTermConn(nil, 1, func(cols, rows int) { grid = cols }, nil)
		defer conn.Close()
		var writes [][]byte
		conn.feedSnapshot = func(p []byte) { writes = append(writes, bytes.Clone(p)) }
		go func() {
			var buf [64 << 10]byte
			for {
				n, err := conn.Read(buf[:])
				if err != nil {
					return
				}
				conn.feedSnapshot(buf[:n])
			}
		}()
		send := func(op orcarpc.TerminalStreamOpcode, data string) {
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: op, Payload: []byte(data)})
			synctest.Wait()
		}
		send(orcarpc.OpSnapshotStart, `{"cols":80,"rows":24}`)
		send(orcarpc.OpSnapshotChunk, "previous screen")
		if grid != 80 || len(writes) != 0 {
			t.Fatal("initial grid should be sized immediately without painting incomplete content")
		}
		send(orcarpc.OpSnapshotEnd, "")
		send(orcarpc.OpSnapshotStart, `{"cols":100,"rows":24,"unavailable":"no-serializable-buffer"}`)
		send(orcarpc.OpSnapshotEnd, "")
		send(orcarpc.OpSnapshotStart, `{"cols":100,"rows":24}`)
		send(orcarpc.OpSnapshotChunk, string(bytes.Repeat([]byte("x"), 64<<10)))
		send(orcarpc.OpSnapshotChunk, "complete screen")
		if grid != 80 || len(writes) != 1 || string(writes[0]) != "previous screen" {
			t.Fatalf("reset, resize or partial screen leaked before snapshot end: grid=%d writes=%d", grid, len(writes))
		}
		send(orcarpc.OpSnapshotEnd, "")
		send(orcarpc.OpOutput, " live")
		if grid != 100 || len(writes) != 3 || string(writes[2]) != " live" {
			t.Fatalf("replacement and live update out of order: grid=%d writes=%d", grid, len(writes))
		}
		replacement := writes[1]
		want := append(bytes.Clone(snapshotResetPrefix), bytes.Repeat([]byte("x"), 64<<10)...)
		want = append(want, "complete screen"...)
		if !bytes.Equal(replacement, want) {
			t.Fatalf("held replacement bytes mismatch: got %d want %d", len(replacement), len(want))
		}
	})
}

func terminalSwitchView(t testing.TB) (*ui.Tester, func() *PaneSession) {
	t.Helper()
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	makePane := func(prompt string) *PaneSession {
		conn := NewOrcadTermConn(nil, 1, nil, nil)
		conn.remoteViewport = true
		term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = term.Close() })
		term.Feed([]byte("\x1b[?25l" + prompt))
		return &PaneSession{Term: term, Conn: conn}
	}
	a, b := makePane("agent A: running"), makePane("agent B: idle")
	current := ui.NewSignal(a)
	tt := ui.NewTester(func() {
		Render(ViewProps{Session: current.Get, Palette: theme.Colors, WantsFocus: rx.Const(true)})
	}, 400, 220)
	tt.SetWindowActive(true)
	settle(tt)
	return tt, func() *PaneSession {
		old := current.Peek()
		if old == a {
			current.Set(b)
		} else {
			current.Set(a)
		}
		tt.Frame()
		return old
	}
}

func TestTerminalSwitchRestoresPixelsAndViewportFocus(t *testing.T) {
	tt, switchPane := terminalSwitchView(t)
	first := bytes.Clone(tt.Image().Pix)
	for i := range 2 {
		old := switchPane()
		tt.Frame()
		if bytes.Equal(first, tt.Image().Pix) != (i == 1) {
			t.Fatal("switch did not paint the selected terminal's retained screen")
		}
		old.Conn.mu.Lock()
		stale := old.Conn.desktopWindowActive
		old.Conn.mu.Unlock()
		if stale || !tt.Focused("Terminal") {
			t.Fatalf("viewport focus after switch: hidden=%v focused=%v", stale, tt.Focused("Terminal"))
		}
	}
}

func BenchmarkWarmTerminalSwitch(b *testing.B) {
	_, switchPane := terminalSwitchView(b)
	switchPane()
	switchPane()
	b.ReportAllocs()
	for b.Loop() {
		switchPane()
	}
}
