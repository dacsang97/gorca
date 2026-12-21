package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestMultiplexMultiDesktopViewportOwnershipAndFitOverride(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	mux := &multiplex{
		server:    &runtimeServer{id: "test-rt"},
		streams:   make(map[*paired.Connection]map[uint32]*terminalStream),
		muxReqIDs: make(map[*paired.Connection]string),
	}

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()

	type peer struct {
		name   string
		client *orcarpc.WSClient
		conn   *paired.Connection
		stream *terminalStream
		events chan orcarpc.MultiplexStreamEvent
	}
	var (
		mu    sync.Mutex
		peers []*peer
	)
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, func(ctx context.Context, c *paired.Connection, msg paired.Message) error {
		if msg.Kind == paired.MessageText {
			var req localrpc.Request
			if json.Unmarshal(msg.Payload, &req) == nil && req.Method == "terminal.multiplex" {
				mu.Lock()
				for _, p := range peers {
					if p.conn == nil {
						p.conn = c
						mux.mu.Lock()
						mux.streams[c] = map[uint32]*terminalStream{p.stream.id: p.stream}
						mux.muxReqIDs[c] = req.ID
						mux.mu.Unlock()
						break
					}
				}
				mu.Unlock()
				b, _ := json.Marshal(orcarpc.Response{
					ID:        req.ID,
					OK:        true,
					Streaming: true,
					Result:    json.RawMessage(`{"type":"ready"}`),
					Meta:      &orcarpc.EnvelopeMeta{RuntimeID: mux.server.id},
				})
				return c.SendText(ctx, b)
			}
		}
		return nil
	}))
	defer listener.Close()

	makePeer := func(name string, streamID uint32) *peer {
		p := &peer{
			name:   name,
			stream: &terminalStream{id: streamID, handle: "term_win", lastCols: 90, lastRows: 28},
			events: make(chan orcarpc.MultiplexStreamEvent, 16),
		}
		mu.Lock()
		peers = append(peers, p)
		mu.Unlock()
		cl := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint:         "ws" + strings.TrimPrefix(listener.URL, "http"),
			DeviceToken:      token,
			PinnedDesktopPub: key.PublicKey().Bytes(),
			DisableReconnect: true,
		})
		t.Cleanup(func() { _ = cl.Close() })
		if err := cl.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		rawEvents, err := cl.Subscribe(ctx, "terminal.multiplex", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{})
		go func() {
			signaled := false
			for raw := range rawEvents {
				var ev orcarpc.MultiplexStreamEvent
				if json.Unmarshal(raw, &ev) != nil {
					continue
				}
				if ev.Type == "ready" && !signaled {
					signaled = true
					close(ready)
					continue
				}
				if ev.Type == "fit-override-changed" {
					p.events <- ev
				}
			}
		}()
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Fatalf("peer %s did not receive multiplex ready", name)
		}
		p.client = cl
		return p
	}

	waitFit := func(p *peer, wantMode string, wantCols, wantRows int) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-p.events:
				if ev.Mode == wantMode && (wantCols == 0 || (ev.Cols == wantCols && ev.Rows == wantRows)) {
					return
				}
			case <-deadline:
				t.Fatalf("peer %s timed out waiting for mode=%q %dx%d", p.name, wantMode, wantCols, wantRows)
			}
		}
	}

	localA := makePeer("local", 1)
	remoteB := makePeer("remote", 2)

	// Local A owns the viewport at 90x28.
	mux.setDesktopOwner("term_win", desktopViewportOwner{conn: localA.conn, streamID: localA.stream.id, cols: 90, rows: 28})

	// When Remote B subscribes, it must see remote-desktop-fit at 90x28.
	mux.emitInitialMobileStateToStream(ctx, remoteB.conn, remoteB.stream, 90, 28)
	waitFit(remoteB, "remote-desktop-fit", 90, 28)

	// When Remote B claims at 160x45, Remote B gets desktop-fit and Local A gets remote-desktop-fit.
	mux.setDesktopOwner("term_win", desktopViewportOwner{conn: remoteB.conn, streamID: remoteB.stream.id, cols: 160, rows: 45})
	mux.broadcastMobileStateToDesktop(ctx, "term_win", mobileFitEntry{Held: false, Cols: 160, Rows: 45}, "desktop")
	waitFit(remoteB, "desktop-fit", 160, 45)
	waitFit(localA, "remote-desktop-fit", 160, 45)

	// When Remote B disconnects/releases ownership, Local A returns to desktop-fit.
	mux.releaseDesktopOwner(ctx, "term_win", remoteB.conn, remoteB.stream.id)
	waitFit(localA, "desktop-fit", 0, 0)

	// Block one desktop's delivery lane. The live-input path and the
	// other desktop must both make progress before that lane drains.
	release := make(chan struct{})
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	started := make(chan struct{})
	localA.stream.desktopState.enqueue(func() { close(started); <-release })
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mux.markMobileActor(ctx, "term_win", "phone", 72, 30)
	waitFit(remoteB, "mobile-fit", 72, 30)
	unblock.Do(func() { close(release) })
	waitFit(localA, "mobile-fit", 72, 30)
}

func TestStalledDesktopDoesNotDelayMobileInput(t *testing.T) {
	var d desktopStateDelivery
	started, release := make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	go d.enqueue(func() { close(started); <-release })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("desktop writer did not start")
	}
	delivered := make(chan int, 100)
	returned := make(chan struct{})
	go func() {
		for i := 1; i <= 100; i++ {
			d.enqueue(func() { delivered <- i })
		}
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("waiting on a desktop write blocked mobile input")
	}
	unblock.Do(func() { close(release) })
	select {
	case n := <-delivered:
		if n != 100 {
			t.Fatalf("sent obsolete viewport %d", n)
		}
	case <-time.After(time.Second):
		t.Fatal("latest viewport was lost")
	}
}
