package orcadserver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestAgentWaitUsesExactTurnEvidence(t *testing.T) {
	rec := &persistedAgentSession{SessionID: "chat", Epoch: "a", Fence: 7, Status: "idle", Items: []*agentRenderItem{{ID: "send", TurnID: "first", Kind: "user", SendReceipt: &agentChatAdmission{SessionID: "chat", OperationID: "send", Epoch: "a", Fence: 7}}}}
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{"chat": rec}}
	check := func(status, outcome string) {
		t.Helper()
		got := m.waitForAgentSend(t.Context(), "send", time.Millisecond)
		if got["status"] != status || outcome != "" && got["outcome"] != outcome {
			t.Fatalf("want %s %s, got %v", status, outcome, got)
		}
	}
	recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{TurnID: "later", Status: "completed"})
	check("unproven", "")
	rec.ActiveTurnID = "first"
	rec.AwaitingTurnEnd = true
	check("timed_out", "")
	rec.AwaitingTurnEnd = false
	recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{TurnID: "first", Status: "failed"})
	check("done", "failure")
	rec.Fence++
	check("fenced", "")
}

func TestChatConversationFilterAndHistory(t *testing.T) {
	rec := &persistedAgentSession{SessionID: "chat", WorktreeID: "repo::/workspace", WorktreePath: "/workspace", Agent: "codex", Status: "idle", Items: []*agentRenderItem{{Kind: "user", Role: "user", Text: "question"}, {Kind: "assistant", Role: "assistant", Text: "reply"}}}
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{"chat": rec}}
	call := func(method, params string) map[string]any {
		t.Helper()
		result, err := m.chatConversation(localrpc.Request{Method: method, Params: json.RawMessage(params)})
		if err != nil {
			t.Fatal(err)
		}
		return result.(map[string]any)
	}
	if rows := call("agent.list", `{"worktreeId":"repo::/workspace","state":"done"}`)["agents"].([]map[string]any); len(rows) != 1 || rows[0]["lastAssistantMessage"] != "reply" {
		t.Fatalf("agent rows: %v", rows)
	}
	if rows := call("agent.list", `{"state":"working"}`)["agents"].([]map[string]any); len(rows) != 0 {
		t.Fatalf("unexpected active rows: %v", rows)
	}
	reply := call("agent.read", `{"id":"chat","limit":1}`)
	entries := reply["entries"].([]map[string]any)
	if len(entries) != 1 || entries[0]["text"] != "reply" || reply["limited"] != true {
		t.Fatalf("history: %v", reply)
	}
}
