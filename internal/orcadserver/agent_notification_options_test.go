package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

// Expectations follow Orca's buildNotificationOptions (src/main/ipc/notification-options.ts).
func TestAgentNotificationOptionsMatchOrcaWording(t *testing.T) {
	cases := []struct {
		name        string
		req         agentNotificationRequest
		title, body string
	}{
		{
			name:  "finished turn previews the reply",
			req:   agentNotificationRequest{RepoLabel: "gorca", WorktreeLabel: "feat/menu", AgentType: "claude", AgentState: "done", AgentLastAssistant: "All done.\n\nShipped  it."},
			title: "gorca / feat/menu - Claude finished", body: "All done. Shipped it.",
		},
		{
			name:  "reply wins over tool",
			req:   agentNotificationRequest{WorktreeLabel: "main", AgentType: "codex", AgentState: "done", AgentToolName: "Bash", AgentToolInput: "make", AgentLastAssistant: "Built."},
			title: "main - Codex finished", body: "Built.",
		},
		{
			name:  "needs input shows the tool and its input",
			req:   agentNotificationRequest{RepoLabel: "gorca", AgentType: "pi", AgentState: "blocked", AgentToolName: "bash", AgentToolInput: "rm -rf build"},
			title: "gorca - Pi needs input", body: "Using bash: rm -rf build",
		},
		{
			name:  "waiting with a tool and no input",
			req:   agentNotificationRequest{AgentType: "omp", AgentState: "waiting", AgentToolName: "ask"},
			title: "workspace - OMP needs input", body: "Using ask",
		},
		{
			name:  "input without a tool",
			req:   agentNotificationRequest{AgentState: "done", AgentToolInput: "npm test"},
			title: "workspace - Agent finished", body: "Tool input: npm test",
		},
		{
			name:  "no reply or tool falls back to the status sentence",
			req:   agentNotificationRequest{WorktreeLabel: "wt", AgentType: "antigravity", AgentState: "done"},
			title: "wt - Antigravity finished", body: "Antigravity finished.",
		},
		{
			name:  "unknown and custom agent types",
			req:   agentNotificationRequest{AgentType: "unknown", AgentState: "done"},
			title: "workspace - Agent finished", body: "Agent finished.",
		},
		{
			name:  "custom agent type passes through",
			req:   agentNotificationRequest{AgentType: "my-agent", AgentState: "working"},
			title: "workspace - my-agent working", body: "my-agent working.",
		},
		{
			name:  "failed and stopped outcomes",
			req:   agentNotificationRequest{AgentType: "claude", AgentState: "done", AgentTurnOutcome: "interruption"},
			title: "workspace - Claude failed", body: "Claude failed.",
		},
		{
			name:  "cancelled turn reads stopped",
			req:   agentNotificationRequest{AgentType: "claude", AgentState: "done", AgentTurnOutcome: "cancellation"},
			title: "workspace - Claude stopped", body: "Claude stopped.",
		},
		{
			name:  "a prompt alone is an agent snapshot",
			req:   agentNotificationRequest{AgentPrompt: "fix it"},
			title: "workspace - Agent finished", body: "Agent finished.",
		},
		{
			name:  "title-only completion without an agent snapshot",
			req:   agentNotificationRequest{RepoLabel: "gorca", WorktreeLabel: "main", TerminalTitle: "✳ Claude Code"},
			title: "Task complete in main", body: "gorca · ✳ Claude Code",
		},
		{
			name:  "fallback without a repository",
			req:   agentNotificationRequest{WorktreeLabel: "main", TerminalTitle: "✳ Claude Code"},
			title: "Task complete in main", body: "✳ Claude Code",
		},
		{
			name:  "fallback with nothing known",
			req:   agentNotificationRequest{},
			title: "Task complete in workspace", body: "A coding agent finished working.",
		},
		{
			name:  "fallback with a repository only",
			req:   agentNotificationRequest{RepoLabel: "gorca"},
			title: "Task complete in workspace", body: "gorca",
		},
	}
	for _, c := range cases {
		title, body := buildAgentNotificationOptions(c.req)
		if title != c.title || body != c.body {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, title, body, c.title, c.body)
		}
	}
}

func TestAgentNotificationTextTruncation(t *testing.T) {
	long := strings.Repeat("a", 300)
	_, body := buildAgentNotificationOptions(agentNotificationRequest{AgentState: "done", AgentLastAssistant: long})
	if want := strings.Repeat("a", 179) + "…"; body != want {
		t.Fatalf("reply preview = %q (%d), want 179 chars and an ellipsis", body, len([]rune(body)))
	}
	// The title context is capped at 80 per label and again once joined.
	title, _ := buildAgentNotificationOptions(agentNotificationRequest{
		RepoLabel: strings.Repeat("r", 50), WorktreeLabel: strings.Repeat("w", 50), AgentType: "claude", AgentState: "done",
	})
	if want := strings.Repeat("r", 50) + " / " + strings.Repeat("w", 26) + "… - Claude finished"; title != want {
		t.Fatalf("title = %q, want %q", title, want)
	}
	// The tool name is capped at 60 and its input at 180.
	_, body = buildAgentNotificationOptions(agentNotificationRequest{
		AgentState: "blocked", AgentToolName: strings.Repeat("t", 70), AgentToolInput: strings.Repeat("i", 200),
	})
	if want := "Using " + strings.Repeat("t", 59) + "…: " + strings.Repeat("i", 179) + "…"; body != want {
		t.Fatalf("tool body = %q", body)
	}
	// An agent type label is capped at 40.
	title, _ = buildAgentNotificationOptions(agentNotificationRequest{AgentType: strings.Repeat("x", 45), AgentState: "done"})
	if want := "workspace - " + strings.Repeat("x", 39) + "… finished"; title != want {
		t.Fatalf("agent label title = %q", title)
	}
	// Lengths count UTF-16 code units and a cut never splits a surrogate pair.
	if got := normalizeNotificationText(strings.Repeat("😀", 5), 6); got != "😀😀…" {
		t.Fatalf("surrogate-safe cut = %q", got)
	}
	if got := normalizeNotificationText(strings.Repeat("😀", 3), 6); got != "😀😀😀" {
		t.Fatalf("text at the limit is kept whole: %q", got)
	}
	// JavaScript white space, including no-break and BOM, collapses; trim applies to both ends.
	if got := normalizeNotificationText("\ufeff a\u00a0\u2028 b\t\n", 10); got != "a b" {
		t.Fatalf("white space collapse = %q", got)
	}
}

// A Pi or Oh My Pi turn end brings its final reply to shared status and to the alert, worded
// as Orca words hook alerts; a later prompt clears it, and the turn's tool words alerts that
// have no reply.
func TestPiFamilyFinalReplyReachesStatusAndAlert(t *testing.T) {
	t.Setenv("ORCA_MOBILE_PUSH_MODE", "disabled")
	s, ptys, _, wtID := newTestAgentHookEnv(t)
	s.mobileNotifications = newMobileNotifications(s)
	ctx := context.Background()
	if _, err := s.agentHooks.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	repoLabel, worktreeLabel := s.notificationWorkspaceLabels(wtID, "unused")
	if repoLabel == "" || worktreeLabel == "" || worktreeLabel == "unused" {
		t.Fatalf("workspace labels = %q / %q", repoLabel, worktreeLabel)
	}
	wsContext := repoLabel + " / " + worktreeLabel
	n := s.mobileNotifications

	for i, tc := range []struct{ provider, label string }{
		{agenthooks.ProviderPi, "Pi"},
		{agenthooks.ProviderOmp, "OMP"},
	} {
		handle := "term_" + tc.provider
		const leaf = "7d1e2f3a-4b5c-4d6e-8f70-81a2b3c4d5e6"
		auth := registerSimulatedPTY(t, s, ptys, handle, "inc_"+tc.provider, leaf, wtID, t.TempDir(), uint32(5100+i))
		seq := uint64(0)
		send := func(ev agenthooks.EventRequest) []mobileNotification {
			t.Helper()
			seq++
			ev.Version, ev.Provider, ev.SessionID, ev.Seq = agenthooks.ProtocolVersion, tc.provider, tc.provider+"_sess", seq
			body, _ := json.Marshal(ev)
			n.mu.Lock()
			clear(n.last)
			since := n.seq
			n.mu.Unlock()
			if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51200", auth, body); rr.Code != http.StatusOK {
				t.Fatalf("%s %s: HTTP %d", tc.provider, ev.Kind, rr.Code)
			}
			return n.missed(since, nil)
		}
		sess := ptys.sessions[handle]
		status := func() *detectedTerminalAgent { return s.agentHooks.LookupStatus(sess) }

		send(agenthooks.EventRequest{Kind: agenthooks.KindSessionStart})
		send(agenthooks.EventRequest{Kind: agenthooks.KindPromptStart, RunGen: 1, TitleSource: "SECRET_PROMPT_" + tc.provider})
		send(agenthooks.EventRequest{Kind: agenthooks.KindWorking, RunGen: 1, ToolName: "bash", ToolInput: "npm test"})
		alerts := send(agenthooks.EventRequest{Kind: agenthooks.KindTurnEnd, RunGen: 1, LastAssistantMessage: "  Tests pass.\r\n\r\n\r\nShip it.  "})
		if st := status(); st == nil || st.State != "done" || st.LastAssistantMessage != "Tests pass.\n\nShip it." {
			t.Fatalf("%s status after turn end = %+v", tc.provider, st)
		}
		ps, _ := json.Marshal(s.buildWorktreePS(ctx, wtID))
		if want, _ := json.Marshal("Tests pass.\n\nShip it."); !strings.Contains(string(ps), `"lastAssistantMessage":`+string(want)) {
			t.Fatalf("%s worktree.ps does not share the reply: %s", tc.provider, ps)
		}
		if len(alerts) != 1 || alerts[0].Title != wsContext+" - "+tc.label+" finished" || alerts[0].Body != "Tests pass. Ship it." ||
			alerts[0].AgentState != "finished" || alerts[0].PaneKey != leaf+":"+leaf {
			t.Fatalf("%s finished alert = %+v", tc.provider, alerts)
		}

		send(agenthooks.EventRequest{Kind: agenthooks.KindPromptStart, RunGen: 2})
		if st := status(); st == nil || st.LastAssistantMessage != "" {
			t.Fatalf("%s reply survived the next prompt: %+v", tc.provider, st)
		}
		alerts = send(agenthooks.EventRequest{Kind: agenthooks.KindBlocked, RunGen: 2, ToolName: "bash", ToolInput: "rm -rf build"})
		if len(alerts) != 1 || alerts[0].Title != wsContext+" - "+tc.label+" needs input" || alerts[0].Body != "Using bash: rm -rf build" {
			t.Fatalf("%s needs-input alert = %+v", tc.provider, alerts)
		}
		// A turn that ends without a reply is worded from the last tool it used, as Orca's
		// row keeps its tool fields through the turn end.
		send(agenthooks.EventRequest{Kind: agenthooks.KindWorking, RunGen: 2})
		alerts = send(agenthooks.EventRequest{Kind: agenthooks.KindTurnEnd, RunGen: 2})
		if len(alerts) != 1 || alerts[0].Title != wsContext+" - "+tc.label+" finished" || alerts[0].Body != "Using bash: rm -rf build" {
			t.Fatalf("%s reply-less finished alert = %+v", tc.provider, alerts)
		}
		for _, a := range n.missed(0, nil) {
			if strings.Contains(a.Title+a.Body, "SECRET_PROMPT") {
				t.Fatalf("an alert carried the prompt: %+v", a)
			}
		}
	}
}
