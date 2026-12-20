package orcadserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// The desktop restores tab subscriptions and terminal streams over the same
// connection. A busy inventory must not stall typing in an attached pane.
func TestTerminalInputDuringInventory(t *testing.T) {
	for _, method := range []string{"session.tabs.subscribeAll", "session.tabs.subscribe", "terminal.multiplex"} {
		t.Run(method, func(t *testing.T) { testInputDuringInventory(t, method) })
	}
}

func testInputDuringInventory(t *testing.T, method string) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	node := startLivePairedTestNode(t, "desktop-input")
	term := node.server.terminal
	host := newFakeLivePTYHarness()
	const active, other = "term_active", "term_other"
	for _, handle := range []string{active, other} {
		rec := orcarpc.TerminalInfo{Handle: handle, PtyID: handle, WorktreeID: "workspace", IncarnationID: handle + "-fixture"}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(term.dir, handle+".json"), mustJSON(rec)); err != nil {
			t.Fatal(err)
		}
		host.upsert(ptyhost.Session{SessionID: handle, IncarnationID: rec.IncarnationID, IsAlive: true, Cols: 80, Rows: 24})
	}
	writes := make(chan string, 8)
	host.onWrite = func(handle, text string) {
		writes <- handle + ":" + text
		if handle == active && text == "\r" {
			node.server.mux.routeTerminalFrame(ptyhost.StreamFrame{
				Kind: ptyhost.StreamDataFrame, Event: ptyhost.StreamEvent{SessionID: handle}, Seq: 1, Data: []byte("reply"),
			})
		}
	}
	term.host, _ = newTerminalProtocolFixture(t, ctx, host)
	block, started, release := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	term.listSessionsOverride = func(ctx context.Context) ([]ptyhost.Session, error) {
		select {
		case <-block:
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
		}
		return host.list(ctx)
	}
	offer, err := node.server.registry.CreateOffer(paired.CreateOfferRequest{Scope: "runtime", Reach: "network"},
		node.wsURL, node.server.identity.PublicKeyB64, &node.server.identity.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := orcarpc.DecodePairingOffer(offer.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := orcarpc.DecodeBase64Key32(parsed.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{Endpoint: node.wsURL, DeviceToken: parsed.DeviceToken, PinnedDesktopPub: pin, DisableReconnect: true})
	defer client.Close()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	mux := orcarpc.NewTerminalMultiplexer(client, "desktop")
	frames := make(chan orcarpc.TerminalStreamFrame, 16)
	output := make(chan orcarpc.TerminalStreamFrame, 1)
	attach := func(handle string) uint32 {
		t.Helper()
		id, err := mux.Subscribe(ctx, handle, 80, 24, "", func(f orcarpc.TerminalStreamFrame) {
			switch f.Opcode {
			case orcarpc.OpOutput:
				output <- f
			case orcarpc.OpInputAck, orcarpc.OpSnapshotEnd, orcarpc.OpError:
				frames <- f
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	next := func(id uint32) orcarpc.TerminalStreamFrame {
		t.Helper()
		select {
		case f := <-frames:
			if f.Opcode == orcarpc.OpError || f.StreamID != id {
				t.Fatalf("unexpected terminal frame: %+v", f)
			}
			return f
		case <-ctx.Done():
			t.Fatalf("terminal %d stalled: %v", id, ctx.Err())
			return orcarpc.TerminalStreamFrame{}
		}
	}
	send := func(id uint32, text string) {
		t.Helper()
		for i, chunk := range []string{text, "\r"} {
			if err := mux.SendInput(id, uint64(i+1), []byte(chunk)); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(id uint32, handle, text string) {
		t.Helper()
		for i, chunk := range []string{text, "\r"} {
			ack := next(id)
			if ack.Opcode != orcarpc.OpInputAck || ack.Seq != uint64(i+1) || orcarpc.DecodeInputAck(ack.Payload) != orcarpc.InputAckApplied {
				t.Fatalf("input not applied in order: %+v", ack)
			}
			select {
			case got := <-writes:
				if got != handle+":"+chunk {
					t.Fatalf("wrong PTY write %q", got)
				}
			default:
				t.Fatal("ack without PTY write")
			}
		}
	}
	id := attach(active)
	if next(id).Opcode != orcarpc.OpSnapshotEnd {
		t.Fatal("missing initial snapshot")
	}
	block <- struct{}{}
	var tabs <-chan json.RawMessage
	var opening uint32
	if method == "terminal.multiplex" {
		opening = attach(other)
	} else {
		tabs, err = client.Subscribe(ctx, method, map[string]string{"worktree": "id:workspace"})
		if err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("inventory never started")
	}
	if opening != 0 {
		send(opening, "early") // must follow its own snapshot, not delay the active pane
	}
	start := time.Now()
	send(id, "chào")
	check(id, active, "chào")
	select {
	case f := <-output:
		if f.StreamID != id || string(f.Payload) != "reply" {
			t.Fatalf("wrong first reply: %+v", f)
		}
	case <-ctx.Done():
		t.Fatal("first reply stalled on inventory")
	}
	t.Logf("text, Enter and first output in %s while inventory blocked", time.Since(start))
	unblock()
	if opening != 0 {
		if next(opening).Opcode != orcarpc.OpSnapshotEnd {
			t.Fatal("input overtook its own snapshot")
		}
		check(opening, other, "early")
		return
	}
	select {
	case raw := <-tabs:
		var initial struct {
			Type, SubscriptionID string
			Snapshot             orcarpc.SessionTabsSnapshot
			Snapshots            []orcarpc.SessionTabsSnapshot
		}
		if json.Unmarshal(raw, &initial) != nil || initial.SubscriptionID == "" {
			t.Fatalf("invalid tab snapshot: %s", raw)
		}
		if method == "session.tabs.subscribeAll" {
			if initial.Type != "snapshots" || len(initial.Snapshots) != 1 || initial.Snapshots[0].Worktree != "workspace" {
				t.Fatalf("missing workspace: %s", raw)
			}
		} else if initial.Type != "snapshot" || initial.Snapshot.Worktree != "workspace" {
			t.Fatalf("missing tab snapshot: %s", raw)
		}
	case <-ctx.Done():
		t.Fatal("tab subscription did not complete")
	}
}
