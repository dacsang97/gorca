package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestFullShellCompositeWorkstationRender(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventRuntimeStatus,
		Runtime: state.RuntimeStatus{
			Connected:       true,
			Owned:           true,
			PID:             4242,
			RuntimeID:       "rt-test",
			BindHost:        "100.64.0.1",
			BindMode:        "auto",
			PairedMobiles:   1,
			SafeStorageWarn: true,
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "p1", Name: "gorca", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt1", RepoID: "p1", Name: "main", Branch: "main", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "ag1", Name: "Claude Code", WorktreeID: "wt1", Status: "working"},
			{ID: "ag2", Name: "Worker 1", WorktreeID: "wt1", ParentID: "ag1", Status: "blocked"},
		},
	})

	app := NewApp(store, nil, "")
	app.Explorer.WorktreeID = "wt1"
	app.Explorer.SetEntries("", []orcarpc.DirEntry{{Name: "main.go", Path: "main.go"}})
	app.Docs["wt1:main.go"] = editorpane.NewDocState("wt1", "main.go", "package main\nfunc main(){}\n", "h1", 1, false, 27)
	app.Chats["c1"] = chatpane.NewSessionState("c1", "wt1", "claude")
	app.Diffs["wt1:main.go:false"] = gitpane.NewDiffReviewState("wt1", "local", "main.go", false, &orcarpc.GitDiffResult{
		Kind:            "text",
		OriginalContent: "a\n",
		ModifiedContent: "b\n",
	}, nil)

	p1 := app.Layout.FocusedPaneID
	app.Layout.SplitPane(p1, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabChat, Title: "Chat", SessionID: "c1"})
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, Title: "main.go", WorktreeID: "wt1", FilePath: "main.go"}, nil)
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabDiff, Title: "± main.go", WorktreeID: "wt1", FilePath: "main.go"}, nil)

	tester := ui.NewTester(app.View, 1440, 900)
	tester.Frame()

	// Exercise Right Panel (Files / Git / Search), New Menu, Command Palette, Settings, and Pairing
	app.Layout.RightPanelVisible = true
	app.RightTab = RightTabFiles
	tester.Frame()
	app.RightTab = RightTabGit
	tester.Frame()
	app.RightTab = RightTabSearch
	tester.Frame()

	app.NewMenuOpen = true
	tester.Frame()
	app.NewMenuOpen = false

	app.Palette.Open = true
	tester.Frame()
	app.Palette.Open = false

	app.Settings.Open = true
	tester.Frame()
	app.Settings.Open = false

	app.Pairing.Open = true
	tester.Frame()
	app.Pairing.Open = false
	tester.Frame()
}

func TestBuildSplitTreeFromSessionTabsSyncsGroupsAndHandles(t *testing.T) {
	snap := &orcarpc.SessionTabsSnapshot{
		Worktree:      "id:wt1",
		ActiveGroupID: "g2",
		ActiveTabID:   "t2",
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type:      "split",
			Direction: "horizontal",
			Ratio:     0.6,
			First:     &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "g1"},
			Second:    &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "g2"},
		},
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "g1", ActiveTabID: "t1", TabOrder: []string{"t1", "t3"}},
			{ID: "g2", ActiveTabID: "t2", TabOrder: []string{"t2"}},
		},
		Tabs: []orcarpc.SessionTabItem{
			{Type: "terminal", ID: "t1", Title: "OMP > \U000f0b79 ZCODE", LeafID: "leaf-1"},
			{Type: "file", ID: "t2", Title: "main.go", RelativePath: "main.go", Mode: "edit", IsActive: true},
			{Type: "agent-session", ID: "t3", Title: "Claude", SessionID: "sess-1", Agent: "claude"},
		},
	}
	terms := []orcarpc.TerminalInfo{
		{Handle: "term_abc", LeafID: "leaf-1", WorktreeID: "wt1"},
	}

	root, focused := buildSplitTreeFromSessionTabs("wt1", snap, terms)
	if root == nil || !root.IsSplit || root.Percent != 60 {
		t.Fatalf("expected horizontal split 60%%, got %+v", root)
	}
	if focused != "pane-g2" {
		t.Fatalf("expected focused pane-g2, got %q", focused)
	}
	if len(root.First.Tabs) != 2 || root.First.Tabs[0].TerminalHandle != "term_abc" {
		t.Fatalf("expected t1 resolved to term_abc + t3 in g1, got %+v", root.First.Tabs)
	}
	if root.First.Tabs[0].Title != "OMP > ZCODE" {
		t.Fatalf("expected PUA glyph stripped from title, got %q", root.First.Tabs[0].Title)
	}
	if len(root.Second.Tabs) != 1 || root.Second.Tabs[0].Kind != splittree.TabEditor || root.Second.Tabs[0].FilePath != "main.go" {
		t.Fatalf("expected editor tab in g2, got %+v", root.Second.Tabs)
	}
}

func TestSavedOnlyTerminalCannotAttachUsingSourceIdentity(t *testing.T) {
	snap := &orcarpc.SessionTabsSnapshot{Tabs: []orcarpc.SessionTabItem{
		{ID: "saved", Type: "terminal", Title: "Saved terminal", LeafID: "reused-id", SavedOnly: true},
	}}
	root, _ := buildSplitTreeFromSessionTabs("wt", snap, []orcarpc.TerminalInfo{
		{Handle: "other-terminal", LeafID: "reused-id"},
	})
	tab := root.Tabs[0]
	if tab.ID != "orca-saved" || !tab.SavedOnly || tab.TerminalHandle != "" || tab.RemoteTabID != "" {
		t.Fatalf("saved tab acquired a runtime target: %+v", tab)
	}
}
