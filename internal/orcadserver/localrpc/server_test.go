package localrpc

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestTailnetBridgeClosesStalledPeer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		cancel  bool
	}{
		{name: "client disconnect", timeout: 100 * time.Millisecond},
		{name: "runtime shutdown", timeout: 30 * time.Second, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, local := net.Pipe()
			remote, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				bridge(ctx, local, remote, tc.timeout)
			}()
			_ = client.SetWriteDeadline(time.Now().Add(time.Second))
			// The bridge takes this data, but the peer never reads or writes.
			if _, err := client.Write([]byte("pending data")); err != nil {
				t.Fatal(err)
			}
			if tc.cancel {
				cancel()
			} else {
				_ = client.Close()
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("stalled peer prevented tunnel cleanup")
			}
		})
	}
}
