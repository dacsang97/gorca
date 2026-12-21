//go:build !windows

package ptyhost

import (
	"encoding/json"
	"io"
	"os"
	"testing"
)

func TestWorkerDropsLateMouseMotionAfterTUIExit(t *testing.T) {
	r, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer out.Close()
	backend := NewNativePTYBackend(nil, nil)
	backend.sessions[1] = &nativePTYSession{ptmx: out}
	vt := newVTState(80, 24, "")
	w := &daemonWorker{bridge: backend, sessionsByHandle: map[string]*workerSession{"term": {ptyID: 1, vt: vt}}}
	write := func(data string) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"sessionId": "term", "data": data})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.handleControl(t.Context(), "write", payload); err != nil {
			t.Fatal(err)
		}
	}
	const enter = "\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1015h\x1b[?1006h"
	const leave = "\x1b[?1006l\x1b[?1015l\x1b[?1003l\x1b[?1002l\x1b[?1000l\x1b[?1049l"
	const motion = "\x1b[<51;47;7M"
	const paste = "\x1b[200~" + motion + "\x1b[201~"
	vt.Feed([]byte(enter))
	write(motion)
	write("\x03")
	vt.Feed([]byte(leave))
	write(motion)
	write("\x1b[<35;46;6M" + motion)
	write(paste)
	write("echo ok\r")
	vt.Feed([]byte(enter))
	write(motion)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := motion + "\x03" + paste + "echo ok\r" + motion; string(got) != want {
		t.Fatalf("PTY input = %q, want %q", got, want)
	}
}
