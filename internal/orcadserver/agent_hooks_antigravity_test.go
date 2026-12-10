package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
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

// Hook order captured from agy 1.5.2 when the model backgrounds run_command (the same replay
// as Orca's antigravity-background-command.test.ts).
func TestAgentHookAntigravityBackgroundCommandMonitoring(t *testing.T) {
	s, ptyHarness, _, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)
	auth := registerSimulatedPTY(t, s, ptyHarness, "term_agy_bg", "inc_agy_bg", "tab_agy_bg", wtID, t.TempDir(), 3002)

	post := func(event, payload string) {
		t.Helper()
		ev := agenthooks.NormalizeAntigravityPayload(event, []byte(payload), "", 0)
		body, _ := json.Marshal(ev)
		if rr := postHookHTTP(s.agentHooks, "127.0.0.1:52000", auth, body); rr.Code != http.StatusOK && rr.Code != http.StatusAccepted {
			t.Fatalf("%s: status %d", event, rr.Code)
		}
	}
	expect := func(step, wantState, wantMode string) {
		t.Helper()
		det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy_bg"])
		if det == nil || det.State != wantState || det.WorkingMode != wantMode {
			t.Fatalf("%s: status = %+v, want state %q mode %q", step, det, wantState, wantMode)
		}
	}

	const turn = `"conversationId":"parent","lastUserInput":"start the job"`
	const command = turn + `,"stepIdx":2,"toolCall":{"name":"run_command","args":{"CommandLine":"sleep 600","IsDaemon":false}}`
	post("PreInvocation", `{`+turn+`}`)
	post("PreToolUse", `{`+command+`}`)
	post("PostInvocation", `{`+turn+`}`)
	expect("command started", "working", "")
	post("Stop", `{`+turn+`,"fullyIdle":false,"terminationReason":"NO_TOOL_CALL"}`)
	expect("Stop while the command runs", "working", "monitoring")
	if det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy_bg"]); agentProcessStatus(det) != "monitoring" {
		t.Fatalf("sidebar status = %q, want monitoring", agentProcessStatus(det))
	}
	// Sent when the backgrounded command exits; agy then wakes the parent.
	post("PostToolUse", `{`+command+`}`)
	expect("command exited", "working", "")
	post("PreInvocation", `{`+turn+`}`)
	post("Stop", `{`+turn+`,"fullyIdle":true,"terminationReason":"NO_TOOL_CALL","last_assistant_message":"The job finished."}`)
	expect("final Stop", "done", "")

	_, messages := s.agentHooks.LocalProjection(ctx)
	if messages["term_agy_bg"] != "The job finished." {
		t.Fatalf("owner-local assistant text = %q", messages["term_agy_bg"])
	}
	// Like Orca, shared status carries the finished turn's reply but never the prompt.
	if det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy_bg"]); det.Prompt != "" || det.LastAssistantMessage != "The job finished." {
		t.Fatalf("shared status = %+v, want the reply without the prompt", det)
	}
	post("PreInvocation", `{`+turn+`}`)
	if _, messages := s.agentHooks.LocalProjection(ctx); messages["term_agy_bg"] != "" {
		t.Fatalf("a new turn must clear the previous reply, got %q", messages["term_agy_bg"])
	}
}

// A helper agent holds a busy Stop as ordinary work, not monitoring.
func TestAgentHookAntigravityHelperHoldIsNotMonitoring(t *testing.T) {
	s, ptyHarness, _, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)
	auth := registerSimulatedPTY(t, s, ptyHarness, "term_agy_helper", "inc_agy_helper", "tab_agy_helper", wtID, t.TempDir(), 3003)
	post := func(event, payload string) {
		t.Helper()
		body, _ := json.Marshal(agenthooks.NormalizeAntigravityPayload(event, []byte(payload), "", 0))
		_ = postHookHTTP(s.agentHooks, "127.0.0.1:52000", auth, body)
	}
	const turn = `"conversationId":"parent","lastUserInput":"go"`
	post("PreInvocation", `{`+turn+`}`)
	post("PreToolUse", `{`+turn+`,"stepIdx":1,"toolCall":{"name":"run_command","args":{}}}`)
	post("PreToolUse", `{`+turn+`,"toolCall":{"name":"invoke_subagent","args":{}}}`)
	post("Stop", `{`+turn+`,"fullyIdle":false}`)
	det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy_helper"])
	if det == nil || det.State != "working" || det.WorkingMode != "" {
		t.Fatalf("helper hold = %+v, want working without monitoring", det)
	}
}

func TestAgentHookAntigravityTitleBackfillAndRestartRecovery(t *testing.T) {
	s, ptyHarness, root, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)
	auth := registerSimulatedPTY(t, s, ptyHarness, "term_agy_title", "inc_agy_title", "tab_agy_title", wtID, t.TempDir(), 3004)

	transcriptPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	post := func(mgr *agentHookManager, event, payload string) int {
		t.Helper()
		ev := agenthooks.NormalizeAntigravityPayload(event, []byte(payload), s.id, 0)
		body, _ := json.Marshal(ev)
		return postHookHTTP(mgr, "127.0.0.1:52000", auth, body).Code
	}

	// PreInvocation arrives before transcript.jsonl has the USER_INPUT record and without lastUserInput.
	if code := post(s.agentHooks, "PreInvocation", `{"conversationId":"conv-agy-1","transcriptPath":`+string(mustJSON(transcriptPath))+`}`); code != http.StatusOK {
		t.Fatalf("PreInvocation status = %d, want 200", code)
	}
	if titles := s.agentHooks.LocalTitles(ctx); titles["term_agy_title"] != "" {
		t.Fatalf("expected empty title before transcript write, got %q", titles["term_agy_title"])
	}

	// Transcript flushes before PreToolUse; the subsequent hook must backfill FirstDerivedTitle.
	line := `{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\nFix Antigravity chat title update\n</USER_REQUEST>"}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := post(s.agentHooks, "PreToolUse", `{"conversationId":"conv-agy-1","transcriptPath":`+string(mustJSON(transcriptPath))+`,"toolCall":{"name":"read_file","args":{}}}`); code != http.StatusOK {
		t.Fatalf("PreToolUse status = %d, want 200", code)
	}
	if titles := s.agentHooks.LocalTitles(ctx); titles["term_agy_title"] != "Fix Antigravity chat title update" {
		t.Fatalf("LocalTitles after PreToolUse backfill = %q, want %q", titles["term_agy_title"], "Fix Antigravity chat title update")
	}

	// Simulate orcad restart: Antigravity bindings (which have no TurnID/Seq) must survive
	// recoverBindings, preserve FirstDerivedTitle, and continue accepting hooks.
	s.id = "rt_agy_restarted"
	restarted := newAgentHookManager(s, root)
	restarted.listLiveSessions = ptyHarness.list
	restarted.mu.Lock()
	restarted.receiverHealthy = true
	restarted.mu.Unlock()
	restarted.recoverBindings(ctx)
	s.agentHooks = restarted

	if titles := s.agentHooks.LocalTitles(ctx); titles["term_agy_title"] != "Fix Antigravity chat title update" {
		t.Fatalf("LocalTitles after restart = %q, want %q", titles["term_agy_title"], "Fix Antigravity chat title update")
	}
	if code := post(s.agentHooks, "Stop", `{"conversationId":"conv-agy-1","fullyIdle":true,"terminationReason":"NO_TOOL_CALL"}`); code != http.StatusOK {
		t.Fatalf("post-restart Stop status = %d, want 200 (binding must not be revoked on restart)", code)
	}
	if det := s.agentHooks.LookupStatus(ptyHarness.sessions["term_agy_title"]); det == nil || det.State != "done" {
		t.Fatalf("post-restart status = %+v, want done", det)
	}
}
