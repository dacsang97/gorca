package orcadserver

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestClaudeResetPromptDoesNotStartTurn(t *testing.T) {
	m := newAgentSessionManager(&runtimeServer{root: t.TempDir()})
	rec := &persistedAgentSession{SessionID: "chat", Agent: "claude", Status: "idle"}
	m.sessions[rec.SessionID] = rec
	for _, text := range []string{"/clear", " /reset\targs", "/new\nchat"} {
		params, err := json.Marshal(map[string]string{"sessionId": rec.SessionID, "text": text})
		if err != nil {
			t.Fatal(err)
		}
		req := localrpc.Request{Method: "agent.send", Params: params}
		if _, rpcErr, handled := m.dispatch(t.Context(), nil, req); !handled || rpcErr == nil || rpcErr.Code != "invalid_argument" {
			t.Fatalf("%q: handled=%t err=%v", text, handled, rpcErr)
		}
		if rec.Status != "idle" || rec.AwaitingTurnEnd || len(rec.Items) != 0 {
			t.Fatalf("%q changed the chat: %+v", text, rec)
		}
	}
	for _, text := range []string{"/Clear", "/cleanup", "Explain /clear"} {
		if err := rejectClaudeResetPrompt("claude", text); err != nil {
			t.Fatalf("ordinary prompt %q rejected: %v", text, err)
		}
	}
	if err := rejectClaudeResetPrompt("codex", "/clear"); err != nil {
		t.Fatalf("non-Claude prompt rejected: %v", err)
	}
}

func TestAgentSessionSleepWorkspaceWire(t *testing.T) {
	m := newAgentSessionManager(&runtimeServer{root: t.TempDir()})
	req := localrpc.Request{Method: "agentSession.sleepWorkspace", Params: json.RawMessage(`{"workspaceId":"empty"}`)}
	result, rpcErr, handled := m.dispatch(context.Background(), nil, req)
	if !handled || rpcErr != nil {
		t.Fatalf("empty workspace rejected: handled=%t error=%v", handled, rpcErr)
	}
	data, err := json.Marshal(result)
	if err != nil || string(data) != `{"stoppedSessionIds":[],"failedSessionIds":[]}` {
		t.Fatalf("unexpected wire response: %s (%v)", data, err)
	}
	req.Params = json.RawMessage(`{"workspaceId":"empty","markAsleep":true}`)
	if _, rpcErr, _ := m.dispatch(context.Background(), nil, req); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("expected invalid_argument to negotiate unmarked stop, got %v", rpcErr)
	}
}

func TestAgentSessionSleepWorkspaceStopsRelayAndPreservesResume(t *testing.T) {
	server := &runtimeServer{root: t.TempDir()}
	m := newAgentSessionManager(server)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	rec := &persistedAgentSession{
		Schema: sessionSchema, SessionID: "chat", WorktreeID: "target", Agent: "codex", Status: "idle",
		ProviderSessionID: "thread-original", ToolToken: "relay-token",
		Items: []*agentRenderItem{{ID: "saved-reply", Kind: rowAssistant, Text: "saved conversation"}},
	}
	m.sessions[rec.SessionID] = rec
	m.toolTokens[rec.ToolToken] = map[string]string{"ORCA_AGENT_SESSION_ID": rec.SessionID}
	m.sessions["busy"] = &persistedAgentSession{SessionID: "busy", WorktreeID: "target", Status: "running", QueuedMessages: []queuedUserMessage{{Text: "keep this"}}}
	m.sessions["uncertain"] = &persistedAgentSession{SessionID: "uncertain", WorktreeID: "target", Status: "idle"}
	m.sessions["other"] = &persistedAgentSession{SessionID: "other", WorktreeID: "other", Status: "running"}
	if err := os.Mkdir(filepath.Join(m.relayRoot, "uncertain"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.saveSessionLocked(rec); err != nil {
		t.Fatal(err)
	}
	startAgentSessionSleepTestRelay(t, ctx, m, rec.SessionID)
	result, rpcErr := m.sleepWorkspace(ctx, "target")
	if rpcErr != nil || !reflect.DeepEqual(result.StoppedSessionIDs, []string{"chat"}) ||
		!reflect.DeepEqual(result.FailedSessionIDs, []string{"busy", "uncertain"}) ||
		!reflect.DeepEqual(result.Failures, []agentSessionSleepFailure{{"busy", "stop-unverifiable"}, {"uncertain", "stop-unverifiable"}}) {
		t.Fatalf("unexpected stop receipts: %+v (%v)", result, rpcErr)
	}
	if m.sessions["busy"].QueuedMessages[0].Text != "keep this" || m.sessions["other"].Status != "running" {
		t.Fatal("sleep mutated an ineligible chat")
	}
	reopened := newAgentSessionManager(server)
	loaded := reopened.sessions[rec.SessionID]
	if loaded == nil || loaded.ProviderSessionID != "thread-original" ||
		len(loaded.Items) != 1 || loaded.Items[0].Text != "saved conversation" || loaded.ToolToken != "" || m.toolTokens["relay-token"] != nil {
		t.Fatalf("chat did not reopen with the original identity and history: %+v", loaded)
	}
	// The next turn's provider is told to continue that conversation.
	if resume := chatOptions(loaded).ResumeID; resume != "thread-original" {
		t.Fatalf("next turn would resume %q", resume)
	}
}

// After an update, recovery ends the relays the old build left behind: those of chats at rest,
// which resume on their next turn, and those whose chat is gone. A chat with work keeps its own.
func TestRecoveryEndsRelaysAnUpdateLeftBehind(t *testing.T) {
	gorcad := filepath.Join(t.TempDir(), "gorcad")
	if err := os.WriteFile(gorcad, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	server := &runtimeServer{root: t.TempDir(), orcadBinary: gorcad}
	old := newAgentSessionManager(server)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	workers := map[string]relayWorkerMeta{}
	for _, id := range []string{"rest", "busy", "deleted"} {
		rec := &persistedAgentSession{
			Schema: sessionSchema, SessionID: id, WorktreeID: "target", Agent: "codex", Status: "idle",
			ProviderSessionID: "thread-" + id, ToolToken: "token-" + id, DriverState: json.RawMessage(`{}`),
		}
		if id == "busy" {
			rec.Status, rec.AwaitingTurnEnd, rec.ActiveTurnID = "running", true, "turn"
		}
		old.sessions[id] = rec
		dir := startAgentSessionSleepTestRelay(t, ctx, old, id)
		old.stopRelayTailer(id)
		if id != "deleted" {
			if err := old.saveSessionLocked(rec); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := os.ReadFile(filepath.Join(dir, "relay-meta.json"))
		if err != nil {
			t.Fatal(err)
		}
		var worker relayWorkerMeta
		if err := json.Unmarshal(raw, &worker); err != nil {
			t.Fatal(err)
		}
		workers[id] = worker
	}
	providerRuns := func(id string) bool {
		return orcad.IsSameLiveProcess(workers[id].ChildPID, workers[id].ChildStartedAt)
	}
	recoverWith := func(builtAt time.Time) *agentSessionManager {
		if err := os.Chtimes(gorcad, builtAt, builtAt); err != nil {
			t.Fatal(err)
		}
		m := newAgentSessionManager(server)
		m.startRecovery(ctx)
		server.botWork.Wait()
		t.Cleanup(func() {
			for id := range workers {
				m.stopRelayTailer(id)
			}
			m.Close()
		})
		return m
	}

	// The same build restarted: only the deleted chat's relay has no owner.
	same := recoverWith(time.Now().Add(-time.Hour))
	waitForAgentSessionSleepTest(t, ctx, func() bool { return !providerRuns("deleted") })
	if _, err := os.Stat(filepath.Join(same.relayRoot, "deleted")); !os.IsNotExist(err) {
		t.Fatalf("the deleted chat's relay folder: %v", err)
	}
	if !providerRuns("rest") || !providerRuns("busy") {
		t.Fatal("a restart on the same build ended a chat's agent")
	}
	for id := range workers {
		same.stopRelayTailer(id)
	}

	updated := recoverWith(time.Now().Add(time.Hour))
	waitForAgentSessionSleepTest(t, ctx, func() bool { return !providerRuns("rest") })
	if !providerRuns("busy") {
		t.Fatal("the update ended a working chat's agent")
	}
	rec := updated.sessions["rest"]
	if rec.ToolToken != "" || updated.toolTokens["token-rest"] != nil || chatOptions(rec).ResumeID != "thread-rest" {
		t.Fatalf("the chat at rest cannot resume cleanly: %+v", rec)
	}
}

func startAgentSessionSleepTestRelay(t *testing.T, ctx context.Context, m *agentSessionManager, id string) string {
	t.Helper()
	dir := filepath.Join(m.relayRoot, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestAgentSessionSleepHelper$"}
	launch, err := json.Marshal(relayLaunchSpec{
		SessionID: id, Provider: "codex", Command: binary, Args: args,
		Env: map[string]string{"GORCA_SLEEP_TEST_MODE": "provider", "GORCA_SLEEP_TEST_DIR": dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "launch.json"), launch, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "GORCA_SLEEP_TEST_MODE=relay", "GORCA_SLEEP_TEST_DIR="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	waitForAgentSessionSleepTest(t, ctx, func() bool {
		_, err := os.Stat(filepath.Join(dir, "relay-meta.json"))
		return err == nil
	})
	m.ensureRelayTailer(ctx, id, dir)
	return dir
}

func waitForAgentSessionSleepTest(t *testing.T, ctx context.Context, ready func() bool) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestAgentSessionSleepHelper(t *testing.T) {
	dir := os.Getenv("GORCA_SLEEP_TEST_DIR")
	switch os.Getenv("GORCA_SLEEP_TEST_MODE") {
	case "relay":
		if err := RunAgentRelayWorker(dir); err != nil {
			t.Fatal(err)
		}
	case "provider":
		// An idle provider: it leaves when its input closes, as sleep expects.
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
}
