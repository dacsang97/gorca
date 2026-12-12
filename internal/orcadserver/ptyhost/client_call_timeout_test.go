package ptyhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// A PTY worker that stops reading its control socket must not block a call
// made on a context without a deadline forever.
func TestCallWithoutDeadlineTimesOutWhenWorkerStopsReading(t *testing.T) {
	prev := defaultCallTimeout
	defaultCallTimeout = 200 * time.Millisecond
	t.Cleanup(func() { defaultCallTimeout = prev })

	local, peer := net.Pipe() // synchronous: a write blocks until the peer reads
	t.Cleanup(func() { _ = local.Close(); _ = peer.Close() })
	c := &Client{control: newControlLane(local), done: make(chan struct{})}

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

func TestControlRecoveryKeepsStreamAndNeverReplays(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	endpoint, err := hostEndpoint(makeShortPtyTestDir(t))
	if err != nil {
		t.Fatal(err)
	}
	ln, cleanup, err := bindWorkerListener(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	stopAccept := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stopAccept()
	start, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("cannot verify test process start")
	}
	identity := Identity{PID: os.Getpid(), StartedAtMS: float64(start), LaunchNonce: "original"}
	const token = "test-recovery"
	worker := &daemonWorker{identity: identity, token: token, streams: make(map[*streamSubscriber]struct{})}
	// Use the same verified endpoint throughout, including a replacement
	// with the correct OS identity but the wrong launch nonce.
	initial := make(chan net.Conn, 2)
	go func() {
		for range 2 {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			initial <- conn
			go worker.serveConn(ctx, conn)
		}
	}()
	client, err := Dial(ctx, endpoint, token)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	<-initial
	stream := <-initial

	// Block the worker's session inventory until after the caller times out.
	callCtx, stop := context.WithTimeout(ctx, 250*time.Millisecond)
	worker.mu.Lock()
	_, err = client.ListSessions(callCtx)
	worker.mu.Unlock()
	stop()
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("blocked list: %v", err)
	}

	accept := func(nonce string) net.Conn {
		t.Helper()
		conn, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		deadline, _ := ctx.Deadline()
		_ = conn.SetDeadline(deadline)
		var hello struct{ Role, Token, ClientID string }
		if err := json.NewDecoder(conn).Decode(&hello); err != nil || hello.Role != "control" || hello.Token != token || hello.ClientID != client.clientID {
			t.Fatalf("expected original authenticated control hello: %v", err)
		}
		id := identity
		id.LaunchNonce = nonce
		if err := json.NewEncoder(conn).Encode(map[string]any{"type": "hello", "ok": true, "daemonIdentity": id}); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	errc := make(chan error, 1)
	go func() { errc <- client.Write(ctx, "term_a", "once") }()
	replacement := accept("replacement")
	var buf [1]byte
	if n, err := replacement.Read(buf[:]); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("replacement must be disconnected before receiving input: n=%d err=%v", n, err)
	}
	if err := <-errc; err == nil {
		t.Fatal("accepted replacement worker")
	}

	writeCtx, stopWrite := context.WithCancel(ctx)
	defer stopWrite()
	go func() { errc <- client.Write(writeCtx, "term_a", "once") }()
	control := accept(identity.LaunchNonce)
	var req struct{ ID, Type string }
	if err := json.NewDecoder(control).Decode(&req); err != nil || req.Type != "write" {
		t.Fatalf("expected write: %v, %v", req, err)
	}
	queued, stopQueued := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stopQueued()
	if err := client.Write(queued, "term_a", "later"); !errors.Is(err, context.DeadlineExceeded) || writeCtx.Err() != nil {
		t.Fatalf("queued call did not time out independently: %v", err)
	}
	stopWrite()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write: %v", err)
	}

	var list ListResult
	go func() {
		var err error
		list, err = client.ListSessions(ctx)
		errc <- err
	}()
	recovered := accept(identity.LaunchNonce)
	if err := json.NewDecoder(recovered).Decode(&req); err != nil || req.Type != "listSessions" {
		t.Fatalf("expected fresh list, not replayed input: %v, %v", req, err)
	}
	if _, err := io.WriteString(recovered, `{"id":"`+req.ID+`","ok":true,"payload":{"sessions":[{"sessionId":"term_a","isAlive":true}]}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil || len(list.Sessions) != 1 || list.Sessions[0].SessionID != "term_a" || !list.Sessions[0].IsAlive {
		t.Fatalf("inventory after recovery: %+v, %v", list, err)
	}
	// Hold the inventory reply outstanding while a real key crosses the
	// recovered input socket. Never replay the canceled or queued writes.
	go func() {
		_, err := client.ListSessions(ctx)
		errc <- err
	}()
	var inventory struct{ ID, Type string }
	if err := json.NewDecoder(recovered).Decode(&inventory); err != nil || inventory.Type != "listSessions" {
		t.Fatalf("pending inventory: %v, %v", inventory, err)
	}
	go func() { errc <- client.Write(ctx, "term_a", "x") }()
	input := accept(identity.LaunchNonce)
	var key struct {
		ID, Type string
		Payload  struct{ SessionID, Data string }
	}
	if err := json.NewDecoder(input).Decode(&key); err != nil || key.Type != "write" || key.Payload.SessionID != "term_a" || key.Payload.Data != "x" {
		t.Fatalf("input while inventory blocked: %+v, %v", key, err)
	}
	if _, err := io.WriteString(input, `{"id":"`+key.ID+`","ok":true}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(recovered, `{"id":"`+inventory.ID+`","ok":true,"payload":{"sessions":[]}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write(encodeWorkerBinaryDataV2Frame("term_a", 1, []byte("alive"))); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-client.Events():
		if frame.Event.SessionID != "term_a" || string(frame.Data) != "alive" {
			t.Fatalf("lost original stream: %+v", frame)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
