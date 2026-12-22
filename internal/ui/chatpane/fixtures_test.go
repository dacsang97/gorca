package chatpane

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

func observedAt(at time.Time) func(obj) {
	return func(it obj) { it["observedAt"] = at.UnixMilli() }
}

// switched is the divider row where a chat changed agents.
func switched(from, fromModel, to, toModel string) obj {
	change := obj{"fromAgent": from, "toAgent": to}
	if fromModel != "" {
		change["fromModel"] = fromModel
	}
	if toModel != "" {
		change["toModel"] = toModel
	}
	return obj{"kind": "status", "presentation": "harness-switched", "text": "Switched from " + from + " to " + to, "harnessSwitch": change}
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

// feed applies a frame as the chat's current follower would, and has the
// pane told of it.
func (s *SessionState) feed(frame json.RawMessage) applied {
	s.mu.Lock()
	me := s.follower
	s.mu.Unlock()
	defer s.Rev.Touch()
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

// hostAgents are the chat agents of the test host: three it can run, the
// chat's own among them, and one that is not installed.
func hostAgents() []orcarpc.RegisteredAgent {
	yes, no := true, false
	gemini := orcarpc.RegisteredAgent{Agent: "gemini", Name: "Gemini", Available: &no}
	gemini.Unavailable = &struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}{Reason: "binary_not_found", Message: "Gemini wasn't found on this computer."}
	return []orcarpc.RegisteredAgent{
		{Agent: "claude", Name: "Claude", Available: &yes},
		{Agent: "codex", Name: "Codex", Available: &yes},
		{Agent: "opencode", Name: "OpenCode", Available: &yes},
		gemini,
	}
}

// hostModels is what the test host lists for the agents the chat does not
// run. OpenCode lists the same models under two providers.
func hostModels(agent string) AgentModels {
	levels := []orcarpc.ChatEffort{{Value: "low", Label: "Low"}, {Value: "medium", Label: "Medium"}, {Value: "high", Label: "High"}, {Value: "xhigh", Label: "Extra high"}}
	switch agent {
	case "codex":
		return AgentModels{Models: []orcarpc.ChatModel{
			{ID: "gpt-5.2-codex", Label: "GPT-5.2 Codex", IsDefault: true, DefaultEffort: "medium", Efforts: levels, SupportsFastMode: true},
			{ID: "gpt-5.2", Label: "GPT-5.2", DefaultEffort: "medium", Efforts: levels[:3]},
			{ID: "gpt-5.1-codex-mini", Label: "GPT-5.1 Codex Mini"},
		}}
	case "opencode":
		return AgentModels{Models: []orcarpc.ChatModel{
			{ID: "anthropic/claude-fable-5", Label: "Claude Fable 5", IsDefault: true, DefaultEffort: "high", Efforts: levels},
			{ID: "anthropic/claude-sonnet-4-5", Label: "Claude Sonnet 4.5"},
			{ID: "devin/claude-fable-5", Label: "Claude Fable 5", Efforts: levels},
			{ID: "devin/swe-1.5", Label: "SWE-1.5"},
			{ID: "anthropic/claude-haiku-4-5", Label: "Claude Haiku 4.5"},
			{ID: "devin/claude-sonnet-4-5", Label: "Claude Sonnet 4.5"},
		}}
	}
	return AgentModels{Status: uikit.ModelsCLIMissing}
}

// onHost wires cb to the test host, which stages every pick it is asked
// for and records it in picks.
func onHost(cb *Callbacks, s **SessionState, picks *[]*orcarpc.ChatTarget) *Callbacks {
	cb.Agents, cb.AgentModels = hostAgents, hostModels
	cb.OnPickTarget = func(_ string, target *orcarpc.ChatTarget) {
		if picks != nil {
			*picks = append(*picks, target)
		}
		staged := target
		if target != nil {
			// The host answers with its own names for the agent and the model.
			named := *target
			named.Label = findAgent(hostAgents(), target.Agent).Label()
			if m := findModel(hostModels(target.Agent).Models, target.Options["model"]); m != nil {
				named.ModelLabel = m.Label
			}
			staged = &named
		}
		(*s).TargetPicked(staged, "")
	}
	return cb
}

func chatOptions() *orcarpc.ChatSessionOptions {
	o := &orcarpc.ChatSessionOptions{
		Agent: "claude",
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

// clock is the time in the last window made by pane; every window starts at
// the same one.
var clock = func() time.Time { return time.Unix(1_000_000, 0) }

// pane is a headless window showing s, whose view is checked for reading and
// writing state as views may once the test is over.
func pane(t *testing.T, s *SessionState, cb *Callbacks, w, h float32) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() {
		c := ui.Current()
		clock = c.Now
		c.SetTheme(cb.Palette.UITheme())
		Render(s, *cb)
	}, w, h)
	t.Cleanup(func() { checkReactive(t, tester) })
	return tester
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
