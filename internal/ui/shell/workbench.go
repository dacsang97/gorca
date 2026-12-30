package shell

import (
	"context"
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// contentKind is what a pane shows in the place of its tab.
type contentKind int

const (
	contentWelcome contentKind = iota
	contentAsleep
	contentSavedTerminal
	contentTerminal
	contentStoppedTerminal
	contentChat
	contentEditor
	contentDiff
	contentBrowser
)

// paneContentKey names the content of a pane: it is made again only when this changes.
type paneContentKey struct {
	kind  contentKind
	tabID string
	id    string // The terminal, chat, file, diff or browser of the tab
}

func (a *App) paneContentKey(pane splittree.Pane) paneContentKey {
	a.rev.Track()
	sleeping, _ := a.workspaceTerminalSleepStatus(a.Layout.ActiveWorkspaceID)
	tab, ok := pane.Tab()
	if !ok {
		if sleeping {
			return paneContentKey{kind: contentAsleep}
		}
		return paneContentKey{}
	}
	key := paneContentKey{tabID: tab.ID}
	switch tab.Kind {
	case splittree.TabTerminal:
		switch {
		case sleeping && tab.TerminalHandle == "":
			key.kind = contentAsleep
		case tab.SavedOnly:
			key.kind = contentSavedTerminal
		case a.TermManager != nil && a.TermManager.Render != nil && tab.TerminalHandle != "":
			key.kind, key.id = contentTerminal, tab.TerminalHandle
		case tab.RemoteTabID != "" && tab.WorktreeID != "":
			key.kind = contentStoppedTerminal
		}
	case splittree.TabChat:
		key.kind, key.id = contentChat, tab.SessionID
	case splittree.TabEditor:
		key.kind, key.id = contentEditor, tab.WorktreeID+":"+tab.FilePath
	case splittree.TabDiff:
		key.kind, key.id = contentDiff, diffKey(tab)
	case splittree.TabBrowser:
		key.kind, key.id = contentBrowser, browserStateKey(tab)
	}
	return key
}

func diffKey(tab splittree.Tab) string {
	return fmt.Sprintf("%s:%s:%v", tab.WorktreeID, tab.FilePath, tab.DiffStaged)
}

// activeTab is the focused pane and the tab it shows.
type activeTab struct{ paneID, tabID string }

func (a *App) activeTab() activeTab {
	a.rev.Track()
	a.Layout.Lock()
	defer a.Layout.Unlock()
	at := activeTab{paneID: a.Layout.FocusedPaneID}
	if pane := a.Layout.FindPane(at.paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		at.tabID = pane.Tabs[pane.ActiveTab].ID
	}
	return at
}

// renderWorkbench shows the layout, a new one after a switch of machine or profile.
func (a *App) renderWorkbench(p theme.Palette) {
	ui.Watch(a.activeTab, func(_, _ activeTab) { a.workbenchFocus.Set(true) })
	agent, shell := a.agentOfTab, a.shellOfTab
	ui.DynamicOn(func() *splittree.Layout { a.rev.Track(); return a.Layout }, func(layout *splittree.Layout) {
		splittree.Render(layout, splittree.RenderCallbacks{
			Palette: p,
			Agent:   agent,
			Shell:   shell,
			OnFocus: a.focusWorkspacePane,
			OnSplit: func(paneID string, axis splittree.Axis) { a.splitPane(paneID, axis, a.activeWorktree()) },
			OnZoom: func(paneID string) {
				a.focusWorkspacePane(paneID)
				a.Layout.ToggleZoom(paneID)
				a.layoutChanged()
			},
			OnDividerMove:  a.onDividerMove,
			OnCloseTab:     a.closePaneTab,
			ContinueInChat: a.continueInChatOffer(agent),
			OnDropTab: func(drag splittree.TabDrag, dstPaneID string) {
				a.Layout.MoveTab(drag.SourcePaneID, drag.TabIndex, dstPaneID, -1)
				a.layoutChanged()
				a.publishCurrentSessionLayoutAsync()
			},
			OnChanged: func() {
				a.layoutChanged()
				a.publishCurrentSessionLayoutAsync()
			},
			RenderLeaf: func(pane splittree.Pane) {
				ui.DynamicOn(func() paneContentKey { return a.paneContentKey(pane) }, func(key paneContentKey) { a.renderPaneContent(pane, key, p) })
			},
		})
	})
}

func (a *App) renderPaneContent(pane splittree.Pane, key paneContentKey, p theme.Palette) {
	tab := ui.Untrack(func() splittree.Tab { tab, _ := pane.Tab(); return tab })
	switch key.kind {
	case contentWelcome:
		a.renderWelcomeWorkbench(pane.ID, p)
	case contentAsleep:
		a.renderAsleep(p)
	case contentSavedTerminal:
		paneNotice("This terminal is still separate from GOrca.", p, func() {
			welcomeActionRow(icons.Terminal, "New Terminal", "Start a separate shell in this workspace", "mod+t", true, p, func() {
				a.createTerminalTabAsync(pane.ID, tab.WorktreeID)
			})
		})
	case contentTerminal:
		a.terminalViewport(func() { a.renderTerminalTab(pane, tab, p) })
	case contentStoppedTerminal:
		a.renderStoppedTerminal(tab, p)
	case contentChat:
		a.renderChatTab(pane.ID, tab, p)
	case contentEditor:
		a.renderEditorTab(key, p)
	case contentDiff:
		a.renderDiffTab(key, p)
	case contentBrowser:
		a.renderBrowserTab(tab, p)
	}
}

// paneNotice says why a pane shows no terminal, and what to do about it.
func paneNotice(text string, p theme.Palette, action func()) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.Width(380), s.Gap(10)).Children(func() {
			ui.Text(text).Style(s.FontSize(theme.FontBase), s.TextColor(p.TextMuted))
			action()
		})
	})
}

// noticeAction shows what is under way, what keeps it from starting, or else the action.
func noticeAction(busy, offline func() bool, busyText, offlineText string, p theme.Palette, action func()) {
	note := func(text string) {
		ui.Text(text).Style(s.FontSize(theme.FontBase), s.TextColor(p.TextSecondary))
	}
	ui.Show(busy, func() { note(busyText) }, func() {
		ui.Show(offline, func() { note(offlineText) }, action)
	})
}

func (a *App) offline() bool { return a.trackedClient() == nil }

func (a *App) renderAsleep(p theme.Palette) {
	paneNotice("Workspace terminals are asleep.", p, func() {
		waking := func() bool {
			a.rev.Track()
			_, waking := a.workspaceTerminalSleepStatus(a.Layout.ActiveWorkspaceID)
			return waking
		}
		noticeAction(waking, a.offline, "Waking Workspace…", "Reconnect to the host to wake this workspace.", p, func() {
			welcomeActionRow(icons.Terminal, "Wake Workspace", "Restore the saved terminals and scrollback", "", true, p, func() {
				a.wakeWorkspaceAsync(a.Layout.ActiveWorkspaceID)
			})
		})
	})
}

func (a *App) renderStoppedTerminal(tab splittree.Tab, p theme.Palette) {
	paneNotice("This terminal is not running.", p, func() {
		restoring := func() bool {
			a.rev.Track()
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.restoringTabs[terminalWakeKey(tab)] != nil
		}
		noticeAction(restoring, a.offline, "Restoring terminal…", "Reconnect to the host to restore this terminal.", p, func() {
			welcomeActionRow(icons.Terminal, "Restore Terminal", "Ask the host to restore this terminal tab", "", true, p, func() {
				a.wakeSessionTabAsync(tab)
			})
		})
	})
}

// Hold the view's last measured box, not the asynchronous Conn.Resize
// requests: MyGo then measures only the final grid and viewport ownership
// stays with the usual connection path. GroupPressed follows the split grip's
// capture even on cancellation or release outside the window.
func (a *App) terminalViewport(render func()) {
	moved := a.dividerMoved
	if moved == nil {
		render()
		return
	}
	box := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
	box.Style(s.Dynamic(func() s.Attr {
		if moved.Get() {
			r := box.LayoutBounds()
			if r.W > 0 && r.H > 0 {
				return s.GroupPressed(s.Width(r.W), s.Height(r.H), s.NoShrink(true))
			}
		}
		return s.GroupPressed()
	})).Children(render)
}

func (a *App) renderTerminalTab(pane splittree.Pane, tab splittree.Tab, p theme.Palette) {
	c := ui.Current()
	handle, wtID := tab.TerminalHandle, tab.WorktreeID
	attach := func() {
		if a.TermManager.Attach != nil {
			a.TermManager.Attach(context.Background(), handle, wtID)
		}
	}
	a.follow(func() {
		if a.TermManager.Status == nil || a.Client() == nil {
			return
		}
		if connected, attaching, errMsg := a.TermManager.Status(handle); !connected && !attaching && errMsg == "" {
			attach()
		}
	})
	a.TermManager.Render(handle, TerminalViewProps{
		Palette: p,
		ContinueInChat: rx.Derive(func() bool {
			a.rev.Track()
			now, ok := pane.Tab()
			return ok && a.canContinueInChat(now, a.agentOfTab)
		}).Get,
		WantsFocus:   func() bool { return a.workbenchFocus.Get() && pane.Focused() },
		OnFocusTaken: func() { a.workbenchFocus.Set(false) },
		OnRetry: func() {
			if a.TermManager.ClearErr != nil {
				a.TermManager.ClearErr(handle)
			}
			attach()
			a.touch()
		},
		OnNewTerm: func() { a.createTerminalTabAsync(pane.ID, wtID) },
		OnAction: func(action string) {
			if action == "Copy ID" {
				a.Layout.Lock()
				leaf := a.Layout.FindPane(pane.ID)
				id := ""
				if leaf != nil {
					id = leaf.CopyID()
				}
				a.Layout.Unlock()
				c.WriteClipboard(id)
				return
			}
			a.terminalMenuAction(pane.ID, tab.ID, action)
		},
	})
}

// inCodeFont shows an editor in the size of the code font.
func (a *App) inCodeFont(p theme.Palette, render func()) {
	size := func() int { a.settings.Rev.Track(); return a.settings.FontSize }
	ui.Themed(func() *ui.Theme { return p.UIThemeForCode(size()) }).
		Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(s.Transparent)).Children(render)
}

func (a *App) renderEditorTab(key paneContentKey, p theme.Palette) {
	doc := func() *editorpane.DocState {
		a.rev.Track()
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.Docs[key.id]
	}
	a.inCodeFont(p, func() {
		ui.DynamicOn(doc, func(doc *editorpane.DocState) {
			if doc != nil {
				ui.Watch(doc.WatchDirty, func(dirty, _ bool) { a.setTabDirty(key.tabID, dirty) })
			}
			editorpane.Render(doc, editorpane.Callbacks{
				Palette:  p,
				OnSave:   func(d *editorpane.DocState, force bool) { go a.saveEditorDoc(d, force) },
				OnReload: func(d *editorpane.DocState) { a.openFileAsync(d.WorktreeID, d.FilePath, 0, 0) },
			})
		})
	})
}

// setTabDirty marks a tab whose file has edits not saved.
func (a *App) setTabDirty(tabID string, dirty bool) {
	changed := false
	a.Layout.Lock()
	a.Layout.ForEachPane(func(pane *splittree.Node) {
		for i := range pane.Tabs {
			if tab := &pane.Tabs[i]; tab.ID == tabID && tab.Dirty != dirty {
				tab.Dirty, changed = dirty, true
			}
		}
	})
	a.Layout.Unlock()
	if changed {
		a.Layout.Rev.Touch()
		a.touch()
	}
}

func (a *App) renderDiffTab(key paneContentKey, p theme.Palette) {
	diff := func() *gitpane.DiffReviewState {
		a.rev.Track()
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.Diffs[key.id]
	}
	a.inCodeFont(p, func() {
		ui.DynamicOn(diff, func(diff *gitpane.DiffReviewState) {
			gitpane.RenderDiffReview(diff, gitpane.DiffCallbacks{
				Palette:       p,
				OnSaveNewSide: func(wtID, fp, content string) { go a.saveRawContent(wtID, fp, content) },
				OnSaveComments: func(wtID string, all []gitpane.ReviewComment) {
					a.Comments[wtID] = all
					go func() {
						if cl := a.Client(); cl != nil {
							_ = cl.WorktreeSetDiffComments(context.Background(), wtID, all, nil)
						}
					}()
				},
				OnStageFile: func(wtID, fp string) { go a.gitStage(wtID, fp) },
			})
		})
	})
}

func (a *App) renderWelcomeWorkbench(paneID string, p theme.Palette) {
	workspace := rx.Derive(func() [2]string {
		snap := a.snapshot()
		wt := snap.WorktreeByID[snap.ActiveWorktreeID]
		return [2]string{firstNonEmptyString(wt.Name, "GOrca"), firstNonEmptyString(wt.Path, "Native GPU terminal & coding-agent workbench")}
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(32), s.Align(s.Center), s.Justify(s.Center), s.Background(p.BgPanel)).Children(func() {
		ui.Column().Style(s.Width(428), s.MaxWidth(s.Percent(100)), s.Radius(theme.RadiusLG), s.Background(p.BgSurface), s.Overflow(s.Clip), p.Elevate(theme.ElevationCard)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(18, 18, 14, 18), s.Gap(12), s.Align(s.Center)).Children(func() {
				if logo := icons.BrandLogo(); logo != nil {
					ui.Image(func() ui.ImageSource { return logo }).Style(s.Width(38), s.Height(38), s.NoShrink(true))
				}
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(func() string { return workspace.Get()[0] }).Style(s.FontSize(theme.FontLG), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text(func() string { return workspace.Get()[1] }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.MaxLines(2), s.Ellipsis("…"))
				})
			})
			theme.HDivider(p.BorderSubtle)
			// Keep actions inset from the card edge.
			ui.Column().Style(s.Width(s.Fill), s.Padding(6), s.Gap(2)).Children(func() {
				welcomeActionRow(icons.Terminal, "New Terminal", "Launch a live shell in the active space", "mod+t", true, p, func() {
					a.createTerminalTabAsync(paneID, a.activeWorktree())
				})
				welcomeActionRow(icons.FolderPlus, "Open Project Folder…", "Add a local git repository or directory", "mod+o", false, p, a.triggerBrowseProjectFolder)
				welcomeActionRow(icons.Sparkles, "New Agent Chat", "Start a Claude, Codex, or ACP session", "", false, p, func() {
					a.createChatTabAsync(paneID, a.activeWorktree())
				})
				welcomeActionRow(icons.Search, "Quick Open File", "Jump directly to any file in this space", "mod+p", false, p, a.Search.OpenQuickOpen)
			})
		})
	})
}

func welcomeActionRow(glyph *ui.SVG, title, desc, hotkey string, primary bool, p theme.Palette, run func()) {
	bg, iconBg, iconCol := s.Transparent, p.FillTertiary, p.TextSecondary
	if primary {
		bg, iconBg, iconCol = p.FillQuaternary, p.FillSecondary, p.TextPrimary
	}
	lit := s.Background(p.FillTertiary)
	ui.ButtonBase().Key("welcome-"+title).Label(title).Group().OnClick(run).
		Style(s.Width(s.Fill), s.Padding(8, 10, 8, 10), s.Radius(theme.RadiusSM), s.Cursor(s.CursorPointer), theme.ButtonTransition, theme.PressFeedback,
			s.Background(bg), s.Hover(lit), s.Focused(lit), s.Pressed(s.Background(p.FillSecondary))).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				litIcon := s.Background(p.FillSecondary)
				ui.Row().Style(s.Width(28), s.Height(28), s.Radius(theme.RadiusXS+1), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Background(iconBg), s.GroupHover(litIcon), s.GroupFocusWithin(litIcon)).Children(func() {
					ink := s.TextColor(p.TextPrimary)
					ui.Icon(glyph).Style(s.Width(14), s.Height(14), s.TextColor(iconCol), s.GroupHover(ink), s.GroupFocusWithin(ink), s.GroupPressed(ink))
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(title).Style(s.FontSize(theme.FontBase), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary), s.SingleLine(true))
					ui.Text(desc).Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
				})
				if hotkey != "" {
					uikit.Hotkey(hotkey, true, p)
				} else {
					ui.Icon(icons.ChevronRight).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.NoShrink(true))
				}
			})
		})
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
