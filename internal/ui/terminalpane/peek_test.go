package terminalpane

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

func TestOrcadTermConnReadOnlyBlocksMutationAndTracksOwnerResize(t *testing.T) {
	sender := &fakeMuxSender{}
	var (
		mu      sync.Mutex
		resizes [][2]int
	)
	conn := NewOrcadTermConn(sender, 7, func(cols, rows int) {
		mu.Lock()
		resizes = append(resizes, [2]int{cols, rows})
		mu.Unlock()
	}, nil)
	conn.readOnly = true
	conn.remoteViewport = true
	conn.viewportReady = true

	// Writes are silently absorbed without forwarding input or claiming viewport.
	if n, err := conn.Write([]byte("ls -la\r")); err != nil || n != 7 {
		t.Fatalf("read-only Write = (%d, %v), want (7, nil)", n, err)
	}
	// Resize, visibility, activity, and explicit claims never send wire mutations.
	if err := conn.Resize(120, 40); err != nil {
		t.Fatalf("read-only Resize error: %v", err)
	}
	conn.setVisibility(false, true)
	conn.noteDesktopActivity()
	conn.setDesktopActive(true, true)
	if err := conn.claimDesktopViewport(false); err != nil {
		t.Fatalf("read-only claimDesktopViewport error: %v", err)
	}
	// Host events must not trigger remote viewport sync or local refit.
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", Mode: "desktop-fit"})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed"})

	sender.mu.Lock()
	inputs := len(sender.inputs)
	sentResizes := len(sender.resizes)
	claims := len(sender.claims)
	pauses := len(sender.pauses)
	sender.mu.Unlock()
	if inputs != 0 || sentResizes != 0 || claims != 0 || pauses != 0 {
		t.Fatalf("read-only conn emitted mutations: inputs=%d resizes=%d claims=%d pauses=%d",
			inputs, sentResizes, claims, pauses)
	}

	// Owner pane resizes still flow through to keep the peek grid aligned.
	payload, _ := json.Marshal(orcarpc.ResizedPayload{Cols: 132, Rows: 44})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpResized, StreamID: 7, Payload: payload})
	buf := make([]byte, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Trigger pending resize flush by closing after checking buffer? Use appendOutput.
		conn.appendOutput([]byte("x"))
		_, _ = conn.Read(buf)
	}()
	<-done

	mu.Lock()
	gotResizes := append([][2]int(nil), resizes...)
	mu.Unlock()
	if len(gotResizes) != 1 || gotResizes[0] != [2]int{132, 44} {
		t.Fatalf("expected owner resize [132 44], got %v", gotResizes)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	sender.mu.Lock()
	unsub := sender.unsubscribed
	sender.mu.Unlock()
	if !unsub {
		t.Fatal("Close did not unsubscribe read-only stream")
	}
}

func TestHandleReadOnlyPeekKey(t *testing.T) {
	dismissed := 0
	onDismiss := func() { dismissed++ }
	sess := &PaneSession{ReadOnly: true}

	// Copy / select-all / find pass through to the terminal view.
	for _, key := range []ui.Key{ui.KeyC, ui.KeyA, ui.KeyF, ui.KeyG} {
		if handleReadOnlyPeekKey(sess, ui.Cmd, key, onDismiss) {
			t.Fatalf("Cmd+%v should pass through in read-only peek", key)
		}
	}
	// Regular typing is swallowed without dismissing.
	if !handleReadOnlyPeekKey(sess, 0, ui.KeyA, onDismiss) {
		t.Fatal("plain key should be consumed in read-only peek")
	}
	if dismissed != 0 {
		t.Fatalf("dismissed=%d after plain key, want 0", dismissed)
	}
	// Escape dismisses when search is closed.
	if !handleReadOnlyPeekKey(sess, 0, ui.KeyEscape, onDismiss) {
		t.Fatal("Escape should be consumed")
	}
	if dismissed != 1 {
		t.Fatalf("dismissed=%d after Escape, want 1", dismissed)
	}
}
