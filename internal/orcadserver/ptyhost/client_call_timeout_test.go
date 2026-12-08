package ptyhost

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// A PTY worker that stops reading its control socket must not block a call
// made on a context without a deadline forever.
func TestCallWithoutDeadlineTimesOutWhenWorkerStopsReading(t *testing.T) {
	prev := defaultCallTimeout
	defaultCallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { defaultCallTimeout = prev })

	local, peer := net.Pipe() // synchronous: a write blocks until the peer reads
	t.Cleanup(func() { _ = local.Close(); _ = peer.Close() })
	c := &Client{control: local, reader: bufio.NewScanner(local), done: make(chan struct{})}

	errc := make(chan error, 1)
	go func() { errc <- c.Call(context.Background(), "createOrAttach", map[string]string{"cwd": "/"}, nil) }()
	select {
	case err := <-errc:
		if err == nil || !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Call error = %v, want a deadline error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call blocked past its default timeout while the worker was not reading")
	}
}
