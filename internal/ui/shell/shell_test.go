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
