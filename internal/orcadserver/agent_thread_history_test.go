package orcadserver

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestThreadsRetireAndRevealTheSamePersistedChat(t *testing.T) {
	s, _, _, wt := newTestAgentHookEnv(t)
	m := newAgentSessionManager(s)
	s.agentSessions = m
	t.Cleanup(m.Close)
	const sid = "thread-with-history"
	chat := &persistedAgentSession{
		Schema: sessionSchema, SessionID: sid, WorktreeID: wt, Agent: "codex", Status: "idle",
		ProviderSessionID: "original-provider-thread", Items: []*agentRenderItem{{ID: "saved", Kind: rowAssistant, Text: "Still here"}},
	}
	m.sessions[sid] = chat
	if err := m.saveSessionLocked(chat); err != nil {
		t.Fatal(err)
	}
	call := func(method string, params map[string]string) any {
		t.Helper()
		out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return out
	}
	listed := func() bool {
		tabs := call("session.tabs.list", map[string]string{"worktree": "id:" + wt}).(orcarpc.SessionTabsSnapshot).Tabs
		return slices.ContainsFunc(tabs, func(tab orcarpc.SessionTabItem) bool { return tab.SessionID == sid })
	}
	if !listed() {
		t.Fatal("open conversation is missing from its workspace")
	}
	call("session.tabs.close", map[string]string{"worktree": "id:" + wt, "tabId": "agent-session:" + sid, "reason": "user"})
	if listed() {
		t.Fatal("closed chat is still present in the tab inventory")
	}
	restarted := newAgentSessionManager(s)
	s.agentSessions = restarted
	t.Cleanup(restarted.Close)
	if listed() {
		t.Fatal("a restart resurrected the retired tab")
	}
	history := call("aiVault.listSessions", nil).(map[string]any)["sessions"].([]map[string]any)
	if len(history) != 1 || history[0]["worktreeId"] != wt || history[0]["tabClosed"] != true {
		t.Fatalf("the closed tab lost its workspace history: %#v", history)
	}
	result := call("agentSession.reveal", map[string]string{"sessionId": sid, "worktree": "not-the-chat-workspace"}).(map[string]any)
	if result["ok"] != true || result["workspaceId"] != wt || !listed() {
		t.Fatalf("history did not restore the same conversation's tab: %#v", result)
	}
	restored := restarted.sessions[sid]
	restored.QueuedMessages = []queuedUserMessage{{Text: "keep this after a stale close"}}
	restarted.stopRetiredChat(t.Context(), wt, sid)
	if restored.ProviderSessionID != chat.ProviderSessionID || len(restored.Items) != 1 || restored.Items[0].Text != "Still here" || len(restored.QueuedMessages) != 1 {
		t.Fatalf("reopening or a stale stop altered the conversation: %+v", restored)
	}
}
