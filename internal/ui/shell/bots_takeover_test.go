package shell

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Exercise the actual sidebar menu, the picker, and a host refusing the turn.
// The original parent and typed goal must both survive, ready for a retry.
func TestWorkspaceMenuHandToBotRestoresPlacementOnRefusal(t *testing.T) {
	const id = "repo::/app/feature"
	app := NewApp(state.NewStore(nil), nil, "")
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "bot1", Name: "Scout", WorkspaceID: "folder:home"}})
	posted := make(chan func(), 1)
	app.PostUI = func(fn func()) { posted <- fn }
	calls := make(chan localrpc.Request, 4)
	handle := func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "worktree.show":
			return map[string]any{"worktree": orcarpc.WorktreeInfo{ID: id, DisplayName: "Billing", ParentWorktreeID: "folder:before"}}, nil
		case "worktree.set":
			calls <- req
			return map[string]any{"ok": true}, nil
		case "bots.takeOver":
			calls <- req
			return nil, &orcarpc.RPCError{Code: "invalid_argument", Message: "Scout is busy"}
		}
		return nil, &orcarpc.RPCError{Code: "not_found", Message: req.Method}
	}
	botClient := newTestLocalClient(t, handle)
	t.Cleanup(func() { _ = botClient.Close() })
	app.botClients = map[string]*orcarpc.Client{"": botClient}
	connections := []*orcarpc.Client{newTestLocalClient(t, handle), newTestLocalClient(t, handle)}
	app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) {
		c := connections[0]
		connections = connections[1:]
		return c, nil
	}
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}, Projects: []state.Project{{ID: "repo", Kind: "git", Name: "Shop", Path: "/app"}}, Worktrees: []state.Worktree{{ID: id, RepoID: "repo", Path: "/app/feature", Name: "Billing"}}}
	tester := ui.NewTester(func() {
		cb := app.sidebarCallbacks(theme.Dark)
		sidebar.Render(app.Sidebar, nil, sidebar.Callbacks{Palette: theme.Dark, Snap: func() state.Snapshot { return snap }, OnUpdateWorkspace: cb.OnUpdateWorkspace, CanHandToBot: cb.CanHandToBot, OnHandToBot: cb.OnHandToBot, RenderHandToBot: cb.RenderHandToBot})
	}, 520, 900)
	frame := func() { tester.Frame(); tester.Advance(300 * time.Millisecond); tester.Frame() }
	frame()
	if err := tester.RightClick("Billing"); err != nil {
		t.Fatalf("workspace: %v (%v)", err, tester.Texts())
	}
	frame()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%s: %v (%v)", label, err, tester.Texts())
		}
		frame()
	}
	click("Hand to bot…")
	if !tester.HasText("Scout") {
		t.Fatalf("the bot picker did not open: %v", tester.Texts())
	}
	click("Goal")
	tester.Type("Check the tests")
	frame()
	click("Hand over")
	select {
	case dispatch := <-posted:
		dispatch()
	case <-time.After(3 * time.Second):
		t.Fatalf("hand-over not submitted: %v", tester.Texts())
	}
	frame()
	if text := strings.Join(tester.Texts(), " "); !strings.Contains(text, "stayed where it was") || !tester.HasText("Hand over") {
		t.Fatalf("retry lost the error or submit button: %s", text)
	}
	if len(calls) != 3 {
		t.Fatalf("expected move, turn, restore; got %d calls", len(calls))
	}
	var move, restore map[string]any
	var notify struct {
		BotID, Chat string
		TakeOver    struct {
			Goal      string
			Workspace struct{ ID string }
		}
	}
	_ = json.Unmarshal((<-calls).Params, &move)
	_ = json.Unmarshal((<-calls).Params, &notify)
	_ = json.Unmarshal((<-calls).Params, &restore)
	if move["parentWorktree"] != "id:folder:home" || notify.BotID != "bot1" || notify.Chat != "new" || notify.TakeOver.Goal != "Check the tests" || notify.TakeOver.Workspace.ID != id || restore["ifParentWorkspace"] != "folder:home" || restore["parentWorktree"] != "id:folder:before" {
		t.Fatalf("unexpected hand-over: %v %+v %v", move, notify, restore)
	}
	click("Hand over")
	select {
	case dispatch := <-posted:
		dispatch()
	case <-time.After(3 * time.Second):
		t.Fatal("could not retry from the open dialog")
	}
	if len(calls) != 3 {
		t.Fatalf("retry did not repeat the conditional hand-over: %d calls", len(calls))
	}
	<-calls
	notify.TakeOver.Goal = ""
	_ = json.Unmarshal((<-calls).Params, &notify)
	if notify.TakeOver.Goal != "Check the tests" {
		t.Fatal("retry lost the owner's goal")
	}
}

func TestHandToBotKeepsRunningAgentsOnTheirOwnComputer(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	wt := state.Worktree{ID: "repo::/src", Name: "feat/fix-relay_reconnect", Comment: "\n  Restore failed connections\nAsk for review"}
	app.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: []state.AgentItem{
		{ID: "one", WorktreeID: wt.ID, Provider: "codex", Status: "working"},
		{ID: "sub", WorktreeID: wt.ID, Provider: "claude", ParentID: "one", Status: "working"},
		{ID: "other", WorktreeID: "other::/src", Provider: "pi", Status: "working"},
	}})
	app.Store.Drain()
	h := app.newWorkspaceHandoff("", wt)
	if len(h.agents) != 1 || h.agents[0] != "Codex" || h.suggestedAgent != "codex" {
		t.Fatalf("wrong agents: %+v", h)
	}
	if remote := app.newWorkspaceHandoff("remote", wt); len(remote.agents) != 0 {
		t.Fatal("another computer's checkout picked up local agents")
	}
	if name, purpose := handoffBotDefaults(wt); name != "Relay Reconnect" || purpose != "Restore failed connections" {
		t.Fatalf("new bot profile: %q %q", name, purpose)
	}
}
