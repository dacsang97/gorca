package orcarpc

import (
	"context"
	"encoding/json"
	"testing"
)

func registerTestStream(c *WSClient, id string, lossless bool) *wsStreamSub {
	ctx, cancel := context.WithCancel(context.Background())
	sub := &wsStreamSub{id: id, events: make(chan json.RawMessage, 256), ctx: ctx, cancel: cancel, lossless: lossless}
	c.mu.Lock()
	c.subs[id] = sub
	c.mu.Unlock()
	return sub
}

// A stream whose frames build on one another must not skip one: a reader
// that fell a full buffer behind gets its channel closed and starts over.
// Other streams keep their channel and lose the frame.
func TestLosslessStreamClosesInsteadOfSkippingAFrame(t *testing.T) {
	c := NewWSClient(WSClientConfig{})
	defer c.cancel()
	for _, lossless := range []bool{true, false} {
		id := "sub-lossy"
		if lossless {
			id = "sub-lossless"
		}
		sub := registerTestStream(c, id, lossless)
		text := `{"id":"` + id + `","ok":true,"streaming":true,"result":{"type":"batch"}}`
		for range cap(sub.events) + 1 {
			c.dispatchText(text)
		}
		got, open := 0, true
		for open {
			select {
			case _, ok := <-sub.events:
				if !ok {
					open = false
					break
				}
				got++
			default:
				// Drained and still open.
				if lossless {
					t.Fatal("a lossless stream stayed open after dropping a frame")
				}
				open = false
			}
		}
		if got != cap(sub.events) {
			t.Fatalf("lossless=%t delivered %d frames, want %d", lossless, got, cap(sub.events))
		}
		c.mu.RLock()
		_, registered := c.subs[id]
		c.mu.RUnlock()
		if registered == lossless {
			t.Fatalf("lossless=%t: stream registered=%t after overflow", lossless, registered)
		}
	}
}

// A stream the host refuses ends with the host's reason, so a chat that no
// longer exists reads as ended and not as a lost connection.
func TestLosslessStreamEndsWithTheHostsReason(t *testing.T) {
	c := NewWSClient(WSClientConfig{})
	defer c.cancel()
	sub := registerTestStream(c, "sub-1", true)
	c.dispatchText(`{"id":"sub-1","ok":false,"error":{"code":"not_found","message":"Agent session not found"}}`)

	var journal ChatJournal
	frames := 0
	for frame := range sub.events {
		frames++
		if !journal.Apply(frame) {
			t.Fatalf("journal refused %s", frame)
		}
	}
	if frames != 1 || !journal.Ended || journal.EndReason != "Agent session not found" {
		t.Fatalf("frames=%d ended=%t reason=%q", frames, journal.Ended, journal.EndReason)
	}
}
