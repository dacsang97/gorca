package shell

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// switchHostFixture is a host whose chat runs Claude and can switch to
// Codex, but not to Gemini.
type switchHostFixture struct {
	mu      sync.Mutex
	methods []string
	picks   []json.RawMessage
	staged  map[string]any
}

func (f *switchHostFixture) handle(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = append(f.methods, req.Method)
	switch req.Method {
	case "agentSession.setTargetSelection":
		var p struct {
			Envelope struct {
				SessionID string `json:"sessionId"`
			} `json:"envelope"`
			TargetSelection json.RawMessage `json:"targetSelection"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Envelope.SessionID != "sess-1" {
			return nil, &orcarpc.RPCError{Code: "not_found", Message: "Session not found"}
		}
		f.picks = append(f.picks, p.TargetSelection)
		var pick *orcarpc.ChatTarget
		_ = json.Unmarshal(p.TargetSelection, &pick)
		switch {
		case pick == nil:
			f.staged = nil
		case pick.Agent == "gemini":
			return map[string]any{"ok": false, "refusal": map[string]string{"code": "pickUnavailable", "message": "Gemini isn't installed on this host."}}, nil
		default:
			f.staged = map[string]any{"agent": pick.Agent, "label": "Codex", "modelLabel": "GPT-5.2", "options": pick.Options}
		}
		return map[string]any{"ok": true, "value": map[string]any{"stagedTargetSelection": f.staged}}, nil
	case "agentSession.options":
		current := map[string]any{}
		if f.staged != nil {
			current["stagedTarget"] = f.staged
		}
		return map[string]any{
			"agent":   "claude",
			"models":  []map[string]any{{"id": "sonnet", "label": "Sonnet 4.5", "isDefault": true}},
			"current": current,
		}, nil
	}
	return map[string]any{}, nil
}

// The picker's choice of another agent goes to the host as a staged
// switch, and the pane then shows what the host says is staged.
func TestChatPickTargetStagesTheSwitchAndReadsTheOptionsAgain(t *testing.T) {
	host := &switchHostFixture{}
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = newTestLocalClient(t, host.handle)
	redraw := make(chan struct{}, 8)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	sess := chatpane.NewSessionState("sess-1", "wt-1", "claude")
	app.Chats["sess-1"] = sess
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		chatpane.Render(c, sess, app.chatCallbacks(state.Snapshot{}, "wt-1", theme.Dark))
	}, 900, 600)
	pick := func(target *orcarpc.ChatTarget) {
		t.Helper()
		app.chatCallbacks(state.Snapshot{}, "wt-1", theme.Dark).OnPickTarget("sess-1", target)
		select {
		case <-redraw:
		case <-time.After(10 * time.Second):
			t.Fatal("the pick never came back from the host")
		}
		tester.Frame()
	}

	pick(&orcarpc.ChatTarget{Agent: "codex", Options: map[string]string{"model": "gpt-5.2", "effort": "high"}})
	host.mu.Lock()
	methods, sent := slices.Clone(host.methods), host.picks[0]
	host.mu.Unlock()
	if want := []string{"agentSession.setTargetSelection", "agentSession.options"}; !slices.Equal(methods, want) {
		t.Fatalf("the host got %v, want %v", methods, want)
	}
	var got orcarpc.ChatTarget
	if err := json.Unmarshal(sent, &got); err != nil || got.Agent != "codex" || got.Options["model"] != "gpt-5.2" || got.Options["effort"] != "high" || len(got.Options) != 2 {
		t.Fatalf("the host was asked to stage %s (%v)", sent, err)
	}
	if _, ok := tester.Find("Model: GPT-5.2"); !ok {
		t.Fatalf("the pane does not show the staged switch: %v", tester.Texts())
	}

	// A refusal reaches the pane in the host's words and leaves the switch staged.
	pick(&orcarpc.ChatTarget{Agent: "gemini"})
	if _, ok := tester.Find("Model: GPT-5.2"); !ok || !tester.HasText("Gemini isn't installed on this host.") {
		t.Fatalf("after a refused pick: %v", tester.Texts())
	}

	// A nil target drops the staged switch.
	pick(nil)
	host.mu.Lock()
	cleared := string(host.picks[len(host.picks)-1])
	host.mu.Unlock()
	if _, ok := tester.Find("Model: Sonnet 4.5"); !ok || cleared != "null" || tester.HasText("Gemini isn't installed on this host.") {
		t.Fatalf("after the staged switch was dropped (asked %s): %v", cleared, tester.Texts())
	}
}

// A chat that switched agents shows the new agent's mark on its tab as
// soon as its stream says so.
func TestChatTabIconFollowsASwitchOfAgents(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	sess := chatpane.NewSessionState("sess-1", "wt-1", "claude")
	app.Chats["sess-1"] = sess
	tab := splittree.Tab{Kind: splittree.TabChat, SessionID: "sess-1", Agent: "claude"}
	icon, _ := app.tabIconResolvers(state.Snapshot{})
	if got := icon(tab); got != "claude" {
		t.Fatalf("the tab of a chat with Claude shows %q", got)
	}

	frames := make(chan json.RawMessage, 1)
	frames <- json.RawMessage(`{"type":"snapshot","sessionId":"sess-1","fence":1,"page":{"sessionId":"sess-1","epoch":"e1","agent":"codex","items":[],"hasOlder":false,"working":false,"queuedMessages":[]}}`)
	close(frames)
	ctx, cancel := context.WithCancel(t.Context())
	changed := make(chan struct{}, 4)
	go sess.Follow(ctx, chatpane.Stream{
		Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) { return frames, nil, nil },
		Changed:   func() { changed <- struct{}{} },
	})
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("the chat never read its stream")
	}
	cancel()
	if got := icon(tab); got != "codex" {
		t.Fatalf("after the switch the tab shows %q, want codex", got)
	}
}
