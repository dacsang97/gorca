package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// BrowserAdapter decouples headless tests (`-tags=mygo_nowebview`) from live `mygo.WebView` instances.
type BrowserAdapter struct {
	Render   func(c *ui.Context, key, url string) bool
	Navigate func(key, url string)
	Close    func(key string)
	CloseAll func()
}

// MigrationModalState manages multi-root selection, preview inspection, live Orca blocker prompts,
// and profile switching in the Gorca UI without exposing any secret values.
type MigrationModalState struct {
	Open                  bool
	SwitcherOpen          bool
	Loading               bool
	ConfirmCutover        bool
	CutoverDefaultApplied bool
	SelectedRoot          string
	ErrorMsg              string
	ActiveProfileID       string
	Profiles              []orcarpc.ProfileSummaryItem
	Preview               *orcarpc.MigrationPreviewResult
	DiscoveredRoots       []orcarpc.DiscoveredRootItem
}

func (a *App) SetBrowserAdapter(adapter BrowserAdapter) {
	a.BrowserManager = &adapter
}

func browserStateKey(tab splittree.Tab) string {
	if tab.BrowserWorkspaceID != "" {
		return tab.BrowserWorkspaceID
	}
	if tab.RemoteTabID != "" {
		return tab.RemoteTabID
	}
	return tab.ID
}

func (a *App) ensureBrowserTabState(tab splittree.Tab) *browserpane.State {
	key := browserStateKey(tab)
	a.mu.Lock()
	st := a.Browsers[key]
	if st == nil {
		st = browserpane.NewFromTab(tab)
		a.Browsers[key] = st
	}
	needDocLoad := st.DocFilePath != "" && st.DocContent == "" && tab.WorktreeID != ""
	docPath := st.DocFilePath
	wtID := tab.WorktreeID
	a.mu.Unlock()

	if needDocLoad {
		go func() {
			cl := a.Client()
			if cl == nil {
				return
			}
			res, err := cl.FilesRead(context.Background(), wtID, docPath)
			a.mu.Lock()
			if err == nil && res != nil {
				st.DocContent = res.Content
			} else if err != nil {
				st.DocContent = "Could not load document: " + err.Error()
			}
			a.mu.Unlock()
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}()
	}
	return st
}

func (a *App) createBrowserTabAsync(paneID, worktreeID string) {
	if worktreeID == "" {
		a.PostToast("Open or select a workspace first")
		return
	}
	go func() {
		cl := a.Client()
		initialURL := "https://example.com"
		var created *orcarpc.SessionTabItem
		if cl != nil {
			created, _ = cl.SessionTabsCreateBrowser(context.Background(), worktreeID, initialURL, "Browser", "")
		}
		remoteID := ""
		wsID := ""
		pageID := ""
		if created != nil {
			remoteID = created.ID
			wsID = created.BrowserWorkspaceID
			pageID = created.ActivePageID
		}
		tab := splittree.Tab{
			ID:                 "browser-" + firstNonEmptyString(remoteID, wsID, initialURL),
			RemoteTabID:        remoteID,
			Kind:               splittree.TabBrowser,
			Title:              "Browser",
			WorktreeID:         worktreeID,
			URL:                initialURL,
			BrowserWorkspaceID: wsID,
			ActivePageID:       pageID,
		}
		a.Layout.Lock()
		if pane := a.Layout.FindPane(paneID); pane != nil {
			pane.Tabs = append(pane.Tabs, tab)
			pane.ActiveTab = len(pane.Tabs) - 1
		}
		a.Layout.Unlock()
		a.ensureBrowserTabState(tab)
		a.persistLayoutAsync()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) refreshProfilesAndSettings(ctx context.Context, cl *orcarpc.Client) {
	if plist, err := cl.ProfileList(ctx); err == nil && plist != nil {
		a.mu.Lock()
		a.Migration.ActiveProfileID = plist.ActiveProfileID
		a.Migration.Profiles = plist.Profiles
		if plist.MigrationRequired {
			a.Migration.Open = true
			a.Migration.ErrorMsg = plist.MigrationError
		}
		a.mu.Unlock()
		if plist.MigrationRequired {
			go a.loadMigrationPreview("")
		}
	}
	if settingsMap, err := cl.SettingsGet(ctx); err == nil && settingsMap != nil {
		if rawMode, ok := settingsMap["theme"].(string); ok {
			a.applyPersistedThemeMode(rawMode)
		} else if rawMode2, ok2 := settingsMap["themeMode"].(string); ok2 {
			a.applyPersistedThemeMode(rawMode2)
		}
	}
	if rems, err := cl.RemotesList(ctx); err == nil {
		a.mu.Lock()
		a.Settings.SavedRemotes = rems
		a.mu.Unlock()
	}
}

func (a *App) applyPersistedThemeMode(raw string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "light":
		a.ThemeMode = theme.ModeLight
		if mygo.App.IsReady() {
			mygo.Theme.SetSource(mygo.ThemeLight)
		}
	case "system":
		a.ThemeMode = theme.ModeSystem
		if mygo.App.IsReady() {
			mygo.Theme.SetSource(mygo.ThemeSystem)
		}
	case "dark":
		a.ThemeMode = theme.ModeDark
		if mygo.App.IsReady() {
			mygo.Theme.SetSource(mygo.ThemeDark)
		}
	}
}

func (a *App) persistThemeSettingAsync(mode theme.Mode) {
	val := "dark"
	switch mode {
	case theme.ModeLight:
		val = "light"
	case theme.ModeSystem:
		val = "system"
	}
	go func() {
		if cl := a.Client(); cl != nil {
			_ = cl.SettingsUpdate(context.Background(), map[string]any{"theme": val, "themeMode": val})
		}
	}()
}

func (a *App) loadMigrationPreview(sourceRoot string) {
	cl := a.Client()
	if cl == nil {
		return
	}
	a.mu.Lock()
	a.Migration.Loading = true
	a.mu.Unlock()
	if a.Invalidate != nil {
		a.Invalidate()
	}

	rootsRes, _ := cl.ProfileDiscoverRoots(context.Background())
	prev, err := cl.ProfilePreviewImport(context.Background(), sourceRoot)

	a.mu.Lock()
	a.Migration.Loading = false
	if rootsRes != nil {
		a.Migration.DiscoveredRoots = rootsRes.Roots
	}
	if err != nil {
		a.Migration.ErrorMsg = err.Error()
	} else if prev != nil {
		a.Migration.Preview = prev
		if prev.SourceRoot != "" {
			a.Migration.SelectedRoot = prev.SourceRoot
		}
		if !a.Migration.CutoverDefaultApplied && (prev.Credentials.HasHostIdentityKeypair || prev.Credentials.HasPairedDevices) {
			a.Migration.ConfirmCutover = true
			a.Migration.CutoverDefaultApplied = true
		}
		a.Migration.ErrorMsg = ""
	}
	a.mu.Unlock()
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) triggerRunProfileImport() {
	cl := a.Client()
	if cl == nil {
		return
	}
	a.mu.Lock()
	src := a.Migration.SelectedRoot
	confirmCutover := a.Migration.ConfirmCutover
	a.Migration.Loading = true
	a.Migration.ErrorMsg = ""
	a.mu.Unlock()
	if a.Invalidate != nil {
		a.Invalidate()
	}

	go func() {
		plist, err := cl.ProfileRunImportWithOptions(context.Background(), src, confirmCutover)
		a.mu.Lock()
		a.Migration.Loading = false
		if err != nil {
			a.Migration.ErrorMsg = err.Error()
			a.mu.Unlock()
			go a.loadMigrationPreview(src)
			return
		}
		if plist != nil {
			a.Migration.ActiveProfileID = plist.ActiveProfileID
			a.Migration.Profiles = plist.Profiles
		}
		a.Migration.Open = false
		a.mu.Unlock()
		a.PostToast("Imported Orca profile into Gorca")
		a.RefreshInitialData(context.Background())
	}()
}

func profileScopedLayoutPath(basePath, profileID string) string {
	if basePath == "" || profileID == "" || profileID == "local-default" {
		return basePath
	}
	dir := filepath.Dir(basePath)
	return filepath.Join(dir, "gorca-layout-"+profileID+".json")
}

func (a *App) switchActiveProfileAsync(profileID string) {
	cl := a.Client()
	if cl == nil || profileID == "" {
		return
	}
	go func() {
		// Save outgoing profile layout first if configured.
		if a.LayoutPath != "" {
			_ = a.Layout.SaveAtomic(a.LayoutPath)
		}
		plist, err := cl.ProfileSetActive(context.Background(), profileID)
		if err != nil {
			a.PostToast("Could not switch profile: " + err.Error())
			return
		}
		// Detach live terminal streams and destroy WebViews from the outgoing profile so zero state leaks across profiles!
		if a.TermManager != nil && a.TermManager.Detach != nil {
			for _, pane := range a.Layout.AllWorkspacePanes() {
				for _, tab := range pane.Tabs {
					if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
						a.TermManager.Detach(tab.TerminalHandle)
					}
				}
			}
		}
		if a.BrowserManager != nil && a.BrowserManager.CloseAll != nil {
			a.BrowserManager.CloseAll()
		}

		a.mu.Lock()
		if plist != nil {
			a.Migration.ActiveProfileID = plist.ActiveProfileID
			a.Migration.Profiles = plist.Profiles
		}
		a.Migration.SwitcherOpen = false
		if a.BaseLayoutPath != "" {
			a.LayoutPath = profileScopedLayoutPath(a.BaseLayoutPath, profileID)
		}
		nextLayout, lErr := splittree.LoadLayout(a.LayoutPath)
		if lErr != nil || nextLayout == nil {
			nextLayout = splittree.NewDefaultLayout()
		}
		a.Layout = nextLayout
		a.Browsers = make(map[string]*browserpane.State)
		a.Chats = make(map[string]*chatpane.SessionState)
		a.Docs = make(map[string]*editorpane.DocState)
		a.Diffs = make(map[string]*gitpane.DiffReviewState)
		a.Comments = make(map[string][]gitpane.ReviewComment)
		a.wakingTabs = make(map[string]bool)
		a.mu.Unlock()

		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: ""})
		a.RefreshInitialData(context.Background())
	}()
}

func (a *App) renderMigrationAndProfileModals(c *ui.Context, p theme.Palette) {
	a.mu.RLock()
	migOpen := a.Migration.Open
	swOpen := a.Migration.SwitcherOpen
	loading := a.Migration.Loading
	errMsg := a.Migration.ErrorMsg
	selectedRoot := a.Migration.SelectedRoot
	prev := a.Migration.Preview
	roots := append([]orcarpc.DiscoveredRootItem(nil), a.Migration.DiscoveredRoots...)
	profiles := append([]orcarpc.ProfileSummaryItem(nil), a.Migration.Profiles...)
	activeProfID := a.Migration.ActiveProfileID
	a.mu.RUnlock()

	if swOpen {
		ui.Modal(c, &a.Migration.SwitcherOpen, func() {
			ui.Column(c).Width(420).Padding(18).Gap(10).Background(p.BgSurface).Border(1, p.BorderStrong).Radius(10).Children(func() {
				ui.Text(c, "Switch Gorca Profile").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
				for _, prof := range profiles {
					pr := prof
					row := ui.ButtonBase(c).FillWidth().PaddingX(12).PaddingY(9).Radius(7)
					if pr.ID == activeProfID {
						row.Background(p.BgActive)
					} else if row.Hovered() {
						row.Background(p.BgHover)
					}
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							ui.Text(c, pr.Name).FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
							ui.Text(c, "("+pr.ID+")").FontSize(11.5).TextColor(p.TextMuted)
							ui.Box(c).FillWidth()
							if pr.ID == activeProfID {
								ui.Text(c, "Active").FontSize(11).FontWeight(600).TextColor(p.Accent)
							}
						})
					})
					if row.Clicked() && pr.ID != activeProfID {
						a.switchActiveProfileAsync(pr.ID)
					}
				}
				theme.HDivider(c, p.BorderSubtle)
				if ui.Button(c, "Re-import from Orca…").Clicked() {
					a.mu.Lock()
					a.Migration.SwitcherOpen = false
					a.Migration.Open = true
					a.mu.Unlock()
					go a.loadMigrationPreview("")
				}
			})
		})
	}

	if !migOpen {
		return
	}

	ui.Modal(c, &a.Migration.Open, func() {
		ui.Column(c).Width(520).Padding(18).Gap(10).Background(p.BgSurface).Border(1, p.BorderStrong).Radius(10).Children(func() {
			ui.Text(c, "Import Installed Orca Profile").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
			if len(roots) > 1 {
				ui.Text(c, "Multiple Orca data directories found — select source root:").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
				for _, rt := range roots {
					rItem := rt
					btn := ui.ButtonBase(c).FillWidth().PaddingX(10).PaddingY(7).Radius(6)
					if rItem.Path == selectedRoot {
						btn.Background(p.BgActive)
					} else if btn.Hovered() {
						btn.Background(p.BgHover)
					}
					btn.Children(func() {
						ui.Text(c, fmt.Sprintf("%s (%s)", rItem.Path, rItem.Source)).FontSize(11.5).TextColor(p.TextPrimary)
					})
					if btn.Clicked() {
						a.mu.Lock()
						a.Migration.SelectedRoot = rItem.Path
						a.mu.Unlock()
						go a.loadMigrationPreview(rItem.Path)
					}
				}
			}

			if errMsg != "" {
				ui.Box(c).FillWidth().Padding(10).Radius(6).Background(p.DangerSoft).Children(func() {
					ui.Text(c, errMsg).FontSize(11.5).TextColor(p.Danger)
				})
			}

			if prev != nil {
				if len(prev.LiveBlockers) > 0 {
					ui.Box(c).FillWidth().Padding(10).Radius(6).Background(p.DangerSoft).Children(func() {
						ui.Column(c).Gap(4).Children(func() {
							ui.Text(c, "Quit Orca before importing for a consistent snapshot:").FontSize(12).FontWeight(600).TextColor(p.Danger)
							for _, b := range prev.LiveBlockers {
								ui.Text(c, fmt.Sprintf("• %s (PID %d on %s)", b.Role, b.PID, b.Host)).FontSize(11.5).TextColor(p.TextPrimary)
							}
						})
					})
				}

				hasInvalidProfile := false
				for _, pp := range prev.Profiles {
					if pp.AuthorityKind == "invalid" {
						hasInvalidProfile = true
					}
					ui.Column(c).FillWidth().PaddingX(10).PaddingY(6).Radius(6).Background(p.BgSurface).Gap(3).Children(func() {
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							ui.Text(c, pp.Name).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary)
							ui.Text(c, fmt.Sprintf("[%s · %d repos · %d worktrees · %d browser tabs]", pp.AuthorityKind, pp.RepoCount, pp.WorktreeCount, pp.BrowserTabCount)).
								FontSize(11.5).TextColor(p.TextSecondary)
						})
						if pp.Error != "" {
							ui.Text(c, "⚠ "+pp.Error).FontSize(11).TextColor(p.Danger)
						}
					})
				}
				if prev.PendingMoveIntents > 0 {
					ui.Text(c, fmt.Sprintf("Pending cross-profile project move intents to replay: %d", prev.PendingMoveIntents)).
						FontSize(11.5).TextColor(p.Accent)
				}
				var credNotes []string
				if prev.Credentials.HasOutgoingEnvironments {
					credNotes = append(credNotes, "saved remote servers")
				}
				if prev.Credentials.HasHostIdentityKeypair {
					credNotes = append(credNotes, "host E2EE identity")
				}
				if prev.Credentials.HasPairedDevices {
					credNotes = append(credNotes, "paired devices")
				}
				if prev.Credentials.HasAccountSession {
					credNotes = append(credNotes, "cloud account session")
				}
				if len(credNotes) > 0 {
					ui.Text(c, "Detected credentials (values hidden): "+strings.Join(credNotes, ", ")).
						FontSize(11).TextColor(p.TextMuted)
				}
				if prev.Credentials.HasHostIdentityKeypair || prev.Credentials.HasPairedDevices {
					cutoverLabel := "☐ Hand off paired Mobile & Remote Server continuity to Gorca (seals rollback backup)"
					if a.Migration.ConfirmCutover {
						cutoverLabel = "☑ Hand off paired Mobile & Remote Server continuity to Gorca (seals rollback backup)"
					}
					if ui.Button(c, cutoverLabel).Clicked() && !loading {
						a.mu.Lock()
						a.Migration.ConfirmCutover = !a.Migration.ConfirmCutover
						a.mu.Unlock()
					}
				}

				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if ui.Button(c, "Refresh Check").Clicked() && !loading {
						go a.loadMigrationPreview(selectedRoot)
					}
					ui.Box(c).FillWidth()
					canImport := !loading && prev != nil && len(prev.LiveBlockers) == 0 && prev.SourceRoot != "" && len(prev.Profiles) > 0 && !hasInvalidProfile
					if canImport && ui.PrimaryButton(c, "Import Profile").Clicked() {
						a.triggerRunProfileImport()
					}
				})
			} else {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if ui.Button(c, "Refresh Check").Clicked() && !loading {
						go a.loadMigrationPreview(selectedRoot)
					}
				})
			}
		})
	})
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
