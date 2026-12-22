package tabstrip

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// clean fails the test for what a retained view must not do.
func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for what, found := range map[string][]string{
		"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(),
		"static effects": tt.StaticEffects(), "disposed memos": tt.DisposedMemos(),
	} {
		if len(found) > 0 {
			t.Errorf("%s: %v", what, found)
		}
	}
}

// rev is touched after a test changes the leaf it shows.
var rev rx.Rev

func shown(leaf *splittree.Node) func() splittree.Node {
	return func() splittree.Node {
		rev.Track()
		shown := *leaf
		shown.Tabs = slices.Clone(leaf.Tabs)
		return shown
	}
}

// choose has leaf follow the tab chosen in its strip.
func choose(leaf *splittree.Node) func(string, int) {
	return func(_ string, i int) {
		leaf.ActiveTab = i
		rev.Touch()
	}
}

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
	st := NewState()
	selected := -1
	tester := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{
			Palette: theme.Colors,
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
				choose(leaf)("", idx)
			},
		})
	}, 640, 80)
	defer func() { clean(t, tester) }()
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
	st := NewState()
	tt := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{Palette: theme.Colors})
	}, 600, 150)
	defer func() { clean(t, tt) }()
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

func TestTabCloseHasDedicatedTargetWithoutMovingNeighbors(t *testing.T) {
	leaf := &splittree.Node{
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{ID: "a", Kind: splittree.TabTerminal, Title: "Terminal"},
			{ID: "b", Kind: splittree.TabEditor, Title: "README.md"},
			{ID: "c", Kind: splittree.TabEditor, Title: "main.go"},
		},
	}
	st := NewState()
	selected, closed := -1, -1
	tt := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{
			Palette:  theme.Colors,
			OnSelect: func(_ string, i int) { selected = i },
			OnClose:  func(_ string, i int) { closed = i },
		})
	}, 600, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()
	target, targetFound := tt.Find("README.md")
	next, nextFound := tt.Find("main.go")
	add, addFound := tt.Find("New tab")
	tab, tabFound := tt.AccessByRole(ui.RoleTab, "README.md")
	close, closeFound := tt.AccessByRole(ui.RoleButton, "Close README.md")
	if !targetFound || !nextFound || !addFound || !tabFound || !closeFound {
		t.Fatal("expected visible tabs and a separate, accessible Close button before pointer hover")
	}
	if b := close.Bounds; b.H != theme.TabH || b.Y != tab.Bounds.Y || b.X < tab.Bounds.X+tab.Bounds.W {
		t.Fatalf("close button overlaps the tab or doesn't span the row: tab %v, close %v", tab.Bounds, b)
	}
	if add.W != theme.ControlSM || add.H != theme.ControlSM || add.Y+add.H/2 != tab.Bounds.Y+tab.Bounds.H/2 {
		t.Fatalf("New tab target %v isn't %g square and centered with the tabs", add, theme.ControlSM)
	}
	tt.MoveTo(ui.Point{X: target.X + target.W/2, Y: target.Y + target.H/2})
	if after, found := tt.AccessByRole(ui.RoleButton, "Close README.md"); !found || after.Bounds != close.Bounds {
		t.Fatalf("close target moved on hover: %v → %v", close.Bounds, after.Bounds)
	}
	for label, before := range map[string]ui.Rect{"README.md": target, "main.go": next, "New tab": add} {
		if after, found := tt.Find(label); !found || before != after {
			t.Errorf("%s moved on hover: %v → %v", label, before, after)
		}
	}
	// The bottom-right corner is outside the old glyph-sized button.
	x, y := close.Bounds.X+close.Bounds.W-1, close.Bounds.Y+close.Bounds.H-1
	tt.MoveTo(ui.Point{X: x, Y: y})
	tt.ClickAt(ui.Point{X: x, Y: y})
	if closed != 1 || selected != -1 || leaf.ActiveTab != 0 {
		t.Fatalf("clicking inactive Close: closed %d, selected %d, active %d", closed, selected, leaf.ActiveTab)
	}
}

func TestDuplicateTabNamesStayDistinctThroughSelectionAndReordering(t *testing.T) {
	leaf := &splittree.Node{
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{ID: "a", Kind: splittree.TabTerminal, Title: "Terminal"},
			{ID: "b", Kind: splittree.TabTerminal, Title: "⠋ Terminal"},
			{ID: "c", Kind: splittree.TabTerminal, Title: "Terminal (1)"},
		},
	}
	st := NewState()
	tt := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{Palette: theme.Colors, OnSelect: choose(leaf)})
	}, 600, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()
	assertSelected := func(want string) {
		t.Helper()
		for _, name := range []string{"Terminal (1)", "Terminal (2)", "Terminal (3)"} {
			tab, ok := tt.AccessByRole(ui.RoleTab, name)
			if !ok || tab.Selected != (name == want) {
				t.Errorf("tab %q: present %t, selected %t (want %t)", name, ok, tab.Selected, name == want)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, "Close "+name); !ok {
				t.Errorf("missing separate Close button for %q", name)
			}
		}
	}
	assertSelected("Terminal (2)")
	if err := tt.Click("Terminal (3)"); err != nil {
		t.Fatal(err)
	}
	assertSelected("Terminal (3)")
	leaf.Tabs[0], leaf.Tabs[1] = leaf.Tabs[1], leaf.Tabs[0]
	leaf.ActiveTab = 0
	rev.Touch()
	tt.Frame()
	assertSelected("Terminal (3)")
}

func TestOverflowScrollbarDoesNotInterceptTabBottom(t *testing.T) {
	leaf := &splittree.Node{PaneID: "pane-1"}
	for _, title := range []string{"Terminal", "README.md", "configuration.md", "release-notes.md"} {
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: title, Kind: splittree.TabTerminal, Title: title})
	}
	st := NewState()
	tt := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{Palette: theme.Colors, OnSelect: choose(leaf)})
	}, 340, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()
	tab, found := tt.AccessByRole(ui.RoleTab, "README.md")
	if !found {
		t.Fatal("missing second tab")
	}
	x, y := tab.Bounds.X+tab.Bounds.W/2, tab.Bounds.Y+tab.Bounds.H-1
	tt.MoveTo(ui.Point{X: x, Y: y})
	tt.ClickAt(ui.Point{X: x, Y: y})
	if leaf.ActiveTab != 1 {
		t.Fatal("click at the bottom of the tab did not select it")
	}
}

func TestTabstripRendersBrandAgentShellAndKindIcons(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"dark", true},
		{"light", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &splittree.Node{
				PaneID:    "pane-1",
				ActiveTab: 0,
				Tabs: []splittree.Tab{
					{ID: "claude-active", Kind: splittree.TabTerminal, Title: "Claude active", Agent: "claude"},
					{ID: "pwsh", Kind: splittree.TabTerminal, Title: "PowerShell", Shell: "pwsh"},
					{ID: "edit-go", Kind: splittree.TabEditor, Title: "SameFile", FilePath: "main.go"},
					{ID: "diff-go", Kind: splittree.TabDiff, Title: "SameDiff", FilePath: "main.go"},
					{ID: "web", Kind: splittree.TabBrowser, Title: "WebPage", URL: "https://example.com"},
					{ID: "doc", Kind: splittree.TabBrowser, Title: "DocPage", DocFilePath: "README.md"},
					{ID: "chat", Kind: splittree.TabChat, Title: "Codex chat", Agent: "codex"},
				},
			}
			st := NewState()
			tt := ui.NewTester(func() {
				Render(shown(leaf), st, Callbacks{
					Palette: theme.Colors,
					Agent:   func(tab splittree.Tab) string { return tab.Agent },
					Shell:   func(tab splittree.Tab) string { return tab.Shell },
				})
			}, 980, 64)
			defer func() { clean(t, tt) }()
			tt.SetDark(tc.dark)
			tt.SetScale(2)
			tt.Frame()

			img := tt.Image()
			claudeTab, ok := tt.AccessByRole(ui.RoleTab, "Claude active")
			if !ok {
				t.Fatal("missing Claude active tab")
			}
			// Sample the leading icon region inside the active Claude tab (2x scale) and
			// verify Claude's warm terracotta brand fill (#D97757) is preserved rather than monochrome.
			ix0 := int(claudeTab.Bounds.X*2) + 8
			iy0 := int(claudeTab.Bounds.Y*2) + 8
			ix1 := ix0 + 40
			iy1 := int((claudeTab.Bounds.Y+claudeTab.Bounds.H)*2) - 8
			foundTerracotta := false
			for y := iy0; y < iy1 && y < img.Bounds().Max.Y; y++ {
				for x := ix0; x < ix1 && x < img.Bounds().Max.X; x++ {
					px := img.RGBAAt(x, y)
					if int(px.R) > 170 && int(px.R)-int(px.G) > 35 && int(px.R)-int(px.B) > 65 {
						foundTerracotta = true
						break
					}
				}
			}
			if !foundTerracotta {
				t.Fatalf("expected Claude brand terracotta pixels in leading icon region (%d..%d, %d..%d)", ix0, ix1, iy0, iy1)
			}

			iconChecksum := func(tabLabel string) uint64 {
				node, found := tt.AccessByRole(ui.RoleTab, tabLabel)
				if !found {
					t.Fatalf("missing tab %q", tabLabel)
				}
				x0 := int(node.Bounds.X*2) + 12
				y0 := int(node.Bounds.Y*2) + 10
				var sum uint64
				for dy := 0; dy < 32; dy++ {
					for dx := 0; dx < 32; dx++ {
						px := img.RGBAAt(x0+dx, y0+dy)
						// Normalize relative to tab background at top-left corner of the tab interior
						bg := img.RGBAAt(int(node.Bounds.X*2)+4, int(node.Bounds.Y*2)+10)
						dr := int(px.R) - int(bg.R)
						dg := int(px.G) - int(bg.G)
						db := int(px.B) - int(bg.B)
						if dr != 0 || dg != 0 || db != 0 {
							sum = sum*131 + uint64(dx*37+dy*17+dr*7+dg*5+db*3+1024)
						}
					}
				}
				return sum
			}

			if editHash, diffHash := iconChecksum("SameFile"), iconChecksum("SameDiff"); editHash == 0 || diffHash == 0 || editHash == diffHash {
				t.Fatalf("expected Editor and Diff tabs for main.go to render distinct leading icons (edit=%d diff=%d)", editHash, diffHash)
			}
			if webHash, docHash := iconChecksum("WebPage"), iconChecksum("DocPage"); webHash == 0 || docHash == 0 || webHash == docHash {
				t.Fatalf("expected Browser web and workspace-doc tabs to render distinct leading icons (web=%d doc=%d)", webHash, docHash)
			}
		})
	}
}

func TestNewTabFollowsLastTabUntilOverflowPinsItAtEnd(t *testing.T) {
	leaf := &splittree.Node{
		PaneID:    "pane-1",
		ActiveTab: 0,
		Tabs: []splittree.Tab{
			{ID: "t1", Kind: splittree.TabTerminal, Title: "Terminal"},
			{ID: "t2", Kind: splittree.TabEditor, Title: "main.go"},
		},
	}
	st := NewState()
	render := func() {
		Render(shown(leaf), st, Callbacks{
			Palette: theme.Colors,
			Trailing: func() {
				ui.ButtonBase().Style(s.Width(theme.ControlSM), s.Height(theme.ControlSM)).Label("Trailing action")
			},
		})
	}

	// 1. Non-overflowing strip: "+" sits immediately right of the last tab, well left of Trailing.
	wide := ui.NewTester(render, 800, 64)
	defer func() { clean(t, wide) }()
	wide.Frame()
	lastClose, okClose := wide.AccessByRole(ui.RoleButton, "Close main.go")
	add, okAdd := wide.Find("New tab")
	trail, okTrail := wide.Find("Trailing action")
	if !okClose || !okAdd || !okTrail {
		t.Fatalf("expected last close, New tab, and Trailing action: close=%v add=%v trail=%v", okClose, okAdd, okTrail)
	}
	if gap := add.X - (lastClose.Bounds.X + lastClose.Bounds.W); gap < 0 || gap > theme.Space2 {
		t.Fatalf("expected New tab immediately beside last tab when not overflowing, got gap=%.1f (close=%+v add=%+v)", gap, lastClose.Bounds, add)
	}
	if trail.X-(add.X+add.W) < 200 {
		t.Fatalf("expected wide drag spacer between New tab and Trailing when not overflowing: add=%+v trail=%+v", add, trail)
	}

	// 2. Overflowing strip: "+" pins at the right end right before Trailing.
	for _, title := range []string{"README.md", "go.mod", "server.go", "automations.go", "theme.go"} {
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: title, Kind: splittree.TabEditor, Title: title})
	}
	narrow := ui.NewTester(render, 420, 64)
	defer func() { clean(t, narrow) }()
	narrow.Frame()
	addN, okAddN := narrow.Find("New tab")
	trailN, okTrailN := narrow.Find("Trailing action")
	if !okAddN || !okTrailN {
		t.Fatalf("expected New tab and Trailing on overflowing strip: add=%v trail=%v", okAddN, okTrailN)
	}
	if gap := trailN.X - (addN.X + addN.W); gap < 0 || gap > theme.Space1+1 {
		t.Fatalf("expected New tab pinned right beside Trailing on overflow, got gap=%.1f (add=%+v trail=%+v)", gap, addN, trailN)
	}
}

func TestTabContextMenuOffersContinueInChatForTheClickedTab(t *testing.T) {
	leaf := &splittree.Node{
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{ID: "shell", Kind: splittree.TabTerminal, Title: "Plain shell", TerminalHandle: "term_shell"},
			{ID: "agent", Kind: splittree.TabTerminal, Title: "Agent terminal", TerminalHandle: "term_agent", Agent: "claude"},
		},
	}
	st := NewState()
	var handed []string
	tt := ui.NewTester(func() {
		Render(shown(leaf), st, Callbacks{
			Palette: theme.Colors,
			ContinueInChat: func(tab splittree.Tab) func() {
				if tab.Agent == "" {
					return nil
				}
				return func() { handed = append(handed, tab.TerminalHandle) }
			},
		})
	}, 600, 150)
	defer func() { clean(t, tt) }()
	if err := tt.RightClick("Plain shell"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Continue in chat"); err == nil {
		t.Fatal("a plain shell tab offered Continue in chat")
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.RightClick("Agent terminal"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Continue in chat"); err != nil {
		t.Fatal(err)
	}
	if len(handed) != 1 || handed[0] != "term_agent" || leaf.ActiveTab != 0 {
		t.Fatalf("handed off %v with tab %d active, want term_agent once and tab 0", handed, leaf.ActiveTab)
	}
}

func threeTabs() *splittree.Node {
	return &splittree.Node{PaneID: "pane-1", Tabs: []splittree.Tab{
		{ID: "a", Kind: splittree.TabTerminal, Title: "one", TerminalHandle: "a"},
		{ID: "b", Kind: splittree.TabTerminal, Title: "two", TerminalHandle: "b"},
		{ID: "c", Kind: splittree.TabTerminal, Title: "three", TerminalHandle: "c"},
	}}
}

func TestOneTabUpdatesAlone(t *testing.T) {
	leaf := threeTabs()
	urgency, unread := map[string]state.Urgency{}, map[string]bool{}
	made := map[string]int{}
	tt := ui.NewTester(func() {
		Render(shown(leaf), NewState(), Callbacks{
			Palette: theme.Colors,
			Urgency: func(tab splittree.Tab) state.Urgency { return urgency[tab.ID] },
			Unread:  func(tab splittree.Tab) bool { return unread[tab.ID] },
		})
	}, 600, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()

	before := tt.Stats()
	rev.Touch()
	tt.Frame()
	if after := tt.Stats(); after.Made != before.Made || after.Arranged != before.Arranged || after.Painted != before.Painted {
		t.Fatalf("an unrelated touch did work: %+v, then %+v", before, after)
	}

	leaf.Tabs[1].Title = "renamed"
	rev.Touch()
	tt.Frame()
	if n := tt.Stats().Made - before.Made; n != 0 || !tt.HasExactText("renamed") {
		t.Fatalf("a title made %d nodes: %q", n, tt.Texts())
	}

	// A status makes its mark and nothing else, whatever tabs there are.
	step := func(name string, change func()) {
		was := tt.Stats().Made
		change()
		rev.Touch()
		tt.Frame()
		made[name] = tt.Stats().Made - was
		if made[name] == 0 || made[name] > 6 {
			t.Errorf("%s made %d nodes", name, made[name])
		}
	}
	step("working", func() { urgency["b"] = state.UrgencyWorking })
	step("unread", func() { urgency["b"], unread["b"] = state.UrgencyDone, true })

	// The other rows keep the focus they have as a tab goes and one comes.
	if err := tt.Focus("Close three"); err != nil {
		t.Fatal(err)
	}
	leaf.Tabs = append(slices.Delete(leaf.Tabs, 0, 1), splittree.Tab{ID: "d", Kind: splittree.TabTerminal, Title: "four"})
	rev.Touch()
	tt.Frame()
	if !tt.Focused("Close three") || !tt.HasExactText("four") || tt.HasExactText("one") {
		t.Fatalf("after a tab closed: focused %v, %q", tt.Focused("Close three"), tt.Texts())
	}
}

func TestDraggingReordersAndTheKeysChoose(t *testing.T) {
	leaf := threeTabs()
	var moved [][2]int
	tt := ui.NewTester(func() {
		Render(shown(leaf), NewState(), Callbacks{
			Palette:  theme.Colors,
			OnSelect: choose(leaf),
			OnReorder: func(pane string, from, to int) {
				if pane != "pane-1" {
					t.Errorf("reordered in %q", pane)
				}
				moved = append(moved, [2]int{from, to})
				tab := leaf.Tabs[from]
				leaf.Tabs = slices.Insert(slices.Delete(leaf.Tabs, from, from+1), to, tab)
				rev.Touch()
			},
		})
	}, 600, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()
	center := func(name string) ui.Point {
		t.Helper()
		tab, ok := tt.AccessByRole(ui.RoleTab, name)
		if !ok {
			t.Fatalf("no tab %q", name)
		}
		return tab.Bounds.Center()
	}
	tt.Drag(center("one"), center("three"))
	tt.Advance(time.Second)
	if !slices.Equal(moved, [][2]int{{0, 2}}) || center("one").X < center("three").X {
		t.Fatalf("moved %v, one at %v, three at %v", moved, center("one"), center("three"))
	}
	// The dragged row's place follows it.
	tt.Drag(center("one"), center("two"))
	if len(moved) != 2 || moved[1] != [2]int{2, 0} {
		t.Fatalf("moved %v", moved)
	}

	if err := tt.Click("one"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	if leaf.ActiveTab != 1 {
		t.Fatalf("Right chose tab %d", leaf.ActiveTab)
	}
}

func TestTheActiveTabScrollsIntoView(t *testing.T) {
	leaf := &splittree.Node{PaneID: "pane-1"}
	for _, title := range []string{"Terminal", "README.md", "configuration.md", "release-notes.md", "last.md"} {
		leaf.Tabs = append(leaf.Tabs, splittree.Tab{ID: title, Kind: splittree.TabTerminal, Title: title})
	}
	leaf.ActiveTab = 4
	tt := ui.NewTester(func() { Render(shown(leaf), NewState(), Callbacks{Palette: theme.Colors}) }, 340, 80)
	defer func() { clean(t, tt) }()
	tt.Frame()
	visible := func(name string) {
		t.Helper()
		tt.Frame()
		tab, ok := tt.AccessByRole(ui.RoleTab, name)
		add, _ := tt.Find("New tab")
		if !ok || tab.Bounds.X < 0 || tab.Bounds.X+tab.Bounds.W > add.X {
			t.Fatalf("%q at %v is out of view, + at %v", name, tab.Bounds, add)
		}
	}
	visible("last.md")
	leaf.ActiveTab = 0
	rev.Touch()
	visible("Terminal")
	leaf.ActiveTab = 2
	rev.Touch()
	visible("configuration.md")
	tt.Resize(280, 80)
	visible("configuration.md")
}
