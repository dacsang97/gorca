package splittree

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// TestSplitTreeSiblingCloseNoPanicAndStateRetention verifies our c.Key(split.ID)
// and c.Key(leaf.PaneID) discipline under headless ui.NewTester.
func TestSplitTreeSiblingCloseNoPanicAndStateRetention(t *testing.T) {
	layout := NewDefaultLayout()
	p1 := layout.FocusedPaneID
	p2, ok := layout.SplitPane(p1, AxisHorizontal, Tab{Kind: TabEditor, Title: "editor.go"})
	if !ok {
		t.Fatal("SplitPane failed")
	}

	renderedPanes := map[string]int{}
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, layout, RenderCallbacks{
			Palette: theme.Dark,
			RenderLeaf: func(c *ui.Context, leaf *Node, focused bool) {
				renderedPanes[leaf.PaneID]++
				ui.Text(c, leaf.PaneID)
			},
		})
	}, 1200, 800)

	tester.Frame()
	if renderedPanes[p1] == 0 || renderedPanes[p2] == 0 {
		t.Fatalf("expected both panes rendered, got %+v", renderedPanes)
	}

	// Close sibling p1 -> p2 promoted to root without panicking ("Key on a Split").
	if !layout.ClosePane(p1) {
		t.Fatal("ClosePane(p1) failed")
	}
	beforeP2 := renderedPanes[p2]
	tester.Frame()
	if renderedPanes[p2] <= beforeP2 {
		t.Fatalf("expected surviving pane %s to render cleanly after sibling close", p2)
	}
}

func TestSplitPanePointerFocusResizeAndClose(t *testing.T) {
	layout := NewDefaultLayout()
	left := layout.FocusedPaneID
	right, _ := layout.SplitPane(left, AxisHorizontal, Tab{Kind: TabTerminal, Title: "right"})
	bottom, _ := layout.SplitPane(right, AxisVertical, Tab{Kind: TabTerminal, Title: "bottom"})
	var presses, saved int
	tt := ui.NewTester(func(c *ui.Context) {
		Render(c, layout, RenderCallbacks{
			Palette:   theme.Dark,
			OnFocus:   func(id string) { layout.FocusedPaneID = id },
			OnChanged: func() { saved++ },
			OnCloseTab: func(id string, index int) {
				layout.CloseTab(id, index)
			},
			RenderLeaf: func(c *ui.Context, leaf *Node, _ bool) {
				ui.Box(c).Fill().Focusable().Label(leaf.PaneID).HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
						presses++
					}
					return true
				})
			},
		})
	}, 900, 600)
	img := tt.Image()
	background := img.RGBAAt(100, 150)
	for _, point := range [][2]int{{447, 150}, {453, 150}, {700, 297}, {700, 303}, {0, 0}} {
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
	tt.Press(100, 80)
	if layout.FocusedPaneID != left || presses != 1 {
		t.Fatalf("press did not focus the left pane and reach its terminal: %s, %d", layout.FocusedPaneID, presses)
	}
	tt.Release(100, 80)
	tt.Press(450, 150)
	tt.Move(500, 150)
	tt.Move(540, 150)
	if layout.Root.Percent <= 50 || saved != 0 {
		t.Fatalf("divider did not resize live without saving: %v, %d saves", layout.Root.Percent, saved)
	}
	tt.Release(540, 150)
	if saved != 1 {
		t.Fatalf("divider release persisted %d times, want 1", saved)
	}
	tt.Press(800, 460)
	tt.Release(800, 460)
	if layout.FocusedPaneID != bottom {
		t.Fatalf("expected bottom split focus, got %s", layout.FocusedPaneID)
	}
	tt.Move(895, 305)
	tt.Press(882, 320)
	tt.Release(882, 320)
	if layout.FindPane(bottom) != nil || layout.FocusedPaneID != right {
		t.Fatalf("closing the bottom split did not promote its neighbor: focus %s", layout.FocusedPaneID)
	}
}

func TestSplitDividerHoverShowsMutedAccent(t *testing.T) {
	for _, pal := range []theme.Palette{theme.Light, theme.Dark} {
		layout := NewDefaultLayout()
		layout.SplitPane(layout.FocusedPaneID, AxisHorizontal, Tab{Kind: TabTerminal})
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(pal.UITheme())
			Render(c, layout, RenderCallbacks{
				Palette:    pal,
				RenderLeaf: func(c *ui.Context, _ *Node, _ bool) { ui.Box(c).Fill() },
			})
		}, 600, 400)
		idle := tt.Image()
		tt.Move(300, 200)
		hover := tt.Image()
		changed := 0
		for x := 298; x <= 302; x++ {
			pixel := hover.RGBAAt(x, 200)
			if pixel != idle.RGBAAt(x, 200) {
				changed++
				if int(pixel.B)-int(pixel.R) < 8 {
					t.Errorf("dark=%v: hovered divider has no visible blue tint: %v", pal.IsDark, pixel)
				}
			}
		}
		if changed != 1 {
			t.Errorf("dark=%v: hover changed %d pixels across the divider, want 1", pal.IsDark, changed)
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
	tt := ui.NewTester(func(c *ui.Context) {
		Render(c, layout, RenderCallbacks{
			Palette: theme.Dark,
			OnFocus: func(id string) { layout.FocusedPaneID = id },
			RenderLeaf: func(c *ui.Context, leaf *Node, _ bool) {
				ui.Text(c, leaf.PaneID)
			},
		})
	}, 600, 300)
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
