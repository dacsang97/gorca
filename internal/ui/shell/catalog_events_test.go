package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestCatalogEventsRefreshActiveSpacesWithoutActivation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-catalog-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	firstRead, release := make(chan struct{}), make(chan struct{})
	served := make(chan error, 1)
	const active = "project::/fixture/main"
	const created = "project::/fixture/topic"
	go func() {
		for pass := range 2 {
			if err := serveCatalogRPC(listener, "repo.list", func() (json.RawMessage, error) {
				return json.RawMessage(`[{"id":"project","displayName":"Fixture","path":"/fixture/main"}]`), nil
			}); err != nil {
				served <- err
				return
			}
			if err := serveCatalogRPC(listener, "worktree.list", func() (json.RawMessage, error) {
				rows := []orcarpc.WorktreeInfo{{ID: active, RepoID: "project"}}
				if pass == 1 {
					rows = append(rows, orcarpc.WorktreeInfo{ID: created, RepoID: "project", DisplayName: "Topic"})
				} else {
					close(firstRead)
					select {
					case <-release:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return json.Marshal(rows)
			}); err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()

	redraw := make(chan struct{}, 1)
	store := state.NewStore(func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	})
	store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: active})
	store.Drain()
	app := NewApp(store, nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	app.HandleClientEvent(json.RawMessage(`{"type":"worktreesChanged","repoId":"project"}`))
	select {
	case <-firstRead:
	case err := <-served:
		t.Fatalf("catalog refresh: %v", err)
	case <-ctx.Done():
		t.Fatal("worktree event did not start a catalog refresh")
	}
	app.HandleClientEvent(json.RawMessage(`{"type":"reposChanged"}`))
	app.HandleClientEvent(json.RawMessage(`{"type":"worktreesChanged","repoId":"project"}`))
	close(release)

	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("catalog refresh: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("invalidation during an in-flight refresh did not trigger a trailing catalog read")
	}
	for {
		snap := store.Drain()
		if space, found := snap.WorktreeByID[created]; found {
			if space.Name != "Topic" || snap.ActiveWorktreeID != active {
				t.Fatalf("catalog refresh changed focus or missed the row label: active=%q space=%+v", snap.ActiveWorktreeID, space)
			}
			break
		}
		select {
		case <-redraw:
		case <-ctx.Done():
			t.Fatal("catalog refresh did not present the new Space")
		}
	}
}

func serveCatalogRPC(listener net.Listener, method string, reply func() (json.RawMessage, error)) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	var req orcarpc.Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return err
	}
	if req.Method != method {
		return fmt.Errorf("expected catalog call %q; got %q", method, req.Method)
	}
	result, err := reply()
	if err != nil {
		return err
	}
	return json.NewEncoder(conn).Encode(orcarpc.Response{ID: req.ID, OK: true, Result: result})
}

func TestTabEventBurstKeepsTrailingRefreshWithoutConcurrentReads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-tab-events-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const worktree = "project::/fixture/main"
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	type read struct {
		req   orcarpc.Request
		reply chan json.RawMessage
	}
	calls := make(chan read)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				var req orcarpc.Request
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				result := json.RawMessage(`{}`)
				if req.Method != "gorca.agentHooks.localTitles" {
					reply := make(chan json.RawMessage, 1)
					select {
					case calls <- read{req, reply}:
					case <-ctx.Done():
						return
					}
					select {
					case result = <-reply:
					case <-ctx.Done():
						return
					}
				}
				_ = json.NewEncoder(conn).Encode(orcarpc.Response{ID: req.ID, OK: true, Result: result})
			}()
		}
	}()

	next := func() read {
		t.Helper()
		select {
		case call := <-calls:
			return call
		case <-ctx.Done():
			t.Fatal("tab refresh did not finish")
			return read{}
		}
	}
	nextRefresh := func() map[string]read {
		t.Helper()
		pair := make(map[string]read, 2)
		for range 2 {
			call := next()
			switch call.req.Method {
			case "session.tabs.list", "worktree.ps":
				if _, duplicate := pair[call.req.Method]; duplicate {
					t.Fatalf("%s started concurrently", call.req.Method)
				}
				pair[call.req.Method] = call
			default:
				t.Fatalf("unexpected refresh: %s", call.req.Method)
			}
		}
		return pair
	}
	event := json.RawMessage(`{"type":"updated","worktree":"` + worktree + `"}`)
	app.HandleSessionTabsEvent(event)
	first := nextRefresh()
	for range 5 {
		app.HandleSessionTabsEvent(event)
	}

	replyTabs := func(call read, title string) {
		call.reply <- json.RawMessage(`{"worktree":"` + worktree + `","tabs":[{"type":"file","id":"f","title":"` + title + `","filePath":"README.md"}]}`)
	}
	replyTerminals := func(call read) {
		t.Helper()
		params, ok := call.req.Params.(map[string]any)
		if call.req.Method != "terminal.list" || !ok || params["includePreview"] != false || params["includeVisualLayouts"] != false {
			t.Fatalf("expected metadata-only terminal list, got %s %+v", call.req.Method, params)
		}
		call.reply <- json.RawMessage(`{"terminals":[]}`)
	}
	replyTabs(first["session.tabs.list"], "Before burst")
	replyTerminals(next())
	first["worktree.ps"].reply <- json.RawMessage(`{"worktrees":[]}`)

	trailing := nextRefresh()
	replyTabs(trailing["session.tabs.list"], "After burst")
	replyTerminals(next())
	trailing["worktree.ps"].reply <- json.RawMessage(`{"worktrees":[]}`)

	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		app.mu.RLock()
		idle := len(app.tabEventRefresh) == 0 && !app.agentEventRefresh.running
		app.mu.RUnlock()
		if idle {
			break
		}
		select {
		case call := <-calls:
			t.Fatalf("burst triggered an extra refresh: %s", call.req.Method)
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("trailing refresh did not settle")
		}
	}
	ws := app.Layout.Workspaces[worktree]
	if ws == nil || len(ws.Root.Tabs) != 1 || ws.Root.Tabs[0].Title != "After burst" {
		t.Fatalf("the latest tab did not reach the workspace: %+v", ws)
	}
}

func TestWorkspaceTabActivationTargetsHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-term-restore-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}

	const worktree = "project::/fixture"
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	app.Layout.SwitchWorkspace(worktree)
	app.applySessionTabsSnapshot(worktree, &orcarpc.SessionTabsSnapshot{
		Worktree: worktree, ActiveTabID: "tab",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "tab", Type: "terminal", LeafID: "pane", Status: "pending-handle"},
			{ID: "ready", Type: "terminal", LeafID: "ready-pane", Terminal: "ready-pty", Status: "ready", Title: "Ready shell"},
		},
	}, nil)
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			app.renderWorkspaceTabs(c, state.Snapshot{}, theme.Dark)
			app.renderWorkbench(c, state.Snapshot{}, theme.Dark)
		})
	}, 800, 500)

	got := make(chan orcarpc.Request, 3)
	wakeAck := make(chan struct{}, 1)
	defer close(wakeAck)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				var req orcarpc.Request
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				res := orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{}`)}
				switch req.Method {
				case "terminal.focus":
					got <- req
					res.Result = json.RawMessage(`{"focus":{"navigated":true}}`)
				case "session.tabs.activate":
					got <- req
					<-wakeAck
				default:
					res.OK = false
					res.Error = &orcarpc.RPCError{Code: "method_not_found", Message: "not part of the focus fixture"}
				}
				_ = json.NewEncoder(conn).Encode(res)
			}()
		}
	}()
	expectActivation := func(tab, leaf string) {
		t.Helper()
		select {
		case req := <-got:
			params, _ := req.Params.(map[string]any)
			if req.Method != "session.tabs.activate" || params["worktree"] != "id:"+worktree ||
				params["tabId"] != tab || params["leafId"] != leaf || params["navigation"] != "host" {
				t.Fatalf("activation must select %s/%s on the runtime host: %+v", tab, leaf, req)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no request to activate %s", tab)
		}
	}
	if err := tester.Click("Restore Terminal"); err != nil {
		t.Fatal(err)
	}
	expectActivation("tab", "pane")
	tester.Frame()
	if !tester.HasText("Restoring terminal…") || tester.HasText("Restore Terminal") {
		t.Fatalf("restore should not be actionable again while in flight: %v", tester.Texts())
	}
	if err := tester.Click("Ready shell"); err != nil {
		t.Fatal(err)
	}
	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	app.selectWorkspaceTab(pane.PaneID, pane.Tabs[0].ID)
	app.applySessionTabsSnapshot(worktree, &orcarpc.SessionTabsSnapshot{
		Worktree: worktree, ActiveTabID: "ready",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "tab", Type: "terminal", LeafID: "pane", Status: "pending-handle"},
			{ID: "ready", Type: "terminal", LeafID: "ready-pane", Terminal: "ready-pty", Status: "ready", Title: "Ready shell"},
		},
	}, nil)
	pane = app.Layout.FindPane(app.Layout.FocusedPaneID)
	if got := pane.Tabs[pane.ActiveTab].RemoteTabID; got != "tab" {
		t.Fatalf("re-selecting the restoring tab lost to the earlier ready selection: %q", got)
	}
	tester.Frame()
	if err := tester.Click("Ready shell"); err != nil {
		t.Fatal(err)
	}
	wakeAck <- struct{}{}
	expectFocus := func(handle string) {
		t.Helper()
		select {
		case req := <-got:
			params, _ := req.Params.(map[string]any)
			if req.Method != "terminal.focus" || params["terminal"] != handle || params["navigation"] != "host" {
				t.Fatalf("ready terminal must focus %s on the Electron host: %+v", handle, req)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no host focus request for %s", handle)
		}
	}
	expectFocus("ready-pty")
	app.applySessionTabsSnapshot(worktree, &orcarpc.SessionTabsSnapshot{
		Worktree: worktree, ActiveTabID: "ready", ActiveGroupID: "left",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "ready", Type: "terminal", LeafID: "ready-pane", Terminal: "ready-pty", Status: "ready"},
			{ID: "split", Type: "terminal", LeafID: "split-pane", Terminal: "split-pty", Status: "ready"},
		},
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "left", TabOrder: []string{"ready"}},
			{ID: "right", TabOrder: []string{"split"}},
		},
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type: "split", Direction: "horizontal", Ratio: .5,
			First:  &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "left"},
			Second: &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "right"},
		},
	}, nil)
	tester.Frame()
	app.focusWorkspacePane("pane-right")
	expectFocus("split-pty")
}
