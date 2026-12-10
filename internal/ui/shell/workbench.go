package shell

import (
	"context"
	"fmt"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderWorkbench(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	wtID := a.Layout.ActiveWorkspaceID
	sleeping, waking := a.workspaceTerminalSleepStatus(wtID)
	renderSleeping := func(c *ui.Context) {
		ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Column(c).Width(380).Gap(10).Children(func() {
				ui.Text(c, "Workspace terminals are asleep.").FontSize(theme.FontBase).TextColor(p.TextMuted)
				if waking {
					ui.Text(c, "Waking Workspace…").FontSize(theme.FontBase).TextColor(p.TextSecondary)
				} else if a.Client() == nil {
					ui.Text(c, "Reconnect to the host to wake this workspace.").FontSize(theme.FontBase).TextColor(p.TextSecondary)
				} else if welcomeActionRow(c, icons.Terminal, "Wake Workspace", "Restore the saved terminals and scrollback", "", true, p) {
					a.wakeWorkspaceAsync(wtID)
				}
			})
		})
	}
	paneID, tabID := a.Layout.FocusedPaneID, ""
	if pane := a.Layout.FindPane(paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		tabID = pane.Tabs[pane.ActiveTab].ID
	}
	if paneID != a.workbenchFocusPane || tabID != a.workbenchFocusTab {
		a.workbenchFocusPane, a.workbenchFocusTab, a.workbenchFocusPending = paneID, tabID, true
	}
	splittree.Render(c, a.Layout, splittree.RenderCallbacks{
		Palette: p,
		OnFocus: a.focusWorkspacePane,
		OnSplit: func(paneID string, axis splittree.Axis) {
			a.splitPane(paneID, axis, snap.ActiveWorktreeID)
		},
		OnZoom: func(paneID string) {
			a.focusWorkspacePane(paneID)
			a.Layout.ToggleZoom(paneID)
			a.persistLayoutAsync()
		},
		OnCloseTab: a.closePaneTab,
		OnSwap: func(src, dst string) {
			a.Layout.SwapPanes(src, dst)
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		OnDropTab: func(drag splittree.TabDrag, dstPaneID string) {
			a.Layout.MoveTab(drag.SourcePaneID, drag.TabIndex, dstPaneID, -1)
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		OnChanged: func() {
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		RenderLeaf: func(c *ui.Context, leaf *splittree.Node, _ bool) {
			if len(leaf.Tabs) == 0 || leaf.ActiveTab < 0 || leaf.ActiveTab >= len(leaf.Tabs) {
				if sleeping {
					renderSleeping(c)
					return
				}
				a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				return
			}

			tab := leaf.Tabs[leaf.ActiveTab]
			switch tab.Kind {
			case splittree.TabTerminal:
				if sleeping && tab.TerminalHandle == "" {
					renderSleeping(c)
					return
				}
				if tab.SavedOnly {
					ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Column(c).Width(380).Gap(10).Children(func() {
							ui.Text(c, "This terminal is still separate from GOrca.").FontSize(theme.FontBase).TextColor(p.TextMuted)
							if welcomeActionRow(c, icons.Terminal, "New Terminal", "Start a separate shell in this workspace", "mod+t", true, p) {
								a.createTerminalTabAsync(leaf.PaneID, tab.WorktreeID)
							}
						})
					})
					return
				}
				if a.TermManager != nil && a.TermManager.Render != nil && tab.TerminalHandle != "" {
					if a.TermManager.Status != nil && a.TermManager.Attach != nil && a.Client() != nil {
						connected, attaching, errMsg := a.TermManager.Status(tab.TerminalHandle)
						if !connected && !attaching && errMsg == "" {
							a.TermManager.Attach(context.Background(), tab.TerminalHandle, tab.WorktreeID)
						}
					}
					handle := tab.TerminalHandle
					wtID := tab.WorktreeID
					paneID := leaf.PaneID
					a.TermManager.Render(c, handle, p,
						func() {
							if a.TermManager.ClearErr != nil {
								a.TermManager.ClearErr(handle)
							}
							if a.TermManager.Attach != nil {
								a.TermManager.Attach(context.Background(), handle, wtID)
							}
						},
						func() {
							a.createTerminalTabAsync(paneID, wtID)
						},
						func(action string) {
							if action == "Copy ID" {
								c.WriteClipboard(leaf.CopyID())
								return
							}
							a.terminalMenuAction(paneID, tab.ID, action)
						},
						func() bool {
							if a.workbenchFocusPending && paneID == a.Layout.FocusedPaneID {
								a.workbenchFocusPending = false
								return true
							}
							return false
						},
					)
				} else if tab.RemoteTabID != "" && tab.WorktreeID != "" {
					a.mu.RLock()
					restoring := a.restoringTabs[terminalWakeKey(tab)] != nil
					a.mu.RUnlock()
					ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Column(c).Width(380).Gap(10).Children(func() {
							ui.Text(c, "This terminal is not running.").FontSize(theme.FontBase).TextColor(p.TextMuted)
							if restoring {
								ui.Text(c, "Restoring terminal…").FontSize(theme.FontBase).TextColor(p.TextSecondary)
							} else if a.Client() == nil {
								ui.Text(c, "Reconnect to the host to restore this terminal.").FontSize(theme.FontBase).TextColor(p.TextSecondary)
							} else if welcomeActionRow(c, icons.Terminal, "Restore Terminal", "Ask the host to restore this terminal tab", "", true, p) {
								a.wakeSessionTabAsync(tab)
							}
						})
					})
				} else {
					a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				}

			case splittree.TabChat:
				sess := a.Chats[tab.SessionID]
				chatpane.Render(c, sess, chatpane.Callbacks{
					Palette: p,
					OnSend:  a.sendChatMessageAsync,
					OnCancel: func(sessionID string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionCancel(context.Background(), sessionID, fence)
							}
						}()
					},
					OnSetOption: func(sessionID, key string, val any) {
						fence := a.chatFence(sessionID)
						valStr := fmt.Sprint(val)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionSetOption(context.Background(), sessionID, fence, key, valStr)
							}
						}()
					},
					OnFetchItem: func(sessionID, itemID string) {
						go a.fetchChatItemDetail(sessionID, itemID)
					},
					OnRespondApprove: func(sessionID, reqID, decision string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToApproval(context.Background(), sessionID, fence, reqID, 1, decision)
							}
						}()
					},
					OnRespondAnswer: func(sessionID, reqID, ans string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToQuestion(context.Background(), sessionID, fence, reqID, 1, []orcarpc.QuestionAnswer{
									{QuestionID: reqID, OptionIDs: []string{}, Other: ans},
								})
							}
						}()
					},
					OnRewind: func(sessionID, turnID string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRewind(context.Background(), sessionID, fence, turnID, "")
							}
						}()
					},
				})

			case splittree.TabEditor:
				doc := a.Docs[tab.WorktreeID+":"+tab.FilePath]
				if doc != nil {
					leaf.Tabs[leaf.ActiveTab].Dirty = doc.Dirty()
				}
				c.SetTheme(p.UIThemeForCode(a.settings.FontSize))
				editorpane.Render(c, doc, editorpane.Callbacks{
					Palette: p,
					OnSave: func(d *editorpane.DocState, force bool) {
						go a.saveEditorDoc(d, force)
					},
					OnReload: func(d *editorpane.DocState) {
						a.openFileAsync(d.WorktreeID, d.FilePath, 0, 0)
					},
				})
				c.SetTheme(p.UITheme())

			case splittree.TabDiff:
				key := fmt.Sprintf("%s:%s:%v", tab.WorktreeID, tab.FilePath, tab.DiffStaged)
				diffSt := a.Diffs[key]
				c.SetTheme(p.UIThemeForCode(a.settings.FontSize))
				gitpane.RenderDiffReview(c, diffSt, gitpane.DiffCallbacks{
					Palette: p,
					OnSaveNewSide: func(wtID, fp, content string) {
						go a.saveRawContent(wtID, fp, content)
					},
					OnSaveComments: func(wtID string, all []gitpane.ReviewComment) {
						a.Comments[wtID] = all
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.WorktreeSetDiffComments(context.Background(), wtID, all, nil)
							}
						}()
					},
					OnStageFile: func(wtID, fp string) {
						go a.gitStage(wtID, fp)
					},
				})
				c.SetTheme(p.UITheme())

			case splittree.TabBrowser:
				bState := a.ensureBrowserTabState(tab)
				bKey := browserStateKey(tab)
				browserpane.Render(c, bState, browserpane.Callbacks{
					Palette: p,
					OnNavigate: func(nextURL string) {
						leaf.Tabs[leaf.ActiveTab].URL = nextURL
						leaf.Tabs[leaf.ActiveTab].DocFilePath = ""
						if a.BrowserManager != nil && a.BrowserManager.Navigate != nil {
							a.BrowserManager.Navigate(bKey, nextURL)
						}
						if tab.RemoteTabID != "" && tab.WorktreeID != "" {
							go func(wtID, tabID, u, activePg string) {
								if cl := a.Client(); cl != nil {
									_ = cl.SessionTabsUpdateBrowser(context.Background(), wtID, tabID, u, "", activePg)
								}
							}(tab.WorktreeID, tab.RemoteTabID, nextURL, bState.ActivePageID)
						}
						a.persistLayoutAsync()
					},
					OnRetryDocument: func() {
						a.loadBrowserDocument(a.Client(), bKey, bState, true)
					},
					OnSelectPage: func(pg splittree.BrowserPage) {
						leaf.Tabs[leaf.ActiveTab].ActivePageID = pg.ID
						leaf.Tabs[leaf.ActiveTab].URL = pg.URL
						leaf.Tabs[leaf.ActiveTab].DocFilePath = pg.DocFilePath
						if pg.DocFilePath != "" {
							a.ensureBrowserTabState(leaf.Tabs[leaf.ActiveTab])
						} else if pg.URL != "" && a.BrowserManager != nil && a.BrowserManager.Navigate != nil {
							a.BrowserManager.Navigate(bKey, pg.URL)
						}
						if tab.RemoteTabID != "" && tab.WorktreeID != "" {
							go func(wtID, tabID, u, pageID string) {
								if cl := a.Client(); cl != nil {
									_ = cl.SessionTabsUpdateBrowser(context.Background(), wtID, tabID, u, "", pageID)
								}
							}(tab.WorktreeID, tab.RemoteTabID, pg.URL, pg.ID)
						}
						a.persistLayoutAsync()
					},
					OnOpenExternal: a.OpenSafeURL,
					RenderWebView: func(c *ui.Context, key, url string) bool {
						if a.BrowserManager != nil && a.BrowserManager.Render != nil {
							return a.BrowserManager.Render(c, key, url)
						}
						return false
					},
				})
			}
		},
	})
}

func (a *App) renderWelcomeWorkbench(c *ui.Context, snap state.Snapshot, paneID string, p theme.Palette) {
	ui.Column(c).Fill().Padding(32).AlignItems(ui.Center).Justify(ui.Center).Background(p.BgPanel).Children(func() {
		card := ui.Column(c).Width(428).MaxWidthPercent(100).Radius(theme.RadiusLG).
			Background(p.BgSurface).Clip()
		p.Elevate(card, theme.ElevationCard)
		card.Children(func() {
			ui.Row(c).FillWidth().Padding(18, 18, 14, 18).Gap(12).AlignItems(ui.Center).Children(func() {
				if logo := icons.BrandLogo(); logo != nil {
					ui.Image(c, logo).Size(38, 38).Shrink(0)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					title := "GOrca"
					if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Name != "" {
						title = wt.Name
					}
					ui.Text(c, title).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
					sub := "Native GPU terminal & coding-agent workbench"
					if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Path != "" {
						sub = wt.Path
					}
					ui.Text(c, sub).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				})
			})
			theme.HDivider(c, p.BorderSubtle)
			// Outer card RadiusLG (12) − container Padding (6) = inner row RadiusSM (6).
			ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
				if welcomeActionRow(c, icons.Terminal, "New Terminal", "Launch a live shell in the active space", "mod+t", true, p) {
					a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
				}
				if welcomeActionRow(c, icons.FolderPlus, "Open Project Folder…", "Add a local git repository or directory", "mod+o", false, p) {
					a.triggerBrowseProjectFolder()
				}
				if welcomeActionRow(c, icons.Sparkles, "New Agent Chat", "Start a Claude, Codex, or ACP session", "", false, p) {
					a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
				}
				if welcomeActionRow(c, icons.Search, "Quick Open File", "Jump directly to any file in this space", "mod+p", false, p) {
					a.Search.OpenQuickOpen()
				}
			})
		})
	})
}

func welcomeActionRow(c *ui.Context, glyph *ui.SVG, title, desc, hotkey string, primary bool, p theme.Palette) bool {
	b := ui.ButtonBase(c.Key("welcome-" + title)).FillWidth().PaddingX(10).PaddingY(8).Radius(theme.RadiusSM).
		Label(title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)

	var bg ui.Color
	iconBg, iconCol, titleCol := p.FillTertiary, p.TextSecondary, p.TextPrimary
	if primary {
		bg = p.FillQuaternary
		iconBg, iconCol = p.FillSecondary, p.TextPrimary
	}
	if b.Pressed() {
		bg = p.FillSecondary
		iconCol = p.TextPrimary
	} else if b.Hovered() || b.Focused() {
		bg = p.FillTertiary
		iconBg = p.FillSecondary
		iconCol = p.TextPrimary
	}
	if bg.A > 0 {
		b.Background(bg)
	}
	theme.PressFeedback(c, b, b.Pressed(), false)

	b.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(28, 28).Radius(theme.RadiusXS + 1).Shrink(0).
				Background(iconBg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, glyph).Size(14, 14).TextColor(iconCol)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(titleCol).SingleLine()
				ui.Text(c, desc).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
			if hotkey != "" {
				uikit.Hotkey(c, hotkey, true, p)
			} else {
				ui.Icon(c, icons.ChevronRight).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
			}
		})
	})
	return b.Clicked()
}

func menuItemWithIcon(m *ui.Menu, label string, icon *ui.SVG) *ui.MenuItem {
	item := m.Item(label)
	if icon != nil {
		item.Content(func(content ui.MenuItemContent) {
			c := content.Context
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).Size(14, 14).TextColor(content.Text).Shrink(0)
				ui.Text(c, label).TextColor(content.Text).SingleLine()
			})
		})
	}
	return item
}

func (a *App) buildNewTabMenu(m *ui.Menu, pane *splittree.Node, worktreeID string, zoomed, multiPane bool) {
	paneID := pane.PaneID
	if menuItemWithIcon(m, "Terminal", icons.Terminal).Shortcut(ui.Cmd, ui.KeyT).Chosen() {
		a.createTerminalTabAsync(paneID, worktreeID)
	}
	if menuItemWithIcon(m, "Browser", icons.Globe).Chosen() {
		a.createBrowserTabAsync(paneID, worktreeID)
	}
	if menuItemWithIcon(m, "Agent Chat", icons.Sparkles).Chosen() {
		a.createChatTabAsync(paneID, worktreeID)
	}
	m.Separator()
	a.buildInstalledAgentMenu(m, pane, worktreeID)
	m.Separator()
	if menuItemWithIcon(m, "Split Pane Right", icons.SplitRight).Shortcut(ui.Cmd, ui.KeyD).Chosen() {
		a.Layout.FocusedPaneID = paneID
		a.splitFocusedPane(splittree.AxisHorizontal, worktreeID)
	}
	if menuItemWithIcon(m, "Split Pane Down", icons.SplitDown).Shortcut(ui.Cmd|ui.Shift, ui.KeyD).Chosen() {
		a.Layout.FocusedPaneID = paneID
		a.splitFocusedPane(splittree.AxisVertical, worktreeID)
	}
	if multiPane || zoomed {
		label, glyph := "Zoom Pane", icons.Zoom
		if zoomed {
			label, glyph = "Unzoom Pane", icons.Unzoom
		}
		if menuItemWithIcon(m, label, glyph).Chosen() {
			a.Layout.ToggleZoom(paneID)
		}
	}
	m.Separator()
	if menuItemWithIcon(m, "Open Project Folder…", icons.FolderPlus).Shortcut(ui.Cmd, ui.KeyO).Chosen() {
		a.triggerBrowseProjectFolder()
	}
}

var rightActivities = [...]struct {
	control string
	label   string
	glyph   *ui.SVG
}{
	RightTabFiles:  {"Files sidebar", "Files", icons.File},
	RightTabGit:    {"Changes sidebar", "Changes", icons.Diff},
	RightTabSearch: {"Search sidebar", "Search", icons.Search},
}
