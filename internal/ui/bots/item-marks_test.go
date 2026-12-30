package bots

import (
	"slices"
	"testing"
)

func TestBotItemActivityClearsAndUnreadUseDifferentEvents(t *testing.T) {
	b := BotFromRecord(map[string]any{
		"itemsSeen": float64(12), "itemsCleared": float64(9),
		"itemActivityMarks": map[string]any{
			"cleared": map[string]any{"cleared": float64(8)},
			"manual":  map[string]any{"seen": float64(11), "unread": float64(11)},
			"snoozed": map[string]any{"unread": float64(13)},
			"gone":    map[string]any{"seen": float64(5)},
		},
		"itemActivity": []any{
			map[string]any{"uid": "cleared", "othersLastEventId": float64(8), "lastEventId": float64(10)},
			map[string]any{"uid": "manual", "othersLastEventId": float64(11), "lastEventId": float64(12)},
			map[string]any{"uid": "snoozed", "othersLastEventId": float64(13), "lastEventId": float64(14), "snoozedUntil": float64(200)},
		},
	})
	a := b.Activity
	cleared, manual, snoozed := a.Items[0], a.Items[1], a.Items[2]
	if a.Visible(cleared, 100) || !a.Unread(manual.UID, manual.OthersLastEventID) || a.Visible(snoozed, 100) || !a.Visible(snoozed, 200) {
		t.Fatal("owner-only edits revived clears, manual unread lost, or snooze ignored")
	}
	prune, through := a.Maintenance(100)
	slices.Sort(prune)
	if !slices.Equal(prune, []string{"gone", "snoozed"}) || through != 0 {
		t.Fatalf("prune=%v through=%d", prune, through)
	}
	cleared.OthersLastEventID = 9
	if !a.Visible(cleared, 100) {
		t.Fatal("new non-owner event must revive a row")
	}
	cleared.LastEventID = 9
	if a.Visible(cleared, 100) {
		t.Fatal("bot-wide clear must hide the row through its last event")
	}
	a.Seen = 0
	a.Marks["manual"] = ActivityMark{Seen: 11}
	if _, through = a.Maintenance(100); through != 11 {
		t.Fatalf("cursor = %d, want last visible other event, not the snooze", through)
	}
	a.Items[1].OthersLastEventID = 15
	if _, through = a.Maintenance(100); through != 0 {
		t.Fatal("advanced past an unseen row")
	}
}
