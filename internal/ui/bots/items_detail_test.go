package bots

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestRightPanelItemsGroupsSearchAndDetailActions(t *testing.T) {
	b1 := Bot{ID: "b1", Name: "Scout", Agent: "claude", ChatSessionID: "home-1"}
	b2 := Bot{ID: "b2", Name: "Tess", Agent: "codex", ChatSessionID: "home-2"}

	var statusCalls []string
	var reassignedTo string
	var openedItems []int

	s := NewState()
	s.SetBots([]Bot{b1, b2})
	future := time.Now().Add(2 * time.Hour).UnixMilli()
	s.Details["b1"] = &Detail{
		Chats: []Chat{
			{ID: "home-1", Home: true},
			{ID: "side-1", Title: "Audit thread"},
		},
		Work: []Work{
			{DispatchID: "ctx_w1", ChatID: "side-1", SessionID: "sess_worker_1", Title: "Shader audit", WorkerStatus: "running"},
		},
		Items: []Item{
			{
				UID: "u1", Number: 1, BotID: "b1", ChatID: "side-1",
				Title: "Audit WebGL shaders", Status: "working",
				Description: "Check **fragment** precision and fallbacks.",
				DoneMeans:   "Zero visual artifacts on Retina",
				Links: []ItemLink{
					{Kind: "dispatch", Ref: "ctx_w1", Title: "Shader audit", State: "working", SessionID: "sess_worker_1"},
					{Kind: "pr", Ref: "https://github.com/acme/web/pull/42"},
				},
				LastActivityAt: time.Now().UnixMilli(),
			},
			{
				UID: "u2", Number: 2, BotID: "b1", ChatID: "home-1",
				Title: "Wait for staging deploy", Status: "waiting",
				WaitingOn: "CI deploy workflow",
			},
			{
				UID: "u3", Number: 3, BotID: "b1", ChatID: "home-1",
				Title: "Snoozed follow-up", Status: "planned",
				SnoozedUntil: &future,
			},
			{
				UID: "u4", Number: 4, BotID: "b1", ChatID: "home-1",
				Title: "Shipped login fix", Status: "done",
				CloseNote: "Merged and verified",
			},
		},
	}

	cb := Callbacks{
		LoadItemEvents: func(_ Bot, it Item, done func([]ItemEvent, bool, error)) {
			ev1 := ItemEvent{ID: 1, Kind: "created", At: time.Now().Add(-10 * time.Minute).UnixMilli()}
			ev1.Actor.Kind, ev1.Actor.BotID = "bot", "b1"
			ev1.Body.Status = "planned"

			ev2 := ItemEvent{ID: 2, Kind: "linked", At: time.Now().Add(-8 * time.Minute).UnixMilli()}
			ev2.Actor.Kind, ev2.Actor.BotID = "bot", "b1"
			ev2.Body.Kind, ev2.Body.Ref = "dispatch", "ctx_w1"

			ev3 := ItemEvent{ID: 3, Kind: "commented", At: time.Now().Add(-3 * time.Minute).UnixMilli()}
			ev3.Actor.Kind = "owner"
			ev3.Body.Text = "Please double-check Safari."
			done([]ItemEvent{ev1, ev2, ev3}, false, nil)
		},
		LocalActions: LocalActions{
			OnItemStatus: func(_ Bot, it Item, st, _ string) {
				statusCalls = append(statusCalls, it.UID+":"+st)
			},
			OnItemReassign: func(_ Bot, _ Item, to string) {
				reassignedTo = to
			},
			OnItemOpened: func(_ Bot, it Item) {
				openedItems = append(openedItems, it.Number)
			},
		},
	}
	tt := mountBot(t, s, cb, "b1", (*view).rightPanel, 390, 760)
	click := clicker(t, tt)

	// 1. Calm "Nothing needs you" all-clear indicator renders; open groups show while Snoozed & Closed fold by default.
	for _, want := range []string{"Nothing needs you", "Working", "Audit WebGL shaders", "Waiting", "Wait for staging deploy", "Snoozed", "Closed"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on outer items panel: %v", want, tt.Texts())
		}
	}
	if tt.HasText("Shipped login fix") || tt.HasText("Snoozed follow-up") {
		t.Fatalf("Closed and Snoozed groups should be folded by default: %v", tt.Texts())
	}

	// Unfolding Closed reveals closed items.
	click("Expand Closed")
	if !tt.HasText("Shipped login fix") {
		t.Fatalf("unfolding Closed did not show closed item: %v", tt.Texts())
	}

	// 2. Search filters items across groups (including folded ones).
	click("Search items")
	click("Search items") // toggle off
	click("Search items") // toggle back on
	s.Panel.itemSearch = "#4"
	s.Rev.Touch()
	settle(tt)
	if !tt.HasText("Shipped login fix") || tt.HasText("Audit WebGL shaders") {
		t.Fatalf("item search '#4' did not filter properly: %v", tt.Texts())
	}
	click("Clear item search")

	// 3. Open item #1 detail page: sticky header, link chips, metadata grid,stepper, and formatted activity timeline.
	click("Audit WebGL shaders")
	for _, want := range []string{
		"Item #1", "1 / 4", "Audit WebGL shaders", "Working",
		"Shader audit", "web#42",
		"Assignee", "Scout", "Chat", "Audit thread", "Done means", "Zero visual artifacts on Retina",
		"Scout created this item (planned)", "Please double-check Safari.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in item detail view: %v", want, tt.Texts())
		}
	}
	if len(openedItems) == 0 || openedItems[0] != 1 {
		t.Fatalf("opening item detail did not trigger OnItemOpened: %v", openedItems)
	}

	// Clicking the live worker link chip opens the worker's structured chat session in Bots.
	click("Shader audit")
	if s.ChatID != "sess_worker_1" {
		t.Fatalf("worker link chip did not open worker session: got %q", s.ChatID)
	}

	// Status dropdown transitions item status via OnItemStatus.
	click("Status: Working")
	click("Done")
	if len(statusCalls) != 1 || statusCalls[0] != "u1:done" {
		t.Fatalf("status menu did not call OnItemStatus: %v", statusCalls)
	}

	// Assignee dropdown reassigns to Tess.
	click("Assignee: Scout")
	click("Tess")
	if reassignedTo != "b2" {
		t.Fatalf("reassign menu did not call OnItemReassign(b2): got %q", reassignedTo)
	}

	// Stepper moves to next item (#2), and Escape returns to bot home (first Escape dismisses any hover tooltip from settle).
	click("Next item")
	if s.Panel.item != 2 || !tt.HasText("Wait for staging deploy") || !tt.HasText("CI deploy workflow") {
		t.Fatalf("stepper Next item did not open item #2: item=%d texts=%v", s.Panel.item, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if s.Panel.item != 0 {
		tt.Key(0, ui.KeyEscape)
	}
	settle(tt)
	if s.Panel.item != 0 {
		t.Fatalf("Escape did not leave item detail: item=%d", s.Panel.item)
	}
}
