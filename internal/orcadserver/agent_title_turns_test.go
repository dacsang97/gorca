package orcadserver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Orca's title-derived rows report a hookless agent at rest as idle
// (worktree-title-derived-agent-rows.ts:187 and :267-276), and its title completion observer
// announces a finished turn only on a working -> rest edge
// (agent-completion-title-observer.ts:82-104).
func TestHooklessAgentRestsIdleUntilATurnEnds(t *testing.T) {
	s := &runtimeServer{}
	longAgo := time.Now().Add(-time.Hour).UnixMilli()
	resolve := func(title string) *detectedTerminalAgent {
		t.Helper()
		return resolveLiveTerminalAgentForServer(s,
			ptyhost.Session{SessionID: "term_claude", IsAlive: true, LastTitle: title},
			orcarpc.TerminalInfo{Handle: "term_claude", LaunchAgent: "claude", StartedAtMS: longAgo})
	}
	expect := func(step, title, want string) {
		t.Helper()
		det := resolve(title)
		if det == nil || det.AgentType != "claude" || det.State != want {
			t.Fatalf("%s: %q -> %+v, want claude %s", step, title, det, want)
		}
	}

	expect("launched, never seen working", "✳ Claude Code", "idle")
	expect("turn running", "⠂ Fix the sidebar", "working")
	expect("permission prompt", "claude - action required", "waiting")
	expect("still running after the answer", "⠐ Fix the sidebar", "working")
	expect("turn finished", "✳ Fix the sidebar", "done")
	expect("finished turn stays done at rest", "✳ Fix the sidebar", "done")
	expect("next turn", "◐ Next task", "working")
	expect("next turn finished", "✳ Next task", "done")

	// A bare shell title between agent titles proves nothing about the turn.
	expect("working again", "⠂ Third task", "working")
	s.titleTurnTracker().observe("term_claude", "zsh")
	expect("agent title returns at rest", "✳ Third task", "done")
}

// Title changes from the PTY host's meta events arm completion even when nobody polls the
// pane while the turn runs.
func TestTitleTurnTrackerFollowsMetaFrames(t *testing.T) {
	tr := newTitleTurnTracker()
	meta := func(title string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"title": title, "agentStatus": ""})
		return b
	}
	tr.observeMetaFrame("h1", meta("⠂ Build the app"))
	if got := tr.restState("h1", "✳ Build the app"); got != "done" {
		t.Fatalf("rest after an observed working title = %q, want done", got)
	}
	if got := tr.restState("h2", "✳ Claude Code"); got != "idle" {
		t.Fatalf("rest without a working title = %q, want idle", got)
	}
	tr.forget("h1")
	if got := tr.restState("h1", "✳ Build the app"); got != "idle" {
		t.Fatalf("a forgotten terminal starts idle, got %q", got)
	}
	tr.observeMetaFrame("h3", json.RawMessage(`{"agentStatus":"x"}`))
	if _, ok := tr.byHandle["h3"]; ok {
		t.Fatal("a meta frame without a title must not be recorded")
	}
}

// The session tab wire has no idle state; an identity-only agent is published as a settled
// done, as Orca does (orca-runtime-mobile-agent-status-title-truthfulness.test.ts:168-196).
func TestTabAgentStatusPublishesIdleAsSettledDone(t *testing.T) {
	entry := buildTabAgentStatusEntry(&detectedTerminalAgent{AgentType: "claude", State: "idle"}, "tab", "leaf", "h", "wt", 1)
	if entry == nil || entry.State != "done" || entry.AgentType != "claude" {
		t.Fatalf("tab entry = %+v, want claude done", entry)
	}
	if !isValidAgentStatusState(entry.State) {
		t.Fatalf("tab entry state %q is not a wire state", entry.State)
	}
	monitoring := &detectedTerminalAgent{AgentType: "antigravity", State: "working", WorkingMode: "monitoring"}
	if e := buildTabAgentStatusEntry(monitoring, "tab", "leaf", "h", "wt", 1); e.State != "working" || e.WorkingMode != "monitoring" {
		t.Fatalf("monitoring tab entry = %+v", e)
	}
	if got := agentProcessStatus(monitoring); got != "monitoring" {
		t.Fatalf("sidebar status = %q, want monitoring", got)
	}
}
