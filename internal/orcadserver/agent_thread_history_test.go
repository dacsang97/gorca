package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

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
		QueuedMessages: []queuedUserMessage{{Text: "queued before closing"}}, ToolToken: "attached-provider",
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
	listed := func() string {
		t.Helper()
		return threadTabInWorkspace(t, s, wt, sid)
	}
	firstTab := listed()
	if firstTab == "" {
		t.Fatal("open conversation is missing from its workspace")
	}
	closeParams := func(id string) map[string]string {
		return map[string]string{"worktree": "id:" + wt, "tabId": id, "reason": "user"}
	}
	call("session.tabs.close", closeParams(firstTab))
	if listed() != "" {
		t.Fatal("closed chat is still present in the tab inventory")
	}
	restarted := newAgentSessionManager(s)
	s.agentSessions = restarted
	t.Cleanup(restarted.Close)
	if listed() != "" {
		t.Fatal("a restart resurrected the retired tab")
	}
	history := call("aiVault.listSessions", nil).(map[string]any)["sessions"].([]map[string]any)
	if len(history) != 1 || history[0]["worktreeId"] != wt || history[0]["tabClosed"] != true {
		t.Fatalf("the closed tab lost its workspace history: %#v", history)
	}
	reveal := func() string {
		t.Helper()
		result := call("agentSession.reveal", map[string]string{"sessionId": sid, "worktree": "not-the-chat-workspace"}).(map[string]any)
		id := listed()
		if result["ok"] != true || result["workspaceId"] != wt || id == "" {
			t.Fatalf("history did not restore the same conversation's tab: %#v", result)
		}
		return id
	}
	secondTab := reveal()
	call("session.tabs.close", closeParams(secondTab))
	thirdTab := reveal()
	if firstTab == secondTab || secondTab == thirdTab || firstTab == thirdTab {
		t.Fatalf("different openings reused the same tab: %q, %q, %q", firstTab, secondTab, thirdTab)
	}
	reloaded := newAgentSessionManager(s)
	s.agentSessions = reloaded
	t.Cleanup(reloaded.Close)
	for _, stale := range []string{firstTab, "agent-session:" + sid, secondTab, secondTab} {
		_, err := s.dispatch(t.Context(), nil, localrpc.Request{Method: "session.tabs.close", Params: mustJSON(closeParams(stale))})
		if err == nil || err.Code != "stale_tab" || listed() != thirdTab {
			t.Fatalf("stale close for %q affected the current opening %q: %v", stale, thirdTab, err)
		}
	}
	restored := reloaded.sessions[sid]
	if restored.ProviderSessionID != chat.ProviderSessionID || restored.ToolToken != "attached-provider" ||
		len(restored.Items) != 1 || restored.Items[0].Text != "Still here" ||
		len(restored.QueuedMessages) != 1 || restored.QueuedMessages[0].Text != "queued before closing" {
		t.Fatalf("closing and reopening altered the conversation or its pending work: %+v", restored)
	}
	for _, tab := range []string{secondTab, thirdTab} {
		_, err := s.dispatch(t.Context(), nil, localrpc.Request{Method: "agentSession.delete", Params: mustJSON(map[string]any{"projectThread": map[string]string{"sessionId": sid, "worktree": wt, "tabId": tab}})})
		if tab == secondTab {
			if err == nil || err.Code != "stale_tab" || listed() != thirdTab {
				t.Fatalf("stale delete affected current chat: %v", err)
			}
		} else if err != nil || listed() != "" || reloaded.sessions[sid] != nil {
			t.Fatalf("project chat was not removed: %v", err)
		}
	}
}

func threadTabInWorkspace(t *testing.T, s *runtimeServer, wt, sid string) string {
	t.Helper()
	out, err := s.dispatch(t.Context(), nil, localrpc.Request{
		Method: "session.tabs.list", Params: mustJSON(map[string]string{"worktree": "id:" + wt}),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tab := range out.(orcarpc.SessionTabsSnapshot).Tabs {
		if tab.SessionID == sid {
			return tab.ID
		}
	}
	return ""
}

func TestThreadsRemovedWorktreeDoesNotRebindHistoryAtSameID(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	s, _ := newTestParityServer(t)
	s.catalog.server = s
	m := s.agentSessions
	t.Cleanup(m.Close)
	repoPath := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if _, stderr, err := runGitCommand(t.Context(), repoPath, 10*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
	}
	git("init", "-b", "main")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": repoPath}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	create := func() orcarpc.WorktreeInfo {
		return call("worktree.create", orcarpc.WorktreeCreateParams{Repo: "id:" + repo.ID, Name: "replacement"}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	}
	wt := create()
	const sid = "old-conversation"
	old := &persistedAgentSession{
		Schema: sessionSchema, SessionID: sid, WorktreeID: wt.ID, WorktreePath: wt.Path, Agent: "codex", TabClosed: true,
		Items: []*agentRenderItem{{ID: "kept", Kind: rowAssistant, Text: "Old checkout's journal"}},
	}
	m.sessions[sid] = old
	if err := m.saveSessionLocked(old); err != nil {
		t.Fatal(err)
	}
	call("worktree.rm", map[string]string{"worktree": "id:" + wt.ID})
	replacement := create()
	if replacement.ID != wt.ID {
		t.Fatalf("fixture did not recreate the same workspace identity: %q != %q", replacement.ID, wt.ID)
	}
	restarted := newAgentSessionManager(s)
	t.Cleanup(restarted.Close)
	s.agentSessions = restarted
	out := call("agentSession.reveal", map[string]string{"sessionId": sid}).(map[string]any)
	if out["ok"] != false || threadTabInWorkspace(t, s, replacement.ID, sid) != "" {
		t.Fatalf("old conversation rebound to replacement workspace: %#v", out)
	}
	history := call("aiVault.listSessions", nil).(map[string]any)["sessions"].([]map[string]any)
	if len(history) != 1 || history[0]["worktreeId"] != "" || history[0]["sessionId"] != sid {
		t.Fatalf("history must retain the journal without advertising a workspace route: %#v", history)
	}
	preserved := restarted.sessions[sid]
	if preserved == nil || !preserved.WorkspaceRemoved || preserved.WorktreeID != wt.ID || len(preserved.Items) != 1 || preserved.Items[0].Text != "Old checkout's journal" {
		t.Fatalf("removal didn't persist the detached journal: %+v", preserved)
	}
}
