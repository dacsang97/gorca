package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// continueFixture is a host with one terminal whose agent hooks report agent
// and conversation; an empty agent leaves the terminal a plain shell.
func continueFixture(t *testing.T, handle, agent, conversation string) *runtimeServer {
	t.Helper()
	s, pty, _, wt := newTestAgentHookEnv(t)
	s.agentHooks.mu.Lock()
	s.agentHooks.enabled = true
	s.agentHooks.mu.Unlock()
	registerSimulatedPTY(t, s, pty, handle, "inc-"+handle, "tab-"+handle, wt, t.TempDir(), uint32(os.Getpid()))
	s.agentHooks.mu.Lock()
	b := s.agentHooks.byHandle[handle]
	if b == nil {
		s.agentHooks.mu.Unlock()
		t.Fatal("the terminal got no hook binding")
	}
	if agent != "" {
		b.Active, b.AgentType, b.State, b.ActiveSessionID = true, agent, "done", conversation
	}
	s.agentHooks.mu.Unlock()
	return s
}

func continueInChat(t *testing.T, s *runtimeServer, handle string) map[string]any {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"resumeFrom": map[string]string{"terminal": handle}})
	out, rpcErr, handled := s.agentSessions.dispatch(context.Background(), nil, localrpc.Request{Method: "agentSession.create", Params: params})
	if !handled || rpcErr != nil {
		t.Fatalf("agentSession.create: handled=%v err=%v", handled, rpcErr)
	}
	return out.(map[string]any)
}

func TestContinueInChatResumesTheTerminalsConversation(t *testing.T) {
	const handle = "term_continue"
	s := continueFixture(t, handle, "codex", "conv-1")
	rec, ok := s.terminal.loadDiskRecord(handle)
	if !ok {
		t.Fatal("the terminal has no record")
	}
	rec.CustomTitle = "Fix login"
	s.terminal.cacheDiskRecord(handle, rec)

	out := continueInChat(t, s, handle)
	if out["ok"] != true {
		t.Fatalf("create was refused: %v", out)
	}
	sid, _ := out["sessionId"].(string)
	m := s.agentSessions
	m.mu.Lock()
	chat := m.sessions[sid]
	if chat == nil {
		m.mu.Unlock()
		t.Fatalf("no chat %q was created", sid)
	}
	agent, conversation, title, worktree := chat.Agent, chat.ProviderSessionID, chat.Title, chat.WorktreeID
	resume := chatOptions(chat).ResumeID
	var rows []agentRenderItem
	for _, it := range chat.Items {
		rows = append(rows, *it)
	}
	m.mu.Unlock()
	if agent != "codex" || conversation != "conv-1" || resume != "conv-1" || title != "Fix login" || worktree != rec.WorktreeID {
		t.Fatalf("chat agent=%q conversation=%q resume=%q title=%q worktree=%q", agent, conversation, resume, title, worktree)
	}
	const notice = "Continued from the terminal. Earlier messages stay in Codex's own history."
	if len(rows) != 1 || rows[0].Kind != rowNotice || rows[0].Tone != "" || rows[0].Text != notice {
		t.Fatalf("chat opened with rows %+v, want the one neutral notice", rows)
	}

	// The conversation has one writer: a second chat for it is refused.
	again := continueInChat(t, s, handle)
	refusal, _ := again["refusal"].(map[string]any)
	if again["ok"] != false || refusal["code"] != "agent_session_conflict" || refusal["message"] != "Another chat is already holding this conversation." {
		t.Fatalf("second create answered %v", again)
	}
	m.mu.Lock()
	count := len(m.sessions)
	m.mu.Unlock()
	if count != 1 {
		t.Fatalf("%d chats after a refused second create, want 1", count)
	}
}

func TestContinueInChatPreservesRunningWorker(t *testing.T) {
	const handle = "term_worker"
	s := continueFixture(t, handle, "codex", "conv-1")
	s.orchestration = newOrchestrationHub(t.TempDir())
	running := &orchWorker{TerminalHandle: handle, Status: "running"}
	s.orchestration.state.Workers = []*orchWorker{
		running,
		{TerminalHandle: handle, Status: "done"},
		{TerminalHandle: "term_other", Status: "running"},
	}

	out := continueInChat(t, s, handle)
	refusal, _ := out["refusal"].(map[string]any)
	details, _ := refusal["details"].(map[string]string)
	if out["ok"] != false || refusal["code"] != "agent_session_operation_invalid" || details["reason"] != "workerTaskOpen" {
		t.Fatalf("create did not refuse an active worker: %v", out)
	}

	s.orchestration.mu.Lock()
	running.Status = "done"
	s.orchestration.mu.Unlock()
	if out := continueInChat(t, s, handle); out["ok"] != true {
		t.Fatalf("create refused a settled worker: %v", out)
	}
}

func TestContinueInChatRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, agent, conversation, code, message string
	}{
		{"nothing saved yet", "claude", "", "agent_session_identity_required", "Claude hasn't saved this conversation yet. Try again after it replies."},
		{"only a made-up id", "pi", "pi-4242", "agent_session_identity_required", "Pi hasn't saved this conversation yet. Try again after it replies."},
		{"agent without chat", "gemini", "conv-1", "structured_agent_session_unsupported", "This terminal's agent can't continue in chat."},
		{"plain shell", "", "", "structured_agent_session_unsupported", "This terminal's agent can't continue in chat."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const handle = "term_refused"
			s := continueFixture(t, handle, tc.agent, tc.conversation)
			out := continueInChat(t, s, handle)
			refusal, _ := out["refusal"].(map[string]any)
			if out["ok"] != false || refusal["code"] != tc.code || refusal["message"] != tc.message {
				t.Fatalf("create answered %v, want refusal %s: %s", out, tc.code, tc.message)
			}
			s.agentSessions.mu.Lock()
			count := len(s.agentSessions.sessions)
			s.agentSessions.mu.Unlock()
			if count != 0 {
				t.Fatalf("a refused create left %d chats", count)
			}
		})
	}
}
