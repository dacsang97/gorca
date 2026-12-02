package splittree

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// PaneDrag is the typed drag payload for drag-to-swap between split-tree leaf panes.
type PaneDrag struct {
	SourcePaneID string
}

// TabDrag is the typed drag payload for dragging tabs within or across panes.
type TabDrag struct {
	SourcePaneID string
	TabIndex     int
	TabID        string
}

type RenderCallbacks struct {
	Palette    theme.Palette
	RenderLeaf func(c *ui.Context, leaf *Node, focused bool)
	OnFocus    func(paneID string)
	OnSwap     func(srcPaneID, dstPaneID string)
	OnDropTab  func(drag TabDrag, dstPaneID string)
	OnChanged  func()
}

// Render builds the recursive split-tree UI.
// Keying discipline (critical MyGo invariant):
//   - Call c.Key(split.ID) BEFORE ui.SplitPercent / ui.SplitVerticalPercent (never chain .Key() on a Split).
//   - Call c.Key(leaf.PaneID) BEFORE each leaf's root container so retained terminal/editor/scroll state
//     survives sibling closure and pane swaps.
func Render(c *ui.Context, layout *Layout, cb RenderCallbacks) {
	if layout == nil || layout.Root == nil {
		return
	}
	if layout.ZoomedPaneID != "" {
		if zoomed := layout.FindPane(layout.ZoomedPaneID); zoomed != nil {
			renderLeaf(c, layout, zoomed, cb)
			return
		}
	}
	renderNode(c, layout, layout.Root, cb)
}

func renderNode(c *ui.Context, layout *Layout, node *Node, cb RenderCallbacks) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		renderLeaf(c, layout, node, cb)
		return
	}
	node.Percent = ClampPercent(node.Percent)
	c.Key(node.ID)
	var sp ui.Element
	if node.Axis == AxisVertical {
		sp = ui.SplitVerticalPercent(c, &node.Percent,
			func() { renderNode(c, layout, node.First, cb) },
			func() { renderNode(c, layout, node.Second, cb) },
		)
	} else {
		sp = ui.SplitPercent(c, &node.Percent,
			func() { renderNode(c, layout, node.First, cb) },
			func() { renderNode(c, layout, node.Second, cb) },
		)
	}
	sp.SplitLimits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).Fill()
	if sp.Changed() {
		node.Percent = ClampPercent(node.Percent)
		if cb.OnChanged != nil {
			cb.OnChanged()
		}
	}
}

func renderLeaf(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks) {
	focused := layout.FocusedPaneID == leaf.PaneID
	multiPane := layout.Root != nil && layout.Root.IsSplit && layout.ZoomedPaneID == ""

	c.Key(leaf.PaneID)
	box := ui.Column(c).
		Fill().
		Background(cb.Palette.BgPanel)

	if multiPane {
		if focused {
			box.Border(1, cb.Palette.BorderFocus)
		} else {
			box.Border(1, cb.Palette.BorderSubtle)
		}
	}

	if drag, ok := ui.Drop[PaneDrag](box); ok && drag.SourcePaneID != leaf.PaneID {
		if cb.OnSwap != nil {
			cb.OnSwap(drag.SourcePaneID, leaf.PaneID)
		}
	}
	if tdrag, ok := ui.Drop[TabDrag](box); ok && tdrag.SourcePaneID != leaf.PaneID {
		if cb.OnDropTab != nil {
			cb.OnDropTab(tdrag, leaf.PaneID)
		}
	}
	if _, over := ui.DragOver[PaneDrag](box); over {
		box.Border(2, cb.Palette.Accent)
	}

	box.Children(func() {
		if cb.RenderLeaf != nil {
			cb.RenderLeaf(c, leaf, focused)
		}
	})
	if box.Clicked() && !focused && cb.OnFocus != nil {
		cb.OnFocus(leaf.PaneID)
	}
}
