package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

// Hook sequences captured from agy 1.4.11 drive the pane status the sidebar shows.
func TestAgentHookAntigravityTurnStates(t *testing.T) {
	s, ptyHarness, _, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)
	auth := registerSimulatedPTY(t, s, ptyHarness, "term_agy", "inc_agy", "tab_agy", wtID, t.TempDir(), 3001)

	post := func(event, payload string) {
		t.Helper()
		ev := agenthooks.NormalizeAntigravityPayload(event, []byte(payload), "", 0)
		if ev == nil {
			t.Fatalf("%s: no event", event)
		}
		body, _ := json.Marshal(ev)
		if rr := postHookHTTP(s.agentHooks, "127.0.0.1:52000", auth, body); rr.Code != http.StatusOK && rr.Code != http.StatusAccepted {
			t.Fatalf("%s: status %d", event, rr.Code)
		}
	}
	state := func() (string, string) {
		s.agentHooks.mu.Lock()
		defer s.agentHooks.mu.Unlock()
		b := s.agentHooks.byHandle["term_agy"]
		return b.AgentType, b.State
	}
	expect := func(step, want string) {
		t.Helper()
		agent, got := state()
		if agent != agenthooks.ProviderAntigravity || got != want {
			t.Fatalf("%s: agent=%q state=%q, want antigravity %q", step, agent, got, want)
		}
	}

	const root = `"conversationId":"root-1"`
	post("PreInvocation", `{`+root+`,"lastUserInput":"Reply with OK.","invocationNum":0}`)
	expect("PreInvocation", "working")
	post("PreToolUse", `{`+root+`,"toolCall":{"name":"ask_question","args":{}}}`)
	expect("ask_question", "waiting")
	post("PostToolUse", `{`+root+`,"toolCall":{"name":"ask_question"}}`)
	expect("answer", "working")

	// A helper agent runs under its own conversation and never carries user input.
	post("PreToolUse", `{`+root+`,"toolCall":{"name":"invoke_subagent","args":{}}}`)
	post("PreInvocation", `{"conversationId":"child-1","invocationNum":0}`)
	post("Stop", `{"conversationId":"child-1","fullyIdle":true}`)
	expect("helper finished", "working")

	// The parent's turn ends while helpers still run, then finishes for real.
	post("Stop", `{`+root+`,"fullyIdle":false}`)
	expect("Stop with helpers running", "working")
	post("Stop", `{`+root+`,"fullyIdle":true,"terminationReason":"NO_TOOL_CALL"}`)
	expect("final Stop", "done")

	// Bookkeeping hooks after the final Stop must not reopen the turn.
	post("PostToolUse", `{`+root+`,"toolCall":{"name":"run_command"}}`)
	post("PostInvocation", `{`+root+`}`)
	expect("post-Stop bookkeeping", "done")

	post("PreInvocation", `{`+root+`,"lastUserInput":"Next question","invocationNum":1}`)
	expect("next turn", "working")

	if det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy"]); det == nil || det.AgentType != "antigravity" || det.State != "working" {
		t.Fatalf("LookupStatus = %+v, want antigravity working", det)
	}
}
