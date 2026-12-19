package orcadserver

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

func TestDesktopWindowRequiresOwnerAndAcknowledgement(t *testing.T) {
	s, _ := newTestParityServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	request := localrpc.Request{Method: "window.focus", Params: json.RawMessage(`{"windowKey":"main"}`)}
	if _, err := s.dispatch(ctx, &paired.Principal{DeviceID: "remote", Scope: "runtime", Grants: []string{"desktop-control"}}, request); err == nil || err.Code != "forbidden" {
		t.Fatalf("paired focus: %v", err)
	}
	result, err := s.dispatchLocal(ctx, request)
	if err != nil || result.(map[string]bool)["focused"] {
		t.Fatalf("no window: %v %v", result, err)
	}
	sub := &clientEventSubscriber{events: make(chan json.RawMessage, 1)}
	s.clientEvents = map[string]*clientEventSubscriber{"main-sub": sub}
	if _, err := s.dispatchLocal(ctx, localrpc.Request{Method: "gorca.window.attach", Params: json.RawMessage(`{"subscriptionId":"main-sub"}`)}); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		out, rpcErr := s.dispatchLocal(ctx, request)
		done <- rpcErr == nil && out.(map[string]bool)["focused"]
	}()
	select {
	case msg := <-sub.events:
		var e struct{ RequestID, Method string }
		if json.Unmarshal(msg, &e) != nil || e.Method != "window.focus" || e.RequestID == "" {
			t.Fatalf("focus event %s", msg)
		}
		_, err := s.dispatchLocal(ctx, localrpc.Request{Method: "gorca.window.reply", Params: mustJSON(map[string]any{"subscriptionId": "main-sub", "requestId": e.RequestID, "opened": true, "focused": true})})
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !<-done {
		t.Fatal("focus was not acknowledged")
	}
}

func TestRuntimeStatusUsesSavedMachineName(t *testing.T) {
	s, _ := newTestParityServer(t)
	_, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "settings.update", Params: json.RawMessage(`{"machineName":"Studio host"}`)})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "status.get", Params: json.RawMessage("{}")})
	var status struct{ MachineName string }
	if err != nil || json.Unmarshal(mustJSON(out), &status) != nil || status.MachineName != "Studio host" {
		t.Fatalf("saved name not reflected: %q %v", status.MachineName, err)
	}
}
