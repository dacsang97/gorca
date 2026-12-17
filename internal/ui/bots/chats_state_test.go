package bots

import (
	"reflect"
	"testing"
)

func TestParseChatTreeRowsAndUnseen(t *testing.T) {
	tree := ParseChatTree(map[string]any{
		"chats": []any{
			map[string]any{
				"chatId": "chat_home", "title": "Home Chat", "origin": "home", "live": "replying",
				"lastActiveAt": 100.0, "unread": false, "closed": false, "unseen": false,
				"preview": "Working on it", "running": []any{}, "runningTotal": 0,
				"finished": []any{}, "finishedTotal": 0, "failedTotal": 0,
			},
			map[string]any{
				"chatId": "chat_side", "title": "Nightly", "origin": "side", "live": "needs-you",
				"lastActiveAt": 50.0, "unread": true, "closed": false, "unseen": true,
				"running":      []any{map[string]any{"key": "worker:w1", "title": "Fix it", "state": "needs-you", "startedAt": 10.0}},
				"runningTotal": 1, "finished": []any{}, "finishedTotal": 0, "failedTotal": 1,
				"cancelledWaits": []any{map[string]any{"automationId": "auto_1", "at": 42.0}},
			},
		},
		"workspaceChats": map[string]any{"wt1": "chat_side"},
		"people":         []any{},
		"cancelledWaits": []any{map[string]any{"automationId": "auto_1", "at": 42.0}},
	})
	if len(tree.Chats) != 2 || tree.Chats[0].ChatID != "chat_home" || tree.Chats[0].Origin != "home" {
		t.Fatalf("tree chats: %+v", tree.Chats)
	}
	side := tree.Chats[1]
	if side.ChatID != "chat_side" || !side.Unseen || !side.Unread || side.Live != "needs-you" || side.FailedTotal != 1 {
		t.Fatalf("side chat: %+v", side)
	}
	if len(side.Running) != 1 || side.Running[0].Key != "worker:w1" || side.Running[0].Title != "Fix it" || side.Running[0].State != "needs-you" {
		t.Fatalf("side workers: %+v", side.Running)
	}
	if len(side.CancelledWaits) != 1 || side.CancelledWaits[0].AutomationID != "auto_1" || side.CancelledWaits[0].At != 42 {
		t.Fatalf("side cancelled waits: %+v", side.CancelledWaits)
	}
	if tree.WorkspaceChats["wt1"] != "chat_side" || len(tree.CancelledWaits) != 1 {
		t.Fatalf("tree extras: %+v", tree)
	}
	if tree.LiveWorkers() != 1 || !tree.HasGoing() {
		t.Fatalf("tree helpers: live=%d going=%v", tree.LiveWorkers(), tree.HasGoing())
	}

	rows := ParseChatRows(map[string]any{"chats": map[string]any{
		"b1": []any{map[string]any{"paneKey": "chat:s1", "title": "Side"}},
	}, "othersWork": map[string]any{}})
	if !reflect.DeepEqual(rows["b1"], []ChatRow{{PaneKey: "chat:s1", Title: "Side"}}) {
		t.Fatalf("rows: %+v", rows)
	}
	unseen := ParseUnseen(map[string]any{"unseen": map[string]any{"b1": 2.0}})
	if unseen["b1"] != 2 {
		t.Fatalf("unseen: %+v", unseen)
	}
	if len(ParseChatTree(nil).Chats) != 0 || ParseChatTree(nil).WorkspaceChats == nil {
		t.Fatal("empty tree should have empty non-nil collections")
	}
}

func TestBotRecordCancelledWaitsAndDetailCarryOnApply(t *testing.T) {
	b := BotFromRecord(map[string]any{
		"id": "b1", "name": "Scout",
		"cancelledWaits": []any{map[string]any{"automationId": "auto_a", "at": 123.0}},
	})
	if len(b.CancelledWaits) != 1 || b.CancelledWaits[0].AutomationID != "auto_a" || b.CancelledWaits[0].At != 123 {
		t.Fatalf("bot cancelled waits: %+v", b.CancelledWaits)
	}
	s := NewState()
	d := &Detail{
		Loaded:   map[string]bool{"Chats": true},
		ChatTree: ParseChatTree(map[string]any{"chats": []any{map[string]any{"chatId": "s1", "title": "Side", "origin": "side", "live": "idle"}}}),
		ChatRows: ChatRows{"b1": {{PaneKey: "chat:s1", Title: "Side"}}},
		Unseen:   Unseen{"b1": 1},
	}
	if !s.Apply(Refresh{Seq: 1, Bots: []Bot{b}, Details: map[string]*Detail{"b1": d}}) {
		t.Fatal("apply failed")
	}
	got := s.Detail("b1")
	if len(got.ChatTree.Chats) != 1 || got.ChatTree.Chats[0].ChatID != "s1" || len(got.ChatRows["b1"]) != 1 || got.Unseen["b1"] != 1 || !got.TabLoaded(TabChats) {
		t.Fatalf("detail chats state not carried: %+v", got)
	}
	// A later list-only refresh keeps the Chats tab data.
	if !s.Apply(Refresh{Seq: 2, Bots: []Bot{b}}) {
		t.Fatal("second apply failed")
	}
	if len(s.Detail("b1").ChatTree.Chats) != 1 || s.Detail("b1").Unseen["b1"] != 1 {
		t.Fatalf("reload lost chats state: %+v", s.Detail("b1"))
	}
}
