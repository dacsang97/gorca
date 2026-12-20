package splittree

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// DisplayTitle removes terminal status decorations before showing a tab's title in chrome.
func (t Tab) DisplayTitle() string {
	return theme.NormalizeTerminalTitle(theme.CleanDisplayText(t.Title))
}

type paneDrag struct{ source string }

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
	OnDropTab  func(drag TabDrag, dstPaneID string)
	OnChanged  func()
	Agent      func(Tab) string
	Shell      func(Tab) string
	// ContinueInChat returns what hands a terminal tab's agent conversation to
	// a chat, or nil for a tab that has no such hand-off.
	ContinueInChat func(Tab) func()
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
			renderLeaf(c, layout, zoomed, cb, nil)
			return
		}
	}
	if !layout.Root.IsSplit {
		renderLeaf(c, layout, layout.Root, cb, nil)
		return
	}

	var drop paneDrop
	renderNode(c, layout, layout.Root, cb, &drop)
	// Finish building the old tree before moving a leaf out of it.
	if drop.source != "" && layout.movePane(drop) {
		if cb.OnChanged != nil {
			cb.OnChanged()
		}
		c.Invalidate()
	}
}

func renderNode(c *ui.Context, layout *Layout, node *Node, cb RenderCallbacks, drop *paneDrop) {
	if node == nil {
		return
	}
	if !node.IsSplit {
		renderLeaf(c, layout, node, cb, drop)
		return
	}
	node.Percent = ClampPercent(node.Percent)
	c.Key(node.ID)
	build := ui.SplitPercent
	if node.Axis == AxisVertical {
		build = ui.SplitVerticalPercent
	}
	sp := cb.Palette.PaneSplitAccent(c, build, &node.Percent,
		func() { renderNode(c, layout, node.First, cb, drop) },
		func() { renderNode(c, layout, node.Second, cb, drop) },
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

func renderLeaf(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks, drop *paneDrop) {
	focused := layout.FocusedPaneID == leaf.PaneID

	c.Key(leaf.PaneID)
	box := ui.Column(c).
		Fill().
		Background(cb.Palette.BgPanel)
	box.PopoverMenu(func(menu *ui.Menu) {
		if i := leaf.ActiveTab; cb.ContinueInChat != nil && i >= 0 && i < len(leaf.Tabs) {
			if handOff := cb.ContinueInChat(leaf.Tabs[i]); handOff != nil && menu.Item("Continue in chat").Chosen() {
				handOff()
			}
		}
		if menu.Item("Copy ID").Chosen() {
			c.WriteClipboard(leaf.CopyID())
		}
	})

	var preview bool
	var zone paneZone
	if drop != nil {
		if drag, ok := ui.Drop[paneDrag](box); ok && drag.source != leaf.PaneID {
			if z, over := paneDropZone(box); over {
				*drop = paneDrop{source: drag.source, target: leaf.PaneID, zone: z}
			}
		}
		if drag, ok := ui.DragOver[paneDrag](box); ok && drag.source != leaf.PaneID {
			zone, preview = paneDropZone(box)
		}
	}
	if tdrag, ok := ui.Drop[TabDrag](box); ok && tdrag.SourcePaneID != leaf.PaneID {
		if cb.OnDropTab != nil {
			cb.OnDropTab(tdrag, leaf.PaneID)
		}
	}
	box.Children(func() {
		// The workspace tab strip already holds the launcher. Only split
		// panes need grip and zoom controls when they have no tabs.
		if len(leaf.Tabs) > 0 || layout.Root.IsSplit {
			renderPaneHeader(c, layout, leaf, cb, focused, drop != nil)
		}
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
		if preview {
			renderPaneDropPreview(c, cb.Palette, zone)
		}
	})
}

// Choose the closest edge only in the outer quarter; the center swaps panes.
func paneDropZone(box ui.Element) (paneZone, bool) {
	x, y, over := box.PointerPosition()
	bounds := box.Bounds()
	if !over || bounds.W <= 0 || bounds.H <= 0 {
		return paneCenter, false
	}
	x, y = x/bounds.W, y/bounds.H
	zone, nearest := paneCenter, float32(0.25)
	for i, distance := range [...]float32{x, 1 - x, y, 1 - y} {
		if distance < nearest {
			zone, nearest = paneLeft+paneZone(i), distance
		}
	}
	return zone, true
}

func renderPaneDropPreview(c *ui.Context, p theme.Palette, zone paneZone) {
	box := ui.Box(c.Key("pane-drop-preview")).Absolute().PassThrough().
		Background(p.AccentSoft).Border(1, p.Accent)
	switch zone {
	case paneLeft:
		box.Left(0).Top(0).Bottom(0).WidthPercent(50)
	case paneRight:
		box.Right(0).Top(0).Bottom(0).WidthPercent(50)
	case paneTop:
		box.Top(0).Left(0).Right(0).HeightPercent(50)
	case paneBottom:
		box.Bottom(0).Left(0).Right(0).HeightPercent(50)
	default:
		box.Left(0).Top(0).Right(0).Bottom(0)
	}
}

func renderPaneHeader(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks, focused, movable bool) {
	p := cb.Palette
	bg, ink := p.BgPanel, p.TextSecondary
	if focused {
		bg, ink = p.BgSurface, p.TextPrimary
	}
	header := ui.Row(c.Key("pane-header")).Height(theme.ControlSM).FillWidth().Shrink(0).
		AlignItems(ui.Center).Clip().Background(bg).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle).
		KeepFocus()
	hovered := header.Hovered()
	showActions := hovered || header.FocusWithin()
	compact := movable && header.Bounds().W < 2*(4*theme.Space5+theme.ControlSM/2)

	active := leaf.ActiveTab
	hasTab := active >= 0 && active < len(leaf.Tabs)
	header.Children(func() {
		caption := ui.Row(c.Key("pane-caption")).FillHeight().Grow(1).MinWidth(0).Clip().
			AlignItems(ui.Center).PaddingX(theme.Space2).Gap(theme.Space1)
		if movable && showActions {
			if compact {
				caption.Opacity(0)
			} else {
				caption.MaxWidthPercent(50).PaddingRight(theme.ControlSM/2 + theme.Space1)
			}
		}
		if hasTab {
			caption.Children(func() {
				tab := leaf.Tabs[active]
				title := tab.DisplayTitle()
				if title == "" {
					title = paneTabCaption(tab.Kind)
				}
				opacity := float32(.76)
				if focused {
					opacity = 1
				}
				tab.RenderIcon(c, p, p.TextMuted, opacity, focused, cb.Agent, cb.Shell)
				ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
					TextColor(ink).SingleLine().Grow(1).MinWidth(0)
			})
		}
		if movable && showActions && !compact {
			ui.Box(c.Key("pane-header-space")).Grow(1)
		}
		renderPaneActions(c, layout, leaf, cb, hasTab, showActions, compact)
		if movable {
			renderPaneGrip(c, p, leaf.PaneID, hovered)
		}
	})
	if cb.OnFocus != nil && !focused && header.Clicked() {
		cb.OnFocus(leaf.PaneID)
	}
}

func paneTabCaption(kind TabKind) string {
	switch kind {
	case TabTerminal:
		return "Terminal"
	case TabChat:
		return "Agent Chat"
	case TabEditor:
		return "Editor"
	case TabDiff:
		return "Diff"
	case TabBrowser:
		return "Browser"
	default:
		return "Pane"
	}
}

func renderPaneGrip(c *ui.Context, p theme.Palette, paneID string, hovered bool) {
	const height = theme.Space5
	grip := ui.Row(c.Key("pane-grip")).Absolute().LeftPercent(50).MarginLeft(-theme.ControlSM/2).
		Top((theme.ControlSM-1-height)/2).ZIndex(1).Size(theme.ControlSM, height).
		Radius(theme.RadiusXS).AlignItems(ui.Center).Justify(ui.Center)
	dragging := grip.Dragging()
	if !hovered && !dragging {
		grip.PassThrough()
		return
	}
	grip.Cursor(ui.CursorGrab).Drag(paneDrag{source: paneID}).Label("Move pane").Tooltip("Drag to move pane")
	ink := p.TextMuted
	if dragging {
		grip.Cursor(ui.CursorGrabbing).Background(p.BgActive)
		ink = p.TextPrimary
	} else if grip.Hovered() {
		grip.Background(p.BgHover)
		ink = p.TextPrimary
	}
	grip.Children(func() {
		ui.Icon(c, icons.Grip).Size(14, 14).TextColor(ink)
	})
}

func renderPaneActions(c *ui.Context, layout *Layout, leaf *Node, cb RenderCallbacks, hasTab, visible, compact bool) {
	canSplit := cb.OnSplit != nil
	canZoom := cb.OnZoom != nil && layout.Root.IsSplit
	canClose := cb.OnCloseTab != nil && hasTab
	if !canSplit && !canZoom && !canClose {
		return
	}

	p := cb.Palette
	bar := ui.Row(c.Key("pane-actions")).Height(theme.ControlSM - 1).Shrink(0).AlignItems(ui.Center)
	if compact {
		bar.Absolute().Left(0).Right(0).Top(0).Justify(ui.SpaceBetween)
	}
	if !visible {
		// Keep the buttons in the tab order, without reserving their width at rest.
		bar.Absolute().Right(0).Top(0).Opacity(0)
	}
	bar.Children(func() {
		button := func(key, label string, icon *ui.SVG, destructive bool) bool {
			b := ui.ButtonBase(c.Key(key)).KeepFocus().FocusRing(true)
			return uikit.StyleActionIcon(c, b, icon, p, uikit.ActionIconProps{
				BoxSize: theme.Space5, GlyphSize: 14, Title: label, Static: true,
				Danger: destructive && (b.Hovered() || b.Focused()),
			}).Clicked()
		}
		ui.Row(c.Key("pane-split-actions")).Children(func() {
			if canSplit {
				if button("split-right", "Split pane right", icons.SplitRight, false) {
					cb.OnSplit(leaf.PaneID, AxisHorizontal)
				}
				if button("split-down", "Split pane down", icons.SplitDown, false) {
					cb.OnSplit(leaf.PaneID, AxisVertical)
				}
			}
		})
		ui.Row(c.Key("pane-window-actions")).Children(func() {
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
