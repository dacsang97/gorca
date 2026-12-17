package orcadserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fakeAgentBinary(t *testing.T, agent string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launch command")
	}
	bin := filepath.Join(t.TempDir(), agent)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_"+strings.ToUpper(agent)+"_BIN", bin)
}

func TestWorkerLaunchCommandPassesBriefAsData(t *testing.T) {
	cases := map[string]string{
		"claude":   `"$GORCA_TAB_AGENT_EXEC" --model sonnet -- "$GORCA_WORKER_PROMPT"`,
		"opencode": `"$GORCA_TAB_AGENT_EXEC" --model sonnet --prompt "$GORCA_WORKER_PROMPT"`,
		"gemini":   `"$GORCA_TAB_AGENT_EXEC" --model sonnet --prompt-interactive "$GORCA_WORKER_PROMPT"`,
	}
	for agent, want := range cases {
		fakeAgentBinary(t, agent)
		brief := "do it; rm -rf / `echo pwned` $(id)"
		command, _, env, rpcErr := workerLaunchCommand(agent, "sonnet", map[string]string{workerPromptEnv: brief})
		if rpcErr != nil {
			t.Fatalf("%s: %v", agent, rpcErr)
		}
		if command != want {
			t.Fatalf("%s command = %q, want %q", agent, command, want)
		}
		if env[workerPromptEnv] != brief || strings.Contains(command, "pwned") {
			t.Fatalf("%s: brief must travel only in the environment: %q %v", agent, command, env)
		}
	}

	if _, _, _, rpcErr := workerLaunchCommand("aider", "", nil); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("aider takes no initial prompt: %v", rpcErr)
	}
	fakeAgentBinary(t, "codex")
	if _, _, _, rpcErr := workerLaunchCommand("codex", "gpt; id", nil); rpcErr == nil {
		t.Fatal("a model with shell characters must be refused")
	}
}

func TestOrchestrationMailRoutesBetweenCoordinatorAndWorker(t *testing.T) {
	h := newOrchestrationHub(t.TempDir())
	h.state.Tasks = []*orchTask{{ID: "task_a", Status: "in_progress"}}
	h.state.Workers = []*orchWorker{{
		ID: "wrk_a", DispatchID: "dsp_a", TaskID: "task_a", Status: "running",
		TerminalHandle: "term_worker", CoordinatorTerminal: "term_coord",
	}}

	// A worker's question reaches the terminal that started it.
	ask, _, rpcErr := h.recordMessageLocked("orchestration.ask", orchSendParams{Question: "Which branch?", CallerTerminal: "term_worker"}, 1, nil)
	if rpcErr != nil || ask.To != "term_coord" || ask.Type != "question" {
		t.Fatalf("ask = %+v, %v", ask, rpcErr)
	}
	// The reply goes back to the asking terminal.
	reply, _, rpcErr := h.recordMessageLocked("orchestration.reply", orchSendParams{ID: ask.ID, Body: "main", CallerTerminal: "term_coord"}, 2, nil)
	if rpcErr != nil || reply.To != "term_worker" || reply.ReplyTo != ask.ID {
		t.Fatalf("reply = %+v, %v", reply, rpcErr)
	}
	// The coordinator can address the Dispatch rather than the terminal.
	nudge, _, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{To: "dispatch:dsp_a", Body: "status?", CallerTerminal: "term_coord"}, 3, nil)
	if rpcErr != nil || nudge.To != "term_worker" {
		t.Fatalf("send to dispatch = %+v, %v", nudge, rpcErr)
	}

	// worker_done names another Dispatch: refused.
	if _, _, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{Type: "worker_done", DispatchID: "dsp_other", CallerTerminal: "term_worker"}, 4, nil); rpcErr == nil {
		t.Fatal("worker_done for an unknown Dispatch must be refused")
	}
	done, settled, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{
		Type: "worker_done", Body: "Did it.", DispatchID: "dsp_a", Outcome: "succeeded", CallerTerminal: "term_worker",
	}, 5, nil)
	if rpcErr != nil || settled == nil || done.To != "term_coord" || done.TaskID != "task_a" {
		t.Fatalf("worker_done = %+v, %+v, %v", done, settled, rpcErr)
	}
	if task := h.taskLocked("task_a"); task.Status != "completed" || task.Result != "Did it." {
		t.Fatalf("task not settled: %+v", task)
	}
	if _, _, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{Type: "worker_done", DispatchID: "dsp_a", CallerTerminal: "term_worker"}, 6, nil); rpcErr == nil || rpcErr.Code != "already_reported" {
		t.Fatalf("second worker_done must be refused: %v", rpcErr)
	}

	// Outside a dispatched worker, a send needs a recipient.
	if _, _, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{Body: "hi", CallerTerminal: "term_other"}, 7, nil); rpcErr == nil {
		t.Fatal("send without --to outside a worker must be refused")
	}

	p := orchSendParams{ID: ask.ID, Body: "main", CallerTerminal: "term_coord"}
	if _, _, rpcErr := h.recordMessageLocked("orchestration.reply", p, 8, map[string]terminalView{"term_worker": {}}); rpcErr != nil {
		t.Fatalf("finished worker with a live terminal must accept replies: %v", rpcErr)
	}
	if _, _, rpcErr := h.recordMessageLocked("orchestration.reply", p, 9, map[string]terminalView{}); rpcErr == nil || rpcErr.Code != "dispatch_inactive" {
		t.Fatalf("reply to unreachable finished worker = %v, want dispatch_inactive", rpcErr)
	}
}
