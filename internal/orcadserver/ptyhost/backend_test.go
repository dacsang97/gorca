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
	if runtime.GOOS != "windows" && !strings.Contains(got, "GOT:hello") {
		t.Fatalf("missing stdin echo response, got %q", got)
	}
}
