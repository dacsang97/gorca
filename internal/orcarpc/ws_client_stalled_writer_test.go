package orcarpc

import (
	"context"
	"testing"
	"time"
)

// A request queued for a writer that has stopped must not block its caller:
// the caller's context, and the end of the connection, both release it.
func TestWSCallReturnsWhenQueuedRequestIsNeverWritten(t *testing.T) {
	newStalled := func(t *testing.T) *WSClient {
		c := NewWSClient(WSClientConfig{})
		connCtx, connCancel := context.WithCancel(c.ctx)
		t.Cleanup(connCancel)
		c.mu.Lock()
		c.connected = true
		c.writeCh = make(chan wsWriteItem, 4) // nothing drains it: the writer has stopped
		c.writeDone = connCtx.Done()
		c.mu.Unlock()
		return c
	}

	t.Run("caller deadline", func(t *testing.T) {
		c := newStalled(t)
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- c.Call(ctx, "worktree.ps", map[string]any{}, nil) }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("a request that was never written reported success")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Call ignored its context while the request waited to be written")
		}
	})

	t.Run("connection closed", func(t *testing.T) {
		c := newStalled(t)
		done := make(chan error, 1)
		go func() { done <- c.Call(context.Background(), "repo.list", map[string]any{}, nil) }()
		time.Sleep(50 * time.Millisecond)
		_ = c.Close()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("a request that was never written reported success")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Call stayed blocked after its connection closed")
		}
	})
}
