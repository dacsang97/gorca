package orcadserver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChatTerminalForkGuards(t *testing.T) {
	r := &persistedAgentSession{
		SessionID: "session", WorktreeID: "work", Epoch: "epoch", TabID: "opening", Agent: "codex", ProviderSessionID: "thread-9",
		Items:          []*agentRenderItem{{Kind: rowUser, Text: "saved"}},
		QueuedMessages: []queuedUserMessage{{MessageID: "waiting"}},
	}
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{"session": r}}
	for agent, command := range map[string]string{
		"codex": "codex fork 'thread-9'", "omp": "omp --fork='thread-9'",
	} {
		r.Agent = agent
		f, err := m.terminalForkSource("session")
		if err != nil || len(f.Queue) != 1 || f.Queue[0] != "waiting" {
			t.Fatalf("missing prompt warning: %+v %v", f, err)
		}
		launch, err := m.terminalForkLaunch("id:work", f)
		if err != nil || launch.Command != command || launch.Worktree != "id:work" || launch.LaunchAgent != agent {
			t.Fatalf("wrong fork: %+v %v", launch, err)
		}
		if len(r.QueuedMessages) != 1 || r.ProviderSessionID != "thread-9" {
			t.Fatal("fork changed the source chat")
		}
	}
	f, _ := m.terminalForkSource("session")
	for _, mutate := range []func(*persistedAgentSession){
		func(s *persistedAgentSession) { s.TabClosed = true },
		func(s *persistedAgentSession) { s.Items = nil },
		func(s *persistedAgentSession) { s.RewoundProviderID = s.ProviderSessionID },
		func(s *persistedAgentSession) { s.TabID = "reopened" },
		func(s *persistedAgentSession) { s.WorkspaceRemoved = true },
		func(s *persistedAgentSession) { s.Epoch = "rewound" },
		func(s *persistedAgentSession) { s.ProviderSessionID = "replaced" },
		func(s *persistedAgentSession) { s.QueuedMessages = []queuedUserMessage{{MessageID: "new"}} },
	} {
		copy := *r
		mutate(&copy)
		m.sessions["session"] = &copy
		if _, err := m.terminalForkLaunch("id:work", f); err == nil {
			t.Fatal("launched after the source changed")
		}
	}
	m.sessions["session"] = r
	for _, id := range []string{"", "--last", "a'b", "a\nexit", "../other", "a;ls", "$(id)"} {
		r.ProviderSessionID = id
		if _, err := m.terminalForkSource("session"); err == nil {
			t.Fatalf("unsafe provider ID accepted: %q", id)
		}
	}
	r.Agent = "pi"
	r.ProviderSessionID = filepath.Join(t.TempDir(), "a'b $(echo bad).jsonl")
	if _, err := m.terminalForkSource("session"); err == nil {
		t.Fatal("missing Pi transcript accepted")
	}
	writeTranscript := func(data string) {
		t.Helper()
		if err := os.WriteFile(r.ProviderSessionID, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, data := range []string{"", "not json", `{"type":"message","id":"wrong"}`} {
		writeTranscript(data)
		if _, err := m.terminalForkSource("session"); err == nil {
			t.Fatal("invalid Pi transcript accepted")
		}
	}
	writeTranscript(`{"type":"session","id":"original"}`)
	pi, err := m.terminalForkSource("session")
	if err != nil {
		t.Fatal(err)
	}
	launch, err := m.terminalForkLaunch("id:work", pi)
	_, kind := ResolvePTYStartupShell("")
	if err != nil || launch.Command != "pi --fork "+QuoteStartupArg(r.ProviderSessionID, kind) {
		t.Fatalf("unsafe Pi launch: %+v %v", launch, err)
	}
	writeTranscript(`{"type":"session","id":"different"}`)
	if _, err := m.terminalForkLaunch("id:work", pi); err == nil {
		t.Fatal("launched a replaced Pi transcript")
	}
	for _, id := range []string{"--last", "relative.jsonl", "/file\nx.jsonl", "/bad.txt"} {
		if validTerminalForkID("pi", id) {
			t.Fatalf("invalid transcript accepted: %q", id)
		}
	}
}
