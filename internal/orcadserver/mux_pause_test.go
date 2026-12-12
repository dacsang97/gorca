package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type pausePublisher struct {
	t       *testing.T
	ctx     context.Context
	stream  *terminalStream
	client  *orcarpc.WSClient
	applied chan struct{}
	frames  chan orcarpc.TerminalStreamFrame
	done    <-chan struct{}
}

func newPausePublisher(t *testing.T, stream *terminalStream, snapshots bool) *pausePublisher {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	mux := &multiplex{server: &runtimeServer{terminal: &terminals{}}}
	if snapshots {
		if runtime.GOOS == "windows" {
			t.Skip("PTY protocol fixture uses Unix peer credentials")
		}
		mux.server.terminal.host, _ = newTerminalProtocolFixture(t, ctx, newFakeLivePTYHarness())
	}
	stream.id, stream.handle = 1, "term_pause"
	stream.lastCols, stream.lastRows = 80, 24
	stream.pending = make(chan ptyhost.StreamFrame)
	stream.resyncWake = make(chan struct{}, 1)
	stream.creditWake = make(chan struct{}, 1)
	streamCtx, stop := context.WithCancel(ctx)
	stream.cancel = stop
	t.Cleanup(stop)
	p := &pausePublisher{
		t: t, ctx: ctx, stream: stream, done: streamCtx.Done(),
		applied: make(chan struct{}, 1), frames: make(chan orcarpc.TerminalStreamFrame, 16),
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, func(ctx context.Context, c *paired.Connection, msg paired.Message) error {
		if stream.conn == nil {
			stream.conn = c
			mux.streams = map[*paired.Connection]map[uint32]*terminalStream{c: {stream.id: stream}}
			go mux.publishStream(streamCtx, c, stream)
		}
		if err := mux.dispatch(ctx, c, msg); err != nil {
			return err
		}
		p.applied <- struct{}{}
		return nil
	}))
	t.Cleanup(listener.Close)
	p.client = orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(), DisableReconnect: true,
	})
	t.Cleanup(func() { _ = p.client.Close() })
	p.client.SetBinaryHandler(func(raw []byte) {
		frame, err := orcarpc.DecodeTerminalStreamFrame(raw)
		if err != nil {
			t.Error(err)
			return
		}
		p.frames <- frame
	})
	if err := p.client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	p.pause(true)
	return p
}

func (p *pausePublisher) pause(paused bool) {
	p.t.Helper()
	if !paused {
		// The unbuffered channel guarantees that the publisher handled the
		// preceding hidden frame before we send the resume command.
		p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamEventFrame, Event: ptyhost.StreamEvent{Event: "meta"}})
	}
	p.command(orcarpc.OpSetOutputPaused, mustJSON(map[string]bool{"paused": paused}))
}

func (p *pausePublisher) command(op orcarpc.TerminalStreamOpcode, payload []byte) {
	p.t.Helper()
	if err := p.client.SendBinary(orcarpc.EncodeTerminalStreamFrame(orcarpc.TerminalStreamFrame{
		Opcode: op, StreamID: p.stream.id, Payload: payload,
	})); err != nil {
		p.t.Fatal(err)
	}
	select {
	case <-p.applied:
	case <-p.ctx.Done():
		p.t.Fatalf("command %d not applied", op)
	}
}

func (p *pausePublisher) push(f ptyhost.StreamFrame) {
	p.t.Helper()
	select {
	case p.stream.pending <- f:
	case <-p.ctx.Done():
		p.t.Fatal("publisher stopped draining PTY frames")
	}
}

func (p *pausePublisher) next(op orcarpc.TerminalStreamOpcode) orcarpc.TerminalStreamFrame {
	p.t.Helper()
	select {
	case f := <-p.frames:
		if f.Opcode != op || f.StreamID != p.stream.id {
			p.t.Fatalf("got opcode %d seq %d on stream %d, want opcode %d on %d", f.Opcode, f.Seq, f.StreamID, op, p.stream.id)
		}
		return f
	case <-p.ctx.Done():
		p.t.Fatalf("timed out waiting for opcode %d", op)
		return orcarpc.TerminalStreamFrame{}
	}
}

func TestTerminalOutputPauseOnlyReplaysMissedOutput(t *testing.T) {
	s := &terminalStream{seq: 4}
	p := newPausePublisher(t, s, false)
	p.pause(false) // An idle pane needs neither output nor a snapshot.
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 5, Data: []byte("live")})
	if f := p.next(orcarpc.OpOutput); f.Seq != 5 || string(f.Payload) != "live" {
		t.Fatalf("unexpected idle resume: %+v", f)
	}
	p.pause(true)
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 5, Data: []byte("stale")})
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 6, Data: []byte("\x1b[")})
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 6, Data: []byte("duplicate")})
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Event: ptyhost.StreamEvent{Payload: []byte(`{"seq":7}`)}, Data: []byte("2K")})
	p.pause(false)
	if f := p.next(orcarpc.OpOutput); f.Seq != 7 || string(f.Payload) != "\x1b[2K" {
		t.Fatalf("expected one contiguous delta without waiting for fresh output, got %+v", f)
	}
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 8, Data: []byte("next")})
	if f := p.next(orcarpc.OpOutput); f.Seq != 8 || string(f.Payload) != "next" {
		t.Fatalf("unexpected stream after catchup: %+v", f)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seq != 8 || s.creditBytes != initialOutputCreditBytes-len("\x1b[2Knext") {
		t.Fatalf("seq=%d credit=%d after catchup and live output", s.seq, s.creditBytes)
	}
}

func TestTerminalOutputPauseLargeCatchupAvoidsSnapshot(t *testing.T) {
	s := &terminalStream{seq: 4}
	p := newPausePublisher(t, s, true)
	hiddenUnit := "agent output line with repeated terminal text 0123456789\n"
	payload := strings.Repeat(hiddenUnit, 300*1024/len(hiddenUnit)+1)[:300*1024]
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 5, Data: []byte(payload)})
	p.pause(false)
	if f := p.next(orcarpc.OpOutput); f.Seq != 5 || string(f.Payload) != payload {
		t.Fatalf("large hidden output did not resume byte-exactly: seq=%d payload=%d want=%d", f.Seq, len(f.Payload), len(payload))
	}
}

func TestPausedOutputCompressedBlocksRoundTrip(t *testing.T) {
	var d pausedOutput
	unit := "compressed catchup block line abcdef abcdef abcdef\n"
	dataLen := pausedCatchupBlockBytes*2 + 913
	data := strings.Repeat(unit, dataLen/len(unit)+1)[:dataLen]
	d.append([]byte(data))
	if len(d.blocks) != 2 {
		t.Fatalf("compressed blocks = %d, want 2", len(d.blocks))
	}
	if len(d.blocks[0]) >= pausedCatchupBlockBytes {
		t.Fatalf("repetitive block did not compress: packed=%d raw=%d", len(d.blocks[0]), pausedCatchupBlockBytes)
	}
	got, ok := d.decode()
	if !ok || string(got) != data {
		t.Fatalf("compressed catchup round trip failed: ok=%v len=%d want=%d", ok, len(got), len(data))
	}
}

func TestTerminalOutputPauseWhileWaitingForCredit(t *testing.T) {
	s := &terminalStream{}
	p := newPausePublisher(t, s, false)
	p.pause(false)
	s.mu.Lock()
	s.creditBytes = 0
	s.mu.Unlock()
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 1, Data: []byte("waiting")})
	p.pause(true)
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 2, Data: []byte("+hidden")})
	p.pause(false)
	if f := p.next(orcarpc.OpOutput); f.Seq != 2 || string(f.Payload) != "waiting+hidden" {
		t.Fatalf("lost credit-blocked output: %+v", f)
	}
}

func TestTerminalOutputPauseExitDoesNotWaitForResume(t *testing.T) {
	p := newPausePublisher(t, &terminalStream{}, false)
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 1, Data: []byte("hidden")})
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamEventFrame, Event: ptyhost.StreamEvent{Event: "exit"}})
	<-p.done
	if p.ctx.Err() != nil {
		t.Fatal("exit stalled while the stream was paused")
	}
}

func TestTerminalOutputPauseChangedSnapshotBoundary(t *testing.T) {
	p := newPausePublisher(t, &terminalStream{seq: 1}, true)
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 2, Data: []byte("old boundary")})
	p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamEventFrame, Event: ptyhost.StreamEvent{Event: "meta"}})
	// The PTY fixture snapshots at seq 0, not the delta's original seq 1.
	p.command(orcarpc.OpSnapshotRequest, nil)
	p.next(orcarpc.OpSnapshotStart)
	p.next(orcarpc.OpSnapshotEnd)
	p.pause(false)
	p.next(orcarpc.OpSnapshotStart)
	p.next(orcarpc.OpSnapshotEnd)
}

func TestTerminalOutputPauseResyncBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream *terminalStream
		next   ptyhost.StreamFrame
	}{
		{"overflow", &terminalStream{}, ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 2, Data: make([]byte, maxPausedOutputCatchupBytes)}},
		{"gap", &terminalStream{}, ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 3, Data: []byte("missing 2")}},
		{"missing sequence", &terminalStream{}, ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Data: []byte("unknown seq")}},
		{"resize", &terminalStream{}, ptyhost.StreamFrame{Kind: ptyhost.StreamEventFrame, Event: ptyhost.StreamEvent{Event: "resized"}, Data: []byte(`{"cols":90,"rows":24}`)}},
		{"mobile", &terminalStream{isMobile: true}, ptyhost.StreamFrame{}},
		{"standalone", &terminalStream{subReqID: "request"}, ptyhost.StreamFrame{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPausePublisher(t, tc.stream, true)
			p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 1, Data: []byte("hidden")})
			if tc.next.Kind != 0 {
				p.push(tc.next)
			}
			if tc.next.Event.Event == "resized" {
				if f := p.next(orcarpc.OpResized); f.Seq != 0 {
					t.Fatalf("hidden bytes advanced resize boundary to %d", f.Seq)
				}
			}
			p.pause(false)
			p.next(orcarpc.OpSnapshotStart)
			p.next(orcarpc.OpSnapshotEnd)
			p.push(ptyhost.StreamFrame{Kind: ptyhost.StreamDataFrame, Seq: 1, Data: []byte("fresh")})
			if f := p.next(orcarpc.OpOutput); f.Seq != 1 || string(f.Payload) != "fresh" {
				t.Fatalf("stale bytes after snapshot: %+v", f)
			}
		})
	}
}
