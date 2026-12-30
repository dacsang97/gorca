package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestInlineThreadTabsWorkspaceActions(t *testing.T) {
	s := NewState()
	var opened, closed string
	rows := []ThreadTab{{TabID: "browser", Kind: splittree.TabBrowser, Title: "Preview"}, {TabID: "file", Kind: splittree.TabEditor, Title: "main.go"}}
	tt := newTester(t, func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
			Palette: theme.Dark,
			Machines: func() []MachineCatalog {
				return []MachineCatalog{{
					ID: "local", Name: "Laptop", Active: true,
					Projects: []state.Project{{ID: "p", Name: "Orbit", Path: "/repos/orbit"}},
					Spaces:   []state.Worktree{{ID: "docs", RepoID: "p", Name: "Documentation", Path: "/repos/orbit/docs", Active: true, PRState: "Merged"}},
				}}
			},
			LoadThreads: func([]MachineCatalog) ([]Thread, bool) {
				return []Thread{
					{Agent: state.AgentItem{Name: "Review changes", SessionID: "live", MachineID: "local", WorktreeID: "docs"}},
					{Agent: state.AgentItem{Name: "Previous review", SessionID: "old", MachineID: "local", WorktreeID: "docs"}, Closed: true},
				}, false
			},
			ThreadTabs: func(machineID, workspaceID string) []ThreadTab {
				if machineID == "local" && workspaceID == "docs" {
					return rows
				}
				return nil
			},
			OnOpenThreadTab:  func(tab ThreadTab) { opened = tab.TabID },
			OnCloseThreadTab: func(tab ThreadTab) { closed = tab.TabID },
		}))
	}, 320, 640)
	tt.Frame()
	if !tt.HasText("Review changes") || tt.HasText("Previous review") {
		t.Fatalf("unexpected workspace chats: %v", tt.Texts())
	}
	if err := tt.Click("Open tab: Preview"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Hover("Open tab: main.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Close tab: main.go"); err != nil {
		t.Fatal(err)
	}
	if opened != "browser" || closed != "file" {
		t.Fatalf("open=%q close=%q", opened, closed)
	}
	s.ShowClosedThreads = true
	s.Rev.Touch()
	tt.Frame()
	if !tt.HasText("Previous review") {
		t.Fatalf("missing opted-in closed chat: %v", tt.Texts())
	}
	for _, label := range []string{"Show Threads", "Thread display", "Group threads by PR status", "Search threads and tabs"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !tt.HasText("Merged") {
		t.Fatal(tt.Texts())
	}
	tt.Type("main.go")
	tt.Frame()
	if tt.HasText("Review changes") || tt.HasText("Preview") || !tt.HasText("main.go") {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	if opened != "file" {
		t.Fatalf("search opened %q instead of the matching editor", opened)
	}
}
