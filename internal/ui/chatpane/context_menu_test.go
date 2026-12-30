package chatpane

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func snapshotWithProvider(t *testing.T, provID string, rows ...obj) []byte {
	t.Helper()
	return raw(t, obj{
		"type": "snapshot", "sessionId": "sess-1", "fence": 3,
		"page": obj{
			"sessionId": "sess-1", "epoch": testEpoch, "agent": "omp", "providerSessionId": provID,
			"items": rows, "hasOlder": false, "working": false, "queuedMessages": []obj{},
		},
	})
}

func TestChatContextMenuActionsAndIDs(t *testing.T) {
	s := newChat(t, snapshotWithProvider(t, "prov-abc-123",
		row("kickoff", 1, obj{"kind": "message", "role": "user", "origin": "bot-created", "blocks": text("setup")}),
		row("u1", 2, userMsg("Review PR #42"), inTurn("t1")),
		row("t1", 3, obj{"kind": "turn", "turnId": "t1", "state": "completed", "outcome": "success", "durationMs": 4000}),
		row("r1", 4, obj{"kind": "message", "role": "reasoning", "blocks": text("internal thought"), "state": "completed"}, inTurn("t1")),
		row("tool1", 5, tool("bash", obj{"command": "gh pr view 42"}, "completed", "ok"), inTurn("t1")),
		row("a1", 6, assistantMsg("PR #42 looks clean.", false), inTurn("t1")),
	))
	var handoffCtx, contSession, contAgent, contProv string
	var splitRight, splitDown int
	var toasts []string
	cb := &Callbacks{
		Palette: theme.Dark,
		OnHandOff: func(_, ctx string) {
			handoffCtx = ctx
		},
		OnContinueInTerminal: func(sid, agent, provID string) {
			contSession, contAgent, contProv = sid, agent, provID
		},
		OnSplitRight: func() { splitRight++ },
		OnSplitDown:  func() { splitDown++ },
		OnToast:      func(msg string) { toasts = append(toasts, msg) },
	}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()

	// Right-click opens full menu matching Orca's items.
	tester.RightClickAt(ui.Point{X: 200, Y: 180})
	tester.Frame()
	wantItems := []string{
		"Find in chat",
		"Hand off to agent",
		"Copy Context",
		"Continue with Terminal Agent",
		"Split Right",
		"Split Down",
		"Copy Session ID",
		"Copy GOrca Session ID",
	}
	for _, want := range wantItems {
		if !tester.HasText(want) {
			t.Fatalf("context menu lacks %q: %v", want, tester.Texts())
		}
	}
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	savePNG(t, "chat-context-menu-dark", tester)

	// Copy GOrca Session ID (keeps the orca_session_id: mailbox prefix on the clipboard).
	if err := tester.Click("Copy GOrca Session ID"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "orca_session_id:sess-1" {
		t.Fatalf("orca session id clipboard = %q", got)
	}

	// Copy Session ID.
	tester.RightClickAt(ui.Point{X: 200, Y: 180})
	tester.Frame()
	if err := tester.Click("Copy Session ID"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "prov-abc-123" {
		t.Fatalf("session id clipboard = %q", got)
	}

	// Copy Context skips bot-created kickoff and internal reasoning.
	tester.RightClickAt(ui.Point{X: 200, Y: 180})
	tester.Frame()
	if err := tester.Click("Copy Context"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	copied := tester.Clipboard()
	if !strings.Contains(copied, "Review PR #42") || !strings.Contains(copied, "gh pr view 42") || !strings.Contains(copied, "PR #42 looks clean.") {
		t.Fatalf("copied context missing content: %q", copied)
	}
	if strings.Contains(copied, "internal thought") || strings.Contains(copied, "setup") {
		t.Fatalf("copied context leaked hidden rows: %q", copied)
	}

	// Hand off, Continue in terminal, Split Right, Split Down.
	for _, step := range []struct {
		label string
		check func() bool
	}{
		{"Hand off to agent", func() bool { return strings.Contains(handoffCtx, "Review PR #42") }},
		{"Continue with Terminal Agent", func() bool { return contSession == "sess-1" && contAgent == "omp" && contProv == "prov-abc-123" }},
		{"Split Right", func() bool { return splitRight == 1 }},
		{"Split Down", func() bool { return splitDown == 1 }},
	} {
		tester.RightClickAt(ui.Point{X: 200, Y: 180})
		tester.Frame()
		if err := tester.Click(step.label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if !step.check() {
			t.Fatalf("%s did not run expected callback", step.label)
		}
	}

	// Find in chat opens prompt outline.
	tester.RightClickAt(ui.Point{X: 200, Y: 180})
	tester.Frame()
	if err := tester.Click("Find in chat"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.outline.open.Peek() {
		t.Fatal("Find in chat did not open prompt outline")
	}
	if len(toasts) < 3 {
		t.Fatalf("expected copy confirmation toasts, got %v", toasts)
	}
}

func TestChatContextMenuHidesProviderItemsWhenMissing(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil, row("u1", 1, userMsg("Hello"))))
	tester := pane(t, s, &Callbacks{
		Palette:              theme.Dark,
		OnContinueInTerminal: func(string, string, string) {},
	}, 720, 520)
	tester.Frame()
	tester.RightClickAt(ui.Point{X: 200, Y: 180})
	tester.Frame()
	if tester.HasText("Copy Session ID") || tester.HasText("Continue in terminal") || tester.HasText("Continue with Terminal Agent") {
		t.Fatalf("menu offered provider actions without provider session id: %v", tester.Texts())
	}
	if !tester.HasText("Copy GOrca Session ID") || !tester.HasText("Copy Context") || !tester.HasText("Find in chat") {
		t.Fatalf("menu missing base actions: %v", tester.Texts())
	}
}
