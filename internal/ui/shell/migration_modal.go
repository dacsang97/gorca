package shell

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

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

// BrowserAdapter decouples headless tests (`-tags=mygo_nowebview`) from live `mygo.WebView` instances.
type BrowserAdapter struct {
	Render           func(c *ui.Context, key, url string) bool
	RenderBackground func(c *ui.Context, visibleKeys map[string]bool)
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
	if retry && a.Invalidate != nil {
		a.Invalidate()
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
		if applied && a.Invalidate != nil {
			a.Invalidate()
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
		if a.Invalidate != nil {
			a.Invalidate()
		}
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

func (a *App) renderMigrationModal(c *ui.Context, p theme.Palette) {
	a.mu.RLock()
	m := *a.Migration
	a.mu.RUnlock()
	if !m.Open {
		return
	}

	title := "Import Orca Profile"
	subtitle := "Copy your Orca projects, workspaces, and tabs into GOrca again. This replaces GOrca's current profile data. Orca can stay open."
	details := func() { a.renderMigrationDetails(c, p, m) }
	actions := func() { a.renderMigrationActions(c, p, m) }
	if m.Required {
		heading := "Set up GOrca"
		intro := "GOrca could not bring your Orca profile over. Try again, or start with an empty profile; neither choice changes Orca."
		switch {
		case waitingForOrca(m.Reason):
			heading, intro = "Quit Orca to finish switching", ""
			details = func() { a.renderOrcaHandoffWait(c, p, m) }
			actions = nil
		case m.Reason == orcarpc.MigrationReasonChooseSource:
			heading = "Choose your Orca data"
			intro = "GOrca found more than one Orca data folder. Pick the one to move into GOrca."
		}
		ui.Column(c).Fill().Padding(20).Background(p.BgChrome).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Column(c).Width(560).MaxWidthPercent(100).MaxHeightPercent(100).MinHeight(0).
				Role(ui.RoleDialog).Label(heading).Background(p.BgElevated).Border(1, p.BorderSubtle).Radius(theme.RadiusLG).Clip().Children(func() {
				ui.Column(c).FillWidth().Padding(16, 18).Gap(5).Shrink(0).Children(func() {
					ui.Text(c, heading).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					if intro != "" {
						ui.Text(c, intro).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
					}
				})
				theme.HDivider(c, p.BorderSubtle)
				ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Padding(16, 18).Gap(12).Children(details)
				})
				if actions != nil {
					theme.HDivider(c, p.BorderSubtle)
					ui.Column(c).FillWidth().Padding(12, 18).Shrink(0).Children(actions)
				}
			})
		})
		return
	}

	open := m.Open
	uikit.Modal(c, &open, p, uikit.ModalProps{Title: title, Subtitle: subtitle, Width: 560, NoFooter: true}, func() {
		details()
		theme.HDivider(c, p.BorderSubtle)
		actions()
	})
	if !open && m.Action == "" {
		a.mu.Lock()
		if !a.Migration.Required {
			a.Migration.Open = false
			a.Migration.ConfirmCutover = false
		}
		a.mu.Unlock()
	}
}

func (a *App) renderMigrationDetails(c *ui.Context, p theme.Palette, m MigrationModalState) {
	busy := m.Loading || m.Action != ""
	prev := m.Preview
	if len(m.DiscoveredRoots) > 1 {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			ui.Text(c, "Source Orca data directory").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
			for _, rt := range m.DiscoveredRoots {
				active := rt.Path == m.SelectedRoot
				btn := ui.ButtonBase(c.Key(rt.Path)).FillWidth().PaddingX(10).PaddingY(8).Radius(theme.RadiusMD).
					Label(rt.Path).Role(ui.RoleRadio).Checked(active).Disabled(busy).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
				switch {
				case active:
					btn.Background(p.AccentSoft).Border(1, p.Accent)
				case btn.Hovered() || btn.Focused():
					btn.Background(p.FillTertiary).Border(1, p.BorderSubtle)
				default:
					btn.Background(p.BgSurface).Border(1, p.BorderSubtle)
				}
				btn.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Folder).Size(14, 14).TextColor(p.TextSecondary).Shrink(0)
						ui.Text(c, rt.Path).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						uikit.Tag(c, rt.Source, p, uikit.TagProps{Tone: uikit.ToneNeutral})
					})
				})
				if btn.Clicked() && !active {
					a.loadMigrationPreview(rt.Path)
				}
			}
		})
	}

	if m.PreviewError != "" {
		uikit.Alert(c, "Could not preview Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: m.PreviewError})
	}
	if m.ActionError != "" {
		props := uikit.AlertProps{Tone: uikit.ToneDanger, Description: m.ActionError}
		if m.NeedsRuntimeRestart && a.settings.CanRestartHelpers && a.settings.RunHelperAction != nil {
			if a.settings.Helpers.Error != "" {
				props.Description += " " + a.settings.Helpers.Error
			}
			props.Actions = func() {
				if uikit.Button(c, "Restart Orcad", p, uikit.ButtonProps{
					Size: theme.SizeSM, Loading: a.settings.Helpers.Busy, Disabled: m.Action != "",
				}).Clicked() {
					a.settings.RunHelperAction("restart")
				}
			}
		}
		uikit.Alert(c, "Could not complete setup", p, props)
	}
	if prev == nil {
		if m.Loading {
			ui.Text(c, "Inspecting Orca profiles…").FontSize(theme.FontSM).TextColor(p.TextSecondary)
		}
		return
	}
	if migrationNeedsOrcaClosed(m) {
		lines := make([]string, 0, len(prev.LiveBlockers))
		for _, b := range prev.LiveBlockers {
			lines = append(lines, fmt.Sprintf("%s (PID %d on %s)", b.Role, b.PID, b.Host))
		}
		uikit.Alert(c, "Quit Orca to move pairings", p, uikit.AlertProps{
			Tone:        uikit.ToneWarning,
			Description: "Orca is still running. Quit it (or click Quit Orca & import to close background processes), then import, or untick the pairing option to import now. Last check: " + strings.Join(lines, " · "),
			Actions: func() {
				if uikit.Button(c, "Quit Orca & import", p, uikit.ButtonProps{
					Size: theme.SizeSM, Disabled: busy, Loading: m.Action == "Quitting Orca…",
				}).Clicked() {
					a.quitOrcaAndImport(true)
				}
			},
		})
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		for _, pp := range prev.Profiles {
			ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(5).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, pp.Name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1)
					uikit.Tag(c, pp.AuthorityKind, p, uikit.TagProps{Tone: uikit.ToneAccent})
				})
				ui.Text(c, fmt.Sprintf("%d repos · %d worktrees · %d browser tabs", pp.RepoCount, pp.WorktreeCount, pp.BrowserTabCount)).
					FontSize(theme.FontSM).FontFeatures("tnum").TextColor(p.TextSecondary)
				if pp.Error != "" {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.TriangleAlert).Size(12, 12).TextColor(p.Danger).Shrink(0)
						ui.Text(c, pp.Error).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
					})
				}
			})
		}
	})

	if prev.PendingMoveIntents > 0 {
		ui.Text(c, fmt.Sprintf("Pending cross-profile project move intents to replay: %d", prev.PendingMoveIntents)).
			FontSize(theme.FontSM).FontFeatures("tnum").TextColor(p.Accent)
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
			FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
	}
	if prev.Credentials.HasHostIdentityKeypair || prev.Credentials.HasPairedDevices {
		ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(theme.RadiusMD).
			Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
			chk := m.ConfirmCutover
			if uikit.Checkbox(c, &chk, "Transfer Mobile & Remote Server pairings to GOrca", busy, p) {
				a.mu.Lock()
				a.Migration.ConfirmCutover = chk
				a.mu.Unlock()
			}
			ui.Text(c, "Optional. Paired phones and remote servers reconnect to GOrca without pairing again. Needs Orca and its terminals closed; a rollback backup is sealed first.").
				Padding(0, 10, 6, 10).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		})
	}
}

func (a *App) renderMigrationActions(c *ui.Context, p theme.Palette, m MigrationModalState) {
	busy := m.Loading || m.Action != ""
	label := "Import profile"
	if migrationNeedsOrcaClosed(m) {
		label = "Check & import"
	}
	if m.Action == "Importing…" {
		label = m.Action
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if m.Required {
			text := "Start fresh"
			if m.Action == "Creating profile…" {
				text = m.Action
			}
			if uikit.Button(c, text, p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Disabled: m.Action != "", Loading: m.Action == "Creating profile…",
			}).Clicked() {
				a.runMigration(true)
			}
		}
		ui.Box(c).Grow(1).MinWidth(0)
		if uikit.Button(c, "Refresh check", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost, Icon: icons.Refresh, Disabled: busy, Loading: m.Loading,
		}).Clicked() {
			a.loadMigrationPreview(m.SelectedRoot)
		}
		if uikit.Button(c, label, p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary, Disabled: busy || !canImportPreview(m.Preview), Loading: m.Action == "Importing…",
		}).Clicked() {
			a.runMigration(false)
		}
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
