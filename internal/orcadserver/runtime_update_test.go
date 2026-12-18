package orcadserver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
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

func TestRuntimeUpdateWaitsForTurnAndApproval(t *testing.T) {
	rec := &persistedAgentSession{Status: "running"}
	s := &runtimeServer{
		updateStop:    make(chan struct{}),
		agentSessions: &agentSessionManager{sessions: map[string]*persistedAgentSession{"live": rec}},
	}
	assertBusy := func() {
		t.Helper()
		if _, err := s.restartIfIdle(t.Context()); err == nil || err.Code != "update_busy" {
			t.Fatalf("unsettled agent work did not defer the update: %v", err)
		}
	}
	assertBusy()
	rec.Status = "idle"
	rec.PendingPrompts = map[string]*pendingPromptState{"input": {}}
	assertBusy()
	rec.PendingPrompts["input"].Resolved = true
	reply, err := s.restartIfIdle(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	reply.(localrpc.AfterReply).Finish(true)
	select {
	case <-s.updateStop:
	default:
		t.Fatal("restart stayed blocked after the approval was resolved")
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
