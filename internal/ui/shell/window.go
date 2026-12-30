package shell

import (
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/pairing"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

// View makes the native shell once: projects and agents on the left, workspace
// tabs and panes in the center, and an independent activity sidebar on the
// right. What it shows then follows the App: see Refresh.
func (a *App) View() {
	// What changed while there was no window. A Watch may touch the models; the view itself may not.
	opened := ui.NewSignal(true)
	ui.Watch(opened.Get, func(_, _ bool) { a.Refresh() })
	p := a.palette()
	a.followThemeMode()
	a.renderToasts()
	a.dividerMoved = ui.NewSignal(false)

	ui.Show(func() bool { a.rev.Track(); return a.migrationRequired() }, func() { a.renderMigrationSetup(p) }, func() {
		inSettings := func() bool { return a.section() == apprail.SectionSettings }
		// The shortcuts of the workspace must not act on tabs a page or a dialog covers.
		ui.Show(func() bool {
			a.Bots.Rev.Track()
			return !inSettings() && a.section() != threadLauncherSection && a.Bots.NewBot == nil
		}, a.workspaceShortcuts)
		a.renderBackgroundBrowsers()
		ui.Row().Group().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgChrome)).ObserveInput(func(ev ui.InputEvent) {
			// ObserveInput follows the hit, not the captured grip. Clear on
			// the next press too if the release was outside this window.
			if ev.Button == 0 && (ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp) {
				a.dividerMoved.Set(false)
			}
		}).Children(func() {
			ui.Show(a.railVisible, func() { a.renderRail(p) })
			page := func() string {
				if section := a.section(); section == apprail.SectionSettings || section == apprail.SectionAutomations {
					return section
				}
				return apprail.SectionWorkspaces
			}
			ui.DynamicOn(page, func(page string) {
				switch page {
				case apprail.SectionSettings:
					a.renderSettings(p)
				case apprail.SectionAutomations:
					automations.Render(a.Automations, a.automationsCallbacks(p))
				default:
					a.renderMain(p)
				}
			})
		})
		ui.Show(rx.Not(inSettings), func() { a.renderOverlays(p) })
	})
}

// section is the page the window shows. What reads it runs again when that changes.
func (a *App) section() string {
	a.rev.Track()
	return a.currentSection()
}

func (a *App) railVisible() bool {
	a.rev.Track()
	return a.settings == nil || a.settings.ShowAppRail
}

func (a *App) sidebarCollapsed() bool {
	a.rev.Track()
	return a.Layout.SidebarCollapsed
}

// followThemeMode has the window use the theme picked in Settings.
func (a *App) followThemeMode() {
	c := ui.Current()
	ui.Watch(func() theme.Mode { a.rev.Track(); return a.settings.ThemeMode }, func(mode, _ theme.Mode) {
		switch mode {
		case theme.ModeDark:
			c.SetTheme(theme.Dark.UITheme())
		case theme.ModeLight:
			c.SetTheme(theme.Light.UITheme())
		default:
			c.SetTheme(nil)
			c.SetThemes(theme.Light.UITheme(), theme.Dark.UITheme())
		}
	})
}

func (a *App) setSidebarCollapsed(collapsed bool) {
	if a.Layout.SidebarCollapsed != collapsed {
		a.Layout.SidebarCollapsed = collapsed
		a.layoutChanged()
	}
}

func (a *App) renderRail(p theme.Palette) {
	a.watchBotItemWakes()
	showSidebar := func(activity bool) {
		a.Sidebar.SetActivity(activity)
		a.SetActiveSection(apprail.SectionWorkspaces)
		a.setSidebarCollapsed(false)
	}
	apprail.Render(apprail.Props{
		Palette:          p,
		ActiveSection:    a.section,
		SidebarCollapsed: a.sidebarCollapsed,
		AutomationsAttention: func() bool {
			a.Automations.Rev.Track()
			return a.Automations.HasAttention()
		},
		PairedMobiles:  func() int { return a.snapshot().Runtime.PairedMobiles },
		ActivityActive: func() bool { a.Sidebar.Rev.Track(); return a.Sidebar.Activity },
		ActivityAttention: func() bool {
			snap := a.snapshot()
			return a.hasUnreadBotItems() || sidebar.HasAttention(snap, a.machineCatalogsForSidebar(snap), a.botHomeIDs())
		},
		OnSelectActivity: func() {
			if a.Sidebar.Activity && a.currentSection() == apprail.SectionWorkspaces && !a.Layout.SidebarCollapsed {
				a.setSidebarCollapsed(true)
				return
			}
			showSidebar(true)
		},
		OnSelectWorkspaces: func() {
			if a.Sidebar.Activity {
				showSidebar(false)
				return
			}
			section, collapsed := apprail.HandleWorkspacesClick(a.currentSection(), a.Layout.SidebarCollapsed)
			a.setSidebarCollapsed(collapsed)
			a.SetActiveSection(section)
		},
		OnSelectAutomations: func() {
			section, _ := apprail.HandleAutomationsClick(a.Layout.SidebarCollapsed)
			a.SetActiveSection(section)
		},
		OnOpenPairing:  a.openPairing,
		OnOpenSettings: a.openSettings,
	})
}

// renderMain shows the sidebar beside the workspace, or beside Bots. Folding
// the sidebar leaves what is beside it alone.
func (a *App) renderMain(p theme.Palette) {
	cb := a.sidebarCallbacks(p)
	sidebar.RenderDialogs(a.Sidebar, cb)
	ui.Show(a.sidebarCollapsed, func() {
		sidebar.RenderRail(a.Sidebar, cb)
		theme.VDivider(p.BorderSubtle)
	})

	inBots := func() bool { return a.section() == apprail.SectionBots }
	split := p.PaneSplit(ui.Split,
		a.layoutSize(func(l *splittree.Layout) *float32 { return &l.SidebarWidth }, identity),
		func() { ui.Show(rx.Not(a.sidebarCollapsed), func() { sidebar.RenderFull(a.Sidebar, cb) }) },
		func() {
			ui.Show(inBots, func() {
				cb := a.botsCallbacks(p)
				cb.Embedded = func() bool {
					a.Sidebar.Rev.Track()
					return !a.sidebarCollapsed() && !a.Sidebar.Activity
				}
				bots.Render(a.Bots, cb)
			}, func() {
				ui.DynamicOn(func() *threadLauncher {
					if a.section() == threadLauncherSection {
						return a.threads.launcher
					}
					return nil
				}, func(launcher *threadLauncher) {
					if launcher != nil {
						a.renderThreadLauncher(launcher, p)
					} else {
						a.renderWorkspaceArea(p)
					}
				})
			})
		},
	).Collapsed(a.sidebarCollapsed)
	split.OnChange(a.onDividerMove)
	ui.Effect(func() {
		panel := a.section() != threadLauncherSection && a.rightPanelOpen()
		if inBots() {
			a.Bots.Rev.Track()
			panel = a.Bots.HasDetail() && !a.Bots.Panel.Hidden
		}
		center := float32(420)
		if panel {
			center = workbenchMin + rightSidebarMin + 1
		}
		split.Limits(ui.SplitLimits{FirstMin: leftSidebarMin, FirstMax: 420, SecondMin: center})
	})
}

func (a *App) onDividerMove() {
	if a.dividerMoved != nil {
		a.dividerMoved.Set(true)
	}
}

func (a *App) rightPanelOpen() bool {
	a.rev.Track()
	return a.Layout.RightPanelVisible
}

func identity(v float32) float32 { return v }

// layoutSize is the signal of a divider that moves a size the layout keeps.
// flip turns the size kept into the one the divider measures, and back.
func (a *App) layoutSize(size func(*splittree.Layout) *float32, flip func(float32) float32) *ui.Signal[float32] {
	sig := rx.Mirror(func() float32 { a.rev.Track(); return flip(*size(a.Layout)) })
	ui.Watch(sig.Get, func(v, _ float32) {
		if at := size(a.Layout); *at != flip(v) {
			*at = flip(v)
			a.saveLayoutSoon()
		}
	})
	return sig
}

func (a *App) renderWorkspaceArea(p theme.Palette) {
	c := ui.Current()
	// The layout keeps the share of the workspace, the first pane.
	percent := a.layoutSize(func(l *splittree.Layout) *float32 { return &l.RightPanelSplit }, func(v float32) float32 { return 100 - v })
	// The window's own buttons are over whichever pane is last.
	inset := func() float32 {
		if a.rightPanelOpen() {
			return 0
		}
		return c.TitleBar().Get().Right
	}
	p.PaneSplit(ui.SplitPercent, percent,
		func() { a.renderWorkspace(p, inset) },
		func() { ui.Show(a.rightPanelOpen, func() { a.renderRightSidebar(p) }) },
	).Second().Collapsed(func() bool { return !a.rightPanelOpen() }).Limits(ui.SplitLimits{FirstMin: workbenchMin, SecondMin: rightSidebarMin}).
		OnChange(a.onDividerMove)
}

func (a *App) renderWorkspace(p theme.Palette, captionInset func() float32) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.Background(p.BgBase)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.PaddingRight(captionInset)).Children(func() {
			a.renderWorkspaceTabs(p)
		})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(p.BgPanel), s.Overflow(s.Clip)).Children(func() {
			failure := func() string {
				if rt := a.snapshot().Runtime; !rt.Connected {
					return rt.LastError
				}
				return ""
			}
			ui.DynamicOn(failure, func(failure string) {
				if failure == "" {
					return
				}
				uikit.Alert(failure, p, uikit.AlertProps{
					Tone:  uikit.ToneDanger,
					Flush: true,
					Actions: func() {
						uikit.Button("Runtime Info", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
							a.settings.ActiveTab = settings.TabRuntime
							a.openSettings()
						})
					},
				})
			})
			a.renderWorkbench(p)
		})
	})
}

// renderBackgroundBrowsers keeps the pages of tabs not on screen alive, for
// agents driving them and for phones watching them.
func (a *App) renderBackgroundBrowsers() {
	if a.BrowserManager == nil || a.BrowserManager.RenderBackground == nil {
		return
	}
	a.BrowserManager.RenderBackground(a.visibleBrowsers)
}

// visibleBrowsers names the pages the workspace shows, by every name they go by.
func (a *App) visibleBrowsers() map[string]bool {
	if a.section() != apprail.SectionWorkspaces || a.shownMachine() != "" {
		return nil
	}
	a.Layout.Rev.Track()
	visible := make(map[string]bool)
	a.Layout.Lock()
	defer a.Layout.Unlock()
	a.Layout.ForEachPane(func(pane *splittree.Node) {
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			return
		}
		tab := pane.Tabs[pane.ActiveTab]
		if tab.Kind != splittree.TabBrowser || tab.DocFilePath != "" || tab.URL == "" {
			return
		}
		for _, key := range [...]string{browserStateKey(tab), tab.ActivePageID, tab.BrowserWorkspaceID, tab.RemoteTabID} {
			if key != "" {
				visible[key] = true
			}
		}
	})
	return visible
}

// renderOverlays makes the dialogs of the workspace, which show over it when opened.
func (a *App) renderOverlays(p theme.Palette) {
	ui.Show(func() bool { a.Bots.Rev.Track(); return a.Bots.NewBot != nil }, func() { a.renderNewBot(p) })
	ui.Show(func() bool { a.Bots.Rev.Track(); return a.Bots.FolderEdit != nil }, func() { bots.RenderFolderDialog(a.Bots, a.botsCallbacks(p)) })
	ui.Show(func() bool { a.Bots.Rev.Track(); return a.Bots.Batch != nil }, func() { bots.RenderBatch(a.Bots, a.botsCallbacks(p)) })
	ui.Show(func() bool { a.Bots.Rev.Track(); return a.Bots.Bundle != nil }, func() { bots.RenderBundle(a.Bots, a.botsCallbacks(p)) })
	items := ui.NewMemoFunc(func() []command.Item { return a.commandPaletteItems(a.snapshot()) }, sameSlice[command.Item])
	command.Palette(a.Palette, items, func(id string) { a.dispatchCommand(id, a.Store.Snapshot()) })
	a.renderProjectMembers(p)
	a.renderAddProject(p)
	a.hostBrowser.Render(p)
	a.renderMigrationModal(p)
	a.renderUpdateNotices(p)
	a.renderBotWorkNotice(p)
	a.renderTerminalRename(p)
	a.renderSSHPrompt(p)
	a.renderPeekOverlay(p)
	explorer.RenderQuickOpenModal(a.Search, a.searchCallbacks(p))
	a.renderPairing(p)
}

// sameSlice reports that a and b are one slice, for lists replaced and never edited.
func sameSlice[T any](a, b []T) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

func (a *App) endPairingWatch() {
	if a.pairingWatchCancel != nil {
		a.pairingWatchCancel()
		a.pairingWatchCancel = nil
		a.pairingWatchCtx = nil
	}
}

func (a *App) renderPairing(p theme.Palette) {
	pairing.RenderModal(a.Pairing, pairing.Callbacks{
		Palette:    p,
		CloudEmail: func() string { a.rev.Track(); return a.cloudEmail() },
		OnCloudSettings: func() {
			a.endPairingWatch()
			a.Pairing.Close()
			a.openCloudSettings()
		},
		OnRequestOffer: func(relay, rotate bool) {
			go a.requestMobilePairingOfferWithReach(a.pairingWatchCtx, a.Pairing.Reach, relay, rotate)
		},
		OnChangeReach: func(reach string) {
			go a.requestMobilePairingOfferWithReach(a.pairingWatchCtx, reach, true, false)
		},
		OnRefreshDevices: func() { go a.refreshPairedDevices(a.pairingWatchCtx) },
		OnRemoveDevice:   func(deviceID string) { go a.removePairedDevice(a.pairingWatchCtx, deviceID) },
		OnClose:          a.endPairingWatch,
		OnCopyURL: func(url string) {
			if a.CopyText != nil {
				a.CopyText(url)
			}
			a.PostToast("Copied pairing URL")
		},
		CanEnableLAN: func() bool {
			return a.snapshot().Runtime.BindMode != "paired" && a.Supervisor.CanRestart()
		},
		OnEnableLAN: func() { go a.restartOrcadBindMode(orcad.BindModeLAN) },
	})
}

type workspaceKey struct {
	mods ui.Modifiers
	key  ui.Key
}

var workspaceKeys = [...]workspaceKey{
	{ui.Cmd, ui.KeyO},
	{ui.Cmd, ui.KeyK},
	{ui.Cmd | ui.Shift, ui.KeyP},
	{ui.Cmd, ui.KeyP},
	{ui.Cmd | ui.Shift, ui.KeyF},
	{ui.Cmd | ui.Alt, ui.KeyF},
	{ui.Cmd, ui.KeyT},
	{ui.Cmd | ui.Shift, ui.KeyT},
	{ui.Cmd, ui.KeyW},
	{ui.Cmd, ui.KeyD},
	{ui.Cmd | ui.Shift, ui.KeyD},
	{ui.Cmd, ui.KeyB},
	{ui.Cmd, ui.KeyBackslash},
	{ui.Cmd, ui.KeyComma},
}

func workspaceShortcut(k ui.KeyShortcut) bool {
	for _, key := range workspaceKeys {
		if key.mods == k.Mods && key.key == k.Key {
			return true
		}
	}
	return k.Mods == ui.Ctrl|ui.Shift && k.Key == ui.KeyT ||
		k.Mods == ui.Cmd|ui.Shift && k.Key == ui.KeyEnter
}

// workspaceShortcuts are the keys of the workspace while the focus is outside
// a terminal; HandleAppShortcut takes the same keys from inside one.
func (a *App) workspaceShortcuts() {
	for _, key := range workspaceKeys {
		ui.Shortcut(key.mods, key.key, func() { a.HandleAppShortcut(key.mods, key.key) })
	}
	if ui.Cmd != ui.Ctrl {
		ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyT, func() { a.HandleAppShortcut(ui.Ctrl|ui.Shift, ui.KeyT) })
	}
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() {
		a.Layout.ToggleZoom(a.Layout.FocusedPaneID)
		a.layoutChanged()
	})
}
