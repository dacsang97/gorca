package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestThreadTabsRespectOwnerAndStableIdentity(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	a.Layout.SwitchWorkspace("docs")
	pane := a.Layout.Root
	pane.Tabs = []splittree.Tab{
		{ID: "chat", Kind: splittree.TabChat, SessionID: "session"},
		{ID: "agent", Kind: splittree.TabTerminal, Agent: "codex"},
		{ID: "shell", Kind: splittree.TabTerminal, Title: "Tests"},
		{ID: "web", Kind: splittree.TabBrowser, Title: "Preview"},
		{ID: "editor", Kind: splittree.TabEditor, FilePath: "src/main.go", Dirty: true},
		{ID: "foreign", Kind: splittree.TabEditor, WorktreeID: "other"},
	}
	pane.ActiveTab = 3
	a.Sidebar.ShowPlainTerminals = false
	rows := a.threadTabs("", "docs")
	if len(rows) != 2 || rows[0].Title != "Preview" || !rows[0].Active || rows[1].Title != "main.go" || !rows[1].Dirty {
		t.Fatalf("wrong visible tabs: %+v", rows)
	}
	a.Sidebar.ShowPlainTerminals = true
	a.Layout.SwitchWorkspace("other")
	a.Layout.Root.Tabs = []splittree.Tab{{ID: "web", Kind: splittree.TabBrowser}}
	rows = a.threadTabs("", "docs")
	if len(rows) != 3 || rows[0].Title != "Tests" || rows[1].Active || len(a.threadTabs("remote", "docs")) != 0 {
		t.Fatalf("wrong inactive workspace tabs: %+v", rows)
	}
	pane.Tabs[3], pane.Tabs[4] = pane.Tabs[4], pane.Tabs[3]
	a.closeThreadTab(rows[2])
	a.closeThreadTab(rows[2])
	if len(pane.Tabs) != 5 || pane.Tabs[3].ID != "web" || a.Layout.ActiveWorkspaceID != "other" {
		t.Fatalf("stale close changed another tab or workspace: %+v", pane)
	}
	a.openThreadTab(rows[1])
	if a.Layout.ActiveWorkspaceID != "docs" || a.Layout.Root != pane || pane.Tabs[pane.ActiveTab].ID != "web" {
		t.Fatalf("wrong target: %+v", a.Layout.Root)
	}
}

func TestThreadTabsGroupOnlySiblingTerminalLeaves(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	a.Sidebar.ShowPlainTerminals = true
	a.Layout.SwitchWorkspace("docs")
	left := &splittree.Node{PaneID: "left", Tabs: []splittree.Tab{
		{ID: "a", Kind: splittree.TabTerminal, RemoteTabID: "split"},
		{ID: "web", Kind: splittree.TabBrowser},
	}}
	right := &splittree.Node{PaneID: "right", Tabs: []splittree.Tab{{ID: "b", Kind: splittree.TabTerminal, RemoteTabID: "split::right"}}}
	a.Layout.Root = &splittree.Node{IsSplit: true, First: left, Second: right}
	a.Layout.FocusedPaneID = "right"
	left.Tabs[0].Agent = "codex"
	if rows := a.threadTabs("", "docs"); len(rows) != 1 || rows[0].TabID != "web" {
		t.Fatalf("mixed split offered a plain terminal action: %+v", rows)
	}
	left.Tabs[0].Agent = ""
	rows := a.threadTabs("", "docs")
	if len(rows) != 2 || !rows[0].Active || rows[0].TabID != "b" {
		t.Fatalf("split should have one focused row: %+v", rows)
	}
	a.closeThreadTab(rows[0])
	if a.Layout.Root != left || len(left.Tabs) != 1 || left.Tabs[0].ID != "web" {
		t.Fatalf("closing a split should preserve the unrelated browser: %+v", a.Layout.Root)
	}
}
