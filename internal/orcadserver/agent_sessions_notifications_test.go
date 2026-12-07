package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStructuredRelayMobileNotifications(t *testing.T) {
	const pane = "structured-agent-session-chat:31e06f7d-89fe-499a-ae6c-0affe198748c"
	for _, tc := range []struct {
		agent, ack, approval, question, stale, failed, success string
	}{
		{
			agent:    "claude",
			approval: `{"type":"control_request","request_id":"approve","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"git status"}}}`,
			question: `{"type":"control_request","request_id":"ask","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[]}}}`,
			stale:    `{"type":"result","subtype":"success","session_id":"other","uuid":"old-result"}`,
			failed:   `{"type":"result","subtype":"error_during_execution","session_id":"provider","is_error":true}`,
			success:  `{"type":"result","subtype":"success","session_id":"provider","uuid":"result"}`,
		},
		{
			agent:    "codex",
			ack:      `{"id":"local-turn","result":{"turn":{"id":"provider-turn"}}}`,
			approval: `{"id":3,"method":"item/commandExecution/requestApproval","params":{"threadId":"provider","turnId":"provider-turn","command":"git status"}}`,
			question: `{"id":4,"method":"item/tool/requestUserInput","params":{"threadId":"provider","turnId":"provider-turn","questions":[]}}`,
			stale:    `{"method":"turn/completed","params":{"threadId":"provider","turn":{"id":"old-turn","status":"completed"}}}`,
			failed:   `{"method":"turn/completed","params":{"threadId":"provider","turn":{"id":"provider-turn","status":"failed"}}}`,
			success:  `{"method":"turn/completed","params":{"threadId":"provider","turn":{"id":"provider-turn","status":"completed"}}}`,
		},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			scenarios := []string{"live", "failed", "cancelled", "relay-exit", "replay", "live-after-replay"}
			if tc.agent == "codex" {
				scenarios = append(scenarios, "rejected")
			}
			for _, scenario := range scenarios {
				t.Run(scenario, func(t *testing.T) {
					s := &runtimeServer{root: t.TempDir()}
					s.mobileNotifications = newMobileNotifications(s)
					m := newAgentSessionManager(s)
					t.Cleanup(m.Close)
					rec := &persistedAgentSession{
						SessionID: "chat", WorktreeID: "workspace", Agent: tc.agent, Status: "running",
						ActiveTurnID: "local-turn", AwaitingTurnEnd: true, ProviderSessionID: "provider",
						CodexThreadID: "provider", PendingPrompts: make(map[string]*pendingPromptState),
						CodexStartTracked: tc.agent == "codex",
					}
					m.sessions[rec.SessionID] = rec
					path := filepath.Join(s.root, "stdout.ndjson")
					var spool strings.Builder
					var replayBytes int64
					feed := func(line string) {
						t.Helper()
						if line == "" {
							return
						}
						spool.WriteString(line)
						spool.WriteByte('\n')
						if err := os.WriteFile(path, []byte(spool.String()), 0o600); err != nil {
							t.Fatal(err)
						}
						m.drainRelaySpoolOnce(rec.SessionID, path, replayBytes)
					}
					// Expire the common sink's cooldown between inputs to exercise the producer's own dedup.
					expireCooldown := func() {
						s.mobileNotifications.mu.Lock()
						clear(s.mobileNotifications.last)
						s.mobileNotifications.mu.Unlock()
					}
					var want []string
					wantStatus := "idle"
					if scenario != "rejected" {
						feed(tc.ack)
					}
					switch scenario {
					case "live":
						feed(tc.approval)
						for _, prompt := range rec.PendingPrompts {
							prompt.Resolved = true
						}
						expireCooldown()
						feed(tc.approval)
						for _, prompt := range rec.PendingPrompts {
							if !prompt.Resolved {
								t.Fatal("duplicate provider request reopened a resolved prompt")
							}
						}
						feed(tc.question)
						feed(tc.stale)
						if rec.Status != "running" {
							t.Fatalf("stale completion settled the active turn: %s", rec.Status)
						}
						feed(tc.success)
						expireCooldown()
						feed(tc.success)
						want = []string{"needs-input", "needs-input", "finished"}
					case "failed":
						feed(tc.failed)
					case "rejected":
						feed(`{"id":"local-turn","error":{"code":-32602,"message":"turn rejected"}}`)
						feed(tc.ack)
						feed(tc.question)
						feed(tc.success)
						wantStatus = "error"
					case "cancelled":
						rec.Status = "idle" // The cancel RPC leaves AwaitingTurnEnd set until the relay settles.
						feed(tc.question)
						feed(tc.success)
					case "relay-exit":
						m.finalizeExitedRelay(rec.SessionID)
						feed(tc.success)
					case "replay", "live-after-replay":
						replayBytes = int64(spool.Len() + len(tc.question) + 1)
						if scenario == "replay" {
							replayBytes += int64(len(tc.success) + 1)
						}
						feed(tc.question)
						feed(tc.success)
						if len(rec.PendingPrompts) != 1 {
							t.Fatal("replay did not rebuild the pending prompt")
						}
						if scenario == "live-after-replay" {
							want = []string{"finished"}
						}
					}
					if rec.Status != wantStatus || rec.AwaitingTurnEnd {
						t.Fatalf("turn did not settle: status=%s awaiting=%t", rec.Status, rec.AwaitingTurnEnd)
					}
					events := s.mobileNotifications.missed(0, nil)
					if len(events) != len(want) {
						t.Fatalf("got events %+v, want states %v", events, want)
					}
					for i, event := range events {
						if event.AgentState != want[i] || event.PaneKey != pane || event.WorktreeID != "workspace" {
							t.Fatalf("event %d: %+v, want %s for %s in workspace", i, event, want[i], pane)
						}
					}
				})
			}
		})
	}
}
