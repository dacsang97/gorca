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
