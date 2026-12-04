package tabstrip

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type Callbacks struct {
	Palette      theme.Palette
	DragWindow   bool
	NewMenu      func(*ui.Menu)
	Trailing     func()
	OnSelect     func(paneID string, idx int)
	OnClose      func(paneID string, idx int)
	OnReorder    func(paneID string, fromIdx, toIdx int)
	OnMoveAcross func(drag splittree.TabDrag, dstPaneID string, dstIdx int)
}

// Render draws a pane's tab strip and its anchored creation menu.
func Render(c *ui.Context, leaf *splittree.Node, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Background(p.BgPanel).Children(func() {
		bar := ui.Row(c).FillWidth().Height(39).Padding(5, 6, 0).
			Gap(4).AlignItems(ui.Center).Background(p.BgChrome)
		bar.Drag(splittree.PaneDrag{SourcePaneID: leaf.PaneID})

		bar.Children(func() {
			tabs := ui.TabsBase(c, &leaf.ActiveTab, len(leaf.Tabs))
			tabs.List.Shrink(1).MinWidth(0).FillHeight().Children(func() {
				ui.ScrollHorizontal(c).MinWidth(0).FillHeight().Gap(2).Children(func() {
					for i, tab := range leaf.Tabs {
						isActive := i == leaf.ActiveTab
						c.Key(tab.ID)
						tEl := tabs.Tab(i).
							Height(34).Shrink(0).PaddingX(15).Gap(6).AlignItems(ui.Center)

						txtCol := p.TextSecondary
						if isActive {
							tEl.Draw(func(painter *ui.Painter, rect ui.Rect) { drawSheetTab(painter, rect, p.BgPanel) })
							txtCol = p.TextPrimary
						} else if tEl.Hovered() {
							tEl.Radius(8).Background(p.BgHover)
							txtCol = p.TextPrimary
						}

						tEl.Drag(splittree.TabDrag{
							SourcePaneID: leaf.PaneID,
							TabIndex:     i,
							TabID:        tab.ID,
						})
						if dropped, ok := ui.Drop[splittree.TabDrag](tEl); ok {
							if dropped.SourcePaneID == leaf.PaneID {
								if cb.OnReorder != nil {
									cb.OnReorder(leaf.PaneID, dropped.TabIndex, i)
								}
							} else if cb.OnMoveAcross != nil {
								cb.OnMoveAcross(dropped, leaf.PaneID, i)
							}
						}

						tEl.Children(func() {
							if tab.Kind == splittree.TabEditor && tab.FilePath != "" {
								ui.Image(c, icons.FileSVG(tab.FilePath, p.IsDark)).Size(13, 13).Shrink(0)
							} else {
								glyphSVG, glyphCol := kindIcon(tab.Kind, p)
								ui.Icon(c, glyphSVG).Size(11, 11).TextColor(glyphCol).Shrink(0)
							}
							if tab.Urgency != state.UrgencyIdle {
								ui.Box(c).Width(6).Height(6).Radius(3).Background(p.UrgencyColor(tab.Urgency))
							}
							label := theme.CleanDisplayText(tab.Title)
							if label == "" {
								label = string(tab.Kind)
							}
							if tab.Dirty {
								ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Warning)
							}
							ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(txtCol).
								SingleLine().MaxWidth(170).Ellipsis("…")

							if isActive || tEl.Hovered() {
								closeBtn := ui.ButtonBase(c).Size(18, 18).Radius(4).Label("Close " + label)
								if closeBtn.Hovered() {
									closeBtn.Background(p.BgSurfaceAlt)
								}
								closeBtn.Children(func() {
									ui.Icon(c, icons.Close).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
								})
								if closeBtn.Clicked() && cb.OnClose != nil {
									cb.OnClose(leaf.PaneID, i)
								}
							}
						})
						if tEl.Clicked() && cb.OnSelect != nil {
							cb.OnSelect(leaf.PaneID, i)
						}
					}
				})
			})
			plusBtn := ui.ButtonBase(c.Key("new-tab")).Size(28, 28).Shrink(0).Radius(7).
				Label("New tab").Tooltip("New tab").PopoverMenuButton(cb.NewMenu)
			if plusBtn.Hovered() {
				plusBtn.Background(p.BgHover)
			}
			plusBtn.Children(func() {
				ui.Icon(c, icons.Plus).Size(14, 14).TextColor(p.TextSecondary)
			})

			space := ui.Box(c).Grow(1).FillHeight()
			if cb.DragWindow {
				space.DragWindow()
			}
			ui.Row(c).Shrink(0).Gap(3).AlignItems(ui.Center).Children(cb.Trailing)
		})
	})
}

// drawSheetTab rounds the shoulders inward at the top and flares the feet
// into the pane at the bottom, without adding hit regions over adjacent tabs.
func drawSheetTab(p *ui.Painter, r ui.Rect, fill ui.Color) {
	const foot, corner = 8, 9
	left, right, top, bottom := r.X, r.X+r.W, r.Y, r.Y+r.H
	var path ui.Path
	path.MoveTo(left, bottom).
		QuadTo(left+foot, bottom, left+foot, bottom-foot).
		LineTo(left+foot, top+corner).
		QuadTo(left+foot, top, left+foot+corner, top).
		LineTo(right-foot-corner, top).
		QuadTo(right-foot, top, right-foot, top+corner).
		LineTo(right-foot, bottom-foot).
		QuadTo(right-foot, bottom, right, bottom).
		Close()
	p.FillPath(&path, fill)
}

func kindIcon(k splittree.TabKind, p theme.Palette) (*ui.SVG, ui.Color) {
	switch k {
	case splittree.TabTerminal:
		return icons.Terminal, p.Success
	case splittree.TabChat:
		return icons.Sparkles, p.Accent
	case splittree.TabEditor:
		return icons.File, p.TextSecondary
	case splittree.TabDiff:
		return icons.Diff, p.Warning
	case splittree.TabBrowser:
		return icons.Globe, p.Accent
	default:
		return icons.File, p.TextMuted
	}
}
