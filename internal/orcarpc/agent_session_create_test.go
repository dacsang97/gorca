package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestAgentSessionCreateContinuesATerminal(t *testing.T) {
	const reason = "Claude hasn't saved this conversation yet. Try again after it replies."
	refuse := false
	client, stop := serveRenameFixture(t, func(renameFixtureRequest) Response {
		if refuse {
			return Response{OK: true, Result: json.RawMessage(`{"ok":false,"refusal":{"code":"agent_session_identity_required","message":"` + reason + `"}}`)}
		}
		return Response{OK: true, Result: json.RawMessage(`{"ok":true,"value":{"sessionId":"sess_host","fence":4,"agent":"codex","title":"Fix login"}}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// The host names the agent and the title: the caller knows only the terminal.
	res, err := client.AgentSessionCreate(ctx, AgentSessionCreateParams{WorktreeID: "wt", ResumeFromTerminal: "term_1"})
	if err != nil {
		t.Fatal(err)
	}
	if *res != (AgentSessionCreateResult{SessionID: "sess_host", Fence: 4, Title: "Fix login", Agent: "codex"}) {
		t.Fatalf("created %+v", *res)
	}

	refuse = true
	_, err = client.AgentSessionCreate(ctx, AgentSessionCreateParams{WorktreeID: "wt", ResumeFromTerminal: "term_1"})
	var refusal *AgentSessionRefusal
	if !errors.As(err, &refusal) || refusal.Code != "agent_session_identity_required" || err.Error() != reason {
		t.Fatalf("a refused create returned %v, want the host's words", err)
	}

	requests := stop()
	resume, _ := requests[0].Params["resumeFrom"].(map[string]any)
	if len(requests) != 2 || requests[0].Method != "agentSession.create" || resume["terminal"] != "term_1" {
		t.Fatalf("the host was sent %+v", requests)
	}
}
