package chatpane

import (
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestChatSessionReducersAndHeadlessTimeline(t *testing.T) {
	sess := NewSessionState("sess-1", "wt-1", "claude")

	// 1. Availability event
	sess.ApplyAvailabilityEvent(json.RawMessage(`{"agents":[{"id":"claude","name":"Claude","available":true},{"id":"codex","name":"Codex","available":true}]}`))
	if len(sess.Available) != 2 {
		t.Fatalf("expected 2 available agents, got %d", len(sess.Available))
	}

	// 2. Snapshot + streaming delta + tool call + approval + end
	sess.ApplyStreamEvent(json.RawMessage(`{
		"type":"snapshot",
		"status":"running",
		"items":[
			{"id":"m1","kind":"user","text":"Fix bug"},
			{"id":"m2","kind":"assistant","text":"Looking into ","streaming":true},
			{"id":"t1","kind":"tool","toolName":"edit_file","toolStatus":"done","diffFilePath":"main.go","diffOld":"a\n","diffNew":"b\n"},
			{"id":"ap1","kind":"approval","title":"Run tests","requestId":"req-1"}
		]
	}`))
	sess.ApplyStreamEvent(json.RawMessage(`{"type":"delta","itemId":"m2","delta":"it now!"}`))

	items := sess.SnapshotItems()
	if len(items) != 4 {
		t.Fatalf("expected 4 items, got %d", len(items))
	}
	if items[1].Text != "Looking into it now!" || !items[1].Streaming {
		t.Fatalf("unexpected delta merge: %+v", items[1])
	}

	// Render headlessly with ui.NewTester while streaming and after end
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, sess, Callbacks{Palette: theme.Dark})
	}, 720, 800)
	tester.Frame()

	sess.ApplyStreamEvent(json.RawMessage(`{"type":"end"}`))
	if sess.Running || sess.SnapshotItems()[1].Streaming {
		t.Fatalf("expected end event to promote streaming items to completed")
	}
	tester.Frame()
}
