package tabstrip

import (
	"slices"
	"strconv"
	"strings"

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
	Unread func(splittree.Tab) bool
	// Agent reports the coding agent provider active in a terminal or chat tab (e.g. "claude", "codex").
	Agent func(splittree.Tab) string
	// Shell reports the shell identifier for a non-agent terminal tab (e.g. "pwsh", "cmd", "wsl", "zsh").
	Shell     func(splittree.Tab) string
	Trailing  func()
	OnSelect  func(paneID string, idx int)
	OnClose   func(paneID string, idx int)
	OnReorder func(paneID string, fromIdx, toIdx int)
}

// Render draws the workspace header with a separate, softly rounded active tab.
func Render(c *ui.Context, leaf *splittree.Node, viewState *State, cb Callbacks) {
	p := cb.Palette
	activeID := ""
	if i := leaf.ActiveTab; i >= 0 && i < len(leaf.Tabs) {
		activeID = leaf.Tabs[i].ID
	}

	ui.Column(c).FillWidth().Shrink(0).Background(p.BgChrome).Children(func() {
		bar := ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(theme.Space1).PaddingRight(10).
			AlignItems(ui.Center)

		bar.Children(func() {
			if len(leaf.Tabs) > 0 {
				tabs := ui.TabsBase(c, &leaf.ActiveTab, len(leaf.Tabs))
				tabs.List.Shrink(1).MinWidth(0).Height(theme.HeaderH).MarginRight(theme.Space1).Children(func() {
					// Center the tabs above the scrollbar's separate bottom gutter.
					scroll := ui.ScrollHorizontal(c).MinWidth(0).Height(theme.HeaderH).
						PaddingTop((theme.HeaderH - theme.TabH) / 2).
						AlignItems(ui.Start).ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: theme.Space1, ThumbWidth: 2}).Gap(2)
					windowWidth, _ := c.Size()
					next := State{
						paneID: leaf.PaneID, tabID: activeID, index: leaf.ActiveTab,
						scrollID: scroll.ID(), scrollWidth: scroll.LayoutBounds().W, windowWidth: windowWidth,
					}
					// The selected tab can be clipped when a sidebar takes some of the strip's width.
					revealActive := *viewState != next
					*viewState = next
					labels := labelsForTabs(leaf.Tabs)
					tabShowsUnread := func(idx int) bool {
						if idx < 0 || idx >= len(leaf.Tabs) || idx == leaf.ActiveTab || cb.Unread == nil {
							return false
						}
						t := leaf.Tabs[idx]
						if !cb.Unread(t) {
							return false
						}
						urg := t.Urgency
						if cb.Urgency != nil {
							urg = cb.Urgency(t)
						}
						return urg != state.UrgencyWorking && urg != state.UrgencyBlocked
					}
					scroll.Children(func() {
						for i, tab := range leaf.Tabs {
							isActive := i == leaf.ActiveTab
							label := labels[i]
							tabRow := ui.Row(c.Key(tab.ID)).Height(theme.TabH).Shrink(0).Role(ui.RoleNone)
							tabRow.PopoverMenu(func(menu *ui.Menu) {
								if menu.Item("Copy ID").Chosen() {
									c.WriteClipboard(tab.CopyID())
								}
							})

							urgency := tab.Urgency
							if cb.Urgency != nil {
								urgency = cb.Urgency(tab)
							}
							showUnread := tabShowsUnread(i)

							hovered := tabRow.Hovered() || tabRow.FocusWithin()
							txtCol := p.TextMuted
							if isActive {
								tabRow.Radius(theme.RadiusMD)
								if p.IsDark {
									tabRow.Background(p.BgSurface).Border(1, p.BorderSubtle)
								} else {
									tabRow.Background(p.BgPanel)
									p.Elevate(tabRow, theme.ElevationTooltip)
								}
								if revealActive {
									tabRow.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollEnd})
								}
								txtCol = p.TextPrimary
							} else if showUnread {
								if hovered {
									tabRow.Radius(theme.RadiusMD).Background(p.Warning.Alpha(0.20))
								} else {
									tabRow.Radius(theme.RadiusMD).Background(p.WarningSoft)
								}
								txtCol = p.TextPrimary
							} else if hovered {
								tabRow.Radius(theme.RadiusMD).Background(p.FillTertiary)
								txtCol = p.TextSecondary
							}
							nextFilled := i+1 == leaf.ActiveTab || tabShowsUnread(i+1)
							if !isActive && !showUnread && !hovered && i+1 < len(leaf.Tabs) && !nextFilled {
								tabRow.Draw(func(painter *ui.Painter, r ui.Rect) {
									painter.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + (r.H-12)/2, W: 1, H: 12}, p.BorderSubtle, 0)
								})
							}

							if dropped, ok := ui.Drop[splittree.TabDrag](tabRow); ok && dropped.SourcePaneID == leaf.PaneID && cb.OnReorder != nil {
								cb.OnReorder(leaf.PaneID, dropped.TabIndex, i)
							}

							tabRow.Children(func() {
								const itemGap = 6
								tEl := tabs.Tab(i).Label(label.accessible).
									Height(theme.TabH).PaddingLeft(10).PaddingRight(2).Gap(itemGap).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Drag(splittree.TabDrag{
									SourcePaneID: leaf.PaneID,
									TabIndex:     i,
									TabID:        tab.ID,
								})
								tEl.Children(func() {
									renderTabLeadingIcon(c, tab, cb, p, txtCol, isActive, showUnread, hovered)
									if showUnread {
										ui.Icon(c, icons.BellFilled).Size(12, 12).TextColor(p.Warning).Shrink(0)
									} else {
										switch urgency {
										case state.UrgencyWorking:
											uikit.Spinner(c, 11, p.UrgencyWorking)
										case state.UrgencyBlocked:
											ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.UrgencyBlocked)
										}
									}
									if tab.Dirty {
										ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.Warning)
									}
									title := ui.Text(c, label.display).FontSize(theme.FontSM + 0.5).TextColor(txtCol).
										SingleLine().MaxWidth(172).Ellipsis("…")
									if isActive || showUnread {
										title.FontWeight(theme.WeightMedium)
									}
									if isActive && cb.Zoomed {
										ui.Icon(c, icons.Unzoom).Size(12, 12).TextColor(p.Accent).Shrink(0)
									}
								})
								if tEl.Clicked() && cb.OnSelect != nil {
									cb.OnSelect(leaf.PaneID, i)
								}

								// A tab is a leaf in MyGo's accessibility tree. Its Close
								// button stays discoverable as a sibling even when its ink is hidden,
								// while painting only a concentric 16×16 inner hover pill.
								const closeBox = 16
								const closeRightPad = 6
								close := ui.ButtonBase(c).Size(closeBox+closeRightPad, theme.TabH).PaddingRight(closeRightPad).
									AlignItems(ui.Center).Justify(ui.Center).
									Label("Close " + label.accessible).Tooltip("Close " + label.accessible).
									FocusRing(true).FocusRingOffset(-3).Cursor(ui.CursorPointer)
								if !isActive && !hovered {
									close.Opacity(0)
								}
								closeInk := p.TextMuted
								var closeBg ui.Color
								switch {
								case close.Pressed():
									closeBg = p.Fill
									closeInk = p.TextPrimary
								case close.Hovered() || close.Focused():
									closeBg = p.FillSecondary
									closeInk = p.TextPrimary
								case isActive:
									closeInk = p.TextSecondary
								}
								close.Children(func() {
									pill := ui.Row(c).Size(closeBox, closeBox).Radius(theme.RadiusXS).
										AlignItems(ui.Center).Justify(ui.Center).Transition(theme.ButtonTransition)
									if closeBg.A > 0 {
										pill.Background(closeBg)
									}
									pill.Children(func() {
										ui.Icon(c, icons.Close).Size(10.5, 10.5).TextColor(closeInk)
									})
								})
								if close.Clicked() && cb.OnClose != nil {
									cb.OnClose(leaf.PaneID, i)
								}
							})
						}
					})
				})
			} else {
				*viewState = State{paneID: leaf.PaneID}
			}

			uikit.StyleActionIcon(c, ui.ButtonBase(c.Key("new-tab")), icons.Plus, p, uikit.ActionIconProps{
				BoxSize:   theme.ControlSM,
				GlyphSize: 15,
				Title:     "New tab",
			}).PopoverMenuButton(cb.NewMenu)

			ui.Box(c).Grow(1).MinWidth(0).FillHeight().DragWindow()

			if cb.Trailing != nil {
				ui.Row(c).Height(theme.TabH).Shrink(0).MarginLeft(theme.Space1).Gap(theme.Space1).AlignItems(ui.Center).Children(cb.Trailing)
			}
		})
	})
}

type tabLabel struct {
	display, accessible string
}

func labelsForTabs(tabs []splittree.Tab) []tabLabel {
	labels := make([]tabLabel, len(tabs))
	counts := map[string]int{}
	for i, tab := range tabs {
		title := theme.NormalizeTerminalTitle(theme.CleanDisplayText(tab.Title))
		if title == "" {
			title = string(tab.Kind)
		}
		labels[i] = tabLabel{display: title, accessible: title}
		counts[title]++
	}

	var duplicates []int
	for i, label := range labels {
		if counts[label.display] > 1 {
			duplicates = append(duplicates, i)
		}
	}
	// Use ID order so reordering the strip doesn't change which tab a name refers to.
	slices.SortFunc(duplicates, func(a, b int) int {
		if byTitle := strings.Compare(labels[a].display, labels[b].display); byTitle != 0 {
			return byTitle
		}
		return strings.Compare(tabs[a].ID, tabs[b].ID)
	})
	prev, ordinal := "", 0
	for _, i := range duplicates {
		title := labels[i].display
		if title != prev {
			prev, ordinal = title, 0
		}
		for {
			ordinal++
			name := title + " (" + strconv.Itoa(ordinal) + ")"
			if counts[name] == 0 {
				labels[i].accessible = name
				break
			}
		}
	}
	return labels
}

func renderTabLeadingIcon(c *ui.Context, tab splittree.Tab, cb Callbacks, p theme.Palette, txtCol ui.Color, isActive, showUnread, hovered bool) {
	brandOpacity := float32(0.76)
	if isActive || showUnread {
		brandOpacity = 1
	} else if hovered {
		brandOpacity = 0.9
	}

	resolveAgent := func() string {
		if cb.Agent != nil {
			if ag := strings.TrimSpace(cb.Agent(tab)); ag != "" {
				return ag
			}
		}
		if ag := strings.TrimSpace(tab.Agent); ag != "" {
			return ag
		}
		return icons.InferAgentFromTitle(tab.Title)
	}

	switch tab.Kind {
	case splittree.TabTerminal:
		if ag := resolveAgent(); ag != "" {
			icons.RenderAgentWithOpacity(c, ag, 14, txtCol, brandOpacity)
			return
		}
		shell := tab.Shell
		if cb.Shell != nil {
			if s := cb.Shell(tab); s != "" {
				shell = s
			}
		}
		icons.RenderShell(c, shell, 14, txtCol, brandOpacity)

	case splittree.TabChat:
		if ag := resolveAgent(); ag != "" {
			icons.RenderAgentWithOpacity(c, ag, 14, txtCol, brandOpacity)
			return
		}
		ui.Icon(c, icons.Sparkles).Size(14, 14).TextColor(txtCol).Shrink(0)

	case splittree.TabDiff:
		diffCol := txtCol
		if isActive {
			diffCol = p.Accent
		}
		ui.Icon(c, icons.Diff).Size(14, 14).TextColor(diffCol).Shrink(0)

	case splittree.TabBrowser:
		if docPath := activeBrowserDocPath(tab); docPath != "" {
			img := ui.Image(c, icons.FileSVG(docPath, p.IsDark)).Size(14, 14).Shrink(0)
			if brandOpacity < 1 {
				img.Opacity(brandOpacity)
			}
			return
		}
		globeCol := txtCol
		if isActive {
			globeCol = p.Info
		}
		ui.Icon(c, icons.Globe).Size(14, 14).TextColor(globeCol).Shrink(0)

	default:
		if tab.FilePath != "" {
			img := ui.Image(c, icons.FileSVG(tab.FilePath, p.IsDark)).Size(14, 14).Shrink(0)
			if brandOpacity < 1 {
				img.Opacity(brandOpacity)
			}
			return
		}
		ui.Icon(c, icons.File).Size(14, 14).TextColor(txtCol).Shrink(0)
	}
}

func activeBrowserDocPath(tab splittree.Tab) string {
	if tab.ActivePageID != "" {
		for _, pg := range tab.BrowserPages {
			if pg.ID == tab.ActivePageID {
				return pg.DocFilePath
			}
		}
	}
	return tab.DocFilePath
}
