package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// A fork sends the same chat and operation ids on every try, and a host that answers without
// saying where the chat came from (one that made a plain chat) is a refusal, not a fork.
func TestAgentSessionForkKeepsItsIdsAndSpotsAnOldHost(t *testing.T) {
	old := false
	client, stop := serveRenameFixture(t, func(renameFixtureRequest) Response {
		if old {
			return Response{OK: true, Result: json.RawMessage(`{"ok":true,"value":{"sessionId":"sess_new","agent":"claude","title":"Scout"}}`)}
		}
		return Response{OK: true, Result: json.RawMessage(`{"ok":true,"fence":1,"value":{"sessionId":"sess_new","agent":"claude","title":"Scout","forkedFrom":{"sessionId":"sess_src"}}}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sid, op := NewAgentSessionForkIDs()
	p := AgentSessionForkParams{SourceSessionID: "sess_src", ThroughItemID: "asst_1", Epoch: "ep_1", SessionID: sid, OperationID: op}
	for range 2 {
		res, err := client.AgentSessionFork(ctx, p)
		if err != nil || res.SessionID != "sess_new" || res.Agent != "claude" {
			t.Fatalf("fork: %+v %v", res, err)
		}
	}
	old = true
	_, err := client.AgentSessionFork(ctx, p)
	var refusal *AgentSessionRefusal
	if !errors.As(err, &refusal) || refusal.Code != "structured_agent_session_unsupported" {
		t.Fatalf("old host: %v", err)
	}
	requests := stop()
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	var fp string
	for i, r := range requests {
		env, _ := r.Params["envelope"].(map[string]any)
		from, _ := r.Params["forkFrom"].(map[string]any)
		if env["sessionId"] != sid || env["clientOperationId"] != op || from["throughItemId"] != "asst_1" || from["epoch"] != "ep_1" {
			t.Fatalf("request %d: %v", i, r.Params)
		}
		if i == 0 {
			fp, _ = env["payloadFingerprint"].(string)
		} else if env["payloadFingerprint"] != fp {
			t.Fatal("the fingerprint changed on a retry")
		}
	}
}
