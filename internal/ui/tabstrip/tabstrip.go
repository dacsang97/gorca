package tabstrip

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type State struct {
	paneID, tabID string
	index         int
	scrollID      uint64
	scrollWidth   float32
	windowWidth   float32
}

type Callbacks struct {
	Palette theme.Palette
	Zoomed  bool
	NewMenu func(*ui.Menu)
	// Urgency reports a tab's live agent status. Without it the strip falls
	// back to the status the tab was opened with.
	Urgency func(splittree.Tab) state.Urgency
	// Unread reports whether a finished agent tab has an unacknowledged completion.
	Unread    func(splittree.Tab) bool
	Trailing  func()
	OnSelect  func(paneID string, idx int)
	OnClose   func(paneID string, idx int)
	OnReorder func(paneID string, fromIdx, toIdx int)
}

// Render draws the shared 46px workspace header for the focused pane,
// flaring the active 35px tab seamlessly into the 11px-radius BgPanel sheet below.
func Render(c *ui.Context, leaf *splittree.Node, viewState *State, cb Callbacks) {
	p := cb.Palette
	activeID := ""
	if i := leaf.ActiveTab; i >= 0 && i < len(leaf.Tabs) {
		activeID = leaf.Tabs[i].ID
	}

	ui.Column(c).FillWidth().Shrink(0).Background(p.BgChrome).Children(func() {
		bar := ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(10).PaddingRight(10).
			Gap(4).AlignItems(ui.End)

		bar.Children(func() {
			tabs := ui.TabsBase(c, &leaf.ActiveTab, len(leaf.Tabs))
			tabs.List.Shrink(1).MinWidth(0).Height(theme.TabH).Children(func() {
				scroll := ui.ScrollHorizontal(c).MinWidth(0).Height(theme.TabH).Gap(1)
				windowWidth, _ := c.Size()
				next := State{
					paneID: leaf.PaneID, tabID: activeID, index: leaf.ActiveTab,
					scrollID: scroll.ID(), scrollWidth: scroll.LayoutBounds().W, windowWidth: windowWidth,
				}
				// The selected tab can be clipped when a sidebar takes some of the strip's width.
				revealActive := *viewState != next
				*viewState = next
				scroll.Children(func() {
					for i, tab := range leaf.Tabs {
						isActive := i == leaf.ActiveTab
						c.Key(tab.ID)
						tEl := tabs.Tab(i).
							Height(theme.TabH).Shrink(0).PaddingX(16).Gap(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						tEl.PopoverMenu(func(menu *ui.Menu) {
							if menu.Item("Copy ID").Chosen() {
								c.WriteClipboard(tab.CopyID())
							}
						})

						urgency := tab.Urgency
						if cb.Urgency != nil {
							urgency = cb.Urgency(tab)
						}
						isUnread := cb.Unread != nil && cb.Unread(tab)
						showUnread := isUnread && !isActive && urgency != state.UrgencyWorking && urgency != state.UrgencyBlocked

						hovered := tEl.Hovered() || tEl.Focused()
						txtCol := p.TextMuted
						if isActive {
							tEl.Draw(func(painter *ui.Painter, rect ui.Rect) { drawSheetTab(painter, rect, p.BgPanel) })
							if revealActive {
								tEl.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollEnd})
							}
							txtCol = p.TextPrimary
						} else if showUnread {
							if hovered {
								tEl.Radius(theme.RadiusMD).Background(p.Warning.Alpha(0.20))
							} else {
								tEl.Radius(theme.RadiusMD).Background(p.WarningSoft)
							}
							txtCol = p.TextPrimary
						} else if hovered {
							tEl.Radius(theme.RadiusMD).Background(p.FillTertiary)
							txtCol = p.TextSecondary
						}

						tEl.Drag(splittree.TabDrag{
							SourcePaneID: leaf.PaneID,
							TabIndex:     i,
							TabID:        tab.ID,
						})
						if dropped, ok := ui.Drop[splittree.TabDrag](tEl); ok && dropped.SourcePaneID == leaf.PaneID && cb.OnReorder != nil {
							cb.OnReorder(leaf.PaneID, dropped.TabIndex, i)
						}

						tEl.Children(func() {
							if showUnread {
								ui.Icon(c, icons.BellFilled).Size(12, 12).TextColor(p.Warning).Shrink(0)
							}
							if (tab.Kind == splittree.TabEditor || tab.Kind == splittree.TabDiff) && tab.FilePath != "" {
								ui.Image(c, icons.FileSVG(tab.FilePath, p.IsDark)).Size(14, 14).Shrink(0)
							} else {
								ui.Icon(c, kindIcon(tab.Kind)).Size(14, 14).TextColor(txtCol).Shrink(0)
							}

							if !showUnread {
								switch urgency {
								case state.UrgencyWorking:
									uikit.Spinner(c, 11, p.UrgencyWorking)
								case state.UrgencyBlocked:
									ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.UrgencyBlocked)
								}
							}

							label := theme.NormalizeTerminalTitle(theme.CleanDisplayText(tab.Title))
							if label == "" {
								label = string(tab.Kind)
							}
							if tab.Dirty {
								ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.Warning)
							}

							title := ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(txtCol).
								SingleLine().MaxWidth(172).Ellipsis("…")
							if isActive || showUnread {
								title.FontWeight(theme.WeightMedium)
							}
							if isActive && cb.Zoomed {
								ui.Icon(c, icons.Unzoom).Size(12, 12).TextColor(p.Accent).Shrink(0)
							}

							if isActive || hovered {
								if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
									BoxSize:   18,
									GlyphSize: 11,
									Title:     "Close " + label,
								}).Clicked() && cb.OnClose != nil {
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

			ui.Row(c).Height(theme.TabH).Shrink(0).AlignItems(ui.Center).Children(func() {
				uikit.StyleActionIcon(c, ui.ButtonBase(c.Key("new-tab")), icons.Plus, p, uikit.ActionIconProps{
					BoxSize:   theme.ControlSM,
					GlyphSize: 15,
					Title:     "New tab",
				}).PopoverMenuButton(cb.NewMenu)
			})

			ui.Box(c).Grow(1).FillHeight().DragWindow()
			ui.Row(c).Height(theme.TabH).Shrink(0).Gap(4).AlignItems(ui.Center).Children(cb.Trailing)
		})
	})
}

// drawSheetTab rounds the shoulders inward at the top and flares the feet
// into the pane at the bottom, without adding hit regions over adjacent tabs.
func drawSheetTab(p *ui.Painter, r ui.Rect, fill ui.Color) {
	const foot, corner = 9, 9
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

func kindIcon(k splittree.TabKind) *ui.SVG {
	switch k {
	case splittree.TabTerminal:
		return icons.Terminal
	case splittree.TabChat:
		return icons.Sparkles
	case splittree.TabDiff:
		return icons.Diff
	case splittree.TabBrowser:
		return icons.Globe
	default:
		return icons.File
	}
}
