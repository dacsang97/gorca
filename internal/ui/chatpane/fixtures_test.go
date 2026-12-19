package chatpane

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type obj = map[string]any

const testEpoch = "epoch-1"

// row is a journal row on the wire.
func row(id string, seq int, body obj, more ...func(obj)) obj {
	it := obj{"itemId": id, "revision": 1, "sequence": seq, "observedAt": 1000 + seq, "body": body}
	for _, change := range more {
		change(it)
	}
	return it
}

func inTurn(turn string) func(obj) {
	return func(it obj) { it["turnScope"] = obj{"kind": "turn", "turnItemId": turn} }
}

func under(parent string) func(obj) {
	return func(it obj) { it["parentItemId"] = parent }
}

func revision(n int) func(obj) {
	return func(it obj) { it["revision"] = n }
}

func text(s string) []obj { return []obj{{"type": "text", "text": s}} }

func userMsg(s string) obj { return obj{"kind": "message", "role": "user", "blocks": text(s)} }

func assistantMsg(s string, running bool) obj {
	body := obj{"kind": "message", "role": "assistant", "blocks": text(s), "state": "running"}
	if !running {
		body["state"], body["completedAt"] = "completed", 2000
	}
	return body
}

func tool(name string, input any, state, output string) obj {
	body := obj{"kind": "tool-call", "name": name, "input": input, "state": state}
	if output != "" {
		body["output"] = obj{"head": output, "byteLength": len(output), "truncated": false}
	}
	return body
}

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// snapshot is the frame that opens a stream.
func snapshot(t *testing.T, working bool, queued []obj, rows ...obj) json.RawMessage {
	t.Helper()
	if queued == nil {
		queued = []obj{}
	}
	return raw(t, obj{
		"type": "snapshot", "sessionId": "sess-1", "fence": 3,
		"page": obj{
			"sessionId": "sess-1", "epoch": testEpoch, "items": rows, "hasOlder": false,
			"working": working, "queuedMessages": queued,
		},
	})
}

// batch is a frame of changed rows.
func batch(t *testing.T, epoch string, working bool, rows ...obj) json.RawMessage {
	t.Helper()
	seq := 0
	for _, r := range rows {
		seq = max(seq, r["sequence"].(int))
	}
	return raw(t, obj{
		"type": "batch", "sessionId": "sess-1", "working": working,
		"batch": obj{"cursor": obj{"epoch": epoch, "sequence": seq}, "items": rows, "removedItemIds": []string{}},
	})
}

func queuedMsg(id string, position int, s string) obj {
	return obj{"messageId": id, "position": position, "body": userMsg(s)}
}

// feed applies a frame as the chat's current follower would.
func (s *SessionState) feed(frame json.RawMessage) applied {
	s.mu.Lock()
	me := s.follower
	s.mu.Unlock()
	return s.applyFrame(me, frame)
}

// newChat is a chat with claude whose stream opened with frame.
func newChat(t *testing.T, frame json.RawMessage) *SessionState {
	t.Helper()
	s := NewSessionState("sess-1", "wt-1", "claude")
	runnable := true
	agent := orcarpc.RegisteredAgent{Agent: "claude", Name: "Claude", Available: &runnable}
	agent.Capabilities.Attachments = true
	s.SetAgents([]orcarpc.RegisteredAgent{agent})
	if frame != nil && !s.feed(frame).fits {
		t.Fatal("opening frame did not fit")
	}
	return s
}

func chatOptions() *orcarpc.ChatSessionOptions {
	o := &orcarpc.ChatSessionOptions{
		Models: []orcarpc.ChatModel{
			{
				ID: "sonnet", Label: "Sonnet 4.5", IsDefault: true, DefaultEffort: "medium", SupportsFastMode: true,
				Efforts: []orcarpc.ChatEffort{{Value: "low", Label: "Low"}, {Value: "medium", Label: "Medium"}, {Value: "high", Label: "High"}},
			},
			{
				ID: "opus", Label: "Opus 4.1", DefaultEffort: "high",
				Efforts: []orcarpc.ChatEffort{{Value: "medium", Label: "Medium"}, {Value: "high", Label: "High"}, {Value: "max", Label: "Max"}},
			},
			{ID: "haiku", Label: "Haiku 4.5"},
		},
		PermissionModes: []string{"ask", "accept-edits", "auto", "full-access"},
	}
	o.Current.ReportedModel = "sonnet"
	o.Current.PermissionMode = "ask"
	o.FastModeSupport.Supported = true
	return o
}

// pane is a headless window showing s.
func pane(s *SessionState, cb *Callbacks, w, h int) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		Render(c, s, *cb)
	}, w, h)
}

// savePNG writes the tester's frame where GORCA_RENDER_SNAPSHOT_DIR says.
func savePNG(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

var palettes = []struct {
	name string
	p    theme.Palette
}{{"dark", theme.Dark}, {"light", theme.Light}}
