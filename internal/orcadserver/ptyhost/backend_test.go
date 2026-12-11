package ptyhost

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNativePTYBackendSpawnWriteResizeInspectExit(t *testing.T) {
	var (
		mu   sync.Mutex
		out  bytes.Buffer
		exCh = make(chan BridgeEvent, 1)
	)
	b := NewNativePTYBackend(
		func(_ uint32, _ int32, chunk []byte) {
			mu.Lock()
			out.Write(chunk)
			mu.Unlock()
		},
		func(evt BridgeEvent) {
			if evt.Event == "exit" {
				select {
				case exCh <- evt:
				default:
				}
			}
		},
	)
	defer b.Shutdown(context.Background())

	file, args := "/bin/sh", []string{"-c", "echo GORCA_NATIVE_PTY_OK; read line; echo GOT:$line"}
	if runtime.GOOS == "windows" {
		file, args = "cmd.exe", []string{"/c", "echo GORCA_NATIVE_PTY_OK"}
	}
	resp, err := b.Spawn(context.Background(), BridgeSpawnRequest{
		PtyID: 1,
		File:  file,
		Args:  args,
		Cols:  80,
		Rows:  24,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if resp.PID == 0 {
		t.Fatal("expected non-zero PID")
	}

	if err := b.Resize(context.Background(), 1, 100, 30); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}
	insp, err := b.Inspect(context.Background(), 1)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if !insp.Alive || insp.PID == nil || *insp.PID != resp.PID {
		t.Fatalf("unexpected inspect response: %+v", insp)
	}

	if runtime.GOOS != "windows" {
		if err := b.WriteFenced(1, int32(resp.PID)+1, []byte("stale reply\n")); err != nil {
			t.Fatalf("Fenced write failed: %v", err)
		}
		if err := b.Write(1, []byte("hello\n")); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
	}

	select {
	case evt := <-exCh:
		if evt.PtyID != 1 || evt.ExitCode != 0 {
			t.Fatalf("unexpected exit event: %+v", evt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for native PTY exit event")
	}

	mu.Lock()
	got := out.String()
	mu.Unlock()
	if !strings.Contains(got, "GORCA_NATIVE_PTY_OK") {
		t.Fatalf("missing expected PTY output, got %q", got)
	}
	if runtime.GOOS != "windows" && (!strings.Contains(got, "GOT:hello") || strings.Contains(got, "stale reply")) {
		t.Fatalf("missing stdin echo response, got %q", got)
	}
}

func TestPTYWorkerAnswersCursorQueriesBeforeViewerFanout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell and stty")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	sess := &workerSession{ptyID: 1, sessionID: "term-cursor-report", vt: newVTState(80, 24, ""), alive: true}
	viewA := &streamSubscriber{ch: make(chan []byte, 32), framing: binaryFraming}
	viewB := &streamSubscriber{ch: make(chan []byte, 32), framing: binaryFramingV2}
	w := &daemonWorker{
		sessionsByPtyID:  map[uint32]*workerSession{sess.ptyID: sess},
		sessionsByHandle: map[string]*workerSession{sess.sessionID: sess},
		streams:          map[*streamSubscriber]struct{}{viewA: {}, viewB: {}},
	}
	w.bridge = NewNativePTYBackend(w.onPtyData, w.onPtyEvent)
	defer w.bridge.Shutdown(context.Background())
	const script = `
saved=$(stty -g) || exit 1
stty -echo -icanon min 1 time 0 || exit 2
printf 'PROBE_START\033[2;4H\033[6'
[ "$(dd bs=1 count=1 2>/dev/null)" = g ] || exit 3
stty min 0 time 2
printf 'n\033[3;5H\033[6n'
got=$(dd bs=1 count=12 2>/dev/null)
stty "$saved"
[ "$got" = "$(printf '\033[2;4R\033[3;5R')" ] || { printf '\nCPR_MISSING\n'; exit 4; }
printf '\nSHELL_READY\n'
IFS= read -r next
[ "$next" = 'next command' ] || exit 5
printf '\nSHELL_INPUT_OK\n'
`
	if _, err := w.bridge.Spawn(ctx, BridgeSpawnRequest{PtyID: sess.ptyID, File: "/bin/sh", Args: []string{"-c", script}, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	var live bytes.Buffer
	readUntil := func(sub *streamSubscriber, out *bytes.Buffer, marker string) {
		t.Helper()
		for !strings.Contains(out.String(), marker) {
			select {
			case raw := <-sub.ch:
				frame, err := readBinaryFrame(bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				if frame.Event.Event == "exit" {
					t.Fatalf("PTY exited before %q: %q", marker, out.String())
				}
				out.Write(frame.Data)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %q: %q", marker, out.String())
			}
		}
	}
	readUntil(viewA, &live, "PROBE_START")
	if err := w.bridge.Write(sess.ptyID, []byte("g")); err != nil {
		t.Fatal(err)
	}
	readUntil(viewA, &live, "SHELL_READY")
	if err := w.bridge.Write(sess.ptyID, []byte("next command\n")); err != nil {
		t.Fatal(err)
	}
	readUntil(viewA, &live, "SHELL_INPUT_OK")
	var other bytes.Buffer
	readUntil(viewB, &other, "SHELL_INPUT_OK")
	for _, output := range []string{live.String(), other.String(), sess.vt.snapshot(10, true).ScrollbackANSI} {
		if strings.Contains(output, "\x1b[6n") || strings.Contains(output, "^[[2;4R") || strings.Contains(output, "^[[3;5R") {
			t.Fatalf("query or echoed reply escaped into viewer output: %q", output)
		}
	}
}
