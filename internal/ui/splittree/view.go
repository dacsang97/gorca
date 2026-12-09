package splittree

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
	OnSplit    func(paneID string, axis Axis)
	OnZoom     func(paneID string)
	OnCloseTab func(paneID string, index int)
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
	build := ui.SplitPercent
	if node.Axis == AxisVertical {
		build = ui.SplitVerticalPercent
	}
	sp := cb.Palette.PaneSplitAccent(c, build, &node.Percent,
		func() { renderNode(c, layout, node.First, cb) },
		func() { renderNode(c, layout, node.Second, cb) },
	)
	sp.SplitLimits(ui.SplitLimits{FirstMin: 120, SecondMin: 120}).SplitReset(DefaultPercent).Fill()
	type resizeState struct{ held, dirty bool }
	resize := ui.Local(sp, resizeState{}, func() resizeState { return resizeState{} })
	sp.ObserveInput(func(ev ui.InputEvent) {
		if ev.Button == 0 {
			switch ev.Kind {
			case ui.InputPointerDown:
				resize.held = true
			case ui.InputPointerUp:
				resize.held = false
			}
		}
	})
	if sp.Changed() {
		node.Percent = ClampPercent(node.Percent)
		resize.dirty = true
	}
	if resize.dirty && !resize.held {
		resize.dirty = false
		if cb.OnChanged != nil {
			cb.OnChanged()
		}
	}
}

func renderLeaf(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks) {
	focused := layout.FocusedPaneID == leaf.PaneID

	c.Key(leaf.PaneID)
	box := ui.Column(c).
		Fill().
		Background(cb.Palette.BgPanel)
	box.PopoverMenu(func(menu *ui.Menu) {
		if menu.Item("Copy ID").Chosen() {
			c.WriteClipboard(leaf.CopyID())
		}
	})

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
	_, dragOver := ui.DragOver[PaneDrag](box)

	box.Children(func() {
		content := ui.Column(c.Key("pane-content")).Fill()
		// Terminal and editor handlers take the press before Clicked can
		// propagate. Observe it without consuming their input.
		if cb.OnFocus != nil && !focused {
			content.ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
					cb.OnFocus(leaf.PaneID)
				}
			})
		}
		content.Children(func() {
			if cb.RenderLeaf != nil {
				cb.RenderLeaf(c, leaf, focused)
			}
		})
		if dragOver {
			ui.Box(c.Key("pane-drop-preview")).Absolute().Left(2).Top(2).Right(2).Bottom(2).
				Radius(theme.RadiusSM).PassThrough().
				Background(cb.Palette.AccentSoft).Border(1, cb.Palette.Accent)
		}
		renderPaneActions(c, layout, leaf, cb)
	})
}

func renderPaneActions(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks) {
	canSplit := cb.OnSplit != nil
	canZoom := cb.OnZoom != nil && layout.Root.IsSplit
	canClose := cb.OnCloseTab != nil && leaf.ActiveTab >= 0 && leaf.ActiveTab < len(leaf.Tabs)
	if !canSplit && !canZoom && !canClose {
		return
	}

	p := cb.Palette
	corner := ui.Box(c.Key("pane-actions")).Absolute().Top(0).Right(0).ZIndex(1).Padding(theme.Space1)
	if !corner.Hovered() && !corner.FocusWithin() {
		corner.Opacity(0)
	}
	corner.Children(func() {
		inset := theme.RadiusSM - theme.RadiusXS
		bar := ui.Row(c.Key("pane-action-bar")).Padding(inset).Gap(inset).
			AlignItems(ui.Center).Radius(theme.RadiusSM).Background(p.BgElevated)
		p.Elevate(bar, theme.ElevationTooltip)
		bar.Children(func() {
			button := func(key, label string, icon *ui.SVG, destructive bool) bool {
				b := ui.ButtonBase(c.Key(key)).KeepFocus().FocusRing(true)
				return uikit.StyleActionIcon(c, b, icon, p, uikit.ActionIconProps{
					BoxSize: theme.ControlXS, GlyphSize: 14, Title: label,
					Danger: destructive && (b.Hovered() || b.Focused()),
				}).Clicked()
			}
			if canSplit {
				if button("split-right", "Split pane right", icons.SplitRight, false) {
					cb.OnSplit(leaf.PaneID, AxisHorizontal)
				}
				if button("split-down", "Split pane down", icons.SplitDown, false) {
					cb.OnSplit(leaf.PaneID, AxisVertical)
				}
			}
			if canZoom {
				label, icon := "Expand pane", icons.Zoom
				if layout.ZoomedPaneID == leaf.PaneID {
					label, icon = "Restore pane layout", icons.Unzoom
				}
				if button("zoom", label, icon, false) {
					cb.OnZoom(leaf.PaneID)
				}
			}
			if canClose && button("close", "Close active tab in pane", icons.Close, true) {
				cb.OnCloseTab(leaf.PaneID, leaf.ActiveTab)
			}
		})
	})
}
