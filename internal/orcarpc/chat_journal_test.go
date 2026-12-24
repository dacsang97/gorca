package orcarpc

import (
	"encoding/json"
	"testing"
)

func chatFrameJSON(t *testing.T, frame map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func chatMessageRow(id string, sequence int, role, text string, completedAt int64) map[string]any {
	body := map[string]any{"kind": "message", "role": role, "blocks": []any{map[string]any{"type": "text", "text": text}}}
	if completedAt > 0 {
		body["completedAt"] = completedAt
	}
	return map[string]any{
		"itemId": id, "revision": 0, "sequence": sequence, "observedAt": 1, "body": body,
		"turnScope": map[string]any{"kind": "turn", "turnItemId": "turn-1"},
	}
}

func chatSnapshot(working bool, rows ...map[string]any) map[string]any {
	return map[string]any{
		"type": "snapshot", "fence": 2,
		"page": map[string]any{"epoch": "ep", "items": rows, "hasOlder": false, "working": working},
	}
}

func chatBatch(working bool, rows ...map[string]any) map[string]any {
	return map[string]any{
		"type": "batch", "working": working,
		"batch": map[string]any{"cursor": map[string]any{"epoch": "ep", "sequence": 9}, "items": rows},
	}
}

func chatAppend(row map[string]any, from int, text string) map[string]any {
	body := row["body"].(map[string]any)
	body["blocks"] = []any{map[string]any{"type": "text", "text": ""}}
	row["textAppend"] = map[string]any{"from": from, "text": text}
	return row
}

func journalTexts(j *ChatJournal) []string {
	var out []string
	for _, row := range j.Rows() {
		out = append(out, row.ItemID+"="+row.Body.MessageText())
	}
	return out
}

func TestChatJournalBuildsRepliesFromAppends(t *testing.T) {
	var j ChatJournal
	turn := map[string]any{"itemId": "turn-1", "sequence": 2, "body": map[string]any{"kind": "turn", "turnId": "turn-1", "state": "running"}}
	if !j.Apply(chatFrameJSON(t, chatSnapshot(true, chatMessageRow("ask", 1, "user", "hi", 0), turn))) {
		t.Fatal("snapshot refused")
	}
	if !j.Working || j.Fence != 2 || j.Epoch != "ep" {
		t.Fatalf("snapshot state: working=%t fence=%d epoch=%q", j.Working, j.Fence, j.Epoch)
	}
	// A reply arrives whole, then grows by appends counted in UTF-16 units.
	if !j.Apply(chatFrameJSON(t, chatBatch(true, chatMessageRow("reply", 3, "assistant", "Hé 😀", 0)))) {
		t.Fatal("whole reply refused")
	}
	if !j.Apply(chatFrameJSON(t, chatBatch(true, chatAppend(chatMessageRow("reply", 3, "assistant", "", 0), 5, " there")))) {
		t.Fatal("append refused")
	}
	// The finishing frame is an append too; the row then stops growing.
	done := chatAppend(chatMessageRow("reply", 3, "assistant", "", 77), 11, "!")
	ended := map[string]any{"itemId": "turn-1", "sequence": 2, "body": map[string]any{"kind": "turn", "turnId": "turn-1", "state": "completed", "outcome": "success"}}
	if !j.Apply(chatFrameJSON(t, chatBatch(false, done, ended))) {
		t.Fatal("finishing append refused")
	}
	want := []string{"ask=hi", "turn-1=", "reply=Hé 😀 there!"}
	got := journalTexts(&j)
	if len(got) != len(want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows %q, want %q", got, want)
		}
	}
	if j.Working || j.Row("reply").Body.CompletedAt != 77 || j.Row("turn-1").Body.Outcome != "success" {
		t.Fatalf("turn end not applied: working=%t", j.Working)
	}
	// A finished row holds no base: an append for it means a frame was lost.
	if j.Apply(chatFrameJSON(t, chatBatch(false, chatAppend(chatMessageRow("reply", 3, "assistant", "", 0), 12, "?")))) {
		t.Fatal("append to a finished row was accepted")
	}
}

func TestChatJournalRefusesAppendThatDoesNotFit(t *testing.T) {
	var j ChatJournal
	j.Apply(chatFrameJSON(t, chatSnapshot(true, chatMessageRow("reply", 1, "assistant", "abc", 0))))
	// The reader holds 3 units; an append from 5 means frames went missing.
	if j.Apply(chatFrameJSON(t, chatBatch(true, chatAppend(chatMessageRow("reply", 1, "assistant", "", 0), 5, "fg")))) {
		t.Fatal("append past the held text was accepted")
	}
	if got := j.Row("reply").Body.MessageText(); got != "abc" {
		t.Fatalf("refused append changed the row to %q", got)
	}
	// An append for a row the reader never saw whole.
	if j.Apply(chatFrameJSON(t, chatBatch(true, chatAppend(chatMessageRow("other", 2, "assistant", "", 0), 0, "x")))) {
		t.Fatal("append to an unknown row was accepted")
	}
	// A new snapshot replaces everything and appends resume from it.
	j.Apply(chatFrameJSON(t, chatSnapshot(true, chatMessageRow("reply", 1, "assistant", "abcde", 0))))
	if !j.Apply(chatFrameJSON(t, chatBatch(true, chatAppend(chatMessageRow("reply", 1, "assistant", "", 0), 5, "fg")))) {
		t.Fatal("append after resubscribing was refused")
	}
	if got := j.Row("reply").Body.MessageText(); got != "abcdefg" {
		t.Fatalf("row is %q", got)
	}
}

func TestChatJournalKeepsRowsInJournalOrder(t *testing.T) {
	var j ChatJournal
	j.Apply(chatFrameJSON(t, chatSnapshot(false, chatMessageRow("c", 30, "assistant", "c", 9))))
	// Rows can reach the reader out of order: a tool row finishing after a later reply started.
	j.Apply(chatFrameJSON(t, chatBatch(false, chatMessageRow("e", 50, "assistant", "e", 9), chatMessageRow("d", 40, "assistant", "d", 9))))
	j.MergeOlder(&ChatPage{Epoch: "ep", HasOlder: false, Items: []ChatItem{
		{ItemID: "a", Sequence: 10, Body: ChatBody{Kind: "message", Role: "user", Blocks: []ChatBlock{{Type: "text", Text: "a"}}}},
		{ItemID: "c", Sequence: 30, Body: ChatBody{Kind: "message", Role: "assistant", Blocks: []ChatBlock{{Type: "text", Text: "stale"}}}},
	}})
	want := []string{"a=a", "c=c", "d=d", "e=e"}
	got := journalTexts(&j)
	if len(got) != len(want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows %q, want %q", got, want)
		}
	}
	// A batch of another epoch belongs to a journal the reader does not hold.
	other := chatBatch(false, chatMessageRow("z", 1, "assistant", "z", 9))
	other["batch"].(map[string]any)["cursor"] = map[string]any{"epoch": "ep2", "sequence": 1}
	if j.Apply(chatFrameJSON(t, other)) {
		t.Fatal("batch of another epoch was accepted")
	}
	if !j.Apply(chatFrameJSON(t, map[string]any{"type": "end"})) || !j.Ended {
		t.Fatal("end frame not applied")
	}
}

// A snapshot carries the host's reading or none; a batch replaces it only with a newer one, null
// clears it, and a frame without the field (an older host) leaves it.
func TestChatJournalKeepsTheNewestContextReading(t *testing.T) {
	reading := func(used, seq int64, model string) map[string]any {
		return map[string]any{"usedTokens": used, "windowTokens": 500000, "epoch": "ep", "model": model, "sequence": seq}
	}
	var j ChatJournal
	snap := chatSnapshot(true)
	snap["page"].(map[string]any)["contextUsage"] = reading(20518, 4, "m")
	j.Apply(chatFrameJSON(t, snap))
	if u := j.ContextUsage; u == nil || u.UsedTokens != 20518 || u.WindowTokens != 500000 {
		t.Fatalf("after snapshot: %+v", u)
	}
	b := chatBatch(true)
	b["contextUsage"] = reading(30000, 5, "m")
	j.Apply(chatFrameJSON(t, b))
	late := chatBatch(true)
	late["contextUsage"] = reading(25000, 3, "m")
	j.Apply(chatFrameJSON(t, late))
	if u := j.ContextUsage; u == nil || u.UsedTokens != 30000 {
		t.Fatalf("a late reading replaced a newer one: %+v", u)
	}
	j.Apply(chatFrameJSON(t, chatBatch(true)))
	if j.ContextUsage == nil {
		t.Fatal("a frame without the field dropped the reading")
	}
	other := chatBatch(true)
	other["contextUsage"] = reading(10, 1, "m")
	other["contextUsage"].(map[string]any)["epoch"] = "old"
	j.Apply(chatFrameJSON(t, other))
	if j.ContextUsage != nil {
		t.Fatal("a reading of another epoch was kept")
	}
	b["contextUsage"] = reading(30000, 6, "m")
	j.Apply(chatFrameJSON(t, b))
	cleared := chatBatch(false)
	cleared["contextUsage"] = nil
	j.Apply(chatFrameJSON(t, cleared))
	if j.ContextUsage != nil {
		t.Fatal("null did not clear the reading")
	}
	zero := chatBatch(false)
	zero["contextUsage"] = map[string]any{"usedTokens": 5, "windowTokens": 0, "epoch": "ep", "sequence": 9}
	j.Apply(chatFrameJSON(t, zero))
	if j.ContextUsage != nil {
		t.Fatal("a reading without a window was kept")
	}
	j.Apply(chatFrameJSON(t, chatSnapshot(false)))
	if j.ContextUsage != nil {
		t.Fatal("a snapshot without a reading kept the old one")
	}
}

// The running turn's bot mode is the latest frame's, and none once a frame names none.
func TestChatJournalFollowsTheTurnPermissionMode(t *testing.T) {
	var j ChatJournal
	apply := func(frame, want string) {
		t.Helper()
		if !j.Apply(json.RawMessage(frame)) || j.TurnPermissionMode != want {
			t.Fatalf("after %s: %q, want %q", frame, j.TurnPermissionMode, want)
		}
	}
	apply(`{"type":"snapshot","page":{"epoch":"e","items":[],"working":true,"turnPermissionMode":"full-access"}}`, "full-access")
	apply(`{"type":"batch","working":true,"turnPermissionMode":"default","batch":{"cursor":{"epoch":"e","sequence":1},"items":[]}}`, "default")
	apply(`{"type":"batch","working":false,"batch":{"cursor":{"epoch":"e","sequence":2},"items":[]}}`, "")
}
