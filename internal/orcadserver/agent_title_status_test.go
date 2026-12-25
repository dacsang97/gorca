package orcadserver

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestTitleAgentIdentityPiStatePrefix(t *testing.T) {
	for _, tc := range []struct{ title, agent string }{
		{"OMP > session", "omp"},
		{"◆ OMP : session", "omp"},
		{"wrapper | π ! session", "pi"},
		{"wrapper | ◆ Pi > session OMP : text", "pi"},
		{"Investigate OMP > output", ""},
		{"⠋ Investigate OMP > output", "claude"},
	} {
		if got := titleAgentIdentity(tc.title); got != tc.agent {
			t.Errorf("titleAgentIdentity(%q) = %q, want %q", tc.title, got, tc.agent)
		}
	}
}

// Expected verdicts come from Orca's detectAgentStatusFromTitle and getAgentLabel
// run over the same titles, except that quarter circles alone never name Claude.
func TestDetectAgentTitleMatchesOrcaTitleRules(t *testing.T) {
	cases := []struct {
		title, agent, status string
	}{
		// Shell, path, and hyphenated titles name no agent.
		{"zsh", "", ""},
		{"nwparker@mac: ~/orca", "", ""},
		{"opencode-blinker", "", ""},
		{"claude-scratch", "", ""},
		{"~/codex/ready", "", ""},
		{"review-14600-codex", "", ""},
		{"android build running", "", ""},
		{"/usr/local/bin/claude/notes", "", ""},
		{"agy-nightly", "", ""},
		{"Fix permission handling", "", ""},

		// Claude Code frames.
		{"✳", "claude", titleStatusIdle},
		{"✳ Claude Code", "claude", titleStatusIdle},
		{"✳ Fix codex title bug", "claude", titleStatusIdle},
		{"Claude Code", "claude", titleStatusIdle},
		{"Claude ready", "claude", titleStatusIdle},
		{"claude - action required", "claude", titleStatusPermission},
		{"Claude Code permission required", "claude", titleStatusPermission},
		{"tmux | claude - action required", "", titleStatusPermission},
		{"⠋ Claude Code", "claude", titleStatusWorking},
		{"⠂ Fix sidebar title", "claude", titleStatusWorking},
		{"◐ Claude Code", "claude", titleStatusWorking},
		{"◐ Fix sidebar title", "", titleStatusWorking},
		// A legacy prefix names Claude but, without an agent name, reports no activity.
		{". building the parser", "claude", ""},
		{"* done", "claude", ""},
		// `claude agents` is the agent manager screen, not a session.
		{"claude agents", "", ""},
		{`"/usr/local/bin/claude" agents`, "", ""},

		// Antigravity: identity by whole token or Orca's owner suffix; its
		// conversation summary never reads as a permission prompt.
		{"agy", "antigravity", titleStatusIdle},
		{"Antigravity", "antigravity", titleStatusIdle},
		{"antigravity gemini 3 pro", "antigravity", titleStatusIdle},
		{"agy - gemini 2 flash", "antigravity", titleStatusIdle},
		{"agy · Gemini 3 Pro", "antigravity", titleStatusIdle},
		{"⠋ agy", "antigravity", titleStatusWorking},
		{"Fix login bug - agy", "antigravity", titleStatusIdle},
		{"Refactor permission checks - agy", "antigravity", titleStatusIdle},
		{"agy - action required", "antigravity", titleStatusIdle},
		{"Antigravity permission required", "antigravity", titleStatusIdle},
		{"✳ agy", "claude", titleStatusIdle},

		// Gemini glyphs and keyword-bearing agent titles.
		{"✦ gemini", "gemini", titleStatusWorking},
		{"✋ Gemini CLI", "gemini", titleStatusPermission},
		{"◇ Gemini CLI", "gemini", titleStatusIdle},
		{"codex working", "codex", titleStatusWorking},
		{"codex ready", "codex", titleStatusIdle},
		{"copilot waiting", "copilot", titleStatusPermission},
		{"aider running", "aider", titleStatusWorking},
		{"zsh | ⠋ Codex", "codex", titleStatusWorking},
		{"openclaude", "openclaude", titleStatusIdle},
	}
	for _, tc := range cases {
		agent, status := detectAgentTitle(tc.title)
		if agent != tc.agent || status != tc.status {
			t.Errorf("detectAgentTitle(%q) = (%q, %q), want (%q, %q)", tc.title, agent, status, tc.agent, tc.status)
		}
	}
}

func TestAgentPresenceTracksEveryPaneInEachWorktree(t *testing.T) {
	s := &runtimeServer{terminal: &terminals{}}
	var sessions []ptyhost.Session
	for _, rec := range []orcarpc.TerminalInfo{
		{Handle: "term_a", WorktreeID: "one"},
		{Handle: "term_b", WorktreeID: "two"},
		{Handle: "term_c", WorktreeID: "one"},
	} {
		s.terminal.cacheDiskRecord(rec.Handle, rec)
		sessions = append(sessions, ptyhost.Session{SessionID: rec.Handle, IsAlive: true, LastTitle: "shell"})
	}
	before := s.agentPresenceSignatures(sessions)
	for _, i := range []int{0, 2} {
		sessions[i].LastTitle = "claude - action required"
		after := s.agentPresenceSignatures(sessions)
		if after["one"].String() == before["one"].String() || after["two"].String() != before["two"].String() {
			t.Fatalf("changing %s must change only its worktree's presence", sessions[i].SessionID)
		}
		sessions[i].LastTitle = "shell"
	}
	sessions[1].IsAlive = false
	if got := s.agentPresenceSignatures(sessions); got["two"] != nil || got["one"].String() != before["one"].String() {
		t.Fatal("closing the last pane must remove only its own worktree")
	}
}

func TestResolveLiveTerminalAgentTitleStates(t *testing.T) {
	longAgo := time.Now().Add(-time.Hour).UnixMilli()
	resolve := func(title, launch string) *detectedTerminalAgent {
		return resolveLiveTerminalAgentForServer(nil,
			ptyhost.Session{SessionID: "s1", IsAlive: true, LastTitle: title},
			orcarpc.TerminalInfo{Handle: "s1", LaunchAgent: launch, StartedAtMS: longAgo})
	}

	// A permission title needs the user; it is not a finished turn.
	if det := resolve("claude - action required", ""); det == nil || det.AgentType != "claude" || det.State != "waiting" {
		t.Fatalf("permission title = %+v, want claude waiting", det)
	}
	// A quarter-circle conversation title proves activity; the launched agent owns it.
	if det := resolve("◐ Fix sidebar title", "claude"); det == nil || det.AgentType != "claude" || det.State != "working" {
		t.Fatalf("launched pane with activity title = %+v, want claude working", det)
	}
	for _, launch := range []string{"opencode", "opencode2"} {
		if det := resolve("OC | Fix sidebar title", launch); det == nil || det.AgentType != launch || det.State != "idle" {
			t.Errorf("%s native title = %+v, want %s idle", launch, det, launch)
		}
	}
	// Free text inside a path names no agent.
	if det := resolve("android build running", ""); det != nil {
		t.Fatalf("path-like title = %+v, want no agent", det)
	}
	if det := resolve("claude agents", "claude"); det != nil {
		t.Fatalf("claude agents screen = %+v, want no agent row", det)
	}
}

func TestResolveLiveTerminalAgentOpenCode2OSCWithoutIdentity(t *testing.T) {
	sess := ptyhost.Session{
		SessionID:   "s1",
		IsAlive:     true,
		LastTitle:   "OC | Fix sidebar title",
		AgentStatus: `{"state":"working"}`,
	}
	rec := orcarpc.TerminalInfo{Handle: "s1", LaunchAgent: "opencode2"}
	if det := resolveLiveTerminalAgentForServer(nil, sess, rec); det == nil || det.AgentType != "opencode2" || det.State != "working" {
		t.Fatalf("OSC without identity = %+v, want opencode2 working", det)
	}
}

func TestAntigravityComposerBusy(t *testing.T) {
	const rule = "────────────────────"
	for _, tc := range []struct {
		name  string
		lines []string
		busy  bool
	}{
		{"live turn", []string{"⣾  Running command...", rule, "> ", rule, "esc to cancel   Gemini 3.8 Flash", "", "  "}, true},
		{"multiline draft", []string{rule, "> Draft", "  continued", rule, "esc to cancel"}, true},
		{"turn settled", []string{"⣾  Running command...", rule, ">", rule, "   Gemini 3.8 Flash"}, false},
		{"dialog hint", []string{"Select a model", "esc to cancel"}, false},
		{"task tray", []string{rule, "Background tasks", rule, "esc to cancel"}, false},
		{"old footer in output", []string{rule, ">", rule, "esc to cancel", rule, ">", rule, "   Gemini 3.8 Flash"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := antigravityComposerBusy(tc.lines); got != tc.busy {
				t.Fatalf("busy = %v, want %v", got, tc.busy)
			}
		})
	}
}
