package shell

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// continueHost is a host that runs Claude chats and answers a chat create
// with create, once hold (when set) is closed.
type continueHost struct {
	mu       sync.Mutex
	create   map[string]any
	hold     chan struct{}
	requests []localrpc.Request
}

func (h *continueHost) handle(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	h.mu.Lock()
	h.requests = append(h.requests, req)
	h.mu.Unlock()
	switch req.Method {
	case "agentSession.agents":
		return map[string]any{"agents": []any{map[string]any{"agent": "claude", "name": "Claude"}}}, nil
	case "agentSession.create":
		if h.hold != nil {
			<-h.hold
		}
		return h.create, nil
	}
	return map[string]any{}, nil
}

// params returns what the host was sent with each call of method.
func (h *continueHost) params(method string) []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, req := range h.requests {
		if req.Method == method {
			var p map[string]any
			_ = json.Unmarshal(req.Params, &p)
			out = append(out, p)
		}
	}
	return out
}

func awaitContinue(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// continueApp is an app on host showing an agent terminal, a shell and an
// editor in one pane.
func continueApp(t *testing.T, host *continueHost) (*App, string) {
	t.Helper()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = newTestLocalClient(t, host.handle)
	app.Layout.SwitchWorkspace("wt")
	for _, tab := range []splittree.Tab{
		{ID: "agent", Kind: splittree.TabTerminal, Title: "Fix login", TerminalHandle: "term_agent", WorktreeID: "wt", Agent: "claude"},
		{ID: "shell", Kind: splittree.TabTerminal, Title: "zsh", TerminalHandle: "term_shell", WorktreeID: "wt"},
		{ID: "notes", Kind: splittree.TabEditor, Title: "notes.md", WorktreeID: "wt", FilePath: "notes.md"},
	} {
		app.Layout.OpenOrFocusTab(tab, nil)
	}
	return app, app.Layout.FocusedPaneID
}

func paneTabs(app *App, paneID string) (tabs []splittree.Tab, active int) {
	app.Layout.Lock()
	defer app.Layout.Unlock()
	pane := app.Layout.FindPane(paneID)
	return slices.Clone(pane.Tabs), pane.ActiveTab
}

func TestContinueInChatIsOfferedForTerminalsWhoseAgentCanChat(t *testing.T) {
	host := &continueHost{}
	app, paneID := continueApp(t, host)
	tabs, _ := paneTabs(app, paneID)
	agentTab, shellTab, editorTab := tabs[0], tabs[1], tabs[2]
	// The live status names the agent of a terminal the tab knows nothing about.
	detected := func(tab splittree.Tab) string {
		if tab.TerminalHandle == "term_detected" {
			return "claude"
		}
		return ""
	}
	offer := app.continueInChatOffer(detected)
	awaitContinue(t, "the host's chat agents", func() bool { return offer(agentTab) != nil })

	detectedTab := splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "term_detected"}
	if offer(detectedTab) == nil {
		t.Error("a terminal whose detected agent can chat got no hand-off")
	}
	noChat := splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "term_gemini", Agent: "gemini"}
	for name, tab := range map[string]splittree.Tab{"plain shell": shellTab, "agent without chat": noChat, "editor": editorTab} {
		if offer(tab) != nil || app.canContinueInChat(tab, detected) {
			t.Errorf("%s was offered Continue in chat", name)
		}
	}
}

func TestContinueInChatReplacesTheTerminalWithItsChat(t *testing.T) {
	host := &continueHost{create: map[string]any{
		"ok":    true,
		"value": map[string]any{"sessionId": "sess_continued", "fence": 1, "agent": "claude", "title": "Fix login"},
	}}
	app, paneID := continueApp(t, host)
	tabs, _ := paneTabs(app, paneID)
	offer := app.continueInChatOffer(nil)
	awaitContinue(t, "the host's chat agents", func() bool { return offer(tabs[0]) != nil })
	// The user is elsewhere in the pane when the chat arrives.
	app.Layout.FindPane(paneID).ActiveTab = 2

	offer(tabs[0])()
	awaitContinue(t, "the terminal to close", func() bool {
		tabs, _ := paneTabs(app, paneID)
		return len(tabs) == 3 && tabs[0].Kind == splittree.TabChat
	})
	tabs, active := paneTabs(app, paneID)
	chat := tabs[0]
	if chat.SessionID != "sess_continued" || chat.Agent != "claude" || chat.Title != "Fix login" || active != 0 ||
		tabs[1].ID != "shell" || tabs[2].ID != "notes" {
		t.Fatalf("after the hand-off the pane shows %+v with tab %d active", tabs, active)
	}
	creates := host.params("agentSession.create")
	resume, _ := creates[0]["resumeFrom"].(map[string]any)
	if len(creates) != 1 || resume["terminal"] != "term_agent" {
		t.Fatalf("the host was asked to create %v", creates)
	}
	awaitContinue(t, "the terminal's close to reach the host", func() bool {
		closes := host.params("session.tabs.close")
		return len(closes) == 1 && closes[0]["terminal"] == "term_agent"
	})
}

func TestContinueInChatRefusalLeavesTheTerminal(t *testing.T) {
	const reason = "Claude hasn't saved this conversation yet. Try again after it replies."
	host := &continueHost{hold: make(chan struct{}), create: map[string]any{
		"ok":      false,
		"refusal": map[string]any{"code": "agent_session_identity_required", "message": reason},
	}}
	app, paneID := continueApp(t, host)
	before, _ := paneTabs(app, paneID)

	app.terminalMenuAction(paneID, "agent", "Continue in chat")
	// A second choice while the host has not answered asks for nothing more.
	app.terminalMenuAction(paneID, "agent", "Continue in chat")
	close(host.hold)
	toasts := func() []string {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return slices.Clone(app.pendingToasts)
	}
	awaitContinue(t, "the refusal", func() bool { return len(toasts()) > 0 })
	if got := toasts(); len(got) != 1 || got[0] != reason {
		t.Fatalf("the refusal was shown as %q, want %q", got, reason)
	}
	after, _ := paneTabs(app, paneID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused hand-off changed the pane: %+v", after)
	}
	if creates, closes := host.params("agentSession.create"), host.params("session.tabs.close"); len(creates) != 1 || len(closes) != 0 {
		t.Fatalf("the host got %d creates and %d closes, want 1 and 0", len(creates), len(closes))
	}
}
