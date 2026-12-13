package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A program redraws as soon as its PTY takes a new size. A viewer switches
// grids at the OpResized boundary in its output, so the redraw must follow
// that boundary. Otherwise the viewer parses it on the old grid, and after a
// window grows, an agent's input row stays blank until the next keystroke.
func TestTerminalResizeBoundaryPrecedesRedraw(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const redraw = "\x1b[40;1Hinput row"
	host := newFakeLivePTYHarness()
	host.onResize = func(string, int, int) []byte { return []byte(redraw) }
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, host)
	mux := &multiplex{server: &runtimeServer{terminal: &terminals{host: ptyClient}}}
	go mux.routeEvents()

	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream := &terminalStream{
		id: 1, handle: "term_resize", lastCols: 80, lastRows: 24,
		pending:    make(chan ptyhost.StreamFrame, 16),
		resyncWake: make(chan struct{}, 1), creditWake: make(chan struct{}, 1),
		creditBytes: initialOutputCreditBytes, cancel: stop,
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	server := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, func(ctx context.Context, c *paired.Connection, msg paired.Message) error {
		if stream.conn == nil {
			stream.conn = c
			mux.mu.Lock()
			mux.streams = map[*paired.Connection]map[uint32]*terminalStream{c: {stream.id: stream}}
			mux.mu.Unlock()
			go mux.publishStream(streamCtx, c, stream)
		}
		return mux.dispatch(ctx, c, msg)
	}))
	defer server.Close()
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(server.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(), DisableReconnect: true,
	})
	defer client.Close()
	frames := make(chan orcarpc.TerminalStreamFrame, 16)
	client.SetBinaryHandler(func(raw []byte) {
		frame, err := orcarpc.DecodeTerminalStreamFrame(raw)
		if err != nil {
			t.Error(err)
			return
		}
		frames <- frame
	})
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	if err := client.SendBinary(orcarpc.EncodeTerminalStreamFrame(orcarpc.TerminalStreamFrame{
		Opcode: orcarpc.OpResize, StreamID: stream.id, Payload: mustJSON(orcarpc.ViewportSize{Cols: 120, Rows: 40}),
	})); err != nil {
		t.Fatal(err)
	}
	for _, want := range []orcarpc.TerminalStreamOpcode{orcarpc.OpResized, orcarpc.OpOutput} {
		select {
		case f := <-frames:
			if f.Opcode != want {
				t.Fatalf("got opcode %d %q, want %d: the redraw reached the viewer before its grid changed", f.Opcode, f.Payload, want)
			}
			if want == orcarpc.OpOutput && string(f.Payload) != redraw {
				t.Fatalf("redraw = %q, want %q", f.Payload, redraw)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for opcode %d", want)
		}
	}
}
