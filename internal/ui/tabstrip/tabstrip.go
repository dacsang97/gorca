package tabstrip

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type Callbacks struct {
	Palette      theme.Palette
	OnSelect     func(paneID string, idx int)
	OnClose      func(paneID string, idx int)
	OnReorder    func(paneID string, fromIdx, toIdx int)
	OnMoveAcross func(drag splittree.TabDrag, dstPaneID string, dstIdx int)
	OnNewTerm    func(paneID string)
	OnNewChat    func(paneID string)
	OnSplitH     func(paneID string)
	OnSplitV     func(paneID string)
	OnToggleZoom func(paneID string)
}

// Render draws a refined IDE tab strip on ui.TabsBase with clean hairlines,
// subtle hover states, active indicator, dirty dot, urgency badge, and drag-to-reorder.
func Render(c *ui.Context, leaf *splittree.Node, focused, zoomed bool, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Background(p.BgChrome).Children(func() {
		bar := ui.Row(c).
			FillWidth().
			Height(36).
			PaddingX(8).
			PaddingY(4).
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
						PaddingX(10).
						PaddingY(5).
						Radius(6).
						Gap(6)

					txtCol := p.TextSecondary
					if isActive {
						tEl.Background(p.BgPanel)
						if focused {
							tEl.Border(1, p.Border)
						}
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
						glyph, glyphCol := kindGlyph(tab.Kind, p)
						ui.Text(c, glyph).FontSize(11).TextColor(glyphCol)
						if tab.Urgency != state.UrgencyIdle {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(p.UrgencyColor(tab.Urgency))
						}
						label := tab.Title
						if label == "" {
							label = string(tab.Kind)
						}
						if tab.Dirty {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Warning)
						}
						ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(txtCol).SingleLine()

						closeBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(1).Radius(4)
						if closeBtn.Hovered() {
							closeBtn.Background(p.BgSurfaceAlt)
						}
						closeBtn.Children(func() {
							ui.Text(c, "×").FontSize(12).TextColor(p.TextMuted)
						})
						if closeBtn.Clicked() && cb.OnClose != nil {
							cb.OnClose(leaf.PaneID, i)
						}
					})
					if tEl.Clicked() && cb.OnSelect != nil {
						cb.OnSelect(leaf.PaneID, i)
					}
				}
			})

			// Ghost pane action buttons
			ui.Row(c).Gap(2).Children(func() {
				if ghostBtn(c, "+Term", p) && cb.OnNewTerm != nil {
					cb.OnNewTerm(leaf.PaneID)
				}
				if ghostBtn(c, "+Chat", p) && cb.OnNewChat != nil {
					cb.OnNewChat(leaf.PaneID)
				}
				if ghostBtn(c, "◫", p) && cb.OnSplitH != nil {
					cb.OnSplitH(leaf.PaneID)
				}
				if ghostBtn(c, "⬓", p) && cb.OnSplitV != nil {
					cb.OnSplitV(leaf.PaneID)
				}
				zoomLabel := "⤢"
				if zoomed {
					zoomLabel = "⤡"
				}
				if ghostBtn(c, zoomLabel, p) && cb.OnToggleZoom != nil {
					cb.OnToggleZoom(leaf.PaneID)
				}
			})
		})
		theme.HDivider(c, p.BorderSubtle)
	})
}

func ghostBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(6).PaddingY(4).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}

func kindGlyph(k splittree.TabKind, p theme.Palette) (string, ui.Color) {
	switch k {
	case splittree.TabTerminal:
		return ">_", p.Success
	case splittree.TabChat:
		return "✦", p.Accent
	case splittree.TabEditor:
		return "≡", p.TextSecondary
	case splittree.TabDiff:
		return "±", p.Warning
	default:
		return "·", p.TextMuted
	}
}
