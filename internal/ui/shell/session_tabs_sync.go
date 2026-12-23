package shell

import (
	"context"
	"encoding/json"
	"maps"
	"path"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

type sessionTabTitleEntry struct {
	worktree  string
	custom    string
	generated string
	title     string
}

func (a *App) currentSessionTabTitles() map[string]sessionTabTitleEntry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.sessionTabTitles) == 0 {
		return nil
	}
	return maps.Clone(a.sessionTabTitles)
}

// Convert every host row once, including terminal leaves hidden by the active split.
func convertSessionTabs(wtID string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo, localTitles map[string]string) (map[string]splittree.Tab, map[string]sessionTabTitleEntry, map[string]bool) {
	if len(snap.Tabs) == 0 {
		return nil, nil, nil
	}
	byLeafID := make(map[string]orcarpc.TerminalInfo, len(terms))
	byPtyID := make(map[string]orcarpc.TerminalInfo, len(terms))
	byTabID := make(map[string]orcarpc.TerminalInfo, len(terms))
	for _, t := range terms {
		if t.LeafID != "" {
			byLeafID[t.LeafID] = t
		}
		if t.PtyID != "" {
			byPtyID[t.PtyID] = t
		}
		if t.Handle != "" {
			if _, ok := byPtyID[t.Handle]; !ok {
				byPtyID[t.Handle] = t
			}
		}
		if t.TabID != "" {
			byTabID[t.TabID] = t
		}
	}
	converted := make(map[string]splittree.Tab, len(snap.Tabs))
	entries := make(map[string]sessionTabTitleEntry, len(snap.Tabs))
	liveAgents := make(map[string]bool)
	for _, st := range snap.Tabs {
		ct, liveAgent := convertSessionTabState(wtID, st, byLeafID, byPtyID, byTabID, localTitles)
		converted[st.ID] = ct
		if liveAgent {
			liveAgents[ct.ID] = true
		}
		if ct.TerminalHandle == "" {
			continue
		}
		entries[ct.TerminalHandle] = sessionTabTitleEntry{
			worktree:  wtID,
			custom:    ct.CustomTitle,
			generated: ct.GeneratedTitle,
			title:     ct.Title,
		}
	}
	return converted, entries, liveAgents
}

func (a *App) recordWorktreeSessionTabTitles(wtID string, entries map[string]sessionTabTitleEntry) {
	a.mu.Lock()
	if a.sessionTabTitles == nil {
		a.sessionTabTitles = make(map[string]sessionTabTitleEntry)
	}
	for k, existing := range a.sessionTabTitles {
		if workspace.WorktreeIDsEqual(existing.worktree, wtID) {
			delete(a.sessionTabTitles, k)
		}
	}
	maps.Copy(a.sessionTabTitles, entries)
	a.mu.Unlock()
}

func (a *App) setLocalHookTitles(titles map[string]string) {
	a.applyLocalHookTitles(titles, false)
}

func (a *App) applyLocalHookTitles(titles map[string]string, clearMissing bool) {
	copied := make(map[string]string, len(titles))
	for k, v := range titles {
		if k != "" && v != "" {
			copied[k] = theme.NormalizeTerminalTitle(theme.CleanDisplayText(v))
		}
	}
	a.mu.Lock()
	a.localHookTitles = copied
	oscTitles := maps.Clone(a.terminalOSCTitles)
	a.mu.Unlock()
	if a.Layout == nil || (len(copied) == 0 && !clearMissing) {
		return
	}
	changed := false
	a.Layout.Lock()
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for i := range pane.Tabs {
			tab := &pane.Tabs[i]
			if tab.Kind != splittree.TabTerminal || tab.TerminalHandle == "" || tab.CustomTitle != "" {
				continue
			}
			localTitle := copied[tab.TerminalHandle]
			if localTitle == "" {
				if clearMissing && tab.GeneratedTitle != "" {
					tab.GeneratedTitle = ""
					if osc := oscTitles[tab.TerminalHandle]; osc != "" {
						tab.Title = osc
					} else {
						tab.Title = "Terminal"
					}
					changed = true
				}
				continue
			}
			if localTitle == tab.GeneratedTitle {
				continue
			}
			tab.GeneratedTitle = localTitle
			tab.Title = localTitle
			changed = true
		}
	}
	a.Layout.Unlock()
	if changed {
		a.InvalidateViews()
	}
}

// refreshLocalHookProjection pulls the owner-local hook titles and last assistant texts.
func (a *App) refreshLocalHookProjection(ctx context.Context, cl *orcarpc.Client) {
	if proj, err := cl.LocalAgentHookProjection(ctx); err == nil && proj != nil && a.Client() == cl {
		a.mu.RLock()
		hooksEnabled := a.settings.AgentHooks == nil || a.settings.AgentHooks.Enabled
		a.mu.RUnlock()
		a.applyLocalHookTitles(proj.Titles, hooksEnabled)
		a.setLocalHookMessages(proj.LastAssistantMessages)
	}
}

// setLocalHookMessages stores the owner-local last assistant text per terminal handle.
func (a *App) setLocalHookMessages(messages map[string]string) {
	copied := make(map[string]string, len(messages))
	for k, v := range messages {
		if k != "" && strings.TrimSpace(v) != "" {
			copied[k] = theme.CleanDisplayText(v)
		}
	}
	a.mu.Lock()
	a.localHookMessages = copied
	a.mu.Unlock()
}

func (a *App) currentLocalHookMessage(handle string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.localHookMessages[handle]
}

func (a *App) currentLocalHookTitles() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.localHookTitles
}

// syncAllWorktreeSessionTabs pulls authoritative session.tabs.listAll from orcad
// (or Orca Desktop) and populates every Space's tabs & split pane tree.
func (a *App) syncAllWorktreeSessionTabs(ctx context.Context, cl *orcarpc.Client) {
	snaps, err := cl.SessionTabsListAll(ctx)
	if ctx.Err() != nil || a.Client() != cl {
		return
	}
	if err != nil {
		// Older paired hosts may only support the per-space inventory. Agent
		// switches otherwise rely on this pass for the other tabs in the space.
		if wt := a.Store.Snapshot().ActiveWorktreeID; wt != "" {
			a.syncWorktreeSessionTabs(ctx, cl, wt)
		}
		return
	}
	hasTabs := false
	for i := range snaps {
		if !snaps[i].Removed && len(snaps[i].Tabs) > 0 {
			hasTabs = true
			break
		}
	}
	var allTerms []orcarpc.TerminalInfo
	if hasTabs {
		a.refreshLocalHookProjection(ctx, cl)
		allTerms, _ = cl.TerminalList(ctx, "")
	}
	for i := range snaps {
		if a.Client() != cl {
			return
		}
		snap := &snaps[i]
		wtID := strings.TrimPrefix(snap.Worktree, "id:")
		if wtID == "" {
			continue
		}
		var terms []orcarpc.TerminalInfo
		for _, t := range allTerms {
			if t.WorktreeID != "" && workspace.WorktreeIDsEqual(t.WorktreeID, wtID) {
				terms = append(terms, t)
			}
		}
		if (snap.TabGroupLayout == nil || snap.TabGroupLayout.Type != "split") && a.publishLocalSessionLayout(ctx, cl, wtID, snap, terms) {
			if updated, err := cl.SessionTabsList(ctx, wtID); err == nil && updated != nil {
				snap = updated
			}
		}
		if a.Client() != cl {
			return
		}
		a.applySessionTabsSnapshot(wtID, snap, terms)
	}
}

// SyncWorktreeSessionTabs syncs a single Space's tabs & split panes from orcad's session.tabs.list
// and owner-local gorca.agentHooks.localTitles.
func (a *App) SyncWorktreeSessionTabs(ctx context.Context, cl *orcarpc.Client, wtID string) bool {
	if cl != nil {
		a.mu.Lock()
		if a.client == nil {
			a.client = cl
		}
		a.mu.Unlock()
	}
	return a.syncWorktreeSessionTabs(ctx, cl, wtID)
}

// syncWorktreeSessionTabs syncs a single Space's tabs & split panes from orcad's session.tabs.list.
// Returns true whenever session.tabs.list succeeded (including an authoritative empty 0-tab workspace).
func (a *App) syncWorktreeSessionTabs(ctx context.Context, cl *orcarpc.Client, wtID string) bool {
	if cl == nil || wtID == "" {
		return false
	}
	snap, err := cl.SessionTabsList(ctx, wtID)
	if err != nil || snap == nil || a.Client() != cl {
		return false
	}
	if !snap.Removed && len(snap.Tabs) > 0 {
		a.refreshLocalHookProjection(ctx, cl)
	}
	terms, _ := cl.TerminalList(ctx, wtID)
	if ctx.Err() != nil || a.Client() != cl {
		return false
	}
	a.applySessionTabsSnapshot(wtID, snap, terms)
	return true
}

func collectNodeTabs(n *splittree.Node, out *[]splittree.Tab) {
	if n == nil {
		return
	}
	if n.IsSplit {
		collectNodeTabs(n.First, out)
		collectNodeTabs(n.Second, out)
		return
	}
	*out = append(*out, n.Tabs...)
}

// hostTabSnapshot is a workspace's last host publication, kept so a click can
// lay out the picked tab without waiting for the host's next one.
type hostTabSnapshot struct {
	snap  *orcarpc.SessionTabsSnapshot
	terms []orcarpc.TerminalInfo
}

// sessionTabsStoreKeyLocked names the layout entry of wtID. a.Layout must be locked.
func (a *App) sessionTabsStoreKeyLocked(wtID string) string {
	if a.Layout.Workspaces == nil {
		a.Layout.Workspaces = make(map[string]*splittree.WorkspaceLayout)
	}
	if workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) && a.Layout.ActiveWorkspaceID != "" {
		return a.Layout.ActiveWorkspaceID
	}
	for existingKey := range a.Layout.Workspaces {
		if workspace.WorktreeIDsEqual(existingKey, wtID) {
			return existingKey
		}
	}
	return wtID
}

func (a *App) applySessionTabsSnapshot(wtID string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo) {
	if snap == nil || snap.Removed {
		return
	}

	a.Layout.Lock()
	storeKey := a.sessionTabsStoreKeyLocked(wtID)
	hostSnap := snap
	var hostFocusChanged bool
	snap, hostFocusChanged = a.projectTabSelection(storeKey, snap)
	if snap == nil {
		a.Layout.Unlock()
		return
	}
	a.mu.Lock()
	if a.hostTabSnapshots == nil {
		a.hostTabSnapshots = make(map[string]hostTabSnapshot)
	}
	if previous := a.hostTabSnapshots[storeKey].snap; previous != nil {
		a.retireHostEditorDocsLocked(wtID, previous.Tabs, hostSnap.Tabs)
	}
	a.hostTabSnapshots[storeKey] = hostTabSnapshot{snap: hostSnap, terms: terms}
	a.mu.Unlock()
	a.applySessionTabsLocked(wtID, storeKey, snap, terms, hostFocusChanged)
}

// Compare the full host snapshots, not the projected panes: selecting another
// split can hide an editor leaf without closing it. The caller holds a.mu.
func (a *App) retireHostEditorDocsLocked(wtID string, previous, next []orcarpc.SessionTabItem) {
	if len(previous) == len(next) {
		same := true
		for i := range previous {
			if hostEditorPath(previous[i]) != hostEditorPath(next[i]) {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	var kept map[string]struct{}
	for _, row := range previous {
		path := hostEditorPath(row)
		if path == "" {
			continue
		}
		key := wtID + ":" + path
		doc, loading := a.Docs[key], a.docLoads[key]
		if (doc == nil && loading == nil) || doc.Dirty() {
			continue
		}
		if kept == nil {
			kept = make(map[string]struct{})
			for _, nextRow := range next {
				if p := hostEditorPath(nextRow); p != "" {
					kept[p] = struct{}{}
				}
			}
		}
		if _, stillOpen := kept[path]; !stillOpen {
			delete(a.Docs, key)
			delete(a.docLoads, key)
		}
	}
}

func hostEditorPath(row orcarpc.SessionTabItem) string {
	if (row.Type == "file" || row.Type == "markdown") && row.Mode != "diff" {
		if row.RelativePath != "" {
			return row.RelativePath
		}
		return row.FilePath
	}
	return ""
}

// updateCachedHostLeafFocusLocked updates the cached host snapshot's active leaf
// when the user focuses another split pane locally, so switching away and back
// before the host republishes preserves the selected panel. a.Layout must be locked.
func (a *App) updateCachedHostLeafFocusLocked(tab splittree.Tab) {
	if tab.Kind != splittree.TabTerminal || tab.LeafID == "" || tab.WorktreeID == "" {
		return
	}
	storeKey := a.sessionTabsStoreKeyLocked(tab.WorktreeID)
	a.mu.Lock()
	defer a.mu.Unlock()
	cached, ok := a.hostTabSnapshots[storeKey]
	if !ok || cached.snap == nil {
		return
	}
	for i, row := range cached.snap.Tabs {
		if selectionMatchesRow(tab, row) {
			cached.snap = projectSelectedTab(cached.snap, i)
			a.hostTabSnapshots[storeKey] = cached
			return
		}
	}
}

// showHostTabLocally lays out a picked host tab from the workspace's last host
// publication in the click's own frame. Waiting for the host's round trip first
// drew a split tab's leaf alone (or a single tab inside a split's leaf), then
// reshaped the panes, resizing their PTYs twice per switch.
func (a *App) showHostTabLocally(tab splittree.Tab) bool {
	a.Layout.Lock()
	storeKey := a.sessionTabsStoreKeyLocked(tab.WorktreeID)
	a.mu.RLock()
	cached, ok := a.hostTabSnapshots[storeKey]
	a.mu.RUnlock()
	if !ok {
		a.Layout.Unlock()
		return false
	}
	for i, row := range cached.snap.Tabs {
		if selectionMatchesRow(tab, row) {
			a.applySessionTabsLocked(tab.WorktreeID, storeKey, projectSelectedTab(cached.snap, i), cached.terms, true)
			return true
		}
	}
	a.Layout.Unlock()
	return false
}

// applySessionTabsLocked replaces a workspace's panes with snap's. a.Layout must
// be locked; it is unlocked on return.
func (a *App) applySessionTabsLocked(wtID, storeKey string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo, hostFocusChanged bool) {
	localTitles := a.currentLocalHookTitles()
	converted, titles, liveAgents := convertSessionTabs(wtID, snap, terms, localTitles)
	a.recordWorktreeSessionTabTitles(wtID, titles)
	var root *splittree.Node
	var focusedPaneID string
	if len(snap.Tabs) == 0 {
		root = &splittree.Node{
			ID:        "leaf-pane-main",
			IsSplit:   false,
			PaneID:    "pane-main",
			Tabs:      nil,
			ActiveTab: 0,
		}
		focusedPaneID = "pane-main"
	} else {
		root, focusedPaneID = buildSessionTabTree(snap, converted)
		if root == nil {
			a.Layout.Unlock()
			return
		}
	}

	keptBrowsers := make(map[string]bool)
	next := splittree.Layout{Root: root}
	next.ForEachPane(func(pane *splittree.Node) {
		for _, tab := range pane.Tabs {
			if tab.Kind == splittree.TabBrowser {
				keptBrowsers[browserStateKey(tab)] = true
			}
		}
	})

	var oldTabs []splittree.Tab
	active := workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID)
	var previous splittree.Layout
	if prev, ok := a.Layout.Workspaces[storeKey]; ok && prev != nil {
		collectNodeTabs(prev.Root, &oldTabs)
		previous.Root, previous.FocusedPaneID = prev.Root, prev.FocusedPaneID
		previous.ZoomedPaneID = prev.ZoomedPaneID
	}
	if active {
		collectNodeTabs(a.Layout.Root, &oldTabs)
		previous.Root, previous.FocusedPaneID = a.Layout.Root, a.Layout.FocusedPaneID
		previous.ZoomedPaneID = a.Layout.ZoomedPaneID
	}
	retainLocalOnlyTabs(root, previous.Root, previous.FocusedPaneID)
	restoreCustomTabTitles(root, oldTabs, localTitles, liveAgents)
	root = splittree.RestorePaneOrder(root, previous.Root)
	next.Root = root
	// A newly added group can take focus; a refresh of existing groups
	// must not override the desktop's pane selection. An actual host focus
	// change still wins, including a move to another leaf of the same split.
	if !hostFocusChanged && (focusedPaneID == "" || previous.FindPane(focusedPaneID) != nil) && next.FindPane(previous.FocusedPaneID) != nil {
		focusedPaneID = previous.FocusedPaneID
	}
	retainSplitSizes(root, previous.Root)

	ws := &splittree.WorkspaceLayout{
		Root:              root,
		FocusedPaneID:     focusedPaneID,
		RightPanelVisible: a.Layout.RightPanelVisible,
		RightPanelSplit:   a.Layout.RightPanelSplit,
	}
	// Zoom belongs to the pane the user enlarged. When host navigation selects
	// another leaf, keeping that zoom would mount only the old leaf and prevent
	// the newly focused host leaf from rendering or receiving keyboard input.
	if previous.ZoomedPaneID != "" && next.FindPane(previous.ZoomedPaneID) != nil && (!hostFocusChanged || previous.ZoomedPaneID == focusedPaneID) {
		ws.ZoomedPaneID = previous.ZoomedPaneID
	}
	if prev, ok := a.Layout.Workspaces[storeKey]; ok && prev != nil {
		ws.RightPanelVisible = prev.RightPanelVisible
		if prev.RightPanelSplit >= 40 && prev.RightPanelSplit <= 85 {
			ws.RightPanelSplit = prev.RightPanelSplit
		}
	}
	a.Layout.Workspaces[storeKey] = ws
	a.mu.Lock()
	if snap.TerminalsSleeping {
		if a.sleepingWorkspaces == nil {
			a.sleepingWorkspaces = make(map[string]bool)
		}
		a.sleepingWorkspaces[wtID] = true
	} else {
		for key := range a.sleepingWorkspaces {
			if workspace.WorktreeIDsEqual(key, wtID) {
				delete(a.sleepingWorkspaces, key)
			}
		}
	}
	a.mu.Unlock()
	var activeTabsToActivate []splittree.Tab
	if active {
		a.Layout.ActiveWorkspaceID = storeKey
		a.Layout.Root = ws.Root
		a.Layout.FocusedPaneID = ws.FocusedPaneID
		a.Layout.ZoomedPaneID = ws.ZoomedPaneID
		a.Layout.Validate()

		for _, pane := range a.Layout.AllPanes() {
			if len(pane.Tabs) > 0 && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
				activeTabsToActivate = append(activeTabsToActivate, pane.Tabs[pane.ActiveTab])
			}
		}
	}
	a.Layout.Unlock()

	detachedHandles := make(map[string]bool)
	closedBrowsers := make(map[string]bool)
	for _, ot := range oldTabs {
		// Titles cover the whole snapshot, so even hidden split leaves stay attached.
		_, live := titles[ot.TerminalHandle]
		if ot.Kind == splittree.TabTerminal && ot.TerminalHandle != "" && !live && !detachedHandles[ot.TerminalHandle] {
			detachedHandles[ot.TerminalHandle] = true
			if a.TermManager != nil && a.TermManager.Detach != nil {
				a.TermManager.Detach(ot.TerminalHandle)
			}
		}
		if ot.Kind == splittree.TabBrowser {
			bKey := browserStateKey(ot)
			if bKey != "" && !keptBrowsers[bKey] && !closedBrowsers[bKey] {
				closedBrowsers[bKey] = true
				a.closeBrowserWebViews(ot)
			}
		}
	}

	for _, tab := range activeTabsToActivate {
		a.activateTabContentAsync(tab)
	}
	a.tryFulfillPendingAutomationFocus(wtID)
	a.persistLayoutAsync()
	a.InvalidateViews()
}

func collectLeaves(n *splittree.Node, out *[]*splittree.Node) {
	if n == nil {
		return
	}
	if n.IsSplit {
		collectLeaves(n.First, out)
		collectLeaves(n.Second, out)
		return
	}
	*out = append(*out, n)
}

func isLocalOnlyTab(t splittree.Tab) bool {
	return t.RemoteTabID == "" && t.TerminalHandle == "" && (t.Kind == splittree.TabEditor || t.Kind == splittree.TabDiff)
}

// Files and diffs opened on this desktop have no host row, so a host snapshot
// rebuilt from rows alone would close them and hand their pane's selection back
// to the host's active tab. Carry them into the same pane (or the focused one).
func retainLocalOnlyTabs(next, previous *splittree.Node, previousFocusedPaneID string) {
	var nextLeaves, prevLeaves []*splittree.Node
	collectLeaves(next, &nextLeaves)
	collectLeaves(previous, &prevLeaves)
	if len(nextLeaves) == 0 {
		return
	}
	findLeaf := func(paneID string) *splittree.Node {
		for _, leaf := range nextLeaves {
			if leaf.PaneID == paneID {
				return leaf
			}
		}
		return nil
	}
	fallback := findLeaf(previousFocusedPaneID)
	if fallback == nil {
		fallback = nextLeaves[0]
	}
	present := func(t splittree.Tab) bool {
		for _, leaf := range nextLeaves {
			for _, existing := range leaf.Tabs {
				if existing.Kind == t.Kind && existing.WorktreeID == t.WorktreeID && existing.FilePath == t.FilePath && existing.DiffStaged == t.DiffStaged {
					return true
				}
			}
		}
		return false
	}
	for _, prev := range prevLeaves {
		target := findLeaf(prev.PaneID)
		if target == nil {
			target = fallback
		}
		for i, t := range prev.Tabs {
			if !isLocalOnlyTab(t) || present(t) {
				continue
			}
			target.Tabs = append(target.Tabs, t)
			if i == prev.ActiveTab {
				target.ActiveTab = len(target.Tabs) - 1
			}
		}
	}
}

func retainSplitSizes(next, previous *splittree.Node) bool {
	if next == nil || previous == nil || next.IsSplit != previous.IsSplit {
		return false
	}
	if !next.IsSplit {
		return next.PaneID == previous.PaneID
	}
	left := retainSplitSizes(next.First, previous.First)
	right := retainSplitSizes(next.Second, previous.Second)
	if left && right && next.Axis == previous.Axis {
		next.Percent = previous.Percent
		return true
	}
	return false
}

func (a *App) activateTabContentAsync(tab splittree.Tab) {
	switch tab.Kind {
	case splittree.TabTerminal:
		if tab.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Attach != nil {
			a.TermManager.Attach(context.Background(), tab.TerminalHandle, tab.WorktreeID)
		}
	case splittree.TabEditor:
		a.hydrateEditorTab(tab)
	case splittree.TabChat:
		if tab.SessionID != "" {
			a.ensureChatSession(tab, 1)
		}
	case splittree.TabBrowser:
		a.ensureBrowserTabState(tab)
	}
}

func (a *App) workspaceTerminalSleepStatus(wtID string) (sleeping, waking bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for key := range a.sleepingWorkspaces {
		if workspace.WorktreeIDsEqual(key, wtID) {
			return true, a.wakingTabs["workspace:"+wtID]
		}
	}
	return false, false
}

func (a *App) wakeWorkspaceAsync(wtID string) {
	cl := a.Client()
	if cl == nil || wtID == "" {
		return
	}
	key := "workspace:" + wtID
	a.mu.Lock()
	if a.wakingTabs[key] {
		a.mu.Unlock()
		return
	}
	a.wakingTabs[key] = true
	a.mu.Unlock()
	a.InvalidateViews()
	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.wakingTabs, key)
			a.mu.Unlock()
			a.InvalidateViews()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := cl.WorktreeActivate(ctx, wtID); err != nil {
			a.PostToast("Could not wake workspace: " + err.Error())
			return
		}
		if a.Client() == cl {
			a.syncWorktreeSessionTabs(ctx, cl, wtID)
		}
	}()
}

func terminalWakeKey(tab splittree.Tab) string {
	return tab.WorktreeID + "::" + tab.RemoteTabID
}

// wakeSessionTabAsync requests restoration of the existing tab, not a new terminal.
func (a *App) wakeSessionTabAsync(tab splittree.Tab) {
	if sleeping, _ := a.workspaceTerminalSleepStatus(tab.WorktreeID); !sleeping {
		a.queueHostTabSelection(tab, terminalWakeKey(tab))
	}
}

type tabEventRefreshKey struct {
	client   *orcarpc.Client
	worktree string
}

// HandleSessionTabsEvent processes live `session.tabs.subscribeAll` updates from orcad.
func (a *App) HandleSessionTabsEvent(raw json.RawMessage) {
	var ev struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	wtID := strings.TrimPrefix(ev.Worktree, "id:")
	if wtID == "" {
		return
	}
	a.mu.Lock()
	if a.client == nil {
		a.mu.Unlock()
		return
	}
	key := tabEventRefreshKey{a.client, wtID}
	_, tabRunning := a.tabEventRefresh[key]
	if a.tabEventRefresh == nil {
		a.tabEventRefresh = make(map[tabEventRefreshKey]bool)
	}
	a.tabEventRefresh[key] = tabRunning
	a.mu.Unlock()

	// A burst during a workspace's read needs one trailing read, not one
	// concurrent read per notification. Other workspaces can still load.
	if !tabRunning {
		go a.refreshTabsFromEvents(key)
	}
	a.requestAgentRefresh()
}

// requestAgentRefresh rereads the host's agent list, coalescing requests that
// arrive while a read is in flight into one trailing read.
func (a *App) requestAgentRefresh() {
	a.mu.Lock()
	if a.client == nil {
		a.mu.Unlock()
		return
	}
	start := !a.agentEventRefresh.running
	a.agentEventRefresh.pending = a.client
	a.agentEventRefresh.running = true
	a.mu.Unlock()
	if start {
		go a.refreshAgentsFromTabEvents()
	}
}

// agentReconcileInterval bounds how long the agent list can lag the host when
// a push is missed. Each pass is one worktree.ps read.
const agentReconcileInterval = 5 * time.Second

// WatchAgents rereads the agent list on a timer as well as on pushes, so a
// missed event cannot leave a new agent unlisted or a finished one listed.
func (a *App) WatchAgents(ctx context.Context) {
	ticker := time.NewTicker(agentReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.requestAgentRefresh()
		}
	}
}

func (a *App) refreshTabsFromEvents(key tabEventRefreshKey) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if a.Client() == key.client {
			a.syncWorktreeSessionTabs(ctx, key.client, key.worktree)
		}
		cancel()

		a.mu.Lock()
		if !a.tabEventRefresh[key] || a.client != key.client {
			delete(a.tabEventRefresh, key)
			a.mu.Unlock()
			return
		}
		a.tabEventRefresh[key] = false
		a.mu.Unlock()
	}
}

// Agent inventory is host-wide, so updates from different workspaces share one worker.
func (a *App) refreshAgentsFromTabEvents() {
	for {
		a.mu.Lock()
		cl := a.agentEventRefresh.pending
		a.agentEventRefresh.pending = nil
		if cl == nil {
			a.agentEventRefresh.running = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.refreshAgents(ctx, cl)
		cancel()
	}
}

// buildSplitTreeFromSessionTabs converts Orca's TabGroupLayoutNode + TabGroups + Tabs
// into Gorca's recursive splittree.Node tree while resolving terminal handles.
func buildSplitTreeFromSessionTabs(wtID string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo) (*splittree.Node, string) {
	converted, _, _ := convertSessionTabs(wtID, snap, terms, nil)
	return buildSessionTabTree(snap, converted)
}

func buildSessionTabTree(snap *orcarpc.SessionTabsSnapshot, convertedByID map[string]splittree.Tab) (*splittree.Node, string) {
	tabByID := make(map[string]orcarpc.SessionTabItem, len(snap.Tabs))
	for _, st := range snap.Tabs {
		tabByID[st.ID] = st
	}
	// Populate parent aliases after the leaf IDs: the first leaf can have
	// the same ID as its parent, even when another leaf is active.
	for _, st := range snap.Tabs {
		if st.Type == "terminal" && st.ParentTabID != "" {
			if _, exists := tabByID[st.ParentTabID]; !exists || (st.ParentLayout != nil && st.LeafID == st.ParentLayout.ActiveLeafID) {
				tabByID[st.ParentTabID] = st
			}
		}
	}

	orderedItems := func(order []string) []orcarpc.SessionTabItem {
		var items []orcarpc.SessionTabItem
		var seen map[string]bool
		if len(snap.TabGroups) == 1 {
			if len(order) == 0 {
				return snap.Tabs
			}
			seen = make(map[string]bool, len(order))
		}
		for _, tid := range order {
			if st, ok := tabByID[tid]; ok {
				items = append(items, st)
				if seen != nil {
					seen[st.ID] = true
				}
			}
		}
		// In a single group, include tabs not listed in the host's order.
		if seen != nil {
			for _, st := range snap.Tabs {
				if !seen[st.ID] {
					items = append(items, st)
				}
			}
		}
		return items
	}

	buildLeaf := func(groupID string, items []orcarpc.SessionTabItem, activeTabID string) *splittree.Node {
		tabs := make([]splittree.Tab, 0, len(items))
		seen := make(map[string]bool, len(items))
		outer := make([]orcarpc.SessionTabItem, 0, len(items))
		activeIdx := 0
		for _, it := range items {
			if it.Type == "terminal" && it.ParentTabID != "" {
				it = tabByID[it.ParentTabID]
			}
			ct, ok := convertedByID[it.ID]
			if !ok || seen[ct.ID] {
				continue
			}
			seen[ct.ID] = true
			if it.ID == activeTabID || it.ParentTabID != "" && it.ParentTabID == activeTabID || (activeTabID == "" && it.IsActive) {
				activeIdx = len(tabs)
			}
			tabs = append(tabs, ct)
			outer = append(outer, it)
		}
		paneID := "pane-" + groupID
		if groupID == "" {
			paneID = "pane-main"
		}
		return expandTerminalLayout(paneID, tabs, activeIdx, outer, snap.Tabs, convertedByID)
	}

	if snap.TabGroupLayout != nil && len(snap.TabGroups) > 0 {
		groupByID := make(map[string]orcarpc.SessionTabGroup, len(snap.TabGroups))
		for _, g := range snap.TabGroups {
			groupByID[g.ID] = g
		}
		var buildNode func(n *orcarpc.TabGroupLayoutNode, idPrefix string) *splittree.Node
		buildNode = func(n *orcarpc.TabGroupLayoutNode, idPrefix string) *splittree.Node {
			if n == nil {
				return nil
			}
			if n.Type == "split" && n.First != nil && n.Second != nil {
				axis := splittree.AxisHorizontal
				if n.Direction == "vertical" {
					axis = splittree.AxisVertical
				}
				pct := float32(50)
				if n.Ratio > 0 && n.Ratio < 1 {
					pct = splittree.ClampPercent(float32(n.Ratio * 100))
				}
				return &splittree.Node{
					ID:      "split-" + idPrefix,
					IsSplit: true,
					Axis:    axis,
					Percent: pct,
					First:   buildNode(n.First, idPrefix+"L"),
					Second:  buildNode(n.Second, idPrefix+"R"),
				}
			}
			g, ok := groupByID[n.GroupID]
			if !ok {
				return buildLeaf(n.GroupID, nil, "")
			}
			act := g.ActiveTabID
			if act == "" {
				act = snap.ActiveTabID
			}
			return buildLeaf(g.ID, orderedItems(g.TabOrder), act)
		}
		root := buildNode(snap.TabGroupLayout, "root")
		focused := "pane-" + snap.ActiveGroupID
		if snap.ActiveGroupID == "" {
			focused = ""
		}
		return root, terminalLayoutFocusedPane(root, focused, snap.Tabs)
	}

	// Single group / flat tabs fallback
	ordered := snap.Tabs
	groupID := ""
	if len(snap.TabGroups) == 1 {
		groupID = snap.TabGroups[0].ID
		ordered = orderedItems(snap.TabGroups[0].TabOrder)
	}
	leaf := buildLeaf(groupID, ordered, snap.ActiveTabID)
	preferred := "pane-" + groupID
	if groupID == "" {
		preferred = "pane-main"
	}
	return leaf, terminalLayoutFocusedPane(leaf, preferred, snap.Tabs)
}

func convertSessionTab(
	wtID string,
	st orcarpc.SessionTabItem,
	byLeafID, byPtyID, byTabID map[string]orcarpc.TerminalInfo,
	localTitles map[string]string,
) splittree.Tab {
	tab, _ := convertSessionTabState(wtID, st, byLeafID, byPtyID, byTabID, localTitles)
	return tab
}

func convertSessionTabState(
	wtID string,
	st orcarpc.SessionTabItem,
	byLeafID, byPtyID, byTabID map[string]orcarpc.TerminalInfo,
	localTitles map[string]string,
) (splittree.Tab, bool) {
	title := theme.CleanDisplayText(st.DisplayTitle())
	tab := splittree.Tab{
		ID:          "orca-" + st.ID,
		RemoteTabID: st.ID,
		LeafID:      st.LeafID,
		WorktreeID:  wtID,
		Title:       title,
		Dirty:       st.IsDirty,
	}
	liveAgent := false
	switch st.Type {
	case "terminal":
		rawOscTitle := theme.CleanDisplayText(st.Title)
		if st.AgentStatus != nil {
			liveAgent = true
		}
		hasLiveStatusAgent := st.AgentStatus != nil && strings.TrimSpace(st.AgentStatus.AgentType) != ""
		if hasLiveStatusAgent {
			tab.Agent = strings.TrimSpace(st.AgentStatus.AgentType)
		} else if inferred := icons.InferAgentFromTitle(rawOscTitle); inferred != "" {
			tab.Agent = inferred
			liveAgent = true
		} else if strings.TrimSpace(st.LaunchAgent) != "" {
			tab.Agent = strings.TrimSpace(st.LaunchAgent)
		} else if strings.TrimSpace(st.Agent) != "" {
			tab.Agent = strings.TrimSpace(st.Agent)
		}
		// A host snapshot catches one frame of the agent's animated title; the
		// live title path strips these glyphs too, so the two agree.
		tab.Title = theme.NormalizeTerminalTitle(title)
		tab.CustomTitle = theme.CleanDisplayText(st.CustomTitle)
		tab.Kind = splittree.TabTerminal
		if st.SavedOnly {
			if tab.CustomTitle == "" && st.AgentStatus != nil {
				if gen := titleFromAgentPrompt(st.AgentStatus.Prompt); gen != "" {
					tab.GeneratedTitle, tab.Title = gen, gen
				}
			}
			tab.SavedOnly = true
			tab.RemoteTabID, tab.LeafID = "", ""
			return tab, liveAgent
		}
		switch st.Status {
		case "pending-handle":
			// A pending tab can carry a historical PTY ID or share a parent with a live split.
			// Neither is a handle for this pane.
		case "ready":
			tab.TerminalHandle = st.Terminal
		default:
			// Older snapshots without a status use inventory rows to resolve handles.
			if ti, ok := byLeafID[st.LeafID]; ok && ti.Handle != "" {
				tab.TerminalHandle = ti.Handle
			} else if ti, ok := byPtyID[st.PtyID]; ok && ti.Handle != "" {
				tab.TerminalHandle = ti.Handle
			} else if st.ParentLayout != nil && st.ParentLayout.PtyIDsByLeafID[st.LeafID] != "" {
				ptyID := st.ParentLayout.PtyIDsByLeafID[st.LeafID]
				if ti, ok := byPtyID[ptyID]; ok && ti.Handle != "" {
					tab.TerminalHandle = ti.Handle
				} else {
					tab.TerminalHandle = ptyID
				}
			} else if ti, ok := byTabID[st.ParentTabID]; ok && ti.Handle != "" {
				tab.TerminalHandle = ti.Handle
			} else if ti, ok := byTabID[st.ID]; ok && ti.Handle != "" {
				tab.TerminalHandle = ti.Handle
			} else if st.Terminal != "" {
				tab.TerminalHandle = st.Terminal
			} else if st.PtyID != "" {
				tab.TerminalHandle = st.PtyID
			}
		}
		if ti, ok := matchSessionTabTerminal(st, tab.TerminalHandle, byLeafID, byPtyID, byTabID); ok {
			if strings.TrimSpace(ti.Shell) != "" {
				tab.Shell = strings.TrimSpace(ti.Shell)
			}
			if !hasLiveStatusAgent {
				if strings.TrimSpace(ti.AgentIdentity) != "" {
					tab.Agent = strings.TrimSpace(ti.AgentIdentity)
				} else if inferred := icons.InferAgentFromTitle(theme.CleanDisplayText(ti.Title)); inferred != "" {
					tab.Agent = inferred
					liveAgent = true
				} else if tab.Agent == "" && strings.TrimSpace(ti.LaunchAgent) != "" {
					tab.Agent = strings.TrimSpace(ti.LaunchAgent)
				}
			}
		}
		if tab.CustomTitle == "" && tab.TerminalHandle != "" {
			if ti, ok := byPtyID[tab.TerminalHandle]; ok && ti.CustomTitle != "" {
				tab.CustomTitle = theme.CleanDisplayText(ti.CustomTitle)
				tab.Title = tab.CustomTitle
			}
		}
		if tab.CustomTitle == "" {
			if localTitle := strings.TrimSpace(localTitles[tab.TerminalHandle]); localTitle != "" {
				tab.GeneratedTitle = localTitle
				tab.Title = localTitle
			} else if st.AgentStatus != nil {
				tab.GeneratedTitle = titleFromAgentPrompt(st.AgentStatus.Prompt)
				if tab.GeneratedTitle != "" {
					tab.Title = tab.GeneratedTitle
				}
			}
		}
		if tab.Title == "" {
			tab.Title = "Terminal"
		}
	case "agent-session":
		tab.Kind = splittree.TabChat
		tab.SessionID = st.SessionID
		tab.Agent = strings.TrimSpace(st.Agent)
		if tab.Title == "" {
			tab.Title = "Chat"
		}
	case "file", "markdown":
		fp := st.RelativePath
		if fp == "" {
			fp = st.FilePath
		}
		tab.FilePath = fp
		if st.Mode == "diff" {
			tab.Kind = splittree.TabDiff
			tab.DiffStaged = st.DiffSource == "staged"
			if tab.Title == "" && fp != "" {
				tab.Title = "± " + path.Base(fp)
			}
		} else {
			tab.Kind = splittree.TabEditor
			if tab.Title == "" && fp != "" {
				tab.Title = path.Base(fp)
			}
		}
	case "browser":
		tab.Kind = splittree.TabBrowser
		tab.URL = st.URL
		tab.BrowserWorkspaceID = st.BrowserWorkspaceID
		tab.ActivePageID = st.ActivePageID
		if st.DocLocation != nil {
			tab.DocFilePath = st.DocLocation.FilePath
		}
		if len(st.Pages) > 0 {
			tab.BrowserPages = make([]splittree.BrowserPage, 0, len(st.Pages))
			for _, pg := range st.Pages {
				docFP := ""
				if pg.DocLocation != nil {
					docFP = pg.DocLocation.FilePath
				}
				tab.BrowserPages = append(tab.BrowserPages, splittree.BrowserPage{
					ID:          pg.ID,
					URL:         pg.URL,
					Title:       pg.Title,
					DocFilePath: docFP,
				})
			}
		}
		if tab.Title == "" {
			if tab.DocFilePath != "" {
				tab.Title = path.Base(tab.DocFilePath)
			} else if tab.URL != "" {
				tab.Title = tab.URL
			} else {
				tab.Title = "Browser"
			}
		}
	default:
		tab.Kind = splittree.TabEditor
		if tab.Title == "" {
			tab.Title = st.Type
		}
	}
	return tab, liveAgent
}

func matchSessionTabTerminal(
	st orcarpc.SessionTabItem,
	resolvedHandle string,
	byLeafID, byPtyID, byTabID map[string]orcarpc.TerminalInfo,
) (orcarpc.TerminalInfo, bool) {
	if resolvedHandle != "" {
		if ti, ok := byPtyID[resolvedHandle]; ok {
			return ti, true
		}
	}
	if st.LeafID != "" {
		if ti, ok := byLeafID[st.LeafID]; ok {
			return ti, true
		}
	}
	if st.PtyID != "" {
		if ti, ok := byPtyID[st.PtyID]; ok {
			return ti, true
		}
	}
	if st.ParentLayout != nil && st.LeafID != "" {
		if ptyID := st.ParentLayout.PtyIDsByLeafID[st.LeafID]; ptyID != "" {
			if ti, ok := byPtyID[ptyID]; ok {
				return ti, true
			}
		}
	}
	if st.ParentTabID != "" {
		if ti, ok := byTabID[st.ParentTabID]; ok {
			return ti, true
		}
	}
	if st.ID != "" {
		if ti, ok := byTabID[st.ID]; ok {
			return ti, true
		}
	}
	return orcarpc.TerminalInfo{}, false
}
