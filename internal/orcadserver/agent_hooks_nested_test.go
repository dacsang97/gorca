package orcadserver

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

// useProcessTable makes process lookups read the given parent → children table.
func useProcessTable(t *testing.T, byParent map[uint32][]procSnapshotEntry) {
	t.Helper()
	procCacheMu.Lock()
	prevSnap, prevAt := procCacheSnap, procCacheAt
	procCacheSnap = procSnapshot{byPP: byParent}
	procCacheAt = time.Now().Add(time.Hour)
	procCacheMu.Unlock()
	t.Cleanup(func() {
		procCacheMu.Lock()
		procCacheSnap, procCacheAt = prevSnap, prevAt
		procCacheMu.Unlock()
	})
}

// An agent that the pane's agent runs as a subprocess (omp calling `agy acp`
// or `claude -p`) reports hooks with the pane's credentials. It must not
// become the pane's agent or retire the session of the agent that owns it.
func TestAgentHookNestedAgentDoesNotTakeOverPane(t *testing.T) {
	const shell, omp, tool, nested = 100, 200, 300, 400
	useProcessTable(t, map[uint32][]procSnapshotEntry{
		shell: {{pid: omp, comm: "omp", args: "omp"}},
		omp:   {{pid: tool, comm: "bash", args: "bash -c probe"}},
		tool:  {{pid: nested, comm: "agy", args: "agy acp"}},
	})
	b := &paneHookBinding{persistedPaneHookBinding: persistedPaneHookBinding{IncarnationID: "inc", Generation: 1, PID: shell}}
	m := &agentHookManager{enabled: true, generation: 1, byHandle: map[string]*paneHookBinding{"term": b}}

	own := agenthooks.EventRequest{
		Provider: agenthooks.ProviderOmp, Kind: agenthooks.KindSessionStart,
		SessionID: "omp-session", PiSessionEpoch: 1, Seq: 1, AgentPID: omp,
	}
	if accepted, _, _ := m.applyEventLocked(b, own); !accepted || b.AgentType != agenthooks.ProviderOmp {
		t.Fatalf("the pane's own agent was refused: accepted=%t agent=%q", accepted, b.AgentType)
	}
	for _, kind := range []string{agenthooks.KindSessionStart, agenthooks.KindPromptStart, agenthooks.KindTurnEnd} {
		ev := agenthooks.EventRequest{
			Provider: agenthooks.ProviderAntigravity, Kind: kind, SessionID: "agy-conversation",
			AgentPID: nested, HasUserInput: true, TitleSource: "Run the shell command: echo hello",
		}
		if accepted, _, _ := m.applyEventLocked(b, ev); accepted {
			t.Fatalf("nested %s was accepted", kind)
		}
	}
	if b.AgentType != agenthooks.ProviderOmp || b.ActiveSessionID != "omp-session" ||
		len(b.RetiredSessionIDs) != 0 || b.FirstDerivedTitle != "" {
		t.Fatalf("nested agent changed the pane: agent=%q session=%q retired=%v title=%q",
			b.AgentType, b.ActiveSessionID, b.RetiredSessionIDs, b.FirstDerivedTitle)
	}
	// The owner keeps reporting for the session it started.
	working := agenthooks.EventRequest{
		Provider: agenthooks.ProviderOmp, Kind: agenthooks.KindWorking,
		SessionID: "omp-session", PiSessionEpoch: 1, Seq: 2, AgentPID: omp,
	}
	if accepted, _, _ := m.applyEventLocked(b, working); !accepted || b.State != "working" {
		t.Fatalf("owner lost its session: accepted=%t state=%q", accepted, b.State)
	}
}

// The pane's agent is found wherever it sits above the nested one: behind a
// launcher shell (Git Bash on Windows roots a pane at one), or as the pane's
// root process itself.
func TestAgentHookNestedAgentIsRefusedInEveryPaneLayout(t *testing.T) {
	const root, launcher, omp, tool, nested = 100, 150, 200, 300, 400
	for name, table := range map[string]map[uint32][]procSnapshotEntry{
		"launcher shell": {
			50:       {{pid: root, comm: "bash", args: "bash --login"}},
			root:     {{pid: launcher, comm: "bash", args: "bash"}},
			launcher: {{pid: omp, comm: "omp", args: "omp"}},
			omp:      {{pid: tool, comm: "bash", args: "bash -c probe"}},
			tool:     {{pid: nested, comm: "claude", args: "claude -p hi"}},
		},
		"agent is the pane root": {
			50:   {{pid: root, comm: "omp", args: "omp"}},
			root: {{pid: tool, comm: "bash", args: "bash -c probe"}},
			tool: {{pid: nested, comm: "claude", args: "claude -p hi"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			useProcessTable(t, table)
			b := &paneHookBinding{persistedPaneHookBinding: persistedPaneHookBinding{
				IncarnationID: "inc", Generation: 1, PID: root,
				AgentType: agenthooks.ProviderOmp, ActiveSessionID: "omp-session", Active: true, State: "working",
			}}
			m := &agentHookManager{enabled: true, generation: 1, byHandle: map[string]*paneHookBinding{"term": b}}
			ev := agenthooks.EventRequest{
				Provider: agenthooks.ProviderClaude, Kind: agenthooks.KindPromptStart,
				SessionID: "claude-session", TurnID: "t1", AgentPID: nested,
			}
			if accepted, _, _ := m.applyEventLocked(b, ev); accepted || b.AgentType != agenthooks.ProviderOmp {
				t.Fatalf("nested agent took the pane: accepted=%t agent=%q", accepted, b.AgentType)
			}
		})
	}
}

// The same agent started as the pane's own job, after another one, takes the pane.
func TestAgentHookPaneJobAgentTakesOverPane(t *testing.T) {
	const shell, agy, helper = 100, 400, 500
	useProcessTable(t, map[uint32][]procSnapshotEntry{
		shell: {{pid: agy, comm: "agy", args: "agy"}},
		agy:   {{pid: helper, comm: "sh", args: "sh -c hook"}},
	})
	// Reported by the agent itself, or by a helper process below it.
	for _, pid := range []int{agy, helper} {
		b := &paneHookBinding{persistedPaneHookBinding: persistedPaneHookBinding{
			IncarnationID: "inc", Generation: 1, PID: shell,
			AgentType: agenthooks.ProviderOmp, ActiveSessionID: "omp-session", Active: true, State: "done",
		}}
		m := &agentHookManager{enabled: true, generation: 1, byHandle: map[string]*paneHookBinding{"term": b}}
		ev := agenthooks.EventRequest{
			Provider: agenthooks.ProviderAntigravity, Kind: agenthooks.KindPromptStart,
			SessionID: "agy-conversation", AgentPID: pid, HasUserInput: true,
		}
		if accepted, _, _ := m.applyEventLocked(b, ev); !accepted || b.AgentType != agenthooks.ProviderAntigravity {
			t.Fatalf("pid %d: accepted=%t agent=%q", pid, accepted, b.AgentType)
		}
	}
}

// A binding an older build let a nested agent claim is told apart by the
// process it recorded: that process is the pane's real agent.
func TestStoredBindingOfNestedAgentIsRecognized(t *testing.T) {
	const shell, omp, pi = 100, 200, 250
	useProcessTable(t, map[uint32][]procSnapshotEntry{
		shell: {{pid: omp, comm: "omp", args: "omp"}, {pid: pi, comm: "pi", args: "pi"}},
	})
	for _, tc := range []struct {
		agent  string
		pid    int
		nested bool
	}{
		{agenthooks.ProviderAntigravity, omp, true},
		{agenthooks.ProviderClaude, omp, true},
		{agenthooks.ProviderOmp, omp, false},
		// Omp reports for a process that reads as pi.
		{agenthooks.ProviderOmp, pi, false},
		// A process that is gone says nothing.
		{agenthooks.ProviderAntigravity, 999, false},
	} {
		got := boundToNestedAgent(persistedPaneHookBinding{AgentType: tc.agent, AgentPID: tc.pid})
		if got != tc.nested {
			t.Errorf("%s bound to pid %d: nested=%t, want %t", tc.agent, tc.pid, got, tc.nested)
		}
	}
}
