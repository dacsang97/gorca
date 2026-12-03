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
	ContextTail  string // optional compact "project · branch" indicator
	MultiPane    bool
	OnSelect     func(paneID string, idx int)
	OnClose      func(paneID string, idx int)
	OnReorder    func(paneID string, fromIdx, toIdx int)
	OnMoveAcross func(drag splittree.TabDrag, dstPaneID string, dstIdx int)
	OnNewMenu    func(paneID string)
	OnNewTerm    func(paneID string)
	OnNewChat    func(paneID string)
	OnSplitH     func(paneID string)
	OnSplitV     func(paneID string)
	OnToggleZoom func(paneID string)
}

// Render draws a Herdr-style calm pane header / tab bar:
//   - Active tab stands out cleanly on BgPanel; inactive tabs stay calm with hover highlight
//   - Hover-only Split / Zoom buttons keep resting panes free of chrome clutter
//   - Trailing `+` opens the New Menu (or creates a terminal if OnNewMenu is nil)
func Render(c *ui.Context, leaf *splittree.Node, focused, zoomed bool, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Background(p.BgPanel).Children(func() {
		bar := ui.Row(c).
			FillWidth().
			Height(34).
			PaddingX(8).
			PaddingY(3).
			Gap(4)

		// Pane header handle is draggable for pane-to-pane swap.
		bar.Drag(splittree.PaneDrag{SourcePaneID: leaf.PaneID})

		bar.Children(func() {
			tabs := ui.TabsBase(c, &leaf.ActiveTab, len(leaf.Tabs))
			tabs.List.FillWidth().Gap(3).Children(func() {
				for i, tab := range leaf.Tabs {
					isActive := i == leaf.ActiveTab
					c.Key(tab.ID)
					tEl := tabs.Tab(i).
						PaddingX(9).
						PaddingY(4).
						Radius(6).
						Gap(6)

					txtCol := p.TextSecondary
					if isActive {
						tEl.Background(p.BgActive)
						txtCol = p.TextPrimary
					} else if tEl.Hovered() {
						tEl.Background(p.BgHover)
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
						ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(txtCol).SingleLine()

						if isActive || tEl.Hovered() {
							closeBtn := ui.ButtonBase(c).PaddingX(3).PaddingY(3).Radius(4)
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

				// Trailing "+" button right beside the last tab (Herdr style)
				plusBtn := ui.ButtonBase(c).PaddingX(6).PaddingY(5).Radius(6)
				if plusBtn.Hovered() {
					plusBtn.Background(p.BgHover)
				}
				plusBtn.Children(func() {
					ui.Icon(c, icons.Plus).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
				})
				if plusBtn.Clicked() {
					if cb.OnNewMenu != nil {
						cb.OnNewMenu(leaf.PaneID)
					} else if cb.OnNewTerm != nil {
						cb.OnNewTerm(leaf.PaneID)
					}
				}
			})

			// Compact context tail ("project · branch") or Zoomed pill
			if zoomed {
				ui.Box(c).PaddingX(6).PaddingY(2).Radius(4).Background(p.AccentSoft).Children(func() {
					ui.Text(c, "Zoomed").FontSize(10).FontWeight(600).TextColor(p.Accent)
				})
			} else if cb.ContextTail != "" && !bar.Hovered() {
				ui.Text(c, cb.ContextTail).FontSize(11).TextColor(p.TextMuted).SingleLine()
			}

			// Progressive disclosure: show pane split/zoom buttons on hover (or when zoomed)
			if bar.Hovered() || zoomed {
				ui.Row(c).Gap(2).Children(func() {
					if ghostBtn(c, "+Term", p) && cb.OnNewTerm != nil {
						cb.OnNewTerm(leaf.PaneID)
					}
					if ghostBtn(c, "+Chat", p) && cb.OnNewChat != nil {
						cb.OnNewChat(leaf.PaneID)
					}
					if ghostIconBtn(c, icons.SplitRight, p) && cb.OnSplitH != nil {
						cb.OnSplitH(leaf.PaneID)
					}
					if ghostIconBtn(c, icons.SplitDown, p) && cb.OnSplitV != nil {
						cb.OnSplitV(leaf.PaneID)
					}
					zoomSVG := icons.Zoom
					if zoomed {
						zoomSVG = icons.Unzoom
					}
					if ghostIconBtn(c, zoomSVG, p) && cb.OnToggleZoom != nil {
						cb.OnToggleZoom(leaf.PaneID)
					}
				})
			}
		})
		theme.HDivider(c, p.BorderSubtle)
	})
}

func ghostBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(6).PaddingY(3).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}

func ghostIconBtn(c *ui.Context, svg *ui.SVG, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(5).PaddingY(4).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Icon(c, svg).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
	})
	return b.Clicked()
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
