package orcadserver

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"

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

func TestTerminalRenameDoesNotSupplyAgentEvidence(t *testing.T) {
	s := &runtimeServer{}
	sess := ptyhost.Session{SessionID: "term_renamed", IsAlive: true, LastTitle: "✳ Claude Code"}
	rec := orcarpc.TerminalInfo{Title: "bash", CustomTitle: "bash"}
	if det := resolveLiveTerminalAgentForServer(s, sess, rec); det == nil || det.AgentType != "claude" {
		t.Fatalf("live PTY title lost after rename: %+v", det)
	}

	rec.Title, rec.CustomTitle = sess.LastTitle, sess.LastTitle
	sess.LastTitle = ""
	for _, status := range []string{"", `{"state":"working"}`} {
		sess.AgentStatus = status
		if det := resolveLiveTerminalAgentForServer(s, sess, rec); det != nil {
			t.Fatalf("custom title supplied agent identity with OSC %q: %+v", status, det)
		}
	}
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
	// Only a completed turn's reply is published (Orca's completedTurnFields,
	// runtime-mobile-agent-status-projection.ts:59-79).
	finished := &detectedTerminalAgent{AgentType: "claude", State: "done", LastAssistantMessage: "All set."}
	if e := buildTabAgentStatusEntry(finished, "tab", "leaf", "h", "wt", 1); e.LastAssistantMessage != "All set." {
		t.Fatalf("done tab entry = %+v, want the reply", e)
	}
	finished.State = "working"
	if e := buildTabAgentStatusEntry(finished, "tab", "leaf", "h", "wt", 1); e.LastAssistantMessage != "" {
		t.Fatalf("working tab entry carried a reply: %+v", e)
	}
	monitoring := &detectedTerminalAgent{AgentType: "antigravity", State: "working", WorkingMode: "monitoring"}
	if e := buildTabAgentStatusEntry(monitoring, "tab", "leaf", "h", "wt", 1); e.State != "working" || e.WorkingMode != "monitoring" {
		t.Fatalf("monitoring tab entry = %+v", e)
	}
	if got := agentProcessStatus(monitoring); got != "monitoring" {
		t.Fatalf("sidebar status = %q, want monitoring", got)
	}
}

// newAnnouncingTracker returns a tracker with a short quiet window and a reader that waits
// until at least want announcements arrived (or a generous deadline passed), then lets any
// extra announcement surface before returning, so slow machines neither miss nor hide one.
func newAnnouncingTracker(t *testing.T) (*titleTurnTracker, func(want int) []string) {
	t.Helper()
	tr := newTitleTurnTracker()
	tr.quiet = 30 * time.Millisecond
	var mu sync.Mutex
	var got []string
	tr.onComplete = func(handle, title string) {
		mu.Lock()
		got = append(got, handle+"|"+title)
		mu.Unlock()
	}
	announced := func(want int) []string {
		deadline := time.Now().Add(3 * time.Second)
		for {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= want || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(10 * tr.quiet)
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
	return tr, announced
}

func TestTitleCompletionAnnouncesOncePerTurn(t *testing.T) {
	tr, announced := newAnnouncingTracker(t)
	tr.observe("h", "⠂ Claude Code")
	tr.observe("h", "⠐ Claude Code")
	tr.observe("h", "✳ Claude Code")
	if got := announced(1); len(got) != 1 || got[0] != "h|✳ Claude Code" {
		t.Fatalf("one finished turn: got %q", got)
	}
	// Rest titles after the turn end, and repeats of it, announce nothing more.
	tr.observe("h", "✳ Claude Code")
	tr.observe("h", "✳ Renamed conversation")
	if got := announced(1); len(got) != 1 {
		t.Fatalf("rest titles re-announced the turn: %q", got)
	}
	// The next turn is announced on its own.
	tr.observe("h", "⠂ Next task")
	tr.observe("h", "✳ Next task")
	if got := announced(2); len(got) != 2 {
		t.Fatalf("second turn: got %q", got)
	}
}

func TestTitleCompletionIgnoresFlickerPermissionAndShellTitles(t *testing.T) {
	tr, announced := newAnnouncingTracker(t)
	// Between tool calls the title can settle for a moment; working again inside the quiet
	// window cancels that turn end.
	tr.observe("flicker", "⠂ Build it")
	tr.observe("flicker", "✳ Build it")
	tr.observe("flicker", "⠐ Build it")
	if got := announced(0); len(got) != 0 {
		t.Fatalf("flicker announced a completion: %q", got)
	}
	tr.observe("flicker", "✳ Build it")
	if got := announced(1); len(got) != 1 {
		t.Fatalf("the real turn end after a flicker: got %q", got)
	}

	tr.observe("perm", "⠂ Deploy")
	tr.observe("perm", "claude - action required")
	tr.observe("shell", "⠂ Deploy")
	tr.observe("shell", "zsh")
	if got := announced(1); len(got) != 1 {
		t.Fatalf("permission or bare shell title announced a completion: %q", got)
	}
	if st := tr.restState("perm", "claude - action required"); st != "idle" {
		t.Fatalf("permission title row = %q", st)
	}
}

func TestTitleCompletionDefersToHookCompletion(t *testing.T) {
	tr, announced := newAnnouncingTracker(t)
	tr.observe("h", "⠂ Claude Code")
	tr.noteHookCompletion("h")
	// The hook's working-title replay inside the guard opens no turn, and the rest title that
	// follows announces nothing: hooks already reported this turn.
	tr.observe("h", "⠐ Claude Code")
	tr.observe("h", "✳ Claude Code")
	if got := announced(0); len(got) != 0 {
		t.Fatalf("title lane duplicated a hook completion: %q", got)
	}
	// A turn end already pending is dropped when the hook reports it first.
	tr.now = func() time.Time { return time.Now().Add(time.Hour) }
	tr.observe("h", "⠂ Later task")
	tr.observe("h", "✳ Later task")
	tr.noteHookCompletion("h")
	if got := announced(0); len(got) != 0 {
		t.Fatalf("pending title completion survived the hook's: %q", got)
	}
}

func TestTitleCompletionDoesNotFireAfterRestart(t *testing.T) {
	tr, announced := newAnnouncingTracker(t)
	// A fresh daemon first sees panes already at rest: no turn was observed, nothing ends.
	tr.observe("h", "✳ Claude Code")
	tr.observeMetaFrame("h", json.RawMessage(`{"title":"✳ Fix the sidebar"}`))
	if st := tr.restState("h", "✳ Fix the sidebar"); st != "idle" {
		t.Fatalf("restored pane row = %q, want idle", st)
	}
	if got := announced(0); len(got) != 0 {
		t.Fatalf("restart announced a completion: %q", got)
	}
}

// End to end: a hookless turn end sends one alert through the hook alert path, worded as
// Orca words a title-only completion ("Task complete in <worktree>", repository and pane
// title), while a pane whose hooks own the turn gets none from titles.
func TestHooklessTurnEndSendsMobileAlert(t *testing.T) {
	s, ptyHarness, _, wtID := newTestAgentHookEnv(t)
	s.mobileNotifications = newMobileNotifications(s)
	_, _ = s.agentHooks.SetEnabled(t.Context(), true)
	tr := s.titleTurnTracker()
	tr.quiet = 30 * time.Millisecond
	const leaf = "3f2a1b4c-5d6e-4f70-8a9b-0c1d2e3f4a5b"
	registerSimulatedPTY(t, s, ptyHarness, "term_plain", "inc_plain", leaf, wtID, t.TempDir(), 4001)
	hookAuth := registerSimulatedPTY(t, s, ptyHarness, "term_hooked", "inc_hooked", "tab_hooked", wtID, t.TempDir(), 4002)

	setTitle := func(handle, title string) {
		t.Helper()
		sess := ptyHarness.sessions[handle]
		sess.LastTitle = title
		ptyHarness.upsert(sess)
		tr.observe(handle, title)
	}
	alerts := func(want int) []mobileNotification {
		deadline := time.Now().Add(3 * time.Second)
		for len(s.mobileNotifications.missed(0, nil)) < want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(10 * tr.quiet)
		return s.mobileNotifications.missed(0, nil)
	}

	setTitle("term_plain", "⠂ Claude Code")
	setTitle("term_plain", "✳ Claude Code")
	got := alerts(1)
	if len(got) != 1 || got[0].AgentState != "finished" || got[0].WorktreeID != wtID || got[0].PaneKey != leaf+":"+leaf {
		t.Fatalf("hookless turn end alerts = %+v", got)
	}
	repoLabel, worktreeLabel := s.notificationWorkspaceLabels(wtID, "unused")
	if repoLabel == "" || got[0].Title != "Task complete in "+worktreeLabel || got[0].Body != repoLabel+" · ✳ Claude Code" {
		t.Fatalf("hookless alert wording = %q / %q (labels %q, %q)", got[0].Title, got[0].Body, repoLabel, worktreeLabel)
	}

	start, _ := json.Marshal(agenthooks.EventRequest{Version: 1, Provider: agenthooks.ProviderClaude, Kind: agenthooks.KindPromptStart, SessionID: "s_hooked", TurnID: "p1"})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:52100", hookAuth, start); rr.Code != http.StatusOK {
		t.Fatalf("hook prompt start: %d", rr.Code)
	}
	setTitle("term_hooked", "⠂ Claude Code")
	setTitle("term_hooked", "✳ Claude Code")
	if got := alerts(1); len(got) != 1 {
		t.Fatalf("title lane alerted for a hook-owned turn: %+v", got)
	}
}
