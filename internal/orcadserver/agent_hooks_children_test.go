package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestAgentHookChildRowsHoldPaneAndClear(t *testing.T) {
	s, ptys, _, worktree := newTestAgentHookEnv(t)
	ctx := context.Background()
	if _, err := s.agentHooks.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	const handle = "term_children"
	auth := registerSimulatedPTY(t, s, ptys, handle, "inc", "tab", worktree, t.TempDir(), 3011)
	send := func(kind, session, id, state string, want int) {
		t.Helper()
		ev := agenthooks.EventRequest{
			Version: agenthooks.ProtocolVersion, Provider: agenthooks.ProviderClaude,
			Kind: kind, SessionID: session, ChildID: id, ChildState: state, ChildLabel: "Reviewer",
		}
		if got := s.agentHooks.IngestEvent(ctx, auth, ev); got != want {
			t.Fatalf("%s %s: HTTP %d, want %d", kind, id, got, want)
		}
	}
	rows := func() []orcarpc.WorktreeAgentRow {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "rows", Method: "worktree.ps", Params: json.RawMessage(`{}`)})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Worktrees []orcarpc.WorktreePSSummary `json:"worktrees"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		for _, wt := range result.Worktrees {
			if wt.WorktreeID == worktree {
				return wt.Agents
			}
		}
		t.Fatal("fixture workspace not found")
		return nil
	}
	send(agenthooks.KindPromptStart, "root", "", "", http.StatusOK)
	send(agenthooks.KindChildUpdate, "wrong-root", "foreign", "working", http.StatusAccepted)
	send(agenthooks.KindChildUpdate, "root", "child", "working", http.StatusOK)
	send(agenthooks.KindTurnEnd, "root", "", "", http.StatusOK)
	got := rows()
	if len(got) != 2 || got[0].PaneKey != "tab:tab" || got[0].State != "working" ||
		got[1].ParentPaneKey != got[0].PaneKey || got[1].Address != "" || got[1].DisplayName != "Reviewer" {
		t.Fatalf("wrong parent/child projection: %+v", got)
	}
	send(agenthooks.KindChildUpdate, "root", "child", "done", http.StatusOK)
	if got := rows(); len(got) != 1 || got[0].State != "done" {
		t.Fatalf("parent should settle once the last child ends: %+v", got)
	}
}

func TestAgentHookNamedTeammateIdleSettlesPane(t *testing.T) {
	b := paneHookBinding{persistedPaneHookBinding: persistedPaneHookBinding{
		Active: true, AgentType: agenthooks.ProviderClaude, ActiveSessionID: "root",
		State: "done", ChildCompletionPending: true,
		Children: []paneHookChild{{ID: "areview-fast-aabb", State: "working"}},
	}}
	ev := agenthooks.EventRequest{
		Provider: agenthooks.ProviderClaude, ChildState: "idle", ChildTeammateName: "review",
	}
	if accepted, _, _ := b.applyChildUpdate(ev, "root"); accepted {
		t.Fatal("name prefix matched a different teammate")
	}
	ev.ChildTeammateName = "review-fast"
	if accepted, publish, alert := b.applyChildUpdate(ev, "root"); !accepted || !publish || alert != "done" ||
		len(b.Children) != 1 || b.Children[0].State != "idle" {
		t.Fatalf("last idle teammate should stay listed and release the pane: %+v, alert %q", b.Children, alert)
	}
}

// Claude's built-in web-fetch helper runs tool hooks under its own agent_id but never
// sends SubagentStart or SubagentStop.
func TestAgentHookClaudeHelperWithoutLifecycleLeavesNoRow(t *testing.T) {
	m := &agentHookManager{}
	b := &paneHookBinding{}
	apply := func(kind, id, state string, tool bool) (bool, string) {
		t.Helper()
		_, publish, alert := m.applyEventLocked(b, agenthooks.EventRequest{
			Version: agenthooks.ProtocolVersion, Provider: agenthooks.ProviderClaude, Kind: kind,
			SessionID: "root", ChildID: id, ChildState: state, ChildLabel: "web-fetch", ChildToolActivity: tool,
		})
		return publish, alert
	}
	child := agenthooks.KindChildUpdate

	apply(agenthooks.KindPromptStart, "", "", false)
	apply(child, "fetch", "working", true)
	if len(b.Children) != 0 {
		t.Fatalf("tool activity alone created a row: %+v", b.Children)
	}

	// A helper that needs the user must stay visible until it is answered.
	apply(child, "fetch", "waiting", true)
	if len(b.Children) != 1 || b.Children[0].State != "waiting" {
		t.Fatalf("permission request is hidden: %+v", b.Children)
	}
	if publish, _ := apply(child, "fetch", "working", true); !publish || len(b.Children) != 0 {
		t.Fatalf("answered helper stayed listed: %+v", b.Children)
	}

	// A denied request may send nothing more; the finished turn clears it and still alerts.
	apply(child, "fetch", "waiting", true)
	if _, alert := apply(agenthooks.KindTurnEnd, "", "", false); alert != "done" || len(b.Children) != 0 {
		t.Fatalf("finished turn kept the helper: %+v, alert %q", b.Children, alert)
	}

	// Rows left by builds that listed every helper have no start evidence.
	b.Children = []paneHookChild{{ID: "stale", State: "working", Label: "web-fetch"}}
	if publish, _ := apply(agenthooks.KindPromptStart, "", "", false); !publish || len(b.Children) != 0 {
		t.Fatalf("stale row survived the next prompt: %+v", b.Children)
	}

	// Subagents with a real start keep their row through tool calls and the lead's turn end.
	apply(child, "worker", "working", false)
	apply(child, "worker", "waiting", true)
	apply(child, "worker", "working", true)
	if _, alert := apply(agenthooks.KindTurnEnd, "", "", false); alert != "" || len(b.Children) != 1 || b.Children[0].State != "working" {
		t.Fatalf("started subagent was lost: %+v, alert %q", b.Children, alert)
	}
	if _, alert := apply(child, "worker", "done", false); alert != "done" || len(b.Children) != 0 {
		t.Fatalf("stopped subagent should settle the pane: %+v, alert %q", b.Children, alert)
	}
}
