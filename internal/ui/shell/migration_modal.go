package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BrowserAdapter decouples headless tests (`-tags=mygo_nowebview`) from live `mygo.WebView` instances.
type BrowserAdapter struct {
	// Render shows the page of key, following url, and reports false when there
	// is no page to show. RenderBackground keeps the pages that no pane shows
	// alive. Both functions they are given must follow App.Invalidate.
	Render           func(key string, url func() string) bool
	RenderBackground func(visibleKeys func() map[string]bool)
	Navigate         func(key, url string)
	Close            func(key string)
	CloseAll         func()
	// Live reports what the page of key shows; Command and Answer act on
	// it. Main thread.
	Live    func(key string) (browserpane.Live, bool)
	Command func(key string, cmd browserpane.Command)
	Answer  func(key string, ans browserpane.PromptAnswer)
	// SetHooks gives the pages the desktop's handlers.
	SetHooks func(BrowserHooks)
}

// BrowserHooks handle what a page opens outside itself. Main thread.
type BrowserHooks struct {
	// OpenPage opens url in a new page of the Browser tab showing the page
	// of key, reporting false when no desktop tab shows it.
	OpenPage func(key, url string) bool
	// OpenExternal opens an http(s) URL in the system browser.
	OpenExternal func(url string)
	// RouteNavigation takes over a link the page of key follows, reporting
	// true when it loads the link itself: a paired server's localhost,
	// which this computer reaches only through a forward.
	RouteNavigation func(key, url string) bool
}

// MigrationModalState manages multi-root selection, preview inspection, live Orca blocker prompts,
// and profile switching in the Gorca UI without exposing any secret values.
type MigrationModalState struct {
	Open                bool
	Required            bool
	Loading             bool
	Action              string
	ConfirmCutover      bool
	SelectedRoot        string
	PreviewError        string
	ActionError         string
	NeedsRuntimeRestart bool
	ActiveProfileID     string
	Profiles            []orcarpc.ProfileSummaryItem
	Preview             *orcarpc.MigrationPreviewResult
	DiscoveredRoots     []orcarpc.DiscoveredRootItem
	// Reason says why required setup is waiting (an orcarpc.MigrationReason value).
	Reason string
	// ImportNoticeShown keeps the "your Orca profile arrived" notice to once per app session.
	ImportNoticeShown  bool
	waitingForOrca     bool
	lastHandoffAttempt time.Time
	revision           uint64
}

func (a *App) SetBrowserAdapter(adapter BrowserAdapter) {
	a.BrowserManager = &adapter
	if adapter.SetHooks != nil {
		adapter.SetHooks(BrowserHooks{
			OpenPage: a.openBrowserPopup,
			OpenExternal: func(url string) {
				a.OpenExternalURL(a.displayBrowserURL(url))
			},
			RouteNavigation: a.routeBrowserNavigation,
		})
	}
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
	cl := a.client
	a.mu.Unlock()
	a.loadBrowserDocument(cl, key, st, false)
	return st
}

func (a *App) loadBrowserDocument(cl *orcarpc.Client, key string, st *browserpane.State, retry bool) {
	if cl == nil {
		return
	}
	docPath, request := st.BeginDocumentLoad(retry)
	if request == 0 {
		return
	}
	if retry {
		a.InvalidateViews()
	}
	go func() {
		res, err := cl.FilesRead(context.Background(), st.WorktreeID, docPath)
		var content string
		if err == nil {
			content = res.Content
		}
		a.mu.RLock()
		applied := a.Browsers[key] == st && st.CompleteDocumentLoad(request, content, err)
		a.mu.RUnlock()
		if applied {
			a.InvalidateViews()
		}
	}()
}

// createBrowserTabAsync opens initialURL in a new Browser tab of paneID, or of
// the focused pane when paneID is empty.
func (a *App) createBrowserTabAsync(paneID, worktreeID, initialURL string) {
	if worktreeID == "" {
		a.PostToast("Open or select a workspace first")
		return
	}
	finish := func(created *orcarpc.SessionTabItem) {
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
		pane := a.Layout.FindPane(paneID)
		if pane == nil && paneID == "" {
			if pane = a.Layout.FindPane(a.Layout.FocusedPaneID); pane == nil {
				if panes := a.Layout.AllWorkspacePanes(); len(panes) > 0 {
					pane = panes[0]
				}
			}
		}
		if pane != nil {
			pane.Tabs = append(pane.Tabs, tab)
			pane.ActiveTab = len(pane.Tabs) - 1
			a.Layout.FocusedPaneID = pane.PaneID
		}
		a.Layout.Unlock()
		a.ensureBrowserTabState(tab)
		a.persistLayoutAsync()
		a.InvalidateViews()
	}
	cl := a.Client()
	if cl == nil {
		finish(nil)
		return
	}
	go func() {
		created, _ := cl.SessionTabsCreateBrowser(context.Background(), worktreeID, initialURL, "Browser", "")
		a.postUI(func() { finish(created) })
	}()
}

func (a *App) refreshProfilesAndSettings(ctx context.Context, cl *orcarpc.Client) {
	a.mu.RLock()
	revision := a.Migration.revision
	a.mu.RUnlock()
	if plist, err := cl.ProfileList(ctx); err == nil && plist != nil {
		a.mu.Lock()
		m := a.Migration
		if a.client == cl && m.revision == revision {
			m.ActiveProfileID = plist.ActiveProfileID
			m.Profiles = plist.Profiles
			firstRequired := plist.MigrationRequired && !m.Required
			m.Required = plist.MigrationRequired
			if m.Required {
				m.Open = true
			}
			if firstRequired {
				m.ActionError = plist.MigrationError
				m.Reason = plist.MigrationReason
				// The default profile always moves pairings with it, as if Orca itself reopened.
				m.ConfirmCutover = defaultHandoffReason(m.Reason)
			}
			notice := ""
			if plist.ImportedFromOrca && !m.ImportNoticeShown {
				m.ImportNoticeShown = true
				notice = orcaImportNotice
			}
			a.mu.Unlock()
			if notice != "" {
				a.PostToast(notice)
			}
			a.InvalidateViews()
			if firstRequired {
				if waitingForOrca(m.Reason) {
					a.startOrcaHandoffWait()
				} else {
					a.loadMigrationPreview("")
				}
			}
		} else {
			a.mu.Unlock()
		}
	}
	// Theme and font size belong to this app, not to a runtime. Only once,
	// before this app saved its own, adopt what earlier versions stored in
	// this computer's runtime.
	if a.prefsLoaded.Load() || cl.Local == nil || !a.isActiveMachine("") {
		return
	}
	if settingsMap, err := cl.SettingsGet(ctx); err == nil && settingsMap != nil {
		rawMode, _ := settingsMap["theme"].(string)
		if rawMode == "" {
			rawMode, _ = settingsMap["themeMode"].(string)
		}
		rawFont, _ := settingsMap["fontSize"].(float64)
		a.postUI(func() {
			if a.Client() != cl || a.prefsLoaded.Load() {
				return
			}
			if mode, ok := parseThemeMode(rawMode); ok {
				a.setThemeMode(mode)
			}
			if fs := int(rawFont); fs >= 10 && fs <= 24 {
				a.setFontSize(fs)
			}
			a.saveAppPreferences()
		})
	}
}

// migrationNeedsOrcaClosed reports whether the chosen setup changes Orca itself. Copying the
// workspace only reads Orca, so Orca can stay open unless pairings are being moved.
func migrationNeedsOrcaClosed(m MigrationModalState) bool {
	return m.ConfirmCutover && m.Preview != nil && len(m.Preview.LiveBlockers) > 0
}

func (a *App) migrationRequired() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.Migration.Required
}

func (a *App) loadMigrationPreview(sourceRoot string) {
	a.mu.Lock()
	cl, m := a.client, a.Migration
	if cl == nil || !m.Open || m.Loading || m.Action != "" {
		a.mu.Unlock()
		return
	}
	m.Loading = true
	revision := m.revision
	m.PreviewError = ""
	if sourceRoot != m.SelectedRoot {
		m.SelectedRoot = sourceRoot
		m.Preview = nil
		m.ConfirmCutover = false
		m.ActionError = ""
	}
	a.mu.Unlock()
	a.InvalidateViews()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		roots, _ := cl.ProfileDiscoverRoots(ctx)
		prev, err := cl.ProfilePreviewImport(ctx, sourceRoot)

		a.mu.Lock()
		if a.client != cl || a.Migration != m || m.revision != revision {
			a.mu.Unlock()
			return
		}
		m.Loading = false
		if roots != nil {
			m.DiscoveredRoots = roots.Roots
		}
		m.Preview = prev
		if err != nil {
			m.PreviewError = err.Error()
		} else if prev != nil && prev.SourceRoot != "" {
			m.SelectedRoot = prev.SourceRoot
		}
		a.mu.Unlock()
		a.InvalidateViews()
	}()
}

func (a *App) runMigration(startFresh bool) {
	a.mu.Lock()
	cl, m := a.client, a.Migration
	if cl == nil || !m.Open || m.Action != "" || (startFresh && !m.Required) || (!startFresh && (m.Loading || !canImportPreview(m.Preview))) {
		a.mu.Unlock()
		return
	}
	src, confirmCutover := m.SelectedRoot, m.ConfirmCutover
	m.Action = "Importing…"
	if startFresh {
		m.Action = "Creating profile…"
	}
	m.NeedsRuntimeRestart = false
	m.ActionError = ""
	a.mu.Unlock()
	a.InvalidateViews()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var plist *orcarpc.ProfileListResult
		var err error
		if startFresh {
			plist, err = cl.ProfileStartFresh(ctx)
		} else {
			plist, err = cl.ProfileRunImportWithOptions(ctx, src, confirmCutover)
		}

		var rpcErr *orcarpc.RPCError
		hasRPCError := errors.As(err, &rpcErr)
		a.mu.Lock()
		if a.client != cl || a.Migration != m {
			a.mu.Unlock()
			return
		}
		m.Action = ""
		if err != nil {
			m.ActionError = err.Error()
			if hasRPCError {
				m.Reason = migrationReasonForRPC(rpcErr.Code, m.Reason)
			}
			if startFresh && hasRPCError && rpcErr.Code == "method_not_found" {
				m.NeedsRuntimeRestart = true
				m.ActionError = "GOrca is connected to an older runtime. Restart Orcad, then choose Start fresh again."
			}
			waiting := m.Required && waitingForOrca(m.Reason)
			a.mu.Unlock()
			a.InvalidateViews()
			if waiting {
				a.startOrcaHandoffWait()
			} else if hasRPCError && rpcErr.Code == "source_orca_busy" {
				a.loadMigrationPreview(src)
			}
			return
		}
		m.revision++
		m.ActiveProfileID = plist.ActiveProfileID
		m.Profiles = plist.Profiles
		m.Required = plist.MigrationRequired
		m.Reason = ""
		m.Open = m.Required
		m.Loading = false
		m.ConfirmCutover = false
		m.Preview = nil
		m.SelectedRoot = ""
		a.mu.Unlock()
		switch {
		case startFresh:
			a.PostToast("GOrca is ready. Your Orca profile was not changed.")
		case confirmCutover:
			a.PostToast(orcaImportNotice)
		default:
			a.PostToast("Imported Orca profile into GOrca")
		}
		a.RefreshInitialData(context.Background())
	}()
}

func canImportPreview(preview *orcarpc.MigrationPreviewResult) bool {
	if preview == nil || preview.SourceRoot == "" || len(preview.Profiles) == 0 {
		return false
	}
	for _, profile := range preview.Profiles {
		if profile.AuthorityKind == "invalid" {
			return false
		}
	}
	return true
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
		// Detach ALL warm & visible terminal streams and destroy WebViews from the outgoing profile so zero state leaks across profiles!
		if a.TermManager != nil {
			if a.TermManager.DetachAll != nil {
				a.TermManager.DetachAll()
			} else if a.TermManager.Detach != nil {
				for _, pane := range a.Layout.AllWorkspacePanes() {
					for _, tab := range pane.Tabs {
						if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
							a.TermManager.Detach(tab.TerminalHandle)
						}
					}
				}
			}
		}
		if a.BrowserManager != nil && a.BrowserManager.CloseAll != nil {
			a.BrowserManager.CloseAll()
		}

		a.mu.Lock()
		for id, cancel := range a.chatCancels {
			if cancel != nil {
				cancel()
			}
			delete(a.chatCancels, id)
		}
		if plist != nil {
			a.Migration.ActiveProfileID = plist.ActiveProfileID
			a.Migration.Profiles = plist.Profiles
		}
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
		a.docLoads = make(map[string]*editorDocLoad)
		a.Diffs = make(map[string]*gitpane.DiffReviewState)
		a.Comments = make(map[string][]gitpane.ReviewComment)
		a.wakingTabs = make(map[string]bool)
		a.pendingAutoFocus = nil
		a.autoProfileEpoch.Add(1)
		a.mu.Unlock()

		a.postUI(func() {
			if a.Automations != nil {
				a.Automations.ResetForProfileSwitch()
				a.syncRemoteAutoRunFlagUI()
			}
		})
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: ""})
		a.RefreshInitialData(context.Background())
		go a.refreshMachineAutomations(context.Background(), "")
	}()
}

// migrationShown is a copy of the setup's state, for the views.
func (a *App) migrationShown() MigrationModalState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return *a.Migration
}

type migrationMemo = *ui.Memo[MigrationModalState]

// migrationHeading titles required setup, by what it waits for.
func migrationHeading(m MigrationModalState) (heading, intro string) {
	switch {
	case waitingForOrca(m.Reason):
		return "Quit Orca to finish switching", ""
	case m.Reason == orcarpc.MigrationReasonChooseSource:
		return "Choose your Orca data", "GOrca found more than one Orca data folder. Pick the one to move into GOrca."
	}
	return "Set up GOrca", "GOrca could not bring your Orca profile over. Try again, or start with an empty profile; neither choice changes Orca."
}

// renderMigrationSetup is the whole window while setup is required.
func (a *App) renderMigrationSetup(p theme.Palette) {
	m := rx.DeriveDeep(a.migrationShown, &a.rev)
	heading := func() string { h, _ := migrationHeading(m.Get()); return h }
	intro := func() string { _, i := migrationHeading(m.Get()); return i }
	waiting := func() bool { return waitingForOrca(m.Get().Reason) }
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Background(p.BgChrome), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.Width(560), s.MaxWidth(s.Percent(100)), s.MaxHeight(s.Percent(100)), s.MinHeight(0), s.Background(p.BgElevated), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Radius(theme.RadiusLG), s.Overflow(s.Clip)).Role(ui.RoleDialog).Label(heading).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(5), s.NoShrink(true)).Children(func() {
				ui.Text(heading).Style(s.FontSize(theme.FontLG), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
				ui.Show(func() bool { return intro() != "" }, func() {
					ui.Text(intro).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
				})
			})
			theme.HDivider(p.BorderSubtle)
			ui.ScrollView().Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(12)).Children(func() {
					ui.Show(waiting, func() { a.renderOrcaHandoffWait(p, m) }, func() { a.renderMigrationDetails(p, m) })
				})
			})
			ui.Show(rx.Not(waiting), func() {
				theme.HDivider(p.BorderSubtle)
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 18), s.NoShrink(true)).Children(func() { a.renderMigrationActions(p, m) })
			})
		})
	})
}

// renderMigrationModal is the dialog that imports the Orca profile again.
func (a *App) renderMigrationModal(p theme.Palette) {
	m := rx.DeriveDeep(a.migrationShown, &a.rev)
	open := rx.Mirror(func() bool { v := m.Get(); return v.Open && !v.Required })
	uikit.Modal(open, p, uikit.ModalProps{
		Title:    "Import Orca Profile",
		Subtitle: "Copy your Orca projects, workspaces, and tabs into GOrca again. This replaces GOrca's current profile data. Orca can stay open.",
		Width:    560, NoFooter: true,
		OnClose: func() {
			a.mu.Lock()
			state := a.Migration
			busy := state.Open && !state.Required && state.Action != ""
			if !state.Required && !busy {
				state.Open = false
				state.ConfirmCutover = false
			}
			a.mu.Unlock()
			if busy {
				open.Set(true) // An import runs to its end in view.
			}
			a.touch()
		},
	}, func() {
		a.renderMigrationDetails(p, m)
		theme.HDivider(p.BorderSubtle)
		a.renderMigrationActions(p, m)
	})
}

func (m MigrationModalState) busy() bool { return m.Loading || m.Action != "" }

func (a *App) renderMigrationDetails(p theme.Palette, m migrationMemo) {
	busy := func() bool { return m.Get().busy() }
	ui.Show(func() bool { return len(m.Get().DiscoveredRoots) > 1 }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text("Source Orca data directory").Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextSecondary))
			ui.For(func() []orcarpc.DiscoveredRootItem { return m.Get().DiscoveredRoots }, func(rt orcarpc.DiscoveredRootItem) string { return rt.Path }, func(rt orcarpc.DiscoveredRootItem) {
				active := func() bool { return rt.Path == m.Get().SelectedRoot }
				hint, chosen := s.Background(p.FillTertiary), s.Of(s.Background(p.AccentSoft), s.BorderColor(p.Accent))
				ui.ButtonBase().Style(s.Width(s.Fill), s.Padding(8, 10, 8, 10), s.Radius(theme.RadiusMD), s.Cursor(s.CursorPointer), theme.ButtonTransition,
					s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Hover(hint), s.Focused(hint),
					s.When(active, chosen, s.Hover(chosen), s.Focused(chosen))).
					Label(rt.Path).Role(ui.RoleRadio).Checked(active).Disabled(busy).
					OnClick(func() {
						if !active() {
							a.loadMigrationPreview(rt.Path)
						}
					}).
					Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Icon(icons.Folder).Style(s.Width(14), s.Height(14), s.TextColor(p.TextSecondary), s.NoShrink(true))
							ui.Text(rt.Path).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
							uikit.Tag(rt.Source, p, uikit.TagProps{Tone: uikit.ToneNeutral})
						})
					})
			})
		})
	})

	ui.Show(func() bool { return m.Get().PreviewError != "" }, func() {
		uikit.Alert("Could not preview Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: func() string { return m.Get().PreviewError }})
	})
	ui.Show(func() bool { return m.Get().ActionError != "" }, func() {
		canRestart := rx.Derive(func() bool {
			return m.Get().NeedsRuntimeRestart && a.settings.CanRestartHelpers && a.settings.RunHelperAction != nil
		}, &a.rev, &a.settings.Rev)
		ui.DynamicOn(canRestart.Get, func(canRestart bool) {
			props := uikit.AlertProps{Tone: uikit.ToneDanger, Description: func() string { return m.Get().ActionError }}
			if canRestart {
				helpers := func() settings.HelperStatus { a.rev.Track(); a.settings.Rev.Track(); return a.settings.Helpers }
				props.Description = func() string {
					if failed := helpers().Error; failed != "" {
						return m.Get().ActionError + " " + failed
					}
					return m.Get().ActionError
				}
				props.Actions = func() {
					uikit.Button("Restart Orcad", p, uikit.ButtonProps{
						Size: theme.SizeSM, Loading: func() bool { return helpers().Busy }, Disabled: func() bool { return m.Get().Action != "" },
					}).OnClick(func() { a.settings.RunHelperAction("restart") })
				}
			}
			uikit.Alert("Could not complete setup", p, props)
		})
	})
	ui.Show(func() bool { v := m.Get(); return v.Preview == nil && v.Loading }, func() {
		ui.Text("Inspecting Orca profiles…").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
	})
	ui.Show(func() bool { return migrationNeedsOrcaClosed(m.Get()) }, func() {
		uikit.Alert("Quit Orca to move pairings", p, uikit.AlertProps{
			Tone: uikit.ToneWarning,
			Description: func() string {
				var lines []string
				if prev := m.Get().Preview; prev != nil {
					for _, b := range prev.LiveBlockers {
						lines = append(lines, fmt.Sprintf("%s (PID %d on %s)", b.Role, b.PID, b.Host))
					}
				}
				return "Orca is still running. Quit it (or click Quit Orca & import to close background processes), then import, or untick the pairing option to import now. Last check: " + strings.Join(lines, " · ")
			},
			Actions: func() {
				uikit.Button("Quit Orca & import", p, uikit.ButtonProps{
					Size: theme.SizeSM, Disabled: busy, Loading: func() bool { return m.Get().Action == "Quitting Orca…" },
				}).OnClick(func() { a.quitOrcaAndImport(true) })
			},
		})
	})
	// What Orca holds is shown anew for each check that finds it changed.
	preview := ui.NewMemoFunc(func() *orcarpc.MigrationPreviewResult { return m.Get().Preview }, func(x, y *orcarpc.MigrationPreviewResult) bool { return reflect.DeepEqual(x, y) })
	ui.DynamicOn(preview.Get, func(prev *orcarpc.MigrationPreviewResult) {
		if prev != nil {
			a.renderMigrationPreview(p, m, prev)
		}
	})
}

func (a *App) renderMigrationPreview(p theme.Palette, m migrationMemo, prev *orcarpc.MigrationPreviewResult) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, pp := range prev.Profiles {
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Gap(5)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(pp.Name).Style(s.FontSize(theme.FontBase), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.Grow(1))
					uikit.Tag(pp.AuthorityKind, p, uikit.TagProps{Tone: uikit.ToneAccent})
				})
				ui.Text(fmt.Sprintf("%d repos · %d worktrees · %d browser tabs", pp.RepoCount, pp.WorktreeCount, pp.BrowserTabCount)).
					Style(s.FontSize(theme.FontSM), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
				if pp.Error != "" {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.TextColor(p.Danger), s.NoShrink(true))
						ui.Text(pp.Error).Style(s.FontSize(theme.FontXS), s.TextColor(p.Danger))
					})
				}
			})
		}
	})

	if prev.PendingMoveIntents > 0 {
		ui.Text(fmt.Sprintf("Pending cross-profile project move intents to replay: %d", prev.PendingMoveIntents)).
			Style(s.FontSize(theme.FontSM), s.FontFeatures("tnum"), s.TextColor(p.Accent))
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
		ui.Text("Detected credentials (values hidden): "+strings.Join(credNotes, ", ")).
			Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
	}
	if prev.Credentials.HasHostIdentityKeypair || prev.Credentials.HasPairedDevices {
		ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle)).Children(func() {
			transfer := rx.Mirror(func() bool { return m.Get().ConfirmCutover })
			uikit.Checkbox(transfer, "Transfer Mobile & Remote Server pairings to GOrca", func() bool { return m.Get().busy() }, p, func(on bool) {
				a.mu.Lock()
				a.Migration.ConfirmCutover = on
				a.mu.Unlock()
				a.touch()
			})
			ui.Text("Optional. Paired phones and remote servers reconnect to GOrca without pairing again. Needs Orca and its terminals closed; a rollback backup is sealed first.").
				Style(s.Padding(0, 10, 6, 10), s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
		})
	}
}

func (a *App) renderMigrationActions(p theme.Palette, m migrationMemo) {
	doing := func(action string) func() bool { return func() bool { return m.Get().Action == action } }
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Show(func() bool { return m.Get().Required }, func() {
			uikit.Button(func() string {
				if action := m.Get().Action; action == "Creating profile…" {
					return action
				}
				return "Start fresh"
			}, p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Disabled: func() bool { return m.Get().Action != "" }, Loading: doing("Creating profile…"),
			}).OnClick(func() { a.runMigration(true) })
		})
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		uikit.Button("Refresh check", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost, Icon: icons.Refresh, Disabled: func() bool { return m.Get().busy() }, Loading: func() bool { return m.Get().Loading },
		}).OnClick(func() { a.loadMigrationPreview(m.Peek().SelectedRoot) })
		uikit.Button(func() string {
			switch v := m.Get(); {
			case v.Action == "Importing…":
				return v.Action
			case migrationNeedsOrcaClosed(v):
				return "Check & import"
			}
			return "Import profile"
		}, p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary, Loading: doing("Importing…"),
			Disabled: func() bool { v := m.Get(); return v.busy() || !canImportPreview(v.Preview) },
		}).OnClick(func() { a.runMigration(false) })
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
