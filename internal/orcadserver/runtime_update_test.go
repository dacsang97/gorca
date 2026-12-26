package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func shortenUpdateDrain(t *testing.T, d time.Duration) {
	t.Helper()
	prev := updateDrainTimeout
	updateDrainTimeout = d
	t.Cleanup(func() { updateDrainTimeout = prev })
}

func TestRuntimeUpdateWaitsForABriefInFlightRequest(t *testing.T) {
	shortenUpdateDrain(t, 2*time.Second)
	s := &runtimeServer{updateStop: make(chan struct{})}
	if !s.admitRuntimeRPC() {
		t.Fatal("idle runtime refused normal work")
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		s.updateAdmission.RUnlock()
	}()
	result, rpcErr := s.restartIfIdle(t.Context())
	if rpcErr != nil {
		t.Fatalf("a short in-flight request made the update fail: %v", rpcErr)
	}
	result.(localrpc.AfterReply).Finish(false)
}

func TestRuntimeUpdateDefersAnInFlightRequestAndReleasesFailedReply(t *testing.T) {
	shortenUpdateDrain(t, 50*time.Millisecond)
	s := &runtimeServer{updateStop: make(chan struct{})}
	if !s.admitRuntimeRPC() {
		t.Fatal("idle runtime refused normal work")
	}
	_, rpcErr := s.restartIfIdle(t.Context())
	s.updateAdmission.RUnlock()
	if rpcErr == nil || rpcErr.Code != "update_busy" {
		t.Fatalf("in-flight work was not protected: %v", rpcErr)
	}
	result, rpcErr := s.restartIfIdle(t.Context())
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if s.admitRuntimeRPC() {
		s.updateAdmission.RUnlock()
		t.Fatal("new work slipped in after the idle census")
	}
	result.(localrpc.AfterReply).Finish(false)
	select {
	case <-s.updateStop:
		t.Fatal("failed acknowledgement stopped the runtime")
	default:
	}
	if !s.admitRuntimeRPC() {
		t.Fatal("failed acknowledgement left admission closed")
	}
	s.updateAdmission.RUnlock()
}

// newUpdateTestServer has one chat in the middle of a turn whose agent, in its own process, can
// be taken over.
func newUpdateTestServer(t *testing.T) (*runtimeServer, *persistedAgentSession) {
	t.Helper()
	s := &runtimeServer{root: t.TempDir(), updateStop: make(chan struct{})}
	m := newAgentSessionManager(s)
	s.agentSessions = m
	t.Cleanup(m.Close)
	rec := &persistedAgentSession{
		SessionID: "live", Title: "Build", Agent: "claude", Status: "running", AwaitingTurnEnd: true, ActiveTurnID: "turn",
		DriverState: json.RawMessage(`{}`), PendingPrompts: map[string]*pendingPromptState{},
	}
	m.sessions["live"] = rec
	m.drivers["live"] = &liveDriver{drv: &scriptedDriver{}}
	dir := filepath.Join(m.relayRoot, "live")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout.ndjson"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return s, rec
}

func TestRuntimeUpdateGoesAheadDuringATurn(t *testing.T) {
	for name, change := range map[string]func(*persistedAgentSession){
		"running":              func(*persistedAgentSession) {},
		"waiting for approval": func(r *persistedAgentSession) { r.PendingPrompts["input"] = &pendingPromptState{} },
		"messages waiting":     func(r *persistedAgentSession) { r.QueuedMessages = []queuedUserMessage{{MessageID: "next"}} },
		"bot chat":             func(r *persistedAgentSession) { r.Bot = &botSessionState{BotID: "b"} },
		"idle with a row left open": func(r *persistedAgentSession) {
			r.Status, r.AwaitingTurnEnd, r.Items = "idle", false, []*agentRenderItem{{ID: "old", Streaming: true}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, rec := newUpdateTestServer(t)
			change(rec)
			reply, err := s.restartIfIdle(t.Context())
			if err != nil {
				t.Fatalf("work the next gorcad takes over deferred the update: %v", err)
			}
			if _, err := s.agentSessions.submitTurn(t.Context(), "live", json.RawMessage(`"more"`), "m"); err == nil || err.Code != "update_busy" {
				t.Fatalf("a turn started while the chats were handed over: %v", err)
			}
			reply.(localrpc.AfterReply).Finish(true)
			select {
			case <-s.updateStop:
			default:
				t.Fatal("the acknowledged update did not stop gorcad")
			}
			if !s.agentSessions.takeUpdateHandover() || s.agentSessions.takeUpdateHandover() {
				t.Fatal("the next gorcad is told of the update exactly once")
			}
		})
	}
}

func TestRuntimeUpdateWaitsForWorkOnlyThisProcessHolds(t *testing.T) {
	for name, change := range map[string]func(*runtimeServer, *persistedAgentSession){
		"no agent process": func(s *runtimeServer, _ *persistedAgentSession) { delete(s.agentSessions.drivers, "live") },
		"no driver state":  func(_ *runtimeServer, r *persistedAgentSession) { r.DriverState = nil },
		"message leaving the queue": func(_ *runtimeServer, r *persistedAgentSession) {
			r.Status, r.AwaitingTurnEnd, r.queuedDispatches = "idle", false, 1
		},
		"look around": func(_ *runtimeServer, r *persistedAgentSession) {
			r.Bot = &botSessionState{BotID: "b", LookAround: true}
		},
		"group": func(_ *runtimeServer, r *persistedAgentSession) {
			r.Bot = &botSessionState{BotID: "b", GroupID: "g"}
		},
		"stopping background turn": func(_ *runtimeServer, r *persistedAgentSession) {
			r.Bot = &botSessionState{BotID: "b", Stopping: true}
		},
		"command tool": func(s *runtimeServer, r *persistedAgentSession) {
			r.Bot = &botSessionState{BotID: "b"}
			s.botToolsState().pipeCount["b\x00tool"] = 1
		},
		"remote tool call": func(s *runtimeServer, _ *persistedAgentSession) { s.botToolsState().beginCall() },
		"turn starting":    func(s *runtimeServer, _ *persistedAgentSession) { s.agentSessions.sessionTurnMutex("live").Lock() },
	} {
		t.Run(name, func(t *testing.T) {
			s, rec := newUpdateTestServer(t)
			change(s, rec)
			if _, err := s.restartIfIdle(t.Context()); err == nil || err.Code != "update_busy" {
				t.Fatalf("the update would lose work: %v", err)
			}
			if s.agentSessions.updating || s.botToolsState().updating {
				t.Fatal("a refused update still holds the chats or the tools")
			}
		})
	}
}

// Between the update's check and gorcad's exit nothing an agent writes is applied: a turn that
// ended there would take the next message off its queue with nobody left to send it.
func TestRuntimeUpdateLeavesAgentOutputToTheNextGorcad(t *testing.T) {
	c := newScriptedChat(t)
	c.rec.DriverState = json.RawMessage(`{}`)
	c.rec.QueuedMessages = []queuedUserMessage{{MessageID: "next", Text: "next"}}
	c.s.updateStop = make(chan struct{})
	c.s.agentSessions = c.m
	dir := filepath.Join(c.m.relayRoot, "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	spool := filepath.Join(dir, "stdout.ndjson")
	c.drv.script["end"] = []agentwire.Event{{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed}}
	if err := os.WriteFile(spool, []byte("end\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply, err := c.s.restartIfIdle(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.m.followRelayOnce(t.Context(), "chat", dir, spool, 0)
	if !c.rec.AwaitingTurnEnd || len(c.rec.QueuedMessages) != 1 || c.rec.AppliedRelayBytes != 0 {
		t.Fatalf("a line was applied during the update: %+v", c.rec)
	}
	reply.(localrpc.AfterReply).Finish(false)
	c.rec.QueuedMessages = nil // or it would start an agent
	c.m.followRelayOnce(t.Context(), "chat", dir, spool, 0)
	if c.rec.AppliedRelayBytes == 0 {
		t.Fatal("the chat stayed still after the update was not acknowledged")
	}
}

func TestRuntimeUpdateAcknowledgedBeforeIdleShutdown(t *testing.T) {
	root := filepath.Join(t.TempDir(), "candidate")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan orcad.Readiness, 1)
	done := make(chan error, 1)
	go func() {
		done <- RunWithOptions(ctx, root, "", "", "", readyWriter(ready), RunOptions{
			InitEmptyDevProfile: true, PinnedBind: "127.0.0.1", RefusePublic: true,
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited before ready: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	meta, err := orcad.ReadRuntimeMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	forged := *meta
	forged.AuthToken = "invalid"
	unauthenticated, err := orcarpc.NewLocalClientFromMetadata(&forged)
	if err != nil {
		t.Fatal(err)
	}
	defer unauthenticated.Close()
	if err := unauthenticated.Call(ctx, "gorca.update.restartIfIdle", nil, nil); err == nil {
		t.Fatal("unauthenticated request stopped Orcad")
	}
	if err := owner.Call(ctx, "gorca.update.restartIfIdle", nil, nil); err != nil {
		t.Fatalf("idle update did not acknowledge before shutdown: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("daemon stayed up after acknowledging an idle update")
	}
}

// The desktop browser host keeps a nextCommand long-poll pending almost all
// the time; an update restart must not wait for it.
func TestRuntimeUpdateDoesNotWaitForBrowserHostLongPoll(t *testing.T) {
	shortenUpdateDrain(t, 200*time.Millisecond)
	s := &runtimeServer{updateStop: make(chan struct{})}
	attached, rpcErr := s.dispatchLocal(t.Context(), localrpc.Request{ID: "a", Method: "gorca.browserHost.attach"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	sid := attached.(map[string]any)["hostSessionId"].(string)
	pollCtx, cancelPoll := context.WithCancel(t.Context())
	defer cancelPoll()
	polled := make(chan struct{})
	go func() {
		defer close(polled)
		params := []byte(`{"hostSessionId":"` + sid + `","waitMs":15000}`)
		_, _ = s.dispatchLocal(pollCtx, localrpc.Request{ID: "p", Method: "gorca.browserHost.nextCommand", Params: params})
	}()
	time.Sleep(50 * time.Millisecond)
	result, rpcErr := s.restartIfIdle(t.Context())
	if rpcErr != nil {
		t.Fatalf("a pending browser host poll blocked the update: %v", rpcErr)
	}
	result.(localrpc.AfterReply).Finish(false)
	cancelPoll()
	<-polled
}

func TestRuntimeUpdateStillWaitsForStateChangingRequests(t *testing.T) {
	for _, method := range []string{"terminal.create", "terminal.send", "agent.send", "files.write"} {
		if !holdsUpdateAdmission(method) {
			t.Fatalf("%s must hold update admission", method)
		}
	}
	for _, method := range []string{"gorca.update.restartIfIdle", "gorca.browserHost.nextCommand", "terminal.wait", "agent.wait"} {
		if holdsUpdateAdmission(method) {
			t.Fatalf("%s must not hold update admission", method)
		}
	}
}
