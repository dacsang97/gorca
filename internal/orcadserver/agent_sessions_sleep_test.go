package orcadserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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
		SessionID: "chat", WorktreeID: "target", Agent: "codex", Status: "idle",
		CodexThreadID: "thread-original", ProviderSessionID: "thread-original", ToolToken: "relay-token",
		Items: []*agentRenderItem{{ID: "saved-reply", Text: "saved conversation"}},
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
	if loaded == nil || loaded.CodexThreadID != "thread-original" || loaded.ProviderSessionID != "thread-original" ||
		len(loaded.Items) != 1 || loaded.Items[0].Text != "saved conversation" || loaded.ToolToken != "" || m.toolTokens["relay-token"] != nil {
		t.Fatalf("chat did not reopen with the original identity and history: %+v", loaded)
	}

	// A fresh provider must receive thread/resume and acknowledge it before turn/start.
	if err := os.RemoveAll(filepath.Join(reopened.relayRoot, rec.SessionID)); err != nil {
		t.Fatal(err)
	}
	relayDir := startAgentSessionSleepTestRelay(t, ctx, reopened, rec.SessionID)
	if err := reopened.writeTurnInputToRelay(ctx, rec.SessionID, relayDir, "codex", "new-message", "continue", nil); err != nil {
		t.Fatal(err)
	}
	waitForAgentSessionSleepTest(t, ctx, func() bool {
		_, err := os.Stat(filepath.Join(relayDir, "resume-observed"))
		return err == nil
	})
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
		attached := false
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var frame struct {
				Method string `json:"method"`
				Params struct {
					ThreadID string `json:"threadId"`
				} `json:"params"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
				t.Fatal(err)
			}
			switch frame.Method {
			case "thread/resume":
				attached = frame.Params.ThreadID == "thread-original"
				if attached {
					fmt.Println(`{"id":2,"result":{"thread":{"id":"thread-original"}}}`)
				}
			case "turn/start":
				if !attached || frame.Params.ThreadID != "thread-original" {
					t.Fatal("turn started without the original thread")
				}
				if err := os.WriteFile(filepath.Join(dir, "resume-observed"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if scanner.Err() != nil {
			t.Fatal(scanner.Err())
		}
		os.Exit(0)
	}
}
