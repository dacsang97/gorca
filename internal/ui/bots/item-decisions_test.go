package bots

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestItemSendIncludesVisibleChoices(t *testing.T) {
	var replies []ItemReply
	cb := Callbacks{}
	cb.OnDecisionReply = func(_ Bot, _ Item, _ string, reply ItemReply, _ func()) { replies = append(replies, reply) }
	s, tt, click := rightPanelTester(t, Bot{ID: "r", Name: "Research"}, 405, cb)
	s.Details["r"] = &Detail{Items: []Item{{Number: 239, Title: "Review samples", QuestionEvent: 40, Status: "needs_you", Questions: []Question{
		{Text: "Which samples?", Multi: true, Options: []string{"Ambient | Loop for ten minutes", "Focus"}},
		{Text: "When?", Slot: 1, Options: []string{"Today", "Later"}},
	}}}}
	s.Rev.Touch()
	settle(tt)
	click("Review samples")
	click("Ambient")
	click("Other answer")
	tt.Type("Birds")
	settle(tt)
	click("Next")
	click("Other answer 2")
	tt.Type("Tomorrow")
	settle(tt)
	click("Change")
	if len(replies) != 0 || !tt.HasText("When? → Tomorrow") || slices.Contains(tt.Texts(), "Next") {
		t.Fatal(tt.Texts())
	}
	click("Focus")
	click("Send")
	if len(replies) != 1 || replies[0].Text != "Which samples? → Ambient, Focus, Birds\nWhen? → Tomorrow" {
		t.Fatalf("lost in-progress changes: %+v", replies)
	}
	checkReactive(t, tt)
}

func TestItemDecisionSteps(t *testing.T) {
	b := Bot{ID: "research", Name: "Research", MachineID: "local"}
	var sent []ItemReply
	var success func()
	cb := Callbacks{}
	cb.OnDecisionReply = func(_ Bot, _ Item, _ string, reply ItemReply, done func()) {
		sent = append(sent, reply)
		success = done
	}
	cb.PickItemFiles = func(_ Bot, pick func([]ItemAttachment)) {
		pick([]ItemAttachment{{Name: "listening.md", Data: []byte("notes")}})
	}
	cb.OnItemFiles = func(Bot, Item, string, string, []ItemAttachment) { t.Fatal("lost question context") }
	s, tt, click := rightPanelTester(t, b, 405, cb)
	it := Item{Number: 239, BotID: b.ID, Version: 1, Title: "Review demo", Status: "needs_you", QuestionEvent: 10, Questions: []Question{
		{Text: "Which version?", Options: []string{"A", "B"}},
		{Slot: 1, Text: "Which samples?", Options: []string{"Ambient | Compare with the demo", "Focus"}, Multi: true},
		{Slot: 2, Text: "Anything else?"},
	}}
	s.Details[b.ID] = &Detail{Items: []Item{it}}
	s.Rev.Touch()
	settle(tt)
	click("Review demo")
	click("A")
	if len(sent) != 0 || !tt.HasText("Which version? → A") || !tt.HasText("Ambient") {
		t.Fatal(tt.Texts())
	}
	click("Change")
	click("B")
	click("Skip")
	click("Undo")
	tt.Key(0, ui.Key1)
	settle(tt)
	click("Focus")
	click("Next")
	if len(sent) != 0 || !tt.HasText("Which samples? → Ambient, Focus") {
		t.Fatal(tt.Texts())
	}
	click("Attach files")
	click("Reply to item")
	tt.Type("Compare again")
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if len(sent) != 1 || sent[0].Text != "Which version? → B\nWhich samples? → Ambient, Focus\nAnything else? → Compare again" || len(sent[0].Files) != 1 || len(sent[0].Answers) != 3 {
		t.Fatalf("batch: %+v %v", sent, tt.Texts())
	}
	click("Send")
	if len(sent) != 2 || sent[1].Text != sent[0].Text || len(sent[1].Files) != 1 {
		t.Fatal("retry lost the held answers")
	}
	it.Version++
	it.Status = "working"
	it.Questions = nil
	s.ItemChanged(it)
	success()
	settle(tt)
	if tt.HasText("Change") || tt.HasText("Skip") {
		t.Fatal(tt.Texts())
	}
	checkReactive(t, tt)
}

func TestItemPartialAndPlainReply(t *testing.T) {
	var sent []ItemReply
	cb := Callbacks{}
	cb.OnDecisionReply = func(_ Bot, _ Item, _ string, reply ItemReply, done func()) { sent = append(sent, reply); done() }
	var slot int
	cb.OnAnswer = func(_ Bot, _ Item, index int, _, _ string) { slot = index }
	s, tt, click := rightPanelTester(t, Bot{ID: "b", Name: "Research"}, 405, cb)
	it := Item{Number: 9, BotID: "b", Title: "Approve", Status: "needs_you", QuestionEvent: 22, Questions: []Question{{Text: "Ship?", Options: []string{"Go"}}, {Slot: 1, Text: "Where?", Options: []string{"Here"}}, {Slot: 2, Text: "When?", Options: []string{"Now"}}}}
	s.Details["b"] = &Detail{Items: []Item{it}}
	s.Rev.Touch()
	settle(tt)
	click("Approve")
	click("Hide replying to")
	click("Reply to item")
	tt.Type("Note")
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if len(sent) != 1 || !sent[0].Plain || sent[0].Text != "Note" {
		t.Fatal(sent)
	}
	click("Go")
	click("Skip")
	click("Send")
	if len(sent) != 2 || len(sent[1].Answers) != 2 || !sent[1].Answers[1].Skipped || sent[1].Text != "Ship? → Go" {
		t.Fatal(sent)
	}
	it.Version++
	it.Questions = it.Questions[2:]
	s.ItemChanged(it)
	settle(tt)
	click("Now")
	if slot != 2 {
		t.Fatalf("sent answer to slot %d", slot)
	}
	checkReactive(t, tt)
}
