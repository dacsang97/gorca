package tabstrip

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestTabstripRendersUnreadDoneHighlightAndBell(t *testing.T) {
	leaf := &splittree.Node{
		PaneID:    "pane-1",
		ActiveTab: 0,
		Tabs: []splittree.Tab{
			{ID: "t1", Kind: splittree.TabTerminal, Title: "Active tab", TerminalHandle: "term_1"},
			{ID: "t2", Kind: splittree.TabTerminal, Title: "Unread done", TerminalHandle: "term_2"},
			{ID: "t3", Kind: splittree.TabTerminal, Title: "Read done", TerminalHandle: "term_3"},
			{ID: "t4", Kind: splittree.TabTerminal, Title: "Working", TerminalHandle: "term_4"},
		},
	}
	var st State
	selected := -1
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, leaf, &st, Callbacks{
			Palette: theme.Dark,
			Urgency: func(tab splittree.Tab) state.Urgency {
				switch tab.TerminalHandle {
				case "term_2", "term_3":
					return state.UrgencyDone
				case "term_4":
					return state.UrgencyWorking
				default:
					return state.UrgencyIdle
				}
			},
			Unread: func(tab splittree.Tab) bool {
				return tab.TerminalHandle == "term_2"
			},
			OnSelect: func(_ string, idx int) {
				selected = idx
				leaf.ActiveTab = idx
			},
		})
	}, 640, 80)
	tester.Frame()

	for _, label := range []string{"Active tab", "Unread done", "Read done", "Working"} {
		if !tester.HasText(label) {
			t.Fatalf("missing tab %q: %v", label, tester.Texts())
		}
	}
	if err := tester.Click("Unread done"); err != nil {
		t.Fatalf("failed to click unread tab: %v", err)
	}
	if selected != 1 {
		t.Fatalf("selected = %d, want 1", selected)
	}
}

func TestTabstripCopyIDUsesClickedTab(t *testing.T) {
	leaf := &splittree.Node{
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{ID: "editor-1", Kind: splittree.TabEditor, Title: "Local editor"},
			{ID: "orca-tab-2::leaf-3", RemoteTabID: "tab-2::leaf-3", Kind: splittree.TabTerminal, Title: "Host split terminal"},
		},
	}
	var st State
	tt := ui.NewTester(func(c *ui.Context) {
		Render(c, leaf, &st, Callbacks{Palette: theme.Dark})
	}, 600, 150)
	for _, tc := range []struct{ label, id string }{
		{"Host split terminal", "tab-2"},
		{"Local editor", "editor-1"},
	} {
		if err := tt.RightClick(tc.label); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("Copy ID"); err != nil {
			t.Fatal(err)
		}
		if got := tt.Clipboard(); got != tc.id || leaf.ActiveTab != 0 {
			t.Fatalf("copying %q wrote %q (want %q), active tab %d (want 0)", tc.label, got, tc.id, leaf.ActiveTab)
		}
	}
}

func TestTabHoverShowsCloseWithoutMovingNeighbors(t *testing.T) {
	leaf := &splittree.Node{
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{ID: "a", Kind: splittree.TabTerminal, Title: "Terminal"},
			{ID: "b", Kind: splittree.TabEditor, Title: "README.md"},
			{ID: "c", Kind: splittree.TabEditor, Title: "main.go"},
		},
	}
	var st State
	tt := ui.NewTester(func(c *ui.Context) {
		Render(c, leaf, &st, Callbacks{Palette: theme.Dark})
	}, 600, 80)
	tt.Frame()
	target, targetFound := tt.Find("README.md")
	next, nextFound := tt.Find("main.go")
	add, addFound := tt.Find("New tab")
	if !targetFound || !nextFound || !addFound || tt.HasText("Close README.md") {
		t.Fatal("expected visible tabs with the inactive close button hidden")
	}
	tt.Move(target.X+target.W/2, target.Y+target.H/2)
	if !tt.HasText("Close README.md") {
		t.Fatal("hovering an inactive tab did not reveal its close button")
	}
	for label, before := range map[string]ui.Rect{"README.md": target, "main.go": next, "New tab": add} {
		if after, found := tt.Find(label); !found || before != after {
			t.Errorf("%s moved on hover: %v → %v", label, before, after)
		}
	}
}

func TestOverflowScrollbarDoesNotInterceptTabBottom(t *testing.T) {
	leaf := &splittree.Node{PaneID: "pane-1"}
	for _, title := range []string{"Terminal", "README.md", "configuration.md", "release-notes.md"} {
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: title, Kind: splittree.TabTerminal, Title: title})
	}
	var st State
	tt := ui.NewTester(func(c *ui.Context) {
		Render(c, leaf, &st, Callbacks{Palette: theme.Dark})
	}, 340, 80)
	tt.Frame()
	tab, found := tt.Find("README.md")
	if !found {
		t.Fatal("missing second tab")
	}
	x, y := tab.X+tab.W/2, theme.Space1+theme.TabH-1
	tt.Move(x, y)
	tt.ClickAt(x, y)
	if leaf.ActiveTab != 1 {
		t.Fatal("click at the bottom of the tab did not select it")
	}
}
