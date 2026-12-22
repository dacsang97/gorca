package splittree

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestSplitTreeSiblingCloseNoPanicAndStateRetention verifies that a pane outlives
// the split it was in.
func TestSplitTreeSiblingCloseNoPanicAndStateRetention(t *testing.T) {
	layout := NewDefaultLayout()
	p1 := layout.FocusedPaneID
	p2, ok := layout.SplitPane(p1, AxisHorizontal, Tab{Kind: TabEditor, Title: "editor.go"})
	if !ok {
		t.Fatal("SplitPane failed")
	}

	renderedPanes := map[string]int{}
	tester := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors,
			RenderLeaf: func(pane Pane) {
				renderedPanes[pane.ID]++
				ui.Text(pane.ID)
			},
		})
	}, 1200, 800)

	tester.Frame()
	if renderedPanes[p1] == 0 || renderedPanes[p2] == 0 {
		t.Fatalf("expected both panes rendered, got %+v", renderedPanes)
	}

	// Close sibling p1 -> p2 promoted to root, keeping what it shows.
	if !layout.ClosePane(p1) {
		t.Fatal("ClosePane(p1) failed")
	}
	layout.Rev.Touch()
	tester.Frame()
	if renderedPanes[p2] != 1 || !tester.HasExactText(p2) || tester.HasExactText(p1) {
		t.Fatalf("expected surviving pane %s to stay as it was after sibling close: made %v, texts %q", p2, renderedPanes, tester.Texts())
	}
	clean(t, tester)
}

func TestSplitPanePointerFocusResizeAndClose(t *testing.T) {
	layout := NewDefaultLayout()
	left := layout.FocusedPaneID
	right, _ := layout.SplitPane(left, AxisHorizontal, Tab{Kind: TabTerminal, Title: "right"})
	bottom, _ := layout.SplitPane(right, AxisVertical, Tab{Kind: TabTerminal, Title: "bottom"})
	layout.FocusedPaneID = right
	var presses, saved int
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette:   theme.Colors,
			OnFocus:   func(id string) { layout.FocusedPaneID = id },
			OnChanged: func() { saved++ },
			OnCloseTab: func(id string, index int) {
				layout.CloseTab(id, index)
			},
			RenderLeaf: func(pane Pane) {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Focusable().Label(pane.ID).OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ev.Button == 0 {
						presses++
					}
				})
			},
		})
	}, 900, 600)
	defer func() { clean(t, tt) }()
	img := tt.Image()
	background := img.RGBAAt(100, 150)
	for _, point := range [][2]int{{447, 150}, {453, 150}, {700, 297}, {700, 303}, {0, 80}} {
		if got := img.RGBAAt(point[0], point[1]); got != background {
			t.Fatalf("unexpected gap or pane outline at %v: got %v, want %v", point, got, background)
		}
	}
	vertical, horizontal := 0, 0
	for offset := -2; offset <= 2; offset++ {
		if img.RGBAAt(450+offset, 150) != background {
			vertical++
		}
		if img.RGBAAt(700, 300+offset) != background {
			horizontal++
		}
	}
	if vertical != 1 || horizontal != 1 {
		t.Fatalf("want one-pixel split dividers, got %d vertical and %d horizontal", vertical, horizontal)
	}
	tt.Press(ui.Point{X: 100, Y: 80}, 0)
	if layout.FocusedPaneID != left || presses != 1 {
		t.Fatalf("press did not focus the left pane and reach its terminal: %s, %d", layout.FocusedPaneID, presses)
	}
	tt.Release(ui.Point{X: 100, Y: 80})
	tt.Press(ui.Point{X: 450, Y: 150}, 0)
	tt.MoveTo(ui.Point{X: 500, Y: 150})
	tt.MoveTo(ui.Point{X: 540, Y: 150})
	if layout.Root.Percent <= 50 || saved != 0 {
		t.Fatalf("divider did not resize live without saving: %v, %d saves", layout.Root.Percent, saved)
	}
	tt.Release(ui.Point{X: 540, Y: 150})
	if saved != 1 {
		t.Fatalf("divider release persisted %d times, want 1", saved)
	}
	tt.Press(ui.Point{X: 800, Y: 460}, 0)
	tt.Release(ui.Point{X: 800, Y: 460})
	if layout.FocusedPaneID != bottom {
		t.Fatalf("expected bottom split focus, got %s", layout.FocusedPaneID)
	}
	tt.ClickAt(ui.Point{X: 890, Y: 314})
	if layout.FindPane(bottom) != nil || layout.FocusedPaneID != right {
		t.Fatalf("closing the bottom split did not promote its neighbor: focus %s", layout.FocusedPaneID)
	}
}

func TestPaneQuickActions(t *testing.T) {
	layout := NewDefaultLayout()
	left := layout.FocusedPaneID
	right, _ := layout.SplitPane(left, AxisHorizontal, Tab{Kind: TabEditor, Title: "Right"})
	layout.FocusedPaneID = left
	toolbarClicks := 0
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors,
			OnSplit: func(id string, axis Axis) {
				layout.SplitPane(id, axis, Tab{Kind: TabTerminal, Title: "Terminal"})
			},
			OnZoom: layout.ToggleZoom,
			OnCloseTab: func(id string, index int) {
				layout.CloseTab(id, index)
			},
			RenderLeaf: func(pane Pane) {
				if pane.ID == right {
					ui.Row().Style(s.Width(s.Fill)).Children(func() {
						ui.ButtonBase().Style(s.Width(28), s.Height(28)).Label("Tab toolbar action").OnClick(func() {
							toolbarClicks++
						})
					})
				}
			},
		})
	}, 900, 600)
	defer func() { clean(t, tt) }()
	click := func(x, y float32) {
		t.Helper()
		tt.MoveTo(ui.Point{X: x, Y: y})
		tt.ClickAt(ui.Point{X: x, Y: y})
	}

	if bounds, ok := tt.Find("Tab toolbar action"); !ok || bounds.Y != theme.ControlSM {
		t.Fatalf("the content toolbar should sit below the pane header: %+v", bounds)
	}
	if title, ok := tt.Find("Right"); !ok || title.Y >= theme.ControlSM {
		t.Fatalf("active tab title should be in the pane header: %+v", title)
	}
	headerInk := func() int {
		img := tt.Image()
		mark := img.RGBAAt(760, 10)
		pixels := 0
		for x := 820; x < 899; x++ {
			for y := 4; y < 24; y++ {
				if img.RGBAAt(x, y) != mark {
					pixels++
				}
			}
		}
		return pixels
	}
	tt.MoveTo(ui.Point{X: 800, Y: 80})
	resting := headerInk()
	tt.MoveTo(ui.Point{X: 500, Y: 14}) // Over the title, well outside the action cluster.
	if headerInk() <= resting {
		t.Fatal("hovering the title did not reveal the pane actions")
	}
	tt.MoveTo(ui.Point{X: 800, Y: 80})
	if headerInk() != resting {
		t.Fatal("moving into the pane content did not hide the pane actions")
	}
	if err := tt.Click("Tab toolbar action"); err != nil || toolbarClicks != 1 {
		t.Fatalf("pane actions blocked the tab toolbar: clicks=%d, err=%v", toolbarClicks, err)
	}

	click(870, 14)
	if layout.ZoomedPaneID != right || layout.FocusedPaneID != right {
		t.Fatal("Expand should target the hovered pane, not the previously focused one")
	}
	click(870, 14)
	if layout.ZoomedPaneID != "" {
		t.Fatal("Restore should leave zoom")
	}
	layout.FocusedPaneID = left
	layout.Rev.Touch()
	tt.Frame()
	click(830, 14)
	branch := layout.Root.Second
	if !branch.IsSplit || branch.Axis != AxisHorizontal || branch.First.PaneID != right {
		t.Fatal("Split right should insert a horizontal split at the hovered pane")
	}
	click(850, 14)
	branch = layout.Root.Second.Second
	if !branch.IsSplit || branch.Axis != AxisVertical {
		t.Fatal("Split down should insert a vertical split at the hovered pane")
	}
	bottom := branch.Second.PaneID
	click(890, 314)
	if layout.FindPane(bottom) != nil || layout.FindPane(right) == nil {
		t.Fatal("Close should remove only the clicked split")
	}
}

func TestPaneGripReordersWithoutClosingTabs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		x, y       float32
		axis       Axis
		movedFirst bool
		shades     [2]bool // Top-left and bottom-right samples within the target.
	}{
		{name: "center swaps", x: 450, y: 200, axis: AxisHorizontal, shades: [2]bool{true, true}},
		{name: "left edge", x: 305, y: 200, axis: AxisHorizontal, movedFirst: true, shades: [2]bool{true, false}},
		{name: "right edge", x: 595, y: 200, axis: AxisHorizontal, shades: [2]bool{false, true}},
		{name: "top edge", x: 450, y: 40, axis: AxisVertical, movedFirst: true, shades: [2]bool{true, false}},
		{name: "bottom edge", x: 450, y: 395, axis: AxisVertical, shades: [2]bool{false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := NewDefaultLayout()
			source := layout.FocusedPaneID
			layout.Root.Tabs[0] = Tab{ID: "shell", Kind: TabTerminal, Title: "Build shell", TerminalHandle: "pty-build"}
			layout.OpenOrFocusTab(Tab{ID: "notes", Kind: TabEditor, Title: "Notes"}, nil)
			target, _ := layout.SplitPane(source, AxisHorizontal, Tab{ID: "target", Kind: TabEditor, Title: "Target"})
			saves := 0
			tt := ui.NewTester(func() {
				Render(layout, RenderCallbacks{Palette: theme.Colors, OnChanged: func() { saves++ }})
			}, 600, 400)
			defer func() { clean(t, tt) }()
			if tt.HasText("Build shell") || !tt.HasText("Notes") {
				t.Fatal("pane header did not follow its active tab")
			}
			if tt.HasText("Move pane") {
				t.Fatal("grip should be hidden until the header is hovered")
			}
			tt.MoveTo(ui.Point{X: 70, Y: 14})
			grip, ok := tt.Find("Move pane")
			if center := grip.X + grip.W/2; !ok || center < 149 || center > 151 {
				t.Fatalf("grip must appear at the center of the hovered pane header: %+v", grip)
			}
			x, y := grip.X+grip.W/2, grip.Y+grip.H/2
			tt.MoveTo(ui.Point{X: x, Y: y})
			if tt.Cursor() != s.CursorGrab {
				t.Fatal("pane grip did not show the grab cursor")
			}
			before := tt.Image()
			tt.Press(ui.Point{X: x, Y: y}, 0)
			tt.MoveTo(ui.Point{X: x + 12, Y: y + 25})
			tt.MoveTo(ui.Point{X: 340, Y: 70})
			tt.MoveTo(ui.Point{X: tc.x, Y: tc.y})
			preview := tt.Image()
			for i, pt := range [2][2]int{{370, 100}, {530, 300}} {
				if shaded := preview.RGBAAt(pt[0], pt[1]) != before.RGBAAt(pt[0], pt[1]); shaded != tc.shades[i] {
					t.Fatalf("preview shading at %v = %v, want %v", pt, shaded, tc.shades[i])
				}
			}
			tt.Release(ui.Point{X: tc.x, Y: tc.y})
			pane := layout.FindPane(source)
			if pane == nil || len(pane.Tabs) != 2 || pane.Tabs[0].TerminalHandle != "pty-build" || pane.Tabs[pane.ActiveTab].ID != "notes" {
				t.Fatalf("move lost the source pane's tabs or active tab: %+v", pane)
			}
			first, second := target, source
			if tc.movedFirst {
				first, second = second, first
			}
			root := layout.Root
			if root.Axis != tc.axis || root.First.PaneID != first || root.Second.PaneID != second ||
				layout.FocusedPaneID != target || saves != 1 {
				t.Fatalf("after %s: geometry=%s %s/%s, focus=%s, saves=%d", tc.name, root.Axis,
					root.First.PaneID, root.Second.PaneID, layout.FocusedPaneID, saves)
			}
		})
	}
}

func TestCompactPaneKeepsGripAndSplitActionsSeparate(t *testing.T) {
	layout := NewDefaultLayout()
	layout.SplitPane(layout.FocusedPaneID, AxisHorizontal, Tab{Kind: TabTerminal})
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors, OnSplit: func(string, Axis) {},
			OnZoom: layout.ToggleZoom, OnCloseTab: func(string, int) {},
		})
	}, 300, 220)
	defer func() { clean(t, tt) }()
	tt.MoveTo(ui.Point{X: 75, Y: 14})
	grip, gripOK := tt.Find("Move pane")
	lastSplit, splitOK := tt.Find("Split pane down")
	firstWindow, windowOK := tt.Find("Expand pane")
	if !gripOK || !splitOK || !windowOK || lastSplit.X+lastSplit.W > grip.X || firstWindow.X < grip.X+grip.W {
		t.Fatalf("narrow toolbar overlaps its centered grip: split=%+v grip=%+v zoom=%+v", lastSplit, grip, firstWindow)
	}
	tt.MoveTo(ui.Point{X: 75, Y: 90})
	if tt.HasText("Move pane") {
		t.Fatal("grip stayed visible after leaving the header")
	}
}

func TestPaneGripCancelsAndDisappearsWhenZoomed(t *testing.T) {
	layout := NewDefaultLayout()
	left := layout.FocusedPaneID
	layout.OpenOrFocusTab(Tab{Kind: TabEditor, Title: "Left pane"}, nil)
	right, _ := layout.SplitPane(left, AxisHorizontal, Tab{Kind: TabEditor, Title: "Right pane"})
	saves := 0
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{Palette: theme.Colors, OnChanged: func() { saves++ }})
	}, 600, 400)
	defer func() { clean(t, tt) }()
	tt.MoveTo(ui.Point{X: 70, Y: 14})
	grip, _ := tt.Find("Move pane")
	x, y := grip.X+grip.W/2, grip.Y+grip.H/2
	for _, tc := range []struct {
		name string
		test func()
	}{
		{"escape", func() {
			tt.Press(ui.Point{X: x, Y: y}, 0)
			tt.MoveTo(ui.Point{X: 450, Y: 200})
			tt.Key(0, ui.KeyEscape)
			tt.Release(ui.Point{X: 450, Y: 200})
		}},
		{"same pane", func() {
			tt.Press(ui.Point{X: x, Y: y}, 0)
			tt.MoveTo(ui.Point{X: 150, Y: 200})
			tt.Release(ui.Point{X: 150, Y: 200})
		}},
		{"outside", func() {
			tt.Press(ui.Point{X: x, Y: y}, 0)
			tt.MoveTo(ui.Point{X: 150, Y: 200})
			tt.MoveTo(ui.Point{X: -20, Y: 200})
			tt.Release(ui.Point{X: -20, Y: 200})
		}},
		{"title is not a handle", func() {
			tt.Press(ui.Point{X: 70, Y: y}, 0)
			tt.MoveTo(ui.Point{X: 450, Y: 200})
			tt.Release(ui.Point{X: 450, Y: 200})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt.MoveTo(ui.Point{X: x, Y: y})
			tc.test()
			if layout.Root.First.PaneID != left || layout.Root.Second.PaneID != right || saves != 0 {
				t.Fatal("cancelled drag changed the layout")
			}
		})
	}
	layout.ToggleZoom(right)
	layout.Rev.Touch()
	tt.Frame()
	if tt.HasText("Move pane") || !tt.HasText("Right pane") {
		t.Fatal("zoomed pane must keep its title without offering drag")
	}
	layout.ClosePane(left)
	layout.ToggleZoom(right)
	layout.Rev.Touch()
	tt.Frame()
	if tt.HasText("Move pane") {
		t.Fatal("a single pane must not offer drag")
	}
}

func TestSplitDividerHoverShowsMutedAccent(t *testing.T) {
	for _, dark := range []bool{false, true} {
		layout := NewDefaultLayout()
		layout.SplitPane(layout.FocusedPaneID, AxisHorizontal, Tab{Kind: TabTerminal})
		tt := ui.NewTester(func() {
			ui.Current().SetThemes(theme.Light.UITheme(), theme.Dark.UITheme())
			Render(layout, RenderCallbacks{
				Palette:    theme.Colors,
				RenderLeaf: func(Pane) { ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)) },
			})
		}, 600, 400)
		defer func() { clean(t, tt) }()
		tt.SetDark(dark)
		idle := tt.Image()
		tt.MoveTo(ui.Point{X: 300, Y: 200})
		hover := tt.Image()
		changed := 0
		for x := 298; x <= 302; x++ {
			pixel := hover.RGBAAt(x, 200)
			if pixel != idle.RGBAAt(x, 200) {
				changed++
				if int(pixel.B)-int(pixel.R) < 8 {
					t.Errorf("dark=%v: hovered divider has no visible blue tint: %v", dark, pixel)
				}
			}
		}
		if changed != 1 {
			t.Errorf("dark=%v: hover changed %d pixels across the divider, want 1", dark, changed)
		}
	}
}

func TestSplitPaneCopyIDUsesClickedPane(t *testing.T) {
	layout := NewDefaultLayout()
	left := layout.FocusedPaneID
	right, ok := layout.SplitPane(left, AxisHorizontal, Tab{
		Kind: TabTerminal, RemoteTabID: "terminal-tab::right-leaf", LeafID: "right-leaf",
	})
	if !ok {
		t.Fatal("SplitPane failed")
	}
	layout.FocusedPaneID = left
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors,
			OnFocus: func(id string) { layout.FocusedPaneID = id },
			RenderLeaf: func(pane Pane) {
				ui.Text(pane.ID)
			},
		})
	}, 600, 300)
	defer func() { clean(t, tt) }()
	for _, tc := range []struct{ label, id string }{
		{right, "terminal-tab:right-leaf"},
		{left, left},
	} {
		if err := tt.RightClick(tc.label); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("Copy ID"); err != nil {
			t.Fatal(err)
		}
		if got := tt.Clipboard(); got != tc.id || layout.FocusedPaneID != left {
			t.Fatalf("copying %q wrote %q (want %q), focused pane %q (want %q)", tc.label, got, tc.id, layout.FocusedPaneID, left)
		}
	}
}

func TestPaneContextMenuOffersContinueInChatForItsActiveTab(t *testing.T) {
	layout := NewDefaultLayout()
	shell := layout.FocusedPaneID
	layout.OpenOrFocusTab(Tab{Kind: TabTerminal, TerminalHandle: "term_shell"}, nil)
	agent, ok := layout.SplitPane(shell, AxisHorizontal, Tab{Kind: TabTerminal, TerminalHandle: "term_agent", Agent: "claude"})
	if !ok {
		t.Fatal("SplitPane failed")
	}
	var handed []string
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors,
			RenderLeaf: func(pane Pane) {
				ui.Text(pane.ID)
			},
			ContinueInChat: func(tab Tab) func() {
				if tab.Agent == "" {
					return nil
				}
				return func() { handed = append(handed, tab.TerminalHandle) }
			},
		})
	}, 600, 300)
	defer func() { clean(t, tt) }()
	if err := tt.RightClick(shell); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Continue in chat"); err == nil {
		t.Fatal("a pane showing a plain shell offered Continue in chat")
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.RightClick(agent); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Continue in chat"); err != nil {
		t.Fatal(err)
	}
	if len(handed) != 1 || handed[0] != "term_agent" {
		t.Fatalf("handed off %v, want term_agent once", handed)
	}
}

func TestEmptyWorkspaceReservesNoPaneHeader(t *testing.T) {
	layout := NewDefaultLayout()
	layout.Root.Tabs = nil
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{Palette: theme.Colors, RenderLeaf: func(Pane) {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Label("Pane body")
		}})
	}, 400, 180)
	defer func() { clean(t, tt) }()
	checkTop := func(want float32) {
		t.Helper()
		layout.Rev.Touch()
		tt.Frame()
		if body, ok := tt.Find("Pane body"); !ok || body.Y != want {
			t.Fatalf("body bounds %+v, want top %g", body, want)
		}
	}
	checkTop(0)
	layout.OpenOrFocusTab(Tab{Kind: TabEditor, Title: "main.go"}, nil)
	checkTop(theme.ControlSM)
	if !tt.HasText("main.go") {
		t.Fatal("missing active tab caption")
	}
	layout.CloseTab(layout.FocusedPaneID, 0)
	checkTop(0)
}
