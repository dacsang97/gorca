package orcadserver

import (
	"strings"
	"testing"
)

func TestAutomationResultNoteFormattingAndPreamble(t *testing.T) {
	n := makeAutomationResultNote(automationResultNote{
		AutomationID:   "auto-1",
		AutomationName: "PR Watch",
		BotName:        "OrcaBot",
		RunID:          "run-1",
		Trigger:        "event",
		Outcome:        "finished",
		Result:         "  First line  \nSecond line",
		At:             1_700_000_000_000,
	})
	if got := automationResultNoteText(n); got != "PR Watch finished: First line" {
		t.Fatalf("unexpected text: %q", got)
	}
	if n.Trigger != "event" || n.Outcome != "finished" {
		t.Fatalf("unexpected trigger/outcome: %+v", n)
	}

	var notes []*automationResultNote
	for i := range 12 {
		notes = append(notes, makeAutomationResultNote(automationResultNote{
			AutomationID:   "auto-1",
			AutomationName: "Check",
			BotName:        "OrcaBot",
			RunID:          string(rune('a' + i)),
			Result:         "ok",
			At:             int64(1_700_000_000_000 + i*1000),
		}))
	}
	p := automationResultsPreamble(notes)
	if !strings.Contains(p, "12 automation results arrived") {
		t.Fatalf("missing count header: %s", p)
	}
	if !strings.Contains(p, "+2 earlier results") {
		t.Fatalf("missing earlier count: %s", p)
	}
}

func TestTakesAutomationResultNote(t *testing.T) {
	yes := true
	no := false
	if !takesAutomationResultNote(&automationBotTarget{RunsIn: "new", ResultsTo: "chat"}) {
		t.Fatal("expected nil letBotReact to leave passive note")
	}
	if !takesAutomationResultNote(&automationBotTarget{RunsIn: "new", ResultsTo: "chat", LetBotReact: &no}) {
		t.Fatal("expected false letBotReact to leave passive note")
	}
	if takesAutomationResultNote(&automationBotTarget{RunsIn: "new", ResultsTo: "chat", LetBotReact: &yes}) {
		t.Fatal("expected true letBotReact to wake bot via mail")
	}
	if takesAutomationResultNote(&automationBotTarget{RunsIn: "chat", ResultsTo: "chat"}) {
		t.Fatal("expected runsIn=chat not to leave note")
	}
}

func TestClaimAutomationResultNotesOnce(t *testing.T) {
	const sid = "home-1"
	m := &agentSessionManager{
		dir:      t.TempDir(),
		sessions: map[string]*persistedAgentSession{},
		batches:  map[string]*sessionBatch{},
	}
	rec := &persistedAgentSession{SessionID: sid}
	m.sessions[sid] = rec

	note := makeAutomationResultNote(automationResultNote{
		AutomationID:   "auto-1",
		AutomationName: "Nightly",
		BotName:        "OrcaBot",
		RunID:          "run-42",
		Result:         "All green",
		At:             1_700_000_000_000,
	})
	if err := m.appendAutomationResultNote(sid, note); err != nil {
		t.Fatalf("append note: %v", err)
	}
	if err := m.appendAutomationResultNote(sid, note); err != nil {
		t.Fatalf("duplicate append: %v", err)
	}
	if len(rec.Items) != 1 {
		t.Fatalf("expected 1 deduplicated item, got %d", len(rec.Items))
	}

	m.mu.Lock()
	first := m.claimAutomationResultNotesLocked(sid, rec, "msg-user-1")
	second := m.claimAutomationResultNotesLocked(sid, rec, "msg-user-2")
	m.mu.Unlock()

	if !strings.Contains(first, "Nightly, finished: All green") {
		t.Fatalf("expected first claim to carry note, got %q", first)
	}
	if second != "" {
		t.Fatalf("expected second claim to be empty, got %q", second)
	}
	if rec.Items[0].AutomationResult.ReadWith != "msg-user-1" {
		t.Fatalf("expected readWith=msg-user-1, got %q", rec.Items[0].AutomationResult.ReadWith)
	}
}
