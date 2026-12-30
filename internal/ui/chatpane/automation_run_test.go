package chatpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestAutomationRunRetrySurvivesJournalUpdates(t *testing.T) {
	run := obj{"runId": "run-1", "automation": obj{"id": "a", "name": "Report", "bot": obj{"botId": "b"}}, "trigger": "scheduled", "wait": obj{"kind": "deadline", "at": 500}}
	card := obj{"kind": "automation-run-not-started", "run": run, "text": "original prompt", "error": "Chat unavailable", "actsFor": []obj{{"kind": "owner"}}}
	s := newChat(t, snapshot(t, false, nil, row("k", 1, kickoffMsg()), row("failed", 2, card)))
	calls := 0
	var finish func(error)
	cb := Callbacks{Palette: theme.Light, BotName: rx.Const("Scout"), OnSendRunAgain: func(sid, id string, done func(error)) {
		if sid != s.SessionID || id != "run-1" {
			t.Errorf("wrong destination: %q %q", sid, id)
		}
		calls++
		finish = done
	}}
	tt := pane(t, s, &cb, 520, 660)
	settled(tt)
	if err := tt.Click("Couldn't start Report"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	settled(tt)
	if !tt.HasText("Chat unavailable") || !tt.HasText("original prompt") {
		t.Fatal(tt.Texts())
	}
	savePNG(t, "bot-run-retry", tt)
	if err := tt.Click("Send again"); err != nil || calls != 1 {
		t.Fatal(err, calls, tt.Texts())
	}
	// A second client can settle the card before our RPC returns.
	msg := userMsg("original prompt")
	msg["origin"], msg["automationRun"] = "automation-run", run
	s.feed(batch(t, testEpoch, false, row("msg", 3, msg, inTurn("t")), row("t", 4, obj{"kind": "turn", "state": "completed", "outcome": "success"}), row("quiet", 5, assistantMsg("NO_REPLY", false), inTurn("t"))))
	settled(tt)
	if !tt.HasText("Sent again") || tt.HasText("Send again") || !tt.HasText("Scheduled · Report") || tt.HasText("Nothing to report") || len(s.tl.prompts) != 0 {
		t.Fatal(tt.Texts(), s.tl.prompts)
	}
	finish(nil)
	settled(tt)
	checkReactive(t, tt)
}
