package orcadserver

import (
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestDeleteHomeThreadGuardsSessionAndOpening(t *testing.T) {
	s, _ := newTestParityServer(t)
	m := s.agentSessions
	folder := func(params map[string]string) string {
		t.Helper()
		out, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "folderWorkspace.create", Params: mustJSON(params)})
		if err != nil {
			t.Fatal(err)
		}
		var wrap struct{ Folder struct{ ID string } }
		if err := json.Unmarshal(mustJSON(out), &wrap); err != nil || wrap.Folder.ID == "" {
			t.Fatalf("missing folder: %v", out)
		}
		return "folder:" + wrap.Folder.ID
	}
	home := folder(map[string]string{"projectGroupId": threadHomeRequest})
	other := folder(map[string]string{"name": "Home", "folderPath": t.TempDir()})
	for _, rec := range []*persistedAgentSession{
		{SessionID: "live", WorktreeID: home, TabID: "agent-session:live:new"},
		{SessionID: "history", WorktreeID: home, TabClosed: true},
		{SessionID: "bot", WorktreeID: home, Bot: &botSessionState{Home: true}},
		{SessionID: "other", WorktreeID: other},
		{SessionID: "project", WorktreeID: other, TabID: "agent-session:project:current"},
	} {
		rec.Schema = sessionSchema
		rec.Agent = "codex"
		rec.Status = "idle"
		m.sessions[rec.SessionID] = rec
		if err := m.saveSessionLocked(rec); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		sid, wt, tab  string
		closed, allow bool
	}{
		{"bot", home, "", false, false},
		{"other", other, "", false, false},
		{"other", home, "", false, false},
		{"live", home, "agent-session:live:old", false, false},
		{"live", home, "", true, false},
		{"history", home, "", true, true},
		{"live", home, "agent-session:live:new", false, true},
	} {
		_, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "agentSession.delete", Params: mustJSON(map[string]any{"homeThread": map[string]any{"sessionId": tc.sid, "worktree": tc.wt, "tabId": tc.tab, "closed": tc.closed}})})
		if (err == nil) != tc.allow || (m.sessions[tc.sid] == nil) != tc.allow {
			t.Fatalf("delete %+v: %v", tc, err)
		}
	}
	for _, tc := range []struct {
		sid, wt, tab string
		allow        bool
	}{
		{"bot", home, "", false}, {"other", home, "", false}, {"project", other, "agent-session:project:old", false}, {"project", other, "agent-session:project:current", true},
	} {
		_, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "agentSession.delete", Params: mustJSON(map[string]any{"projectThread": map[string]string{"sessionId": tc.sid, "worktree": tc.wt, "tabId": tc.tab}})})
		if (err == nil) != tc.allow || (m.sessions[tc.sid] == nil) != tc.allow {
			t.Fatalf("project delete %+v: %v", tc, err)
		}
	}
	reloaded := newAgentSessionManager(s)
	defer reloaded.Close()
	if reloaded.sessions["project"] != nil || reloaded.sessions["live"] != nil || reloaded.sessions["history"] != nil || reloaded.sessions["other"] == nil || reloaded.sessions["bot"] == nil {
		t.Fatal("wrong conversations survived restart")
	}
	if again := folder(map[string]string{"projectGroupId": threadHomeRequest}); again != home {
		t.Fatal("deletion removed Home")
	}
}
