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
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestRapidTabSelectionKeepsLatestThroughHostEcho(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-tab-order-")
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
	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}
	const wt = "project::/fixture"
	app.Layout.SwitchWorkspace(wt)
	snapshot := func(version int, id string) {
		app.applySessionTabsSnapshot(wt, &orcarpc.SessionTabsSnapshot{
			Worktree: wt, PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: id,
			Tabs: []orcarpc.SessionTabItem{
				{ID: "one", Type: "terminal", Terminal: "pty-one", Status: "ready", Title: "Shell One"},
				{ID: "two", Type: "terminal", Terminal: "pty-two", Status: "ready", Title: "Shell Two"},
				{ID: "three", Type: "terminal", Terminal: "pty-three", Status: "ready", Title: "Shell Three"},
				{ID: "notes", Type: "file", Title: "notes.go", RelativePath: "notes.go"},
			},
		}, nil)
	}
	snapshot(1, "one")
	tester := newAppTester(app, func() { app.renderWorkspaceTabs(theme.Dark) }, 800, 50)
	type call struct {
		req orcarpc.Request
		ack chan struct{}
	}
	calls := make(chan call, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				c := call{req: req, ack: make(chan struct{})}
				calls <- c
				select {
				case <-c.ack:
					return orcarpc.Response{ID: c.req.ID, OK: true, Result: json.RawMessage(`{"focus":{"navigated":true}}`)}, true
				case <-t.Context().Done():
					return orcarpc.Response{}, false
				}
			})
		}
	}()
	click := func(title string) {
		t.Helper()
		if err := tester.Click(title); err != nil {
			t.Fatal(err)
		}
	}
	next := func(want string) call {
		t.Helper()
		select {
		case c := <-calls:
			params, _ := c.req.Params.(map[string]any)
			if c.req.Method != "terminal.focus" || params["terminal"] != want {
				t.Fatalf("host should focus %s next, got %+v", want, c.req)
			}
			return c
		case <-time.After(10 * time.Second): // generous: only bounds a hang on a loaded runner
			t.Fatalf("no host focus for %s", want)
			return call{}
		}
	}
	selected := func(want string) {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if got := pane.Tabs[pane.ActiveTab].RemoteTabID; got != want {
			t.Fatalf("GOrca selected %s; want %s", got, want)
		}
	}

	click("Shell Two")
	first := next("pty-two")
	click("Shell One")
	click("Shell Three")
	snapshot(2, "two") // the first click echoes while the latest selection is still local
	selected("three")
	close(first.ack)
	last := next("pty-three") // the intermediate click must not reach the host
	close(last.ack)
	snapshot(3, "three")
	snapshot(2, "two") // a delayed older read must not undo confirmation
	selected("three")
	snapshot(4, "one") // a new selection originating at the host still wins
	selected("one")

	// Loading an existing editor can finish after we move back to a shell.
	// Neither the initial read nor a repeated snapshot should reopen the file.
	loaded := make(chan struct{}, 1)
	app.Invalidate = func() {
		app.mu.RLock()
		doc := app.Docs[wt+":notes.go"]
		app.mu.RUnlock()
		if doc != nil {
			loaded <- struct{}{}
		}
	}
	snapshot(5, "notes")
	var read call
	select {
	case read = <-calls:
		if read.req.Method != "files.read" {
			t.Fatalf("expected to load the editor, got %s", read.req.Method)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("editor did not request the file")
	}
	snapshot(6, "notes")
	tester.Frame()
	click("Shell Two")
	close(read.ack)
	close(next("pty-two").ack)
	select {
	case <-loaded:
		selected("two")
	case c := <-calls:
		t.Fatalf("background editor load triggered another navigation: %s", c.req.Method)
	case <-time.After(3 * time.Second):
		t.Fatal("editor read did not finish")
	}
}

func TestJumpToAgentKeepsItsTabThroughStaleHostSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-agent-jump-")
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
	focused := make(chan string, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				params, _ := req.Params.(map[string]any)
				switch req.Method {
				case "terminal.focus":
					focused <- fmt.Sprint(params["terminal"])
				case "session.tabs.activate":
					focused <- fmt.Sprint(params["tabId"])
				}
				return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"focus":{"navigated":true}}`)}, true
			})
		}
	}()
	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}

	snapshot := func(wt string, version int, active string) {
		app.applySessionTabsSnapshot(wt, &orcarpc.SessionTabsSnapshot{
			Worktree: wt, PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: active,
			Tabs: []orcarpc.SessionTabItem{
				{ID: "one", Type: "terminal", Terminal: "pty-one", Status: "ready", Title: "Shell One"},
				{ID: "two", Type: "terminal", Terminal: "pty-two", Status: "ready", Title: "Agent Two"},
				{ID: "chat-tab", Type: "agent-session", SessionID: "session", Agent: "codex"},
			},
		}, nil)
	}
	selected := func(want string) {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			t.Fatalf("no selected tab; want %s", want)
		}
		if got := pane.Tabs[pane.ActiveTab].TerminalHandle; got != want {
			t.Fatalf("GOrca selected %s; want %s", got, want)
		}
	}
	hostFocus := func(want string) {
		t.Helper()
		select {
		case got := <-focused:
			if got != want {
				t.Fatalf("host focused %s; want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("host was not asked to focus %s", want)
		}
	}

	// The space's tabs are known: the jump selects the agent's tab on both sides.
	const known = "project::/known"
	app.Layout.SwitchWorkspace(known)
	snapshot(known, 1, "one")
	var attached []string
	app.SetTerminalAdapter(TerminalAdapter{Attach: func(_ context.Context, handle, _ string) {
		attached = append(attached, handle)
	}})
	app.jumpToAgent(&state.AgentItem{ID: "two", WorktreeID: known + "/", TerminalHandle: "pty-two"})
	if len(attached) != 1 || attached[0] != "pty-two" {
		t.Fatalf("same-space jump attached %v; want only the selected terminal", attached)
	}
	if app.Explorer.CurrentWorktreeID() != "" || app.gitPanelData().WorktreeID != "" {
		t.Fatal("same-space jump reset the workspace panels")
	}
	selected("pty-two")
	hostFocus("pty-two")
	snapshot(known, 1, "one") // the space-switch sync can still carry the old host tab
	selected("pty-two")

	app.jumpToAgent(&state.AgentItem{WorktreeID: known, SessionID: "session"})
	hostFocus("chat-tab")
	snapshot(known, 1, "one")
	if _, id := app.activeTabIdentity(); id != "session" {
		t.Fatalf("host echo replaced the selected chat with %q", id)
	}

	// A space whose tab inventory has not arrived yet: the agent is selected by handle.
	const fresh = "project::/fresh"
	app.Layout.SwitchWorkspace(fresh)
	app.openAgentContent(&state.AgentItem{ID: "two", WorktreeID: fresh, TerminalHandle: "pty-two"})
	hostFocus("pty-two")
	snapshot(fresh, 1, "one")
	selected("pty-two")

	const unseen = "project::/unseen"
	app.Layout.SwitchWorkspace(unseen)
	app.jumpToAgent(&state.AgentItem{WorktreeID: unseen, SessionID: "session"})
	hostFocus("agent-session:session")
	snapshot(unseen, 1, "one")
	if _, id := app.activeTabIdentity(); id != "session" {
		t.Fatalf("first host inventory replaced the selected chat with %q", id)
	}

	// The parent and its first leaf share an ID. A newer publication
	// naming the parent still has to confirm the selected leaf.
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "right", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "horizontal",
		First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
		Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
	}}
	split := &orcarpc.SessionTabsSnapshot{
		ActiveTabID: "split", SnapshotVersion: 2, PublicationEpoch: "host",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "split", Type: "terminal", Terminal: "left-pty", ParentTabID: "split", LeafID: "left", ParentLayout: parent},
			{ID: "split::right", Type: "terminal", Terminal: "right-pty", ParentTabID: "split", LeafID: "right", ParentLayout: parent},
			{ID: "other", Type: "terminal", Terminal: "other-pty"},
		},
	}
	app.applySessionTabsSnapshot(unseen, split, nil)
	app.jumpToAgent(&state.AgentItem{WorktreeID: unseen, TerminalHandle: "left-pty"})
	hostFocus("left-pty")
	split.SnapshotVersion++
	app.applySessionTabsSnapshot(unseen, split, nil)
	split.ActiveTabID = "other"
	split.SnapshotVersion++
	app.applySessionTabsSnapshot(unseen, split, nil)
	selected("left-pty")
}

func TestSidebarAgentSwitchSelectsOnlyDestinationAcrossZoomAndSpaces(t *testing.T) {
	const wt = "project::/destination"
	store := state.NewStore(nil)
	store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: []state.Worktree{{ID: "source"}, {ID: wt}}})
	store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: []state.AgentItem{
		{ID: "old", WorktreeID: wt, TerminalHandle: "pty-old", Name: "Previous task", Status: "done"},
		{ID: "term", WorktreeID: wt, TerminalHandle: "pty-target", Name: "Selected task", Status: "done"},
		{ID: "chat", WorktreeID: wt, SessionID: "session", Name: "Structured task", Status: "done"},
	}})
	for _, key := range []string{"pty-old", "pty-target", "session"} {
		store.Enqueue(state.Event{Kind: state.EventAgentUnreadSet, AgentKey: key, Unread: true})
	}
	app := NewApp(store, nil, "")
	app.Layout.SwitchWorkspace(wt)
	left := app.Layout.FocusedPaneID
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, Title: "Target", TerminalHandle: "pty-target"}, nil)
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, Title: "Another", TerminalHandle: "pty-other"}, nil)
	right, _ := app.Layout.SplitPane(left, splittree.AxisHorizontal, splittree.Tab{
		Kind: splittree.TabChat, Title: "Chat", SessionID: "session", WorktreeID: wt,
	})
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, Title: "Previous", TerminalHandle: "pty-old"}, nil)
	app.Layout.ToggleZoom(right)
	app.Layout.SwitchWorkspace("source")
	sess := chatpane.NewSessionState("session", wt, "codex")
	app.Chats["session"] = sess
	var posted []func()
	app.PostUI = func(fn func()) { posted = append(posted, fn) }
	tester := newAppTester(app, app.View, 1200, 840)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %s: %v; visible: %v", label, err, tester.Texts())
		}
		tester.Frame()
	}
	// Threads, under Projects, names the agent as Activity does: by its tab.
	if !tester.HasText("Target") || tester.HasText("Selected task") {
		t.Fatalf("thread is not named by its tab; visible: %v", tester.Texts())
	}
	click("Activity")
	click("Target")
	if app.Layout.ActiveWorkspaceID != wt || app.Layout.FocusedPaneID != left || app.Layout.ZoomedPaneID != "" {
		t.Fatalf("jump did not reveal target pane: workspace=%s focus=%s zoom=%s", app.Layout.ActiveWorkspaceID, app.Layout.FocusedPaneID, app.Layout.ZoomedPaneID)
	}
	if h, _ := app.activeTabIdentity(); h != "pty-target" || len(app.Layout.FindPane(left).Tabs) != 2 {
		t.Fatalf("expected existing target terminal, got %q", h)
	}
	click("Structured task")
	if _, id := app.activeTabIdentity(); id != "session" || app.Layout.FocusedPaneID != right || app.Chats[id] != sess {
		t.Fatalf("chat selection did not immediately restore the existing session: %q", id)
	}
	for _, ag := range store.Drain().Agents {
		if ag.Unread != (ag.ID == "old") {
			t.Fatalf("only the two visited agents should be read: %s unread=%v", ag.Name, ag.Unread)
		}
	}
	click("Target")
	for _, fn := range posted {
		fn()
	}
	if h, _ := app.activeTabIdentity(); h != "pty-target" {
		t.Fatalf("a delayed chat activation replaced the latest selection: %q", h)
	}
}

func TestHostChatHydrationDoesNotStealPaneFocus(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{
		ActiveTabID: "shell", ActiveGroupID: "left",
		Tabs: []orcarpc.SessionTabItem{
			{ID: "shell", Type: "terminal", Title: "Shell", Terminal: "pty"},
			{ID: "chat", Type: "agent-session", Title: "Chat", SessionID: "session", Agent: "claude"},
		},
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "left", TabOrder: []string{"shell"}},
			{ID: "right", TabOrder: []string{"chat"}},
		},
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type: "split", Direction: "horizontal", Ratio: .5,
			First:  &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "left"},
			Second: &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "right"},
		},
	}, nil)
	tester := newAppTester(app, app.View, 1200, 720)
	if app.Layout.FocusedPaneID != "pane-left" || !tester.HasText("Shell") || tester.HasText("No chat session open") {
		t.Fatalf("hydrating the adjacent chat must keep the terminal selected: %v", tester.Texts())
	}
	if err := tester.Click("Switch pane"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if err := tester.Click("Pane 2"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, id := app.activeTabIdentity(); id != "session" || !tester.HasText("Chat") {
		t.Fatalf("pane switch did not select the hydrated chat: %v", tester.Texts())
	}
}

func TestSettledSelectionYieldsToHostLeafNavigation(t *testing.T) {
	const wt = "project::/split"
	app := NewApp(state.NewStore(nil), nil, "")
	snapshot := func(version int, activeLeaf string) *orcarpc.SessionTabsSnapshot {
		layout := &orcarpc.TerminalParentLayout{ActiveLeafID: activeLeaf, Root: &orcarpc.TerminalLayoutNode{
			Type: "split", Direction: "horizontal",
			First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
			Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
		}}
		return &orcarpc.SessionTabsSnapshot{
			Worktree: wt, PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: "split",
			Tabs: []orcarpc.SessionTabItem{
				{ID: "split", Type: "terminal", Terminal: "left-pty", ParentTabID: "split", LeafID: "left", ParentLayout: layout},
				{ID: "split::right", Type: "terminal", Terminal: "right-pty", ParentTabID: "split", LeafID: "right", ParentLayout: layout},
			},
		}
	}
	baseline := snapshot(1, "right")
	baselineRevision := tabSnapshotRevision{epoch: "host", version: 1, hostTab: snapshotHostFocus(baseline)}
	app.tabSnapshotRevisions = map[string]tabSnapshotRevision{wt: baselineRevision}
	selection := &hostTabSelection{
		tab:      splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: wt, TerminalHandle: "left-pty"},
		started:  true,
		baseline: baselineRevision,
		// The host focus reply has already arrived; only independent host
		// navigation may replace the local projection after this point.
		settleUntil: time.Now().Add(-time.Second),
	}
	app.tabSelection = selection

	if got, changed := app.projectTabSelection(wt, snapshot(2, "right")); got == nil || changed || app.tabSelection != selection {
		t.Fatal("an unchanged host leaf released the local selection")
	}
	if got, changed := app.projectTabSelection(wt, snapshot(3, "left")); got == nil {
		t.Fatal("host leaf navigation dropped the inventory")
	} else if !changed || app.tabSelection != nil || got.ActiveTabID != "split" || got.Tabs[0].ParentLayout.ActiveLeafID != "left" {
		t.Fatalf("host leaf navigation did not take over: changed=%v selection=%v active=%q leaf=%q", changed, app.tabSelection, got.ActiveTabID, got.Tabs[0].ParentLayout.ActiveLeafID)
	}
}

func TestSelectionByHandleMatchesTerminalOrPtyRow(t *testing.T) {
	byHandle := splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "pty-7"}
	for _, tc := range []struct {
		name string
		row  orcarpc.SessionTabItem
		want bool
	}{
		{"terminal handle", orcarpc.SessionTabItem{Type: "terminal", ID: "t1", Terminal: "pty-7"}, true},
		{"pty id when the row has no handle", orcarpc.SessionTabItem{Type: "terminal", ID: "t1", PtyID: "pty-7"}, true},
		{"other terminal", orcarpc.SessionTabItem{Type: "terminal", ID: "t2", Terminal: "pty-8"}, false},
		{"not a terminal", orcarpc.SessionTabItem{Type: "file", ID: "f", PtyID: "pty-7"}, false},
	} {
		if got := selectionMatchesRow(byHandle, tc.row); got != tc.want {
			t.Errorf("%s: match = %v; want %v", tc.name, got, tc.want)
		}
	}
	byID := splittree.Tab{RemoteTabID: "t1", LeafID: "l1"}
	if !selectionMatchesRow(byID, orcarpc.SessionTabItem{ID: "t1", LeafID: "l1"}) || selectionMatchesRow(byID, orcarpc.SessionTabItem{ID: "t1", LeafID: "l2"}) {
		t.Error("tab ID selection must still match on tab and leaf")
	}
}

func TestJumpToAgentInHiddenSplitLeafProjectsAllSplitPanesAndSplitsCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-hidden-leaf-jump-")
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

	const wt = "project::/one-system"
	parent := &orcarpc.TerminalParentLayout{
		ActiveLeafID: "leaf-pnpm",
		Root: &orcarpc.TerminalLayoutNode{
			Type: "split", Direction: "vertical", Ratio: 0.5,
			First: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "tab-split"},
			Second: &orcarpc.TerminalLayoutNode{
				Type: "split", Direction: "horizontal", Ratio: 0.5,
				First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "leaf-make"},
				Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "leaf-pnpm"},
			},
		},
	}
	snap := &orcarpc.SessionTabsSnapshot{
		Worktree: wt, PublicationEpoch: "gorca:host", SnapshotVersion: 1,
		ActiveGroupID: "main", ActiveTabID: "other",
		TabGroups: []orcarpc.SessionTabGroup{{ID: "main", ActiveTabID: "other", TabOrder: []string{"tab-split", "other"}}},
		Tabs: []orcarpc.SessionTabItem{
			{ID: "tab-split", Type: "terminal", Title: "Memo outline", ParentTabID: "tab-split", LeafID: "tab-split", Terminal: "term_agent", PtyID: "term_agent", Status: "ready", LaunchAgent: "claude", ParentLayout: parent},
			{ID: "tab-split::leaf-make", Type: "terminal", Title: "make dev", ParentTabID: "tab-split", LeafID: "leaf-make", Terminal: "term_make", PtyID: "term_make", Status: "ready", ParentLayout: parent},
			{ID: "tab-split::leaf-pnpm", Type: "terminal", Title: "pnpm dev:desktop", ParentTabID: "tab-split", LeafID: "leaf-pnpm", Terminal: "term_pnpm", PtyID: "term_pnpm", Status: "ready", ParentLayout: parent},
			{ID: "other", Type: "terminal", Title: "Other agent", ParentTabID: "other", LeafID: "other", Terminal: "term_other", PtyID: "term_other", Status: "ready", LaunchAgent: "claude", IsActive: true},
		},
	}

	activations := make(chan map[string]any, 4)
	splits := make(chan map[string]any, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				params, _ := req.Params.(map[string]any)
				switch req.Method {
				case "status.get":
					return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"capabilities":["gorca.terminal.in-tab-split.v1"]}`)}, true
				case "terminal.focus":
					// Match native gorcad: no Electron renderer focus receipt.
					return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"ok":true,"restored":true}`)}, true
				case "session.tabs.activate":
					activations <- params
					return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{}`)}, true
				case "session.tabs.createTerminal":
					splits <- params
					return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"tab":{"id":"tab-split::added"}}`)}, true
				case "session.tabs.list":
					raw, _ := json.Marshal(snap)
					return orcarpc.Response{ID: req.ID, OK: true, Result: raw}, true
				default:
					return orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{}`)}, true
				}
			})
		}
	}()

	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}
	app.Layout.SwitchWorkspace(wt)
	app.applySessionTabsSnapshot(wt, snap, nil)
	if app.Layout.Root.IsSplit || len(app.Layout.AllPanes()) != 1 {
		t.Fatalf("expected single pane while non-split tab is active, got %d panes", len(app.Layout.AllPanes()))
	}

	// Jump to the agent sitting in the hidden first leaf of the 3-pane split tab.
	app.jumpToAgent(&state.AgentItem{ID: "agent", WorktreeID: wt, TerminalHandle: "term_agent", Provider: "claude", Name: "Memo outline"})
	panes := app.Layout.AllPanes()
	if !app.Layout.Root.IsSplit || len(panes) != 3 {
		t.Fatalf("jumping to hidden split leaf rendered %d pane(s), want all 3 split panes", len(panes))
	}
	focused := app.Layout.FindPane(app.Layout.FocusedPaneID)
	if focused == nil || focused.ActiveTab < 0 || focused.ActiveTab >= len(focused.Tabs) {
		t.Fatalf("no focused active tab after jump: %+v", focused)
	}
	activeTab := focused.Tabs[focused.ActiveTab]
	if activeTab.TerminalHandle != "term_agent" || activeTab.RemoteTabID != "tab-split" || activeTab.LeafID != "tab-split" {
		t.Fatalf("focused tab lost host split identity: %+v", activeTab)
	}
	if len(focused.Tabs) != 2 {
		t.Fatalf("expected 2 outer tabs without duplicates on active leaf, got %d: %+v", len(focused.Tabs), focused.Tabs)
	}

	select {
	case got := <-activations:
		if got["tabId"] != "tab-split" || got["leafId"] != "tab-split" {
			t.Fatalf("native host activation got %v, want tabId=tab-split leafId=tab-split", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session.tabs.activate on native host")
	}

	app.splitFocusedPane(splittree.AxisHorizontal, wt)
	select {
	case got := <-splits:
		if got["afterTabId"] != "tab-split" || got["afterLeafId"] != "tab-split" {
			t.Fatalf("split sent %v, want afterTabId=tab-split afterLeafId=tab-split", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session.tabs.createTerminal")
	}

	// Jumping back to the single-pane agent immediately collapses the split layout.
	app.jumpToAgent(&state.AgentItem{ID: "other", WorktreeID: wt, TerminalHandle: "term_other", Provider: "claude", Name: "Other agent"})
	if app.Layout.Root.IsSplit || len(app.Layout.AllPanes()) != 1 {
		t.Fatalf("jumping to single-pane agent left %d panes open", len(app.Layout.AllPanes()))
	}
	select {
	case got := <-activations:
		if got["tabId"] != "other" {
			t.Fatalf("native host activation for single tab got %v, want other", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for single-tab session.tabs.activate")
	}

	// Even before a workspace's tab inventory arrives, native hosts still receive
	// session.tabs.activate by live terminal handle.
	const unhydrated = "project::/unhydrated"
	app.Layout.SwitchWorkspace(unhydrated)
	app.openAgentContent(&state.AgentItem{ID: "fresh", WorktreeID: unhydrated, TerminalHandle: "term_fresh", Provider: "claude"})
	select {
	case got := <-activations:
		if got["tabId"] != "term_fresh" {
			t.Fatalf("handle-only native activation got %v, want tabId=term_fresh", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for handle-only session.tabs.activate")
	}
}
