package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (c catalog) publishTabLayout(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before mutating tabs")
	}
	var p struct {
		Worktree       string                         `json:"worktree"`
		TabGroups      []profile.SessionTabGroup      `json:"tabGroups"`
		TabGroupLayout *profile.SessionTabGroupLayout `json:"tabGroupLayout"`
		ActiveGroupID  string                         `json:"activeGroupId"`
		ActiveTabID    string                         `json:"activeTabId"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Worktree == "" || len(p.TabGroups) == 0 || p.TabGroupLayout == nil {
		return nil, rpcError("invalid_argument", "worktree, tabGroups and tabGroupLayout are required")
	}
	snap := c.selectedTabsSnapshot(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	wt := snap.Worktree
	available := make(map[string]string, len(snap.Tabs))
	for _, item := range snap.Tabs {
		member := sessionTabGroupMember(item)
		available[item.ID] = member
		available[member] = member
	}
	members := make(map[string]bool, len(available))
	groups := make([]profile.SessionTabGroup, 0, len(p.TabGroups))
	for _, group := range p.TabGroups {
		if group.ID == "" {
			return nil, rpcError("invalid_argument", "group id is required")
		}
		group.WorktreeID = wt
		order := make([]string, 0, len(group.TabOrder))
		for _, row := range group.TabOrder {
			if id := available[row]; id != "" && !members[id] {
				order = append(order, id)
				members[id] = true
			}
		}
		if group.ActiveTabID != nil {
			id := available[*group.ActiveTabID]
			group.ActiveTabID = &id
		}
		group.TabOrder = order
		groups = append(groups, group)
	}
	for _, item := range snap.Tabs {
		id := sessionTabGroupMember(item)
		if !members[id] {
			groups[0].TabOrder = append(groups[0].TabOrder, id)
			members[id] = true
		}
	}
	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		var byWorktree map[string][]profile.SessionTabGroup
		_ = json.Unmarshal(sess["tabGroups"], &byWorktree)
		if byWorktree == nil {
			byWorktree = make(map[string][]profile.SessionTabGroup)
		}
		byWorktree[wt] = groups
		sess["tabGroups"], _ = json.Marshal(byWorktree)
		var layouts map[string]profile.SessionTabGroupLayout
		_ = json.Unmarshal(sess["tabGroupLayouts"], &layouts)
		if layouts == nil {
			layouts = make(map[string]profile.SessionTabGroupLayout)
		}
		layouts[wt] = *p.TabGroupLayout
		sess["tabGroupLayouts"], _ = json.Marshal(layouts)
		setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, p.ActiveGroupID)
		setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, available[p.ActiveTabID])
		encoded, err := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, err
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if c.server != nil {
		c.server.broadcastSessionTabsUpdated(wt)
	}
	return map[string]any{"ok": true}, nil
}

func (c catalog) dispatchTabs(req localrpc.Request) (any, *orcarpc.RPCError) {
	return c.dispatchTabsCtx(context.Background(), req)
}

func (c catalog) dispatchTabsCtx(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "session.tabs.list":
		var params struct {
			Worktree string `json:"worktree"`
		}
		if len(req.Params) == 0 || json.Unmarshal(req.Params, &params) != nil || params.Worktree == "" {
			return nil, rpcError("invalid_argument", "An explicit worktree ID is required")
		}
		return c.selectedTabsSnapshot(ctx, strings.TrimPrefix(params.Worktree, "id:")), nil

	case "session.tabs.listAll":
		if len(req.Params) != 0 {
			var params map[string]json.RawMessage
			if json.Unmarshal(req.Params, &params) != nil || len(params) != 0 {
				return nil, rpcError("invalid_argument", "session.tabs.listAll takes no parameters")
			}
		}
		_, snapshots := c.allTabSnapshots(ctx, "")
		return map[string]any{"snapshots": snapshots}, nil

	case "gorca.sessionTabs.publishLayout":
		return c.publishTabLayout(ctx, req.Params)

	case "session.tabs.activate":
		return c.mutateActivateTab(ctx, req.Params)

	case "session.tabs.close", "session.tabs.closeLifecycle":
		return c.mutateCloseTab(ctx, req.Params)

	case "session.tabs.createTerminal":
		return c.mutateCreateTerminalTab(ctx, req.Params)

	case "session.tabs.createBrowser":
		return c.mutateCreateBrowserTab(ctx, req.Params)

	case "session.tabs.openFile":
		return c.mutateOpenFileTab(ctx, req.Params)

	case "session.tabs.updateBrowser":
		return c.mutateUpdateBrowserTab(ctx, req.Params)

	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}

func (c catalog) canonicalSavedWorktreeKey(selector string) string {
	return canonicalTabKey(selector, c.savedTabWorktrees())
}

func canonicalTabKey(selector string, keys []string) string {
	for _, existing := range keys {
		if workspace.WorktreeIDsEqual(existing, selector) {
			return existing
		}
	}
	return selector
}

type liveTabTerminal struct {
	rec     orcarpc.TerminalInfo
	session *ptyhost.Session
	det     *detectedTerminalAgent
}

// A nil inventory means the host is unavailable. A successful empty inventory
// allows saved panes to materialize, so never conflate it with a failed read.
func (c catalog) liveTabTerminals(ctx context.Context, preloaded *ptyhost.ListResult) []liveTabTerminal {
	if c.server == nil || !c.server.terminal.hasLiveHost() {
		return nil
	}
	if preloaded == nil {
		list, err := c.server.terminal.listSessions(ctx)
		if err != nil {
			return nil
		}
		preloaded = &list
	}
	live := make([]liveTabTerminal, 0, len(preloaded.Sessions))
	for i := range preloaded.Sessions {
		session := &preloaded.Sessions[i]
		if rec, ok := c.server.terminal.liveRecord(*session); ok && rec.WorktreeID != "" {
			live = append(live, liveTabTerminal{rec: rec, session: session})
		}
	}
	return live
}

func (c catalog) savedTabWorktrees() []string {
	return c.tabWorktreeKeys(c.currentWorkspace(), c.liveTabTerminals(context.Background(), nil))
}

func (c catalog) tabWorktreeKeys(ws profile.Workspace, live []liveTabTerminal) []string {
	keys := make(map[string]struct{})
	collectSessionKeys := func(session profile.WorkspaceSession) {
		addMapKeys(keys, session.SavedTerminalTabs)
		addMapKeys(keys, session.SavedUnifiedTabs)
		addMapKeys(keys, session.SavedTabGroups)
		addMapKeys(keys, session.SavedTabGroupLayouts)
		addMapKeys(keys, session.OpenFilesByWorktree)
		addMapKeys(keys, session.BrowserTabsByWorktree)
		addMapKeys(keys, session.ActiveGroupIDByWorktree)
		addMapKeys(keys, session.ActiveTabIDByWorktree)
	}
	collectSessionKeys(ws.WorkspaceSession)
	if localHostSess, ok := ws.WorkspaceSessionsByHostID["local"]; ok {
		collectSessionKeys(localHostSess)
	}
	for i := range live {
		keys[live[i].rec.WorktreeID] = struct{}{}
	}
	if c.server != nil {
		if c.server.agentSessions != nil {
			c.server.agentSessions.mu.Lock()
			for _, session := range c.server.agentSessions.sessions {
				if !session.TabClosed && session.WorktreeID != "" {
					keys[session.WorktreeID] = struct{}{}
				}
			}
			c.server.agentSessions.mu.Unlock()
		}
	}
	out := make([]string, 0, len(keys))
	var deduped []string
	for key := range keys {
		if key != "" {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	for _, key := range out {
		dup := false
		for _, existing := range deduped {
			if workspace.WorktreeIDsEqual(existing, key) {
				dup = true
				break
			}
		}
		if !dup {
			deduped = append(deduped, key)
		}
	}
	return deduped
}

func addMapKeys[V any](target map[string]struct{}, source map[string]V) {
	for key := range source {
		target[key] = struct{}{}
	}
}

func lookupSliceByWorktree[T any](m map[string][]T, wt string) []T {
	if v, ok := m[wt]; ok && len(v) > 0 {
		return v
	}
	var merged []T
	for k, v := range m {
		if workspace.WorktreeIDsEqual(k, wt) {
			merged = append(merged, v...)
		}
	}
	return merged
}

func lookupValueByWorktree[V any](m map[string]V, wt string) (V, bool) {
	if v, ok := m[wt]; ok {
		return v, true
	}
	for k, v := range m {
		if workspace.WorktreeIDsEqual(k, wt) {
			return v, true
		}
	}
	var zero V
	return zero, false
}

func mergeWorktreeMap[V any](dst, src map[string]V) map[string]V {
	if len(src) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return src
	}
	merged := make(map[string]V, len(dst)+len(src))
	for k, v := range dst {
		merged[k] = v
	}
	for k, v := range src {
		exists := false
		for dk := range dst {
			if dk == k || workspace.WorktreeIDsEqual(dk, k) {
				exists = true
				break
			}
		}
		if !exists {
			merged[k] = v
		}
	}
	return merged
}

func mergeLocalWorkspaceSession(ws profile.Workspace) profile.WorkspaceSession {
	primary := ws.WorkspaceSession
	localSess, hasLocal := ws.WorkspaceSessionsByHostID["local"]
	if !hasLocal {
		return primary
	}
	primary.SavedUnifiedTabs = mergeWorktreeMap(primary.SavedUnifiedTabs, localSess.SavedUnifiedTabs)
	primary.SavedTerminalTabs = mergeWorktreeMap(primary.SavedTerminalTabs, localSess.SavedTerminalTabs)
	primary.SavedTabGroups = mergeWorktreeMap(primary.SavedTabGroups, localSess.SavedTabGroups)
	if len(localSess.SavedTerminalLayouts) > 0 {
		layouts := make(map[string]profile.SessionTerminalLayout, len(primary.SavedTerminalLayouts)+len(localSess.SavedTerminalLayouts))
		for id, layout := range localSess.SavedTerminalLayouts {
			layouts[id] = layout
		}
		for id, layout := range primary.SavedTerminalLayouts {
			layouts[id] = layout
		}
		primary.SavedTerminalLayouts = layouts
	}
	primary.SavedTabGroupLayouts = mergeWorktreeMap(primary.SavedTabGroupLayouts, localSess.SavedTabGroupLayouts)
	primary.OpenFilesByWorktree = mergeWorktreeMap(primary.OpenFilesByWorktree, localSess.OpenFilesByWorktree)
	primary.BrowserTabsByWorktree = mergeWorktreeMap(primary.BrowserTabsByWorktree, localSess.BrowserTabsByWorktree)
	primary.BrowserPagesByWorkspace = mergeWorktreeMap(primary.BrowserPagesByWorkspace, localSess.BrowserPagesByWorkspace)
	primary.ActiveGroupIDByWorktree = mergeWorktreeMap(primary.ActiveGroupIDByWorktree, localSess.ActiveGroupIDByWorktree)
	primary.ActiveTabIDByWorktree = mergeWorktreeMap(primary.ActiveTabIDByWorktree, localSess.ActiveTabIDByWorktree)
	if primary.ActiveWorktreeID == nil && localSess.ActiveWorktreeID != nil {
		primary.ActiveWorktreeID = localSess.ActiveWorktreeID
	}
	if primary.ActiveTabID == nil && localSess.ActiveTabID != nil {
		primary.ActiveTabID = localSess.ActiveTabID
	}
	return primary
}

func (c catalog) savedTabsSnapshot(worktree string) orcarpc.SessionTabsSnapshot {
	return c.savedTabsSnapshotWithLive(worktree, nil)
}

type tabInventory struct {
	version int
	session profile.WorkspaceSession
	live    []liveTabTerminal
	keys    []string
}

// Capture the version before reading the workspace or waiting on the PTY.
// A concurrent focus change must not relabel an older inventory as newer.
func (c catalog) readTabInventory(ctx context.Context, preloaded *ptyhost.ListResult, needKeys bool) tabInventory {
	inv := tabInventory{version: 1}
	if c.server != nil {
		inv.version = max(1, int(c.server.tabSnapVersion.Load()))
	}
	ws := c.currentWorkspace()
	inv.session = mergeLocalWorkspaceSession(ws)
	inv.live = c.liveTabTerminals(ctx, preloaded)
	if needKeys {
		inv.keys = c.tabWorktreeKeys(ws, inv.live)
	}
	return inv
}

func (c catalog) savedTabsSnapshotWithLive(worktree string, preloaded *ptyhost.ListResult) orcarpc.SessionTabsSnapshot {
	if c.server != nil {
		c.server.tabLifecycleMu.RLock()
		defer c.server.tabLifecycleMu.RUnlock()
	}
	inv := c.readTabInventory(context.Background(), preloaded, false)
	return c.projectTabs(worktree, &inv)
}

func (c catalog) selectedTabsSnapshot(ctx context.Context, selector string) orcarpc.SessionTabsSnapshot {
	if c.server != nil {
		c.server.tabLifecycleMu.RLock()
		defer c.server.tabLifecycleMu.RUnlock()
	}
	inv := c.readTabInventory(ctx, nil, true)
	return c.projectTabs(canonicalTabKey(selector, inv.keys), &inv)
}

// Build both the changed worktree and the complete inventory from one PTY
// listing. Don't publish a stale pre-close record under a post-close version.
func (c catalog) allTabSnapshots(ctx context.Context, changed string) (orcarpc.SessionTabsSnapshot, []orcarpc.SessionTabsSnapshot) {
	if c.server != nil {
		c.server.tabLifecycleMu.RLock()
		defer c.server.tabLifecycleMu.RUnlock()
	}
	inv := c.readTabInventory(ctx, nil, true)
	var snap orcarpc.SessionTabsSnapshot
	snapshots := make([]orcarpc.SessionTabsSnapshot, 0, len(inv.keys))
	for _, key := range inv.keys {
		if changed != "" && workspace.WorktreeIDsEqual(key, changed) {
			snap = c.projectTabs(changed, &inv)
			snapshots = append(snapshots, snap)
		} else {
			snapshots = append(snapshots, c.projectTabs(key, &inv))
		}
	}
	if changed != "" && snap.Worktree == "" {
		// A closed last standalone terminal removes its inventory key. Keep
		// the explicit empty snapshot and its retirement proof in the update.
		snap = c.projectTabs(changed, &inv)
		snapshots = append(snapshots, snap)
	}
	return snap, snapshots
}

func (c catalog) projectTabs(worktree string, inv *tabInventory) orcarpc.SessionTabsSnapshot {
	session := &inv.session
	unified := lookupSliceByWorktree(session.SavedUnifiedTabs, worktree)
	openFiles := lookupSliceByWorktree(session.OpenFilesByWorktree, worktree)
	files := make(map[string]profile.SessionOpenFile, len(openFiles))
	for _, file := range openFiles {
		files[file.FilePath] = file
	}
	browserList := lookupSliceByWorktree(session.BrowserTabsByWorktree, worktree)
	browsers := make(map[string]profile.SessionBrowserTab, len(browserList))
	for _, browser := range browserList {
		browsers[browser.ID] = browser
	}

	itemsByID := make(map[string]orcarpc.SessionTabItem, len(unified))
	paneLayouts := make(map[string]profile.SessionTerminalLayout)
	for _, tab := range unified {
		if !workspace.WorktreeIDsEqual(tab.WorktreeID, worktree) {
			continue
		}
		item, ok := savedTabItem(tab, files, browsers, session.BrowserPagesByWorkspace)
		if ok {
			itemsByID[item.ID] = item
			if item.Type == "terminal" {
				layout, ok := session.SavedTerminalLayouts[tab.ID]
				if !ok {
					layout = session.SavedTerminalLayouts[tab.EntityID]
				}
				if layout.Root != nil {
					paneLayouts[item.ID] = layout
				}
			}
		}
	}
	_, hasUnifiedEntry := lookupValueByWorktree(session.SavedUnifiedTabs, worktree)
	for _, tab := range lookupSliceByWorktree(session.SavedTerminalTabs, worktree) {
		layout, hasLayout := session.SavedTerminalLayouts[tab.ID]
		if hasLayout && layout.Root != nil {
			for _, u := range unified {
				if u.EntityID == tab.ID {
					hasLayout = false
					break
				}
			}
			if hasLayout {
				paneLayouts[tab.ID] = layout
			}
		}
		if ((!hasUnifiedEntry && len(unified) == 0) || hasLayout) && workspace.WorktreeIDsEqual(tab.WorktreeID, worktree) {
			custom := ""
			if tab.CustomTitle != nil {
				custom = strings.TrimSpace(*tab.CustomTitle)
			}
			itemsByID[tab.ID] = orcarpc.SessionTabItem{Type: "terminal", ID: tab.ID, Title: terminalTitle(tab), CustomTitle: custom, SavedOnly: true}
		}
	}

	groups, orderedIDs := savedGroups(lookupSliceByWorktree(session.SavedTabGroups, worktree), itemsByID)
	seen := make(map[string]bool, len(itemsByID))
	items := make([]orcarpc.SessionTabItem, 0, len(itemsByID))
	for _, id := range orderedIDs {
		if item, ok := itemsByID[id]; ok && !seen[id] {
			seen[id] = true
			items = append(items, item)
		}
	}
	for _, tab := range unified {
		if item, ok := itemsByID[tab.ID]; ok && !seen[tab.ID] {
			seen[tab.ID] = true
			items = append(items, item)
		}
	}
	if len(items) < len(itemsByID) {
		rest := make([]string, 0, len(itemsByID)-len(items))
		for id := range itemsByID {
			if !seen[id] {
				rest = append(rest, id)
			}
		}
		sort.Strings(rest)
		for _, id := range rest {
			items = append(items, itemsByID[id])
		}
	}

	rawActiveGroup, _ := lookupValueByWorktree(session.ActiveGroupIDByWorktree, worktree)
	activeGroup := savedString(rawActiveGroup)
	if !containsGroup(groups, activeGroup) {
		activeGroup = ""
		if len(groups) > 0 {
			activeGroup = groups[0].ID
		}
	}
	rawActiveTab, _ := lookupValueByWorktree(session.ActiveTabIDByWorktree, worktree)
	activeTab := savedString(rawActiveTab)
	if activeTab == "" && session.ActiveWorktreeID != nil && workspace.WorktreeIDsEqual(*session.ActiveWorktreeID, worktree) && session.ActiveTabID != nil {
		activeTab = *session.ActiveTabID
	}
	if _, ok := itemsByID[activeTab]; !ok {
		activeTab = ""
		for _, group := range groups {
			if group.ID == activeGroup {
				activeTab = group.ActiveTabID
				break
			}
		}
	}
	activeType := ""
	for i := range items {
		items[i].IsActive = items[i].ID == activeTab
		if items[i].IsActive {
			activeType = items[i].Type
		}
	}

	var layout *orcarpc.TabGroupLayoutNode
	if saved, ok := lookupValueByWorktree(session.SavedTabGroupLayouts, worktree); ok {
		allowed := make(map[string]bool, len(groups))
		for _, group := range groups {
			allowed[group.ID] = true
		}
		layout = savedLayout(&saved, allowed)
	}

	epoch := "saved"
	if c.server != nil {
		epoch = "gorca:" + c.server.id
	}
	items, groups, activeGroup, activeTab, activeType = c.attachLiveSurfacesToSnapshot(worktree, items, groups, activeGroup, activeTab, activeType, paneLayouts, inv.live)

	if c.server != nil {
		allItems := make(map[string]orcarpc.SessionTabItem, len(items))
		for _, item := range items {
			member := sessionTabGroupMember(item)
			if _, exists := allItems[member]; !exists || item.IsActive {
				allItems[member] = item
			}
			if item.ID != member {
				allItems[item.ID] = item
			}
		}
		requestedActive := savedString(rawActiveTab)
		if item, ok := allItems[requestedActive]; ok {
			activeTab, activeType = item.ID, item.Type
			for i := range items {
				items[i].IsActive = items[i].ID == activeTab
			}
		}
		if liveGroups, _ := savedGroups(lookupSliceByWorktree(session.SavedTabGroups, worktree), allItems); len(liveGroups) > 0 {
			groups = liveGroups
			activeGroup = savedString(rawActiveGroup)
			if !containsGroup(groups, activeGroup) {
				activeGroup = groups[0].ID
			}
			members := make(map[string]bool, len(items))
			for _, group := range groups {
				for _, id := range group.TabOrder {
					members[id] = true
				}
			}
			for _, item := range items {
				id := sessionTabGroupMember(item)
				if !members[id] {
					groups[0].TabOrder = append(groups[0].TabOrder, id)
					members[id] = true
				}
			}
			if saved, ok := lookupValueByWorktree(session.SavedTabGroupLayouts, worktree); ok {
				allowed := make(map[string]bool, len(groups))
				for _, group := range groups {
					allowed[group.ID] = true
				}
				layout = savedLayout(&saved, allowed)
			}
		}
	}

	sleeping := false
	var retired []orcarpc.RetiredTerminalSurface
	if c.server != nil && c.server.terminal != nil {
		sleeping, _ = c.server.terminal.hasSleepingWorkspace(worktree)
		retired = c.server.sessionTabRetirements(worktree, items)
	}
	return orcarpc.SessionTabsSnapshot{
		// Orca clients join snapshots to workspaces by exact bare worktree id
		// (`<repoId>::<path>`); the `id:` prefix is selector-only syntax.
		Worktree: strings.TrimPrefix(worktree, "id:"), PublicationEpoch: epoch, SnapshotVersion: inv.version,
		ActiveGroupID: activeGroup, ActiveTabID: activeTab, ActiveTabType: activeType,
		TabGroups: groups, TabGroupLayout: layout, Tabs: items,
		RetiredTerminalSurfaces: retired, TerminalsSleeping: sleeping,
	}
}

func (c catalog) attachLiveSurfacesToSnapshot(
	worktree string,
	items []orcarpc.SessionTabItem,
	groups []orcarpc.SessionTabGroup,
	activeGroup, activeTab, activeType string,
	paneLayouts map[string]profile.SessionTerminalLayout,
	live []liveTabTerminal,
) ([]orcarpc.SessionTabItem, []orcarpc.SessionTabGroup, string, string, string) {
	if c.server == nil && len(paneLayouts) == 0 {
		return items, groups, activeGroup, activeTab, activeType
	}

	var liveTerms []*liveTabTerminal
	for i := range live {
		lt := &live[i]
		if workspace.WorktreeIDsEqual(lt.rec.WorktreeID, worktree) {
			lt.det = resolveLiveTerminalAgentForServer(c.server, *lt.session, lt.rec)
			liveTerms = append(liveTerms, lt)
		}
	}
	materialize := live != nil && c.currentStore() != nil && c.server.terminal.host != nil
	if materialize {
		sleeping, err := c.server.terminal.hasSleepingWorkspace(worktree)
		materialize = err == nil && !sleeping
	}

	matchedHandles := make(map[string]bool, len(liveTerms))
	var priorBindings map[string]bool
	var lostBindings map[[2]string][]orcarpc.TerminalInfo
	materializePane := func(parent, leaf, title, binding string) *liveTabTerminal {
		if materialize && priorBindings == nil {
			priorBindings, lostBindings = c.server.terminal.priorTerminalTabBindings(worktree)
			materialize = priorBindings != nil
		}
		if materialize && !priorBindings[binding] {
			if spawned, rpcErr := c.materializeSavedTerminal(context.Background(), worktree, parent, leaf, title, lostBindings[[2]string{parent, leaf}]); rpcErr == nil && spawned.Handle != "" {
				return &liveTabTerminal{rec: spawned}
			}
		}
		return nil
	}
	findLive := func(matches func(orcarpc.TerminalInfo) bool) *liveTabTerminal {
		for _, lt := range liveTerms {
			if !matchedHandles[lt.rec.Handle] && matches(lt.rec) {
				return lt
			}
		}
		return nil
	}
	bind := func(item *orcarpc.SessionTabItem, matched *liveTabTerminal) {
		rec := matched.rec
		matchedHandles[rec.Handle] = true
		item.ParentTabID, item.LeafID = terminalTabIdentity(rec)
		if rec.TabID == "" && item.ParentTabID == rec.Handle && item.ID != terminalPaneRowID(item.ParentTabID, item.LeafID) {
			item.ParentTabID = item.ID
		}
		item.PtyID = firstNonempty(rec.PtyID, rec.Handle)
		item.IncarnationID, item.Terminal = rec.IncarnationID, rec.Handle
		item.Status, item.SavedOnly = "ready", false
		if item.CustomTitle == "" && rec.CustomTitle != "" {
			item.CustomTitle = rec.CustomTitle
			item.Title = rec.CustomTitle
		} else if rec.Title != "" && item.CustomTitle == "" {
			item.Title = rec.Title
		}
		item.LaunchAgent = rec.LaunchAgent
		if matched.det != nil {
			item.AgentStatus = buildTabAgentStatusEntry(matched.det, item.ParentTabID, item.LeafID, rec.Handle, worktree, rec.StartedAtMS)
			item.LaunchAgent = firstNonempty(item.LaunchAgent, matched.det.AgentType)
		}
	}
	var projected []orcarpc.SessionTabItem
	if len(paneLayouts) > 0 {
		projected = make([]orcarpc.SessionTabItem, 0, len(items)+len(paneLayouts))
	}
	for i, item := range items {
		if item.Type == "terminal" {
			saved := paneLayouts[item.ID]
			if leaves := terminalPaneLeaves(saved.Root); len(leaves) > 0 {
				start := len(projected)
				for i, leaf := range leaves {
					row := item
					if i > 0 {
						row.CustomTitle = ""
					}
					row.ParentTabID, row.LeafID = item.ID, leaf
					row.ID = terminalPaneRowID(item.ID, leaf)
					row.Title = firstNonempty(row.CustomTitle, saved.TitlesByLeafID[leaf], item.Title)
					matched := findLive(func(rec orcarpc.TerminalInfo) bool {
						parent, boundLeaf := terminalTabIdentity(rec)
						return parent == item.ID && boundLeaf == leaf
					})
					if matched == nil {
						matched = materializePane(item.ID, leaf, row.CustomTitle, item.ID+"::"+leaf)
					}
					if matched != nil {
						bind(&row, matched)
					}
					projected = append(projected, row)
				}
				rows := projected[start:]
				layout := snapshotTerminalPaneLayout(saved, rows)
				for j := range rows {
					rows[j].ParentLayout = layout
					rows[j].IsActive = item.ID == activeTab && rows[j].LeafID == layout.ActiveLeafID
					if rows[j].IsActive {
						activeTab = rows[j].ID
					}
				}
				continue
			}
			matched := findLive(func(rec orcarpc.TerminalInfo) bool {
				return rec.TabID == item.ID || rec.LeafID == item.ID || rec.Handle == item.ID
			})
			// A snapshot racing an owned PTY's exit must not start another process.
			if matched == nil {
				matched = materializePane(item.ID, item.ID, item.CustomTitle, item.ID)
			}
			if matched != nil {
				bind(&item, matched)
			}
		}
		if projected != nil {
			projected = append(projected, item)
		} else {
			items[i] = item
		}
	}
	if projected != nil {
		items = projected
	}

	if c.server != nil {
		bh := c.server.ensureBrowserHost()
		for i := range items {
			if items[i].Type != "browser" {
				continue
			}
			if items[i].DocLocation != nil {
				items[i].BrowserPageID = nil
				continue
			}
			if items[i].ActivePageID != "" && items[i].BrowserPageID == nil {
				pid := items[i].ActivePageID
				items[i].BrowserPageID = &pid
			}
			if items[i].ActivePageID != "" {
				if liveSt, ok := bh.pageState(items[i].ActivePageID); ok {
					l, gb, gf := liveSt.Loading, liveSt.CanGoBack, liveSt.CanGoForward
					items[i].Loading = &l
					items[i].CanGoBack = &gb
					items[i].CanGoForward = &gf
					if liveSt.URL != "" {
						items[i].URL = liveSt.URL
					}
					if liveSt.Title != "" && items[i].CustomTitle == "" {
						items[i].Title = liveSt.Title
					}
				}
			}
		}
	}

	// Surface any standalone live PTYs created directly via `terminal.create` for this worktree.
	for _, lt := range liveTerms {
		rec := lt.rec
		if matchedHandles[rec.Handle] {
			continue
		}
		parentID, leafID := terminalTabIdentity(rec)
		tabID := terminalPaneRowID(parentID, leafID)
		launchAg := rec.LaunchAgent
		if launchAg == "" && lt.det != nil {
			launchAg = lt.det.AgentType
		}
		items = append(items, orcarpc.SessionTabItem{
			Type:          "terminal",
			ID:            tabID,
			Title:         firstNonempty(rec.Title, "Terminal"),
			CustomTitle:   rec.CustomTitle,
			ParentTabID:   parentID,
			LeafID:        leafID,
			PtyID:         firstNonempty(rec.PtyID, rec.Handle),
			IncarnationID: rec.IncarnationID,
			Terminal:      rec.Handle,
			Status:        "ready",
			LaunchAgent:   launchAg,
			AgentStatus:   buildTabAgentStatusEntry(lt.det, parentID, leafID, rec.Handle, worktree, rec.StartedAtMS),
			IsActive:      activeTab == "" && len(items) == 0,
		})
	}

	// Surface structured `agentSession` chats belonging to this worktree if not already listed.
	if c.server != nil && c.server.agentSessions != nil {
		listedSessions := make(map[string]bool, len(items))
		c.server.agentSessions.mu.Lock()
		kept := items[:0]
		for _, it := range items {
			if rec := c.server.agentSessions.sessions[it.SessionID]; it.Type == "agent-session" && rec != nil {
				if rec.TabClosed || !workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) ||
					rec.TabID != "" && it.ID != rec.TabID {
					continue
				}
				// A saved tab names the agent the chat opened with; the chat may have switched since.
				it.Agent = firstNonempty(rec.Agent, it.Agent)
				it.UpdatedAt = rec.UpdatedAt
				listedSessions[it.SessionID] = true
			}
			kept = append(kept, it)
		}
		items = kept
		for _, rec := range c.server.agentSessions.sessions {
			if !rec.TabClosed && workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) && !listedSessions[rec.SessionID] {
				items = append(items, orcarpc.SessionTabItem{
					Type:      "agent-session",
					ID:        rec.tabID(),
					Title:     firstNonempty(rec.Title, "Chat"),
					SessionID: rec.SessionID,
					Agent:     firstNonempty(rec.Agent, "claude"),
					UpdatedAt: rec.UpdatedAt,
					IsActive:  activeTab == "" && len(items) == 0,
				})
			}
		}
		c.server.agentSessions.mu.Unlock()
	}

	if activeTab == "" && len(items) > 0 {
		activeTab = items[len(items)-1].ID
		for i := range items {
			items[i].IsActive = items[i].ID == activeTab
		}
		activeType = items[len(items)-1].Type
	}
	if len(groups) == 0 && len(items) > 0 {
		order := make([]string, len(items))
		for i, it := range items {
			id := sessionTabGroupMember(it)
			if !slices.Contains(order[:i], id) {
				order[i] = id
			}
		}
		order = slices.DeleteFunc(order, func(id string) bool { return id == "" })
		groupActive := activeTab
		for _, item := range items {
			if item.ID == activeTab {
				groupActive = sessionTabGroupMember(item)
				break
			}
		}
		groups = []orcarpc.SessionTabGroup{{
			ID:          "default",
			ActiveTabID: groupActive,
			TabOrder:    order,
		}}
		activeGroup = "default"
	}
	if len(groups) > 0 {
		members := make(map[string]bool, len(items))
		for _, group := range groups {
			for _, id := range group.TabOrder {
				members[id] = true
			}
		}
		target := 0
		for i := range groups {
			if groups[i].ID == activeGroup {
				target = i
				break
			}
		}
		for _, item := range items {
			id := sessionTabGroupMember(item)
			if !members[id] {
				groups[target].TabOrder = append(groups[target].TabOrder, id)
				members[id] = true
			}
		}
	}
	return items, groups, activeGroup, activeTab, activeType
}

func (c catalog) spawnTabTerminal(
	ctx context.Context,
	worktree string,
	tabID string,
	leafID string,
	title string,
	shellOverride string,
	command string,
	launchAgent string,
	cwdOverride string,
	extraEnv map[string]string,
) (orcarpc.TerminalInfo, *orcarpc.RPCError) {
	if c.server == nil || c.server.terminal == nil || c.server.terminal.host == nil {
		return orcarpc.TerminalInfo{}, nil
	}
	createParams := orcarpc.TerminalCreateParams{
		Worktree:    "id:" + strings.TrimPrefix(worktree, "id:"),
		Cwd:         cwdOverride,
		Shell:       shellOverride,
		Title:       title,
		Command:     command,
		LaunchAgent: launchAgent,
		TabID:       tabID,
		LeafID:      leafID,
		Env:         extraEnv,
	}
	rawParams, _ := json.Marshal(createParams)
	out, rpcErr := c.server.terminal.dispatch(ctx, nil, localrpc.Request{
		ID:     "tab-pty-" + tabID,
		Method: "terminal.create",
		Params: rawParams,
	}, c)
	if rpcErr != nil {
		return orcarpc.TerminalInfo{}, rpcErr
	}
	if m, ok := out.(map[string]any); ok {
		if rec, ok := m["terminal"].(orcarpc.TerminalInfo); ok {
			return rec, nil
		}
	}
	return orcarpc.TerminalInfo{}, nil
}

func terminalTabIdentity(rec orcarpc.TerminalInfo) (parentID, leafID string) {
	parentID = firstNonempty(rec.TabID, rec.Handle)
	return parentID, firstNonempty(rec.LeafID, parentID)
}

func (t *terminals) readTerminalTabRecord(handle string) (orcarpc.TerminalInfo, bool) {
	var rec orcarpc.TerminalInfo
	if !isSafeTerminalHandle(handle) {
		return rec, false
	}
	raw, err := os.ReadFile(filepath.Join(t.dir, handle+".json"))
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.Handle != handle {
		return orcarpc.TerminalInfo{}, false
	}
	return rec, true
}

func (t *terminals) priorTerminalTabBindings(worktree string) (map[string]bool, map[[2]string][]orcarpc.TerminalInfo) {
	entries, err := os.ReadDir(t.dir)
	if err != nil {
		return nil, nil
	}
	bound := make(map[string]bool)
	lost := make(map[[2]string][]orcarpc.TerminalInfo)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		rec, ok := t.readTerminalTabRecord(strings.TrimSuffix(entry.Name(), ".json"))
		if ok && workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) {
			parent, leaf := terminalTabIdentity(rec)
			// Compare with this shell's owner, not a newly launched worker.
			// A racing exit from a draining host must not respawn the pane.
			var hostStartedMS int64
			if t.host != nil {
				hostStartedMS = int64(t.host.ForSession(rec.Handle).Identity().StartedAtMS)
			}
			if hostStartedMS > 0 && rec.StartedAtMS > 0 && rec.StartedAtMS < hostStartedMS {
				key := [2]string{parent, leaf}
				lost[key] = append(lost[key], rec)
				continue
			}
			bound[rec.Handle], bound[parent], bound[leaf], bound[parent+"::"+leaf] = true, true, true, true
		}
	}
	return bound, lost
}

func (s *runtimeServer) applySessionTerminalExit(handle string) (string, error) {
	s.tabLifecycleMu.Lock()
	defer s.tabLifecycleMu.Unlock()
	t := s.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.readTerminalTabRecord(handle)
	if !ok {
		return "", nil // Explicit close already handled it, or no owned binding existed.
	}
	wt := rec.WorktreeID
	path := filepath.Join(t.dir, handle+".json")
	if wt != "" {
		journal, err := t.readSleepJournal(wt)
		if err != nil {
			return "", err
		}
		if journal != nil && slices.ContainsFunc(journal.Panes, func(pane sleepingTerminal) bool {
			return pane.OldHandle == handle || pane.NewHandle == handle
		}) {
			return "", nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	inventory, err := t.listSessions(ctx)
	if err != nil {
		return "", err
	}
	parent, leaf := terminalTabIdentity(rec)
	records := []orcarpc.TerminalInfo{rec}
	for _, sess := range inventory.Sessions {
		if sess.IsAlive && sess.SessionID == handle {
			return "", nil // A delayed event must not close a new incarnation of the same handle.
		}
		live, ok := t.record(sess)
		if !ok || !workspace.WorktreeIDsEqual(live.WorktreeID, wt) {
			continue
		}
		if liveParent, liveLeaf := terminalTabIdentity(live); liveParent == parent && liveLeaf == leaf {
			return "", nil // The same pane was rebound, e.g. during a completed wake.
		}
		records = append(records, live)
	}
	if wt != "" {
		if store := s.catalog.currentStore(); store != nil {
			candidates := savedTerminalPaneCloseRecords(store.Workspace(), wt, records)
			_, savedIDs, _ := selectTerminalTabClose(sessionTabCloseSelector{Terminal: handle}, candidates)
			if err := persistClosedSessionTabs(ctx, store, wt, savedIDs, records[:1]); err != nil {
				return "", err
			}
		}
		s.recordSessionTabRetirements(wt, records[:1])
	}
	_ = os.Remove(path)
	if s.agentHooks != nil {
		s.agentHooks.RevokeHandle(handle)
	}
	return wt, nil
}

func (c catalog) closeTabTerminal(ctx context.Context, rec orcarpc.TerminalInfo) *orcarpc.RPCError {
	params, _ := json.Marshal(map[string]string{"terminal": rec.Handle})
	_, rpcErr := c.server.terminal.dispatch(ctx, nil, localrpc.Request{
		ID:     "tab-close-" + rec.Handle,
		Method: "terminal.close",
		Params: params,
	}, c)
	if rpcErr != nil && rpcErr.Code != "terminal_not_found" {
		return rpcErr
	}
	return nil
}

type sessionTabRetirement struct {
	worktree string
	surface  orcarpc.RetiredTerminalSurface
}

// A later snapshot can supersede a close frame while Electron is still applying it.
// Keep the latest proofs on subsequent snapshots, including inventory and replay.
func (s *runtimeServer) recordSessionTabRetirements(worktree string, records []orcarpc.TerminalInfo) {
	if len(records) == 0 {
		return
	}
	const limit = 64 // Stock Orca's MAX_RETIRED_TERMINAL_SURFACE_PROOFS.
	s.tabSubsMu.Lock()
	defer s.tabSubsMu.Unlock()
	for _, rec := range records {
		parentID, leafID := terminalTabIdentity(rec)
		s.tabRetirements = slices.DeleteFunc(s.tabRetirements, func(retired sessionTabRetirement) bool {
			return retired.surface.Terminal == rec.Handle
		})
		if len(s.tabRetirements) == limit {
			copy(s.tabRetirements, s.tabRetirements[1:])
			s.tabRetirements = s.tabRetirements[:limit-1]
		}
		s.tabRetirements = append(s.tabRetirements, sessionTabRetirement{worktree: worktree, surface: orcarpc.RetiredTerminalSurface{
			ParentTabID: parentID, LeafID: leafID, PtyID: firstNonempty(rec.PtyID, rec.Handle),
			Terminal: rec.Handle, IncarnationID: rec.IncarnationID,
		}})
	}
}

func (s *runtimeServer) sessionTabRetirements(worktree string, items []orcarpc.SessionTabItem) []orcarpc.RetiredTerminalSurface {
	s.tabSubsMu.Lock()
	defer s.tabSubsMu.Unlock()
	var out []orcarpc.RetiredTerminalSurface
	for _, retired := range s.tabRetirements {
		if !worktreeKeyMatches(retired.worktree, worktree) {
			continue
		}
		surface := retired.surface
		if !slices.ContainsFunc(items, func(item orcarpc.SessionTabItem) bool {
			return item.Type == "terminal" && (item.Terminal == surface.Terminal ||
				item.ParentTabID == surface.ParentTabID && item.LeafID == surface.LeafID)
		}) {
			out = append(out, surface)
		}
	}
	return out
}

func (s *runtimeServer) registerSessionTabSubscriber(conn *paired.Connection, reqID, subID, worktree string, all bool, sendOverride func([]byte)) {
	if s == nil || conn == nil {
		return
	}
	sub := &sessionTabSubscriber{
		conn:         conn,
		sendOverride: sendOverride,
		reqID:        reqID,
		subID:        subID,
		worktree:     worktree,
		all:          all,
	}
	s.tabSubsMu.Lock()
	s.tabSubs = append(s.tabSubs, sub)
	s.tabSubsMu.Unlock()

	go func() {
		<-conn.Context().Done()
		s.tabSubsMu.Lock()
		kept := s.tabSubs[:0]
		for _, existing := range s.tabSubs {
			if existing != sub {
				kept = append(kept, existing)
			}
		}
		s.tabSubs = kept
		s.tabSubsMu.Unlock()
	}()
}

func (s *runtimeServer) broadcastSessionTabsUpdated(worktree string) int {
	ver, _ := s.publishSessionTabs(worktree, false)
	return ver
}

func (s *runtimeServer) publishSessionTabs(worktree string, needReply bool) (int, orcarpc.SessionTabsSnapshot) {
	if s == nil {
		return 1, orcarpc.SessionTabsSnapshot{}
	}
	ver := int(s.tabSnapVersion.Add(1))
	s.tabSubsMu.Lock()
	subs := make([]*sessionTabSubscriber, len(s.tabSubs))
	copy(subs, s.tabSubs)
	s.tabSubsMu.Unlock()
	if len(subs) == 0 {
		if needReply {
			return ver, s.catalog.savedTabsSnapshot(worktree)
		}
		return ver, orcarpc.SessionTabsSnapshot{}
	}

	var snap orcarpc.SessionTabsSnapshot
	var snapshots []orcarpc.SessionTabsSnapshot
	if slices.ContainsFunc(subs, func(sub *sessionTabSubscriber) bool { return sub.all }) {
		snap, snapshots = s.catalog.allTabSnapshots(context.Background(), worktree)
	} else {
		snap = s.catalog.savedTabsSnapshot(worktree)
	}
	var snapMap map[string]any
	if rawSnap, err := json.Marshal(snap); err == nil {
		_ = json.Unmarshal(rawSnap, &snapMap)
	}
	if snapMap == nil {
		snapMap = map[string]any{}
	}
	snapMap["type"] = "updated"
	snapMap["snapshot"] = snap

	for _, sub := range subs {
		if sub.sendOverride == nil && (sub.conn == nil || sub.conn.Context().Err() != nil) {
			continue
		}
		deliver := func(b []byte) {
			if sub.sendOverride != nil {
				sub.sendOverride(b)
				return
			}
			_ = sub.conn.SendText(sub.conn.Context(), b)
		}
		if sub.all {
			frame := make(map[string]any, len(snapMap)+1)
			for k, v := range snapMap {
				frame[k] = v
			}
			frame["subscriptionId"] = sub.subID
			frame["snapshots"] = snapshots
			updJSON, _ := json.Marshal(frame)
			b, _ := json.Marshal(orcarpc.Response{
				ID:        sub.reqID,
				OK:        true,
				Streaming: true,
				Result:    updJSON,
				Meta:      &orcarpc.EnvelopeMeta{RuntimeID: s.id},
			})
			deliver(b)
			continue
		}
		if workspace.WorktreeIDsEqual(sub.worktree, worktree) {
			frame := make(map[string]any, len(snapMap)+1)
			for k, v := range snapMap {
				frame[k] = v
			}
			frame["subscriptionId"] = sub.subID
			updJSON, _ := json.Marshal(frame)
			b, _ := json.Marshal(orcarpc.Response{
				ID:        sub.reqID,
				OK:        true,
				Streaming: true,
				Result:    updJSON,
				Meta:      &orcarpc.EnvelopeMeta{RuntimeID: s.id},
			})
			deliver(b)
		}
	}
	return ver, snap
}

func savedTabItem(
	tab profile.SessionUnifiedTab,
	files map[string]profile.SessionOpenFile,
	browsers map[string]profile.SessionBrowserTab,
	pagesByWorkspace map[string][]profile.SessionBrowserPage,
) (orcarpc.SessionTabItem, bool) {
	title := savedLabel(tab)
	custom := ""
	if tab.CustomLabel != nil {
		custom = strings.TrimSpace(*tab.CustomLabel)
	}
	item := orcarpc.SessionTabItem{ID: tab.ID, Title: title, CustomTitle: custom}
	switch tab.ContentType {
	case "terminal":
		item.Type = "terminal"
		item.SavedOnly = true
		if item.Title == "" {
			item.Title = "Terminal"
		}
		// A restored terminal is deliberately dormant: no pty, pane, parent-tab,
		// process, relay, or remote-session identity crosses profile boundaries.
		return item, true
	case "editor":
		file, ok := files[tab.EntityID]
		if !ok {
			return orcarpc.SessionTabItem{}, false
		}
		item.Type, item.FilePath, item.RelativePath, item.Mode = "file", file.FilePath, file.RelativePath, "edit"
		if file.Language == "markdown" {
			item.Type = "markdown"
		}
		if item.Title == "" {
			item.Title = filepath.Base(firstNonempty(file.RelativePath, file.FilePath))
		}
		return item, true
	case "diff":
		diffSource, rel, ok := parseDiffTabEntityID(tab.EntityID)
		if !ok {
			return orcarpc.SessionTabItem{}, false
		}
		filePath := ""
		language := ""
		if file, hasFile := files[tab.EntityID]; hasFile {
			filePath = file.FilePath
			if file.RelativePath != "" {
				rel = file.RelativePath
			}
			language = file.Language
		} else {
			for _, f := range files {
				if f.RelativePath == rel {
					filePath = f.FilePath
					language = f.Language
					break
				}
			}
		}
		ext := strings.ToLower(filepath.Ext(rel))
		item.Type = "file"
		if language == "markdown" || ext == ".md" || ext == ".markdown" || ext == ".mdx" {
			item.Type = "markdown"
		}
		item.FilePath = filePath
		item.RelativePath = rel
		item.Mode = "diff"
		item.DiffSource = diffSource
		if item.Title == "" {
			item.Title = filepath.Base(firstNonempty(rel, filePath))
		}
		return item, true
	case "browser":
		browser, ok := browsers[tab.EntityID]
		if !ok {
			return orcarpc.SessionTabItem{}, false
		}
		item.Type = "browser"
		item.BrowserWorkspaceID = browser.ID
		item.URL = browser.URL
		if browser.DocLocation != nil {
			item.DocLocation = &orcarpc.BrowserDocLocation{
				Kind:       browser.DocLocation.Kind,
				WorktreeID: browser.DocLocation.WorktreeID,
				FilePath:   browser.DocLocation.FilePath,
			}
		}
		if pages := pagesByWorkspace[browser.ID]; len(pages) > 0 {
			item.Pages = make([]orcarpc.BrowserPageItem, 0, len(pages))
			activePageID := ""
			if browser.ActivePageID != nil {
				activePageID = *browser.ActivePageID
			}
			for _, pg := range pages {
				var dl *orcarpc.BrowserDocLocation
				if pg.DocLocation != nil {
					dl = &orcarpc.BrowserDocLocation{
						Kind:       pg.DocLocation.Kind,
						WorktreeID: pg.DocLocation.WorktreeID,
						FilePath:   pg.DocLocation.FilePath,
					}
				}
				item.Pages = append(item.Pages, orcarpc.BrowserPageItem{
					ID:          pg.ID,
					WorkspaceID: pg.WorkspaceID,
					WorktreeID:  pg.WorktreeID,
					URL:         pg.URL,
					Title:       pg.Title,
					DocLocation: dl,
				})
				if (activePageID != "" && pg.ID == activePageID) || (activePageID == "" && len(item.Pages) == 1) {
					item.ActivePageID = pg.ID
					if pg.URL != "" || dl != nil {
						item.URL = pg.URL
						item.DocLocation = dl
					}
					if title == "" && pg.Title != "" {
						item.Title = pg.Title
					}
				}
			}
			// Fallback cleanly to the first page if ActivePageID was stale or unset across multiple pages.
			if item.ActivePageID == "" && len(item.Pages) > 0 {
				firstPg := item.Pages[0]
				item.ActivePageID = firstPg.ID
				if firstPg.URL != "" || firstPg.DocLocation != nil {
					item.URL = firstPg.URL
					item.DocLocation = firstPg.DocLocation
				}
				if title == "" && firstPg.Title != "" {
					item.Title = firstPg.Title
				}
			}
		}
		if item.Title == "" {
			docName := ""
			if item.DocLocation != nil {
				docName = filepath.Base(item.DocLocation.FilePath)
			}
			item.Title = firstNonempty(browser.Title, browser.Label, docName, item.URL, "Browser")
		}
		f := false
		item.Loading = &f
		item.CanGoBack = &f
		item.CanGoForward = &f
		if item.DocLocation == nil && item.ActivePageID != "" {
			pid := item.ActivePageID
			item.BrowserPageID = &pid
		}
		return item, true
	case "agent-session":
		if tab.Agent == "" {
			return orcarpc.SessionTabItem{}, false
		}
		item.Type, item.SessionID, item.Agent = "agent-session", tab.EntityID, tab.Agent
		if item.Title == "" {
			item.Title = "Chat"
		}
		return item, true
	default:
		return orcarpc.SessionTabItem{}, false
	}
}

func hydrateWorktreeFromLocalHostSession(sess map[string]json.RawMessage, rawByHost json.RawMessage, wt string) {
	if len(rawByHost) == 0 {
		return
	}
	var byHost map[string]json.RawMessage
	if json.Unmarshal(rawByHost, &byHost) != nil || len(byHost["local"]) == 0 {
		return
	}
	var unified map[string][]profile.SessionUnifiedTab
	_ = json.Unmarshal(sess["unifiedTabs"], &unified)
	for k := range unified {
		if worktreeKeyMatches(k, wt) {
			return
		}
	}
	localSess := parseRawSessionMap(byHost["local"])
	copyKeySlice := func(field string) {
		var srcMap map[string]json.RawMessage
		if json.Unmarshal(localSess[field], &srcMap) != nil || len(srcMap) == 0 {
			return
		}
		var dstMap map[string]json.RawMessage
		_ = json.Unmarshal(sess[field], &dstMap)
		if dstMap == nil {
			dstMap = make(map[string]json.RawMessage)
		}
		copied := false
		for k, v := range srcMap {
			if worktreeKeyMatches(k, wt) {
				dstMap[wt] = v
				copied = true
				break
			}
		}
		if copied {
			sess[field], _ = json.Marshal(dstMap)
		}
	}
	for _, f := range []string{"unifiedTabs", "tabsByWorktree", "tabGroups", "tabGroupLayouts", "openFilesByWorktree", "browserTabsByWorktree"} {
		copyKeySlice(f)
	}
}

func (c catalog) mutateActivateTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before mutating tabs")
	}
	var p struct {
		Worktree      string `json:"worktree"`
		TabID         string `json:"tabId"`
		LeafID        string `json:"leafId"`
		Navigation    string `json:"navigation"`
		NotifyClients *bool  `json:"notifyClients"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || p.TabID == "" {
		return nil, rpcError("invalid_argument", "worktree and tabId are required")
	}
	// Ignore late activate calls for a tab that was already closed concurrently.
	curSnap := c.selectedTabsSnapshot(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	wt := curSnap.Worktree
	// A desktop mounts each mirrored leaf with caller-only activation. Do not
	// persist host focus or send a whole new inventory for each attachment.
	if p.Navigation == "caller" || (p.Navigation == "" && p.NotifyClients != nil && !*p.NotifyClients) {
		selectCallerTab(&curSnap, p.TabID, p.LeafID)
		return curSnap, nil
	}
	tabExists := false
	targetParentTabID := ""
	targetLeafID := ""
	for _, it := range curSnap.Tabs {
		chatAlias := it.Type == "agent-session" && it.SessionID != "" && p.TabID == "agent-session:"+it.SessionID
		if (chatAlias || it.ID == p.TabID || it.ParentTabID == p.TabID || it.Terminal == p.TabID || it.PtyID == p.TabID || it.LeafID == p.TabID) &&
			(p.LeafID == "" || p.LeafID == it.LeafID) {
			tabExists = true
			if it.ParentLayout != nil && it.ParentTabID != "" && it.LeafID != "" && (p.LeafID != "" || p.TabID != it.ParentTabID) {
				targetParentTabID = it.ParentTabID
				targetLeafID = it.LeafID
			}
			p.TabID = sessionTabGroupMember(it)
			break
		}
	}
	if !tabExists {
		return curSnap, nil
	}
	// A chat belongs to no saved group until it is first selected: the
	// inventory only shows it in one. Its group must record it then, or the
	// group keeps showing the tab that was selected before.
	shownGroup := ""
	for _, group := range curSnap.TabGroups {
		if slicesContainsStr(group.TabOrder, p.TabID) {
			shownGroup = group.ID
			break
		}
	}

	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)
		setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, p.TabID)

		var groups map[string][]profile.SessionTabGroup
		_ = json.Unmarshal(sess["tabGroups"], &groups)
		if groups != nil {
			saved := slices.IndexFunc(groups[wt], func(group profile.SessionTabGroup) bool {
				return slicesContainsStr(group.TabOrder, p.TabID)
			})
			if saved < 0 {
				saved = slices.IndexFunc(groups[wt], func(group profile.SessionTabGroup) bool { return group.ID == shownGroup })
				if saved >= 0 {
					groups[wt][saved].TabOrder = append(groups[wt][saved].TabOrder, p.TabID)
				}
			}
			if saved >= 0 {
				tid := p.TabID
				groups[wt][saved].ActiveTabID = &tid
				setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groups[wt][saved].ID)
			}
			sess["tabGroups"], _ = json.Marshal(groups)
		}
		if targetParentTabID != "" && targetLeafID != "" {
			layouts := decodeTerminalPaneLayouts(sess)
			entityID := ""
			var unified map[string][]profile.SessionUnifiedTab
			_ = json.Unmarshal(sess["unifiedTabs"], &unified)
			for _, tab := range lookupSliceByWorktree(unified, wt) {
				if tab.ID == targetParentTabID && tab.EntityID != "" {
					entityID = tab.EntityID
					break
				}
			}
			layoutKey := targetParentTabID
			raw := layouts[layoutKey]
			if raw == nil && entityID != "" && layouts[entityID] != nil {
				layoutKey = entityID
				raw = layouts[layoutKey]
			}
			if raw == nil {
				var byHost map[string]json.RawMessage
				_ = json.Unmarshal(cur["workspaceSessionsByHostId"], &byHost)
				local := decodeTerminalPaneLayouts(parseRawSessionMap(byHost["local"]))
				if local[targetParentTabID] != nil {
					layoutKey = targetParentTabID
					raw = local[layoutKey]
				} else if entityID != "" && local[entityID] != nil {
					layoutKey = entityID
					raw = local[layoutKey]
				}
			}
			if raw != nil {
				var layout profile.SessionTerminalLayout
				if json.Unmarshal(raw, &layout) == nil && layout.ActiveLeafID != targetLeafID && slices.Contains(terminalPaneLeaves(layout.Root), targetLeafID) {
					layout.ActiveLeafID = targetLeafID
					layouts[layoutKey] = encodeTerminalPaneLayout(raw, layout)
					sess[terminalLayoutsField], _ = json.Marshal(layouts)
				}
			}
		}
		encoded, mErr := json.Marshal(sess)
		if mErr == nil && bytes.Equal(encoded, cur["workspaceSession"]) {
			return nil, nil
		}
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if c.server != nil {
		_, snap := c.server.publishSessionTabs(wt, true)
		return snap, nil
	}
	return c.savedTabsSnapshot(wt), nil
}

func selectCallerTab(snap *orcarpc.SessionTabsSnapshot, tabID, leafID string) {
	for _, tab := range snap.Tabs {
		if tab.ID != tabID && tab.ParentTabID != tabID && tab.LeafID != tabID && tab.Terminal != tabID {
			continue
		}
		if leafID != "" && tab.LeafID != leafID {
			continue
		}
		snap.ActiveTabID, snap.ActiveTabType = tab.ID, tab.Type
		for i := range snap.Tabs {
			snap.Tabs[i].IsActive = snap.Tabs[i].ID == tab.ID
		}
		for i := range snap.TabGroups {
			group := &snap.TabGroups[i]
			if member := sessionTabGroupMember(tab); slicesContainsStr(group.TabOrder, member) {
				snap.ActiveGroupID, group.ActiveTabID = group.ID, member
				break
			}
		}
		return
	}
}

func worktreeKeyMatches(k, wt string) bool {
	return k == wt || workspace.WorktreeIDsEqual(k, wt)
}

func purgeClosedTabFromRawSession(sess map[string]json.RawMessage, wt string, targetIDs map[string]bool) []string {
	closedSet := make(map[string]bool, len(targetIDs)+2)
	for id := range targetIDs {
		closedSet[id] = true
	}
	var closedEntities []string
	addClosed := func(id string) {
		if id != "" {
			closedSet[id] = true
			closedEntities = append(closedEntities, id)
		}
	}

	var unified map[string][]profile.SessionUnifiedTab
	remainingUnifiedForWT := 0
	if json.Unmarshal(sess["unifiedTabs"], &unified) == nil && unified != nil {
		for k, list := range unified {
			if !worktreeKeyMatches(k, wt) {
				continue
			}
			kept := make([]profile.SessionUnifiedTab, 0, len(list))
			for _, u := range list {
				if closedSet[u.ID] || closedSet[u.EntityID] {
					addClosed(u.ID)
					addClosed(u.EntityID)
					continue
				}
				kept = append(kept, u)
			}
			unified[k] = kept
			remainingUnifiedForWT += len(kept)
		}
		sess["unifiedTabs"], _ = json.Marshal(unified)
	}

	for _, termField := range []string{"tabsByWorktree", "tabs"} {
		var terms map[string][]profile.SessionTerminalTab
		if json.Unmarshal(sess[termField], &terms) == nil && terms != nil {
			changed := false
			for k, list := range terms {
				if !worktreeKeyMatches(k, wt) {
					continue
				}
				kept := make([]profile.SessionTerminalTab, 0, len(list))
				for _, t := range list {
					if closedSet[t.ID] {
						addClosed(t.ID)
						changed = true
						continue
					}
					kept = append(kept, t)
				}
				if changed {
					terms[k] = kept
				}
			}
			if changed {
				sess[termField], _ = json.Marshal(terms)
			}
		}
	}

	var openFiles map[string][]profile.SessionOpenFile
	if json.Unmarshal(sess["openFilesByWorktree"], &openFiles) == nil && openFiles != nil {
		var currentUnified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &currentUnified)
		stillReferenced := func(wtKey, filePath, relPath string) bool {
			for uk, tabs := range currentUnified {
				if !worktreeKeyMatches(uk, wtKey) {
					continue
				}
				for _, ut := range tabs {
					if ut.EntityID == filePath {
						return true
					}
					if ut.ContentType == "diff" {
						if _, dRel, ok := parseDiffTabEntityID(ut.EntityID); ok && dRel == relPath {
							return true
						}
					}
				}
			}
			return false
		}
		changed := false
		for k, list := range openFiles {
			if !worktreeKeyMatches(k, wt) {
				continue
			}
			kept := make([]profile.SessionOpenFile, 0, len(list))
			for _, f := range list {
				if (closedSet[f.FilePath] || closedSet[f.RelativePath]) && !stillReferenced(k, f.FilePath, f.RelativePath) {
					changed = true
					continue
				}
				kept = append(kept, f)
			}
			if changed {
				openFiles[k] = kept
			}
		}
		if changed {
			sess["openFilesByWorktree"], _ = json.Marshal(openFiles)
		}
	}

	var browsers map[string][]profile.SessionBrowserTab
	var removedBrowserWorkspaces []string
	if json.Unmarshal(sess["browserTabsByWorktree"], &browsers) == nil && browsers != nil {
		changed := false
		for k, list := range browsers {
			if !worktreeKeyMatches(k, wt) {
				continue
			}
			kept := make([]profile.SessionBrowserTab, 0, len(list))
			for _, b := range list {
				if closedSet[b.ID] {
					removedBrowserWorkspaces = append(removedBrowserWorkspaces, b.ID)
					changed = true
					continue
				}
				kept = append(kept, b)
			}
			if changed {
				browsers[k] = kept
			}
		}
		if changed {
			sess["browserTabsByWorktree"], _ = json.Marshal(browsers)
		}
	}
	if len(removedBrowserWorkspaces) > 0 {
		var pages map[string][]profile.SessionBrowserPage
		if json.Unmarshal(sess["browserPagesByWorkspace"], &pages) == nil && pages != nil {
			for _, wsID := range removedBrowserWorkspaces {
				for _, pg := range pages[wsID] {
					addClosed(pg.ID)
				}
				delete(pages, wsID)
			}
			sess["browserPagesByWorkspace"], _ = json.Marshal(pages)
		}
	}

	var nextFallbackTabID string
	var groups map[string][]profile.SessionTabGroup
	if json.Unmarshal(sess["tabGroups"], &groups) == nil && groups != nil {
		for k := range groups {
			if !worktreeKeyMatches(k, wt) {
				continue
			}
			for gi := range groups[k] {
				order := make([]string, 0, len(groups[k][gi].TabOrder))
				for _, id := range groups[k][gi].TabOrder {
					if !closedSet[id] {
						order = append(order, id)
					}
				}
				groups[k][gi].TabOrder = order
				if groups[k][gi].ActiveTabID != nil && closedSet[*groups[k][gi].ActiveTabID] {
					if len(order) > 0 {
						next := order[len(order)-1]
						groups[k][gi].ActiveTabID = &next
						nextFallbackTabID = next
					} else {
						groups[k][gi].ActiveTabID = nil
					}
				} else if nextFallbackTabID == "" && groups[k][gi].ActiveTabID != nil {
					nextFallbackTabID = *groups[k][gi].ActiveTabID
				}
			}
		}
		sess["tabGroups"], _ = json.Marshal(groups)
	}

	var activeByWT map[string]string
	if json.Unmarshal(sess["activeTabIdByWorktree"], &activeByWT) == nil && activeByWT != nil {
		changed := false
		for k, act := range activeByWT {
			if worktreeKeyMatches(k, wt) && closedSet[act] {
				if nextFallbackTabID != "" {
					activeByWT[k] = nextFallbackTabID
				} else {
					delete(activeByWT, k)
				}
				changed = true
			}
		}
		if changed {
			sess["activeTabIdByWorktree"], _ = json.Marshal(activeByWT)
		}
	}

	var activeBrowserByWT map[string]string
	if json.Unmarshal(sess["activeBrowserTabIdByWorktree"], &activeBrowserByWT) == nil && activeBrowserByWT != nil {
		changed := false
		for k, act := range activeBrowserByWT {
			if worktreeKeyMatches(k, wt) && closedSet[act] {
				delete(activeBrowserByWT, k)
				changed = true
			}
		}
		if changed {
			sess["activeBrowserTabIdByWorktree"], _ = json.Marshal(activeBrowserByWT)
		}
	}

	if nextFallbackTabID == "" {
		var activeTypeByWT map[string]string
		if json.Unmarshal(sess["activeTabTypeByWorktree"], &activeTypeByWT) == nil && activeTypeByWT != nil {
			changed := false
			for k := range activeTypeByWT {
				if worktreeKeyMatches(k, wt) && remainingUnifiedForWT == 0 {
					delete(activeTypeByWT, k)
					changed = true
				}
			}
			if changed {
				sess["activeTabTypeByWorktree"], _ = json.Marshal(activeTypeByWT)
			}
		}
	}

	if topAct := savedString(sess["activeTabId"]); topAct != "" && closedSet[topAct] {
		if nextFallbackTabID != "" {
			sess["activeTabId"], _ = json.Marshal(nextFallbackTabID)
		} else {
			sess["activeTabId"] = json.RawMessage("null")
		}
	}

	return closedEntities
}

type sessionTabCloseSelector struct {
	Worktree         string `json:"worktree"`
	TabID            string `json:"tabId"`
	LeafID           string `json:"leafId"`
	Terminal         string `json:"terminal"`
	PtyID            string `json:"ptyId"`
	PublicationEpoch string `json:"publicationEpoch"`
}

// The wire can address a whole parent, a parent::leaf row, or an exact handle.
// A parent remains durable while an unselected leaf still belongs to it.
func selectTerminalTabClose(p sessionTabCloseSelector, records []orcarpc.TerminalInfo) (closing []orcarpc.TerminalInfo, savedIDs map[string]bool, stale bool) {
	// On a whole-parent close the handle is an optimistic guard, not a leaf
	// selector. A scoped leaf or a direct handle instead targets one pane.
	handleMatches := func(rec orcarpc.TerminalInfo) bool {
		return (p.Terminal == "" || p.Terminal == rec.Handle) &&
			(p.PtyID == "" || p.PtyID == rec.PtyID || p.PtyID == rec.Handle)
	}
	guardedParent := p.TabID != "" && p.LeafID == "" && (p.Terminal != "" || p.PtyID != "") &&
		slices.ContainsFunc(records, func(rec orcarpc.TerminalInfo) bool {
			parent, _ := terminalTabIdentity(rec)
			return parent == p.TabID && handleMatches(rec)
		})
	remaining := make(map[string]int)
	var foundTab bool
	for _, rec := range records {
		parent, leaf := terminalTabIdentity(rec)
		remaining[parent]++
		tabMatches := p.TabID == parent || p.TabID == parent+"::"+leaf ||
			p.TabID == leaf || p.TabID == rec.Handle || (rec.PtyID != "" && p.TabID == rec.PtyID)
		foundTab = foundTab || tabMatches
		if (guardedParent && parent == p.TabID) ||
			((p.TabID == "" || tabMatches) && (p.LeafID == "" || p.LeafID == leaf) && handleMatches(rec)) {
			closing = append(closing, rec)
			remaining[parent]--
		}
	}
	savedIDs = make(map[string]bool)
	if len(closing) == 0 {
		if foundTab {
			// A different leaf or a replacement handle now owns this parent.
			return nil, nil, true
		}
		for _, id := range []string{p.TabID, p.LeafID, p.Terminal, p.PtyID} {
			if id != "" {
				savedIDs[id] = true
			}
		}
		return closing, savedIDs, false
	}
	for _, rec := range closing {
		parent, leaf := terminalTabIdentity(rec)
		if remaining[parent] == 0 {
			for _, id := range []string{parent, leaf, rec.Handle, rec.PtyID} {
				if id != "" {
					savedIDs[id] = true
				}
			}
		}
		if leaf != parent {
			savedIDs[parent+"::"+leaf] = true
		}
	}
	return closing, savedIDs, false
}

func (c catalog) mutateCloseTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before closing tabs")
	}
	var p sessionTabCloseSelector
	if json.Unmarshal(rawParams, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid tab close parameters")
	}
	p.Worktree, p.TabID, p.LeafID = strings.TrimSpace(p.Worktree), strings.TrimSpace(p.TabID), strings.TrimSpace(p.LeafID)
	p.Terminal, p.PtyID = strings.TrimSpace(p.Terminal), strings.TrimSpace(p.PtyID)
	selector := strings.TrimPrefix(p.Worktree, "id:")
	if selector == "" || p.TabID == "" && p.Terminal == "" && p.PtyID == "" && p.LeafID == "" {
		return nil, rpcError("invalid_argument", "worktree and a tab, leaf, or terminal ID are required")
	}
	wt := c.canonicalSavedWorktreeKey(selector)
	applied, closeErr := c.retireSessionTab(ctx, store, wt, p, true)
	if !applied {
		return nil, closeErr
	}
	epoch := firstNonempty(p.PublicationEpoch, "saved")
	snapVer := 1
	if c.server != nil {
		epoch = "gorca:" + c.server.id
		snapVer = c.server.broadcastSessionTabsUpdated(wt)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return map[string]any{
		"closed":              true,
		"retirementConfirmed": true,
		"publicationEpoch":    epoch,
		"snapshotVersion":     snapVer,
	}, nil
}

func (c catalog) retireSessionTab(ctx context.Context, store *profile.Store, wt string, p sessionTabCloseSelector, allowChat bool) (bool, *orcarpc.RPCError) {
	if c.server != nil {
		// Snapshot construction can materialize saved terminals. It must not
		// race a close and respawn a row from pre-close saved state.
		c.server.tabLifecycleMu.Lock()
		defer c.server.tabLifecycleMu.Unlock()
	}
	var records []orcarpc.TerminalInfo
	var journal *terminalSleepJournal
	if c.server != nil && c.server.terminal != nil {
		var err error
		journal, err = c.server.terminal.readSleepJournal(wt)
		if err != nil {
			return false, rpcError("runtime_error", "Could not read workspace sleep state")
		}
	}
	if c.server != nil && c.server.terminal.hasLiveHost() {
		terms := c.server.terminal
		sessions, err := terms.listSessions(ctx)
		if err != nil {
			return false, ptyFailure(err)
		}
		for _, sess := range sessions.Sessions {
			if rec, ok := terms.record(sess); ok && workspace.WorktreeIDsEqual(rec.WorktreeID, wt) {
				records = append(records, rec)
			}
		}
	}
	candidates := savedTerminalPaneCloseRecords(store.Workspace(), wt, terminalPaneCloseRecords(journal, records))
	closing, savedIDs, stale := selectTerminalTabClose(p, candidates)
	if stale {
		return false, rpcError("terminal_not_found", "The selected terminal pane is no longer attached to this tab")
	}
	var chats *agentSessionManager
	if allowChat && c.server != nil && len(closing) == 0 {
		chats = c.server.agentSessions
		if chats != nil {
			sessionID, stale := chats.chatTabCloseTarget(wt, p.TabID)
			if stale {
				return false, rpcError("stale_tab", "The chat tab was already closed or reopened")
			}
			if sessionID != "" && chats.botChatLive(sessionID) {
				// A bot's chat is no workspace tab: Bots opens it, and only Bots closes it.
				return false, rpcError("bot_chat_not_a_tab", "A bot's chat is closed from Bots, not as a workspace tab")
			}
			if sessionID != "" {
				if p.LeafID != "" || p.Terminal != "" || p.PtyID != "" {
					return false, rpcError("invalid_argument", "A chat close must address the tab, not a terminal pane")
				}
				savedIDs[sessionID] = true
			} else if p.LeafID != "" || p.Terminal != "" || p.PtyID != "" {
				chats = nil
			}
		}
	}
	if err := persistClosedSessionTabs(ctx, store, wt, savedIDs, closing); err != nil {
		return false, rpcError("runtime_error", err.Error())
	}
	if c.server != nil && c.server.terminal != nil {
		if err := c.server.terminal.discardSleepingTabs(wt, savedIDs, closing); err != nil {
			return true, rpcError("runtime_error", "Could not remove the saved sleeping terminal")
		}
	}

	var closed []orcarpc.TerminalInfo
	var closeErr *orcarpc.RPCError
	for _, rec := range closing {
		if !slices.ContainsFunc(records, func(live orcarpc.TerminalInfo) bool { return live.Handle == rec.Handle }) {
			continue
		}
		if rpcErr := c.closeTabTerminal(ctx, rec); rpcErr != nil {
			if closeErr == nil {
				closeErr = rpcErr
			}
		} else {
			closed = append(closed, rec)
		}
	}
	if chats != nil {
		if err := chats.retireTabChats(wt, savedIDs); err != nil && closeErr == nil {
			closeErr = rpcError("runtime_error", "Could not save the closed chat: "+err.Error())
		}
	}

	if c.server != nil {
		c.server.recordSessionTabRetirements(wt, closed)
		closedIDs := make([]string, 0, len(savedIDs))
		for id := range savedIDs {
			closedIDs = append(closedIDs, id)
		}
		c.server.ensureBrowserHost().onPagesClosed(closedIDs)
	}
	return true, closeErr
}

func persistClosedSessionTabs(ctx context.Context, store *profile.Store, wt string, ids map[string]bool, closing []orcarpc.TerminalInfo) error {
	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		purge := func(raw json.RawMessage) (json.RawMessage, error) {
			sess := parseRawSessionMap(raw)
			pruneClosedTerminalPanes(sess, wt, ids, closing)
			for _, id := range purgeClosedTabFromRawSession(sess, wt, ids) {
				ids[id] = true
			}
			return json.Marshal(sess)
		}
		sess, err := purge(cur["workspaceSession"])
		if err != nil {
			return nil, err
		}
		updates := map[string]json.RawMessage{"workspaceSession": sess}
		var byHost map[string]json.RawMessage
		if json.Unmarshal(cur["workspaceSessionsByHostId"], &byHost) == nil && len(byHost["local"]) > 0 {
			byHost["local"], err = purge(byHost["local"])
			if err != nil {
				return nil, err
			}
			updates["workspaceSessionsByHostId"], err = json.Marshal(byHost)
		}
		return updates, err
	})
	return err
}

func (c catalog) mutateCreateTerminalTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	return c.createTerminalTabWithFallbackTitle(ctx, rawParams, "")
}

func (c catalog) createTerminalTabWithFallbackTitle(ctx context.Context, rawParams json.RawMessage, fallbackTitle string) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before creating tabs")
	}
	var p struct {
		Worktree              string            `json:"worktree"`
		TargetGroupID         string            `json:"targetGroupId"`
		SplitDirection        string            `json:"splitDirection"`
		AfterTabID            string            `json:"afterTabId"`
		AfterLeafID           string            `json:"afterLeafId"`
		Command               string            `json:"command"`
		Shell                 string            `json:"shell"`
		Cwd                   string            `json:"cwd"`
		Title                 string            `json:"title"`
		Agent                 string            `json:"agent"`
		LaunchAgent           string            `json:"launchAgent"`
		Launch                agentLaunchPicks  `json:"launch"`
		ResumeAutomationRunID string            `json:"resumeAutomationRunId"`
		Env                   map[string]string `json:"env"`
		Activate              *bool             `json:"activate"`
		Select                *bool             `json:"select"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree is required")
	}
	if (p.SplitDirection != "" || p.AfterLeafID != "") &&
		(p.AfterTabID == "" || p.SplitDirection != "horizontal" && p.SplitDirection != "vertical") {
		return nil, rpcError("invalid_argument", "split requires a source tab and horizontal or vertical direction")
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))
	makeActive := true
	if p.Activate != nil || p.Select != nil {
		act := p.Activate != nil && *p.Activate
		sel := p.Select != nil && *p.Select
		makeActive = act || sel
	}

	reqAgent := strings.TrimSpace(firstNonempty(p.LaunchAgent, p.Agent))
	cmdStr := strings.TrimSpace(p.Command)
	explicitTitle := strings.TrimSpace(p.Title)
	resumeRunID := strings.TrimSpace(p.ResumeAutomationRunID)
	var resumeAuto *Automation
	if resumeRunID != "" {
		if c.server != nil && c.server.automations != nil {
			c.server.automations.terminalOwnershipMu.Lock()
			defer c.server.automations.terminalOwnershipMu.Unlock()
		}
		existingOut, resolvedAgent, resolvedCmd, resolvedShell, resolvedCwd, resolvedTitle, resolvedEnv, matchedAuto, rpcErr := c.prepareResumeAutomationRunTab(ctx, store, wt, resumeRunID, reqAgent, p.Shell, p.Cwd, p.Title, p.Env, makeActive)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if existingOut != nil {
			return existingOut, nil
		}
		reqAgent = resolvedAgent
		if resolvedCmd != "" {
			cmdStr = resolvedCmd
		}
		p.Shell = resolvedShell
		p.Cwd = resolvedCwd
		if explicitTitle == "" {
			fallbackTitle = resolvedTitle
		}
		p.Env = resolvedEnv
		resumeAuto = matchedAuto
	}

	tabID, _ := orcad.NewUUIDv4()
	entityID, _ := orcad.NewUUIDv4()
	nowMS := float64(time.Now().UnixMilli())

	if cmdStr == "" && reqAgent != "" {
		var rpcErr *orcarpc.RPCError
		dataRoot := ""
		if c.server != nil {
			dataRoot = c.server.root
		}
		cmdStr, p.Shell, p.Env, rpcErr = pickedAgentCommand(reqAgent, p.Launch, p.Shell, p.Env, dataRoot)
		if rpcErr != nil {
			return nil, rpcErr
		}
	}
	if fallbackTitle == "" {
		if reqAgent != "" {
			fallbackTitle = strings.ToUpper(reqAgent[:1]) + reqAgent[1:]
		} else {
			fallbackTitle = "Terminal"
		}
	}
	if p.AfterLeafID != "" {
		item, rpcErr := c.createTerminalPaneSplit(ctx, store, wt, p.AfterTabID, p.AfterLeafID, p.SplitDirection, orcarpc.TerminalCreateParams{
			LeafID: tabID, Title: explicitTitle, Shell: p.Shell, Command: cmdStr, LaunchAgent: reqAgent, Cwd: p.Cwd, Env: p.Env,
		}, fallbackTitle, makeActive)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{
			"tab": item, "publicationEpoch": "gorca:" + c.server.id, "snapshotVersion": c.server.broadcastSessionTabsUpdated(wt),
		}, nil
	}

	// Read before the new terminal is live: it would be shown in a group too.
	var shownGroups []orcarpc.SessionTabGroup
	if p.SplitDirection != "" {
		shownGroups = c.selectedTabsSnapshot(ctx, wt).TabGroups
	}

	// Spawn a live PTY immediately when the runtime's native terminal host is running!
	var spawned orcarpc.TerminalInfo
	if c.server != nil && c.server.terminal != nil && c.server.terminal.host != nil {
		var ptyErr *orcarpc.RPCError
		spawned, ptyErr = c.spawnTabTerminal(ctx, wt, tabID, tabID, explicitTitle, p.Shell, cmdStr, reqAgent, p.Cwd, p.Env)
		if ptyErr != nil {
			return nil, ptyErr
		}
		if spawned.Handle != "" {
			entityID = spawned.Handle
		}
	}

	var savedCustom *string
	if spawned.Handle == "" && explicitTitle != "" {
		savedCustom = &explicitTitle
	}
	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)
		var groupID string
		if p.SplitDirection == "" {
			groupID = ensureWorktreeGroup(sess, wt, p.TargetGroupID, tabID, makeActive)
		} else {
			if err := splitTerminalGroup(sess, wt, p.AfterTabID, tabID, p.SplitDirection, shownGroups); err != nil {
				return nil, err
			}
			groupID = tabID
		}

		var terms map[string][]profile.SessionTerminalTab
		_ = json.Unmarshal(sess["tabsByWorktree"], &terms)
		if terms == nil {
			terms = make(map[string][]profile.SessionTerminalTab)
		}
		terms[wt] = append(terms[wt], profile.SessionTerminalTab{
			ID:          entityID,
			WorktreeID:  wt,
			Title:       fallbackTitle,
			CustomTitle: savedCustom,
		})
		sess["tabsByWorktree"], _ = json.Marshal(terms)

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		if unified == nil {
			unified = make(map[string][]profile.SessionUnifiedTab)
		}
		unified[wt] = append(unified[wt], profile.SessionUnifiedTab{
			ID:          tabID,
			EntityID:    entityID,
			GroupID:     groupID,
			WorktreeID:  wt,
			ContentType: "terminal",
			Label:       fallbackTitle,
			CustomLabel: savedCustom,
			SortOrder:   float64(len(unified[wt])),
			CreatedAt:   nowMS,
		})
		sess["unifiedTabs"], _ = json.Marshal(unified)
		if makeActive {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, tabID)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groupID)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, "terminal")
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		if spawned.Handle != "" {
			_ = c.closeTabTerminal(ctx, spawned)
		}
		return nil, rpcError("runtime_error", err.Error())
	}

	epoch := "saved"
	snapVer := 1
	if c.server != nil {
		if resumeRunID != "" && spawned.Handle != "" {
			if err := c.bindResumedAutomationRunTab(ctx, store, resumeRunID, spawned.Handle, tabID+":"+tabID, resumeAuto); err != nil {
				// The new terminal is open and unowned by automation if its history link could not be saved.
				c.server.logDiag("automation_resume_link_failed", map[string]any{"runId": resumeRunID, "error": err.Error()})
			}
		}
		epoch = "gorca:" + c.server.id
		snapVer = c.server.broadcastSessionTabsUpdated(wt)
	}

	tabItem := orcarpc.SessionTabItem{
		Type:        "terminal",
		ID:          tabID,
		Title:       firstNonempty(explicitTitle, spawned.Title, fallbackTitle),
		CustomTitle: explicitTitle,
		LaunchAgent: normalizeAgentSlug(reqAgent),
		IsActive:    makeActive,
	}
	if spawned.Handle != "" {
		tabItem.ParentTabID = tabID
		tabItem.LeafID = tabID
		tabItem.PtyID = spawned.Handle
		tabItem.IncarnationID = spawned.IncarnationID
		tabItem.Terminal = spawned.Handle
		tabItem.Status = "ready"
		if tabItem.LaunchAgent != "" {
			tabItem.AgentStatus = buildTabAgentStatusEntry(&detectedTerminalAgent{
				AgentType: tabItem.LaunchAgent,
				State:     "working",
			}, tabID, tabID, spawned.Handle, wt, spawned.StartedAtMS)
		}
	} else {
		tabItem.SavedOnly = true
	}

	return map[string]any{
		"tab":              tabItem,
		"publicationEpoch": epoch,
		"snapshotVersion":  snapVer,
	}, nil
}

func (c catalog) prepareResumeAutomationRunTab(
	ctx context.Context,
	store *profile.Store,
	wt string,
	runID string,
	fallbackAgent string,
	shell string,
	cwd string,
	title string,
	env map[string]string,
	makeActive bool,
) (
	existingOut map[string]any,
	resolvedAgent string,
	resolvedCmd string,
	resolvedShell string,
	resolvedCwd string,
	resolvedTitle string,
	resolvedEnv map[string]string,
	matchedAuto *Automation,
	rpcErr *orcarpc.RPCError,
) {
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil, "", "", "", "", "", nil, nil, rpcError("runtime_error", err.Error())
	}
	var matchedRun *AutomationRun
	for i := range runs {
		if runs[i].ID == runID {
			matchedRun = &runs[i]
			break
		}
	}
	if matchedRun == nil {
		return nil, "", "", "", "", "", nil, nil, rpcError("not_found", "Automation run not found")
	}
	var autoVal Automation
	for i := range autos {
		if autos[i].ID == matchedRun.AutomationID {
			autoVal = autos[i]
			matchedAuto = &autoVal
			break
		}
	}

	rawRunWT := ""
	if matchedRun.WorkspaceID != nil {
		rawRunWT = strings.TrimSpace(*matchedRun.WorkspaceID)
	}
	if rawRunWT == "" && matchedAuto != nil && matchedAuto.WorkspaceMode != "new_per_run" && matchedAuto.WorkspaceID != nil {
		rawRunWT = strings.TrimSpace(*matchedAuto.WorkspaceID)
	}
	if rawRunWT == "" {
		return nil, "", "", "", "", "", nil, nil, rpcError("invalid_argument", "Automation run did not launch a workspace")
	}
	runWT := c.canonicalSavedWorktreeKey(rawRunWT)
	if !workspace.WorktreeIDsEqual(runWT, wt) {
		return nil, "", "", "", "", "", nil, nil, rpcError("invalid_argument", "Automation run belongs to a different workspace")
	}

	// 1. If the run's PTY session is still alive and bound to a saved tab in `wt`, activate and return it directly!
	if matchedRun.TerminalPtyID != nil && *matchedRun.TerminalPtyID != "" && c.server != nil && c.server.terminal != nil && c.server.terminal.hasLiveHost() {
		liveHandle := strings.TrimSpace(*matchedRun.TerminalPtyID)
		if sessions, sErr := c.server.terminal.listSessions(ctx); sErr == nil {
			alive := false
			for _, sess := range sessions.Sessions {
				if sess.SessionID == liveHandle && sess.IsAlive {
					alive = true
					break
				}
			}
			if alive {
				snap := c.savedTabsSnapshotWithLive(wt, &sessions)
				wantTabID := ""
				if matchedRun.TerminalPaneKey != nil {
					if parts := strings.SplitN(*matchedRun.TerminalPaneKey, ":", 2); len(parts) >= 1 {
						wantTabID = parts[0]
					}
				}
				for _, st := range snap.Tabs {
					if st.Type != "terminal" {
						continue
					}
					if st.Terminal == liveHandle || st.PtyID == liveHandle || (wantTabID != "" && st.ID == wantTabID) {
						if IsFinalAutomationRunStatus(matchedRun.Status) && !matchedRun.TerminalResumed {
							if err := c.bindResumedAutomationRunTab(ctx, store, runID, liveHandle, "", matchedAuto); err != nil {
								return nil, "", "", "", "", "", nil, nil, rpcError("runtime_error", err.Error())
							}
						}
						existingTab := st
						snapVer := snap.SnapshotVersion
						if makeActive {
							actRaw, _ := json.Marshal(map[string]any{
								"worktree": "id:" + wt,
								"tabId":    existingTab.ID,
							})
							_, _ = c.mutateActivateTab(ctx, actRaw)
							existingTab.IsActive = true
							snapVer = c.server.broadcastSessionTabsUpdated(wt)
						}
						return map[string]any{
							"tab":              existingTab,
							"publicationEpoch": "gorca:" + c.server.id,
							"snapshotVersion":  snapVer,
							"reused":           true,
						}, "", "", "", "", "", nil, matchedAuto, nil
					}
				}
			}
		}
	}

	// 2. PTY already exited or was pruned: resolve worktree path and build shell-safe CLI resume plan!
	resolvedCwd = strings.TrimSpace(cwd)
	if resolvedCwd == "" {
		wtInfo, wErr := c.resolveWorktree(ctx, wt)
		if wErr != nil || strings.TrimSpace(wtInfo.Path) == "" {
			return nil, "", "", "", "", "", nil, nil, rpcError("not_found", "Run workspace is no longer available on this host")
		}
		resolvedCwd = wtInfo.Path
	}

	rawAgent := firstNonempty(autoVal.AgentID, fallbackAgent)
	resolvedAgent = strings.TrimSpace(rawAgent)
	if normAg, nErr := NormalizeAutomationAgentID(rawAgent); nErr == nil {
		resolvedAgent = normAg
	}

	providerSID := ""
	if matchedRun.Usage != nil && matchedRun.Usage.ProviderSessionID != nil {
		providerSID = strings.TrimSpace(*matchedRun.Usage.ProviderSessionID)
	}
	if providerSID == "" && c.server != nil && c.server.agentHooks != nil && matchedRun.TerminalPtyID != nil {
		providerSID = c.server.agentHooks.LookupLastSessionID(*matchedRun.TerminalPtyID, resolvedAgent)
	}

	resolvedTitle = strings.TrimSpace(firstNonempty(title, matchedRun.Title, autoVal.Name))
	resolvedShell = shell
	resolvedEnv = env

	if resolvedAgent != "" && c.server != nil {
		if execPath := terminalAgentExecutable(resolvedAgent); execPath != "" {
			if plan, pErr := BuildShellSafePTYResumePlan(resolvedAgent, execPath, shell, autoVal, resolvedCwd, c.server.root, providerSID); pErr == nil {
				resolvedCmd = plan.Command
				resolvedShell = plan.Shell
				mergedEnv := make(map[string]string, len(env)+len(plan.Env))
				for k, v := range env {
					mergedEnv[k] = v
				}
				for k, v := range plan.Env {
					mergedEnv[k] = v
				}
				resolvedEnv = mergedEnv
			}
		}
	}

	return nil, resolvedAgent, resolvedCmd, resolvedShell, resolvedCwd, resolvedTitle, resolvedEnv, matchedAuto, nil
}

// bindResumedAutomationRunTab links a new PTY when paneKey is nonempty and
// hands a finished run's PTY over to the user without changing the run outcome.
func (c catalog) bindResumedAutomationRunTab(ctx context.Context, store *profile.Store, runID, handle, paneKey string, auto *Automation) error {
	err := mutateAutomationsInStore(ctx, store, "", false, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		// A previous run can share a PTY with an active scheduled run. Opening
		// that pane must not take ownership away from the active run.
		for _, run := range curRuns {
			if run.TerminalPtyID != nil && *run.TerminalPtyID == handle && !IsFinalAutomationRunStatus(run.Status) {
				return curAutos, curRuns, false, false, nil
			}
		}
		changed := false
		for i := range curRuns {
			run := &curRuns[i]
			if run.ID == runID && paneKey != "" {
				run.TerminalPtyID = &handle
				run.TerminalSessionID = &handle
				run.TerminalPaneKey = &paneKey
				changed = true
			}
			if run.TerminalPtyID != nil && *run.TerminalPtyID == handle && IsFinalAutomationRunStatus(run.Status) && !run.TerminalResumed {
				run.TerminalResumed = true
				changed = true
			}
		}
		return curAutos, curRuns, false, changed, nil
	})
	if err != nil {
		return err
	}
	if c.server != nil && c.server.automations != nil && auto != nil {
		sel := c.server.automations.projectItemSelector(ctx, *auto)
		c.server.emitAutomationsChanged(toChangeSelector(sel), "run")
	}
	return nil
}

// Both desktop and hosted tabs need a workspace, its first page and a unified tab
// committed together, even when the caller leaves the desktop focus unchanged.
type browserTabCreation struct {
	worktreeID, tabID, workspaceID, pageID string
	url, title, targetGroupID              string
	createdAt                              float64
	activate                               bool
}

func (tab browserTabCreation) persist(ctx context.Context, store *profile.Store) error {
	wt, wsID, pageID := tab.worktreeID, tab.workspaceID, tab.pageID
	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		groupID := ensureWorktreeGroup(sess, wt, tab.targetGroupID, tab.tabID, tab.activate)

		var browsers map[string][]profile.SessionBrowserTab
		_ = json.Unmarshal(sess["browserTabsByWorktree"], &browsers)
		if browsers == nil {
			browsers = make(map[string][]profile.SessionBrowserTab)
		}
		browsers[wt] = append(browsers[wt], profile.SessionBrowserTab{
			ID:           wsID,
			WorktreeID:   wt,
			ActivePageID: &pageID,
			PageIDs:      []string{pageID},
			URL:          tab.url,
			Title:        tab.title,
		})
		sess["browserTabsByWorktree"], _ = json.Marshal(browsers)

		var pages map[string][]profile.SessionBrowserPage
		_ = json.Unmarshal(sess["browserPagesByWorkspace"], &pages)
		if pages == nil {
			pages = make(map[string][]profile.SessionBrowserPage)
		}
		pages[wsID] = []profile.SessionBrowserPage{{
			ID:          pageID,
			WorkspaceID: wsID,
			WorktreeID:  wt,
			URL:         tab.url,
			Title:       tab.title,
		}}
		sess["browserPagesByWorkspace"], _ = json.Marshal(pages)

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		if unified == nil {
			unified = make(map[string][]profile.SessionUnifiedTab)
		}
		unified[wt] = append(unified[wt], profile.SessionUnifiedTab{
			ID:          tab.tabID,
			EntityID:    wsID,
			GroupID:     groupID,
			WorktreeID:  wt,
			ContentType: "browser",
			Label:       tab.title,
			SortOrder:   float64(len(unified[wt])),
			CreatedAt:   tab.createdAt,
		})
		sess["unifiedTabs"], _ = json.Marshal(unified)
		if tab.activate {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, tab.tabID)
			setNestedStringMapEntry(sess, "activeBrowserTabIdByWorktree", wt, wsID)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groupID)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, "browser")
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	return err
}

func (c catalog) mutateCreateBrowserTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before creating browser tabs")
	}
	var p struct {
		Worktree      string `json:"worktree"`
		URL           string `json:"url"`
		Title         string `json:"title"`
		TargetGroupID string `json:"targetGroupId"`
		Activate      bool   `json:"activate"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || !isAllowedBrowserTabURL(p.URL) {
		return nil, rpcError("invalid_argument", "worktree and a valid http/https/about:blank url are required")
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))
	tabID, _ := orcad.NewUUIDv4()
	wsID, _ := orcad.NewUUIDv4()
	pageID, _ := orcad.NewUUIDv4()
	title := firstNonempty(strings.TrimSpace(p.Title), p.URL)
	tab := browserTabCreation{
		worktreeID: wt, tabID: tabID, workspaceID: wsID, pageID: pageID,
		url: p.URL, title: title, targetGroupID: p.TargetGroupID,
		createdAt: float64(time.Now().UnixMilli()), activate: p.Activate,
	}
	if err := tab.persist(ctx, store); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	f := false
	pidCopy := pageID
	return map[string]any{
		"tab": orcarpc.SessionTabItem{
			Type:               "browser",
			ID:                 tabID,
			Title:              title,
			URL:                p.URL,
			BrowserWorkspaceID: wsID,
			BrowserPageID:      &pidCopy,
			ActivePageID:       pageID,
			Loading:            &f,
			CanGoBack:          &f,
			CanGoForward:       &f,
			Pages: []orcarpc.BrowserPageItem{{
				ID:          pageID,
				WorkspaceID: wsID,
				WorktreeID:  wt,
				URL:         p.URL,
				Title:       title,
			}},
			IsActive: p.Activate,
		},
	}, nil
}

func (c catalog) mutateUpdateBrowserTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before updating browser tabs")
	}
	var p struct {
		Worktree     string `json:"worktree"`
		TabID        string `json:"tabId"`
		URL          string `json:"url"`
		Title        string `json:"title"`
		ActivePageID string `json:"activePageId"`
		// Pages, when sent, is the tab's whole page list in order: a
		// desktop opened a pop-up as a page, or closed one.
		Pages *[]struct {
			ID    string `json:"id"`
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"pages"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || p.TabID == "" || (p.URL != "" && !isAllowedBrowserTabURL(p.URL)) {
		return nil, rpcError("invalid_argument", "worktree, tabId, and safe http/https/about:blank url are required")
	}
	if p.Pages != nil {
		seen := make(map[string]bool, len(*p.Pages))
		for _, pg := range *p.Pages {
			// A page showing a workspace document has no URL; it keeps its document.
			if pg.ID == "" || seen[pg.ID] || (pg.URL != "" && !isAllowedBrowserTabURL(pg.URL)) {
				return nil, rpcError("invalid_argument", "pages need distinct ids and safe http/https/about:blank urls")
			}
			seen[pg.ID] = true
		}
		if len(*p.Pages) == 0 || (p.ActivePageID != "" && !seen[p.ActivePageID]) {
			return nil, rpcError("invalid_argument", "pages must hold the active page")
		}
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))

	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		var entityID string
		for i := range unified[wt] {
			if unified[wt][i].ID == p.TabID && unified[wt][i].ContentType == "browser" {
				entityID = unified[wt][i].EntityID
				if p.Title != "" {
					unified[wt][i].Label = p.Title
				}
				break
			}
		}
		if entityID == "" {
			entityID = p.TabID
		}
		if unified != nil {
			sess["unifiedTabs"], _ = json.Marshal(unified)
		}

		var browsers map[string][]profile.SessionBrowserTab
		_ = json.Unmarshal(sess["browserTabsByWorktree"], &browsers)
		var activePage string
		if browsers != nil {
			for i := range browsers[wt] {
				if browsers[wt][i].ID == entityID {
					if p.ActivePageID != "" {
						ap := p.ActivePageID
						browsers[wt][i].ActivePageID = &ap
					}
					if p.Pages != nil {
						ids := make([]string, len(*p.Pages))
						for j, pg := range *p.Pages {
							ids[j] = pg.ID
						}
						browsers[wt][i].PageIDs = ids
					}
					if browsers[wt][i].ActivePageID != nil {
						activePage = *browsers[wt][i].ActivePageID
					}
					if p.URL != "" {
						browsers[wt][i].URL = p.URL
					}
					if p.Title != "" {
						browsers[wt][i].Title = p.Title
					}
					break
				}
			}
			sess["browserTabsByWorktree"], _ = json.Marshal(browsers)
		}

		var pages map[string][]profile.SessionBrowserPage
		_ = json.Unmarshal(sess["browserPagesByWorkspace"], &pages)
		if p.Pages != nil {
			if pages == nil {
				pages = make(map[string][]profile.SessionBrowserPage)
			}
			prev := make(map[string]profile.SessionBrowserPage, len(pages[entityID]))
			for _, old := range pages[entityID] {
				prev[old.ID] = old
			}
			next := make([]profile.SessionBrowserPage, 0, len(*p.Pages))
			for _, pg := range *p.Pages {
				saved := prev[pg.ID]
				saved.ID, saved.WorkspaceID, saved.WorktreeID = pg.ID, entityID, wt
				if pg.URL != "" {
					saved.URL = pg.URL
				}
				if pg.Title != "" {
					saved.Title = pg.Title
				}
				next = append(next, saved)
			}
			pages[entityID] = next
			sess["browserPagesByWorkspace"], _ = json.Marshal(pages)
		} else if pages != nil && len(pages[entityID]) > 0 {
			for i := range pages[entityID] {
				if (activePage != "" && pages[entityID][i].ID == activePage) || (activePage == "" && i == 0) {
					if p.URL != "" {
						pages[entityID][i].URL = p.URL
					}
					if p.Title != "" {
						pages[entityID][i].Title = p.Title
					}
					break
				}
			}
			sess["browserPagesByWorkspace"], _ = json.Marshal(pages)
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	return map[string]any{"ok": true}, nil
}

func parseRawSessionMap(raw json.RawMessage) map[string]json.RawMessage {
	m := make(map[string]json.RawMessage)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

func isAllowedBrowserTabURL(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || s == "about:blank"
}

func setNestedStringMapEntry(sess map[string]json.RawMessage, field, key, val string) {
	m := make(map[string]string)
	if len(sess[field]) > 0 {
		_ = json.Unmarshal(sess[field], &m)
	}
	m[key] = val
	sess[field], _ = json.Marshal(m)
}

func ensureWorktreeGroup(sess map[string]json.RawMessage, wt, targetGroupID, newTabID string, activate bool) string {
	var groups map[string][]profile.SessionTabGroup
	_ = json.Unmarshal(sess["tabGroups"], &groups)
	if groups == nil {
		groups = make(map[string][]profile.SessionTabGroup)
	}
	wtGroups := groups[wt]
	chosenIdx := -1
	if targetGroupID != "" {
		for i := range wtGroups {
			if wtGroups[i].ID == targetGroupID {
				chosenIdx = i
				break
			}
		}
	}
	if chosenIdx < 0 && len(wtGroups) > 0 {
		chosenIdx = 0
	}
	if chosenIdx < 0 {
		gid := targetGroupID
		if gid == "" {
			gid, _ = orcad.NewUUIDv4()
		}
		tid := newTabID
		wtGroups = []profile.SessionTabGroup{{
			ID:          gid,
			WorktreeID:  wt,
			ActiveTabID: &tid,
			TabOrder:    []string{newTabID},
		}}
		groups[wt] = wtGroups
		sess["tabGroups"], _ = json.Marshal(groups)
		return gid
	}
	wtGroups[chosenIdx].TabOrder = append(wtGroups[chosenIdx].TabOrder, newTabID)
	if activate || wtGroups[chosenIdx].ActiveTabID == nil {
		tid := newTabID
		wtGroups[chosenIdx].ActiveTabID = &tid
	}
	groups[wt] = wtGroups
	sess["tabGroups"], _ = json.Marshal(groups)
	return wtGroups[chosenIdx].ID
}

// splitTerminalGroup opens a group for newID beside the one holding sourceTabID.
// shown is the groups the workspace's snapshot lists: a chat, or a terminal made
// outside a tab, is saved in no group and only shown in one.
func splitTerminalGroup(sess map[string]json.RawMessage, wt, sourceTabID, newID, direction string, shown []orcarpc.SessionTabGroup) error {
	var groups map[string][]profile.SessionTabGroup
	_ = json.Unmarshal(sess["tabGroups"], &groups)
	if groups == nil {
		groups = make(map[string][]profile.SessionTabGroup)
	}
	var target string
	for _, group := range groups[wt] {
		if slicesContainsStr(group.TabOrder, sourceTabID) {
			target = group.ID
			break
		}
	}
	if target == "" {
		for _, group := range shown {
			if !slicesContainsStr(group.TabOrder, sourceTabID) {
				continue
			}
			target = group.ID
			// A group the host only made up for the snapshot is saved as shown,
			// so the layout has a group to keep beside the new one.
			if !slices.ContainsFunc(groups[wt], func(saved profile.SessionTabGroup) bool { return saved.ID == target }) {
				active := group.ActiveTabID
				groups[wt] = append(groups[wt], profile.SessionTabGroup{ID: target, WorktreeID: wt, ActiveTabID: &active, TabOrder: slices.Clone(group.TabOrder)})
			}
			break
		}
	}
	if target == "" {
		return errors.New("terminal split source tab no longer exists")
	}
	var layouts map[string]profile.SessionTabGroupLayout
	_ = json.Unmarshal(sess["tabGroupLayouts"], &layouts)
	if layouts == nil {
		layouts = make(map[string]profile.SessionTabGroupLayout)
	}
	root, ok := layouts[wt]
	if !ok && (len(groups[wt]) == 1 || len(shown) == 1) {
		root = profile.SessionTabGroupLayout{Type: "leaf", GroupID: target}
	}
	var split func(*profile.SessionTabGroupLayout) bool
	split = func(node *profile.SessionTabGroupLayout) bool {
		if node == nil {
			return false
		}
		if node.Type == "leaf" && node.GroupID == target {
			first := *node
			*node = profile.SessionTabGroupLayout{
				Type: "split", Direction: direction, Ratio: 0.5, First: &first,
				Second: &profile.SessionTabGroupLayout{Type: "leaf", GroupID: newID},
			}
			return true
		}
		return split(node.First) || split(node.Second)
	}
	if !split(&root) {
		return errors.New("terminal split target no longer exists")
	}
	groups[wt] = append(groups[wt], profile.SessionTabGroup{ID: newID, WorktreeID: wt, ActiveTabID: &newID, TabOrder: []string{newID}})
	layouts[wt] = root
	sess["tabGroups"], _ = json.Marshal(groups)
	sess["tabGroupLayouts"], _ = json.Marshal(layouts)
	return nil
}

func slicesContainsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func savedGroups(saved []profile.SessionTabGroup, items map[string]orcarpc.SessionTabItem) ([]orcarpc.SessionTabGroup, []string) {
	groups := make([]orcarpc.SessionTabGroup, 0, len(saved))
	ordered := []string{}
	for _, group := range saved {
		order := make([]string, 0, len(group.TabOrder))
		seen := make(map[string]bool, len(group.TabOrder))
		for _, row := range group.TabOrder {
			item, ok := items[row]
			if id := sessionTabGroupMember(item); ok && !seen[id] {
				seen[id] = true
				order = append(order, id)
				ordered = append(ordered, id)
			}
		}
		if len(order) == 0 {
			continue
		}
		active := ""
		if group.ActiveTabID != nil {
			if id := sessionTabGroupMember(items[*group.ActiveTabID]); seen[id] {
				active = id
			}
		}
		groups = append(groups, orcarpc.SessionTabGroup{ID: group.ID, ActiveTabID: active, TabOrder: order})
	}
	return groups, ordered
}

func savedLayout(layout *profile.SessionTabGroupLayout, allowed map[string]bool) *orcarpc.TabGroupLayoutNode {
	if layout == nil {
		return nil
	}
	if layout.Type == "leaf" {
		if !allowed[layout.GroupID] {
			return nil
		}
		return &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: layout.GroupID}
	}
	first, second := savedLayout(layout.First, allowed), savedLayout(layout.Second, allowed)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return &orcarpc.TabGroupLayoutNode{Type: "split", Direction: layout.Direction, First: first, Second: second, Ratio: layout.Ratio}
}

func savedLabel(tab profile.SessionUnifiedTab) string {
	if tab.CustomLabel != nil && strings.TrimSpace(*tab.CustomLabel) != "" {
		return strings.TrimSpace(*tab.CustomLabel)
	}
	if tab.Generated != nil && strings.TrimSpace(*tab.Generated) != "" {
		return strings.TrimSpace(*tab.Generated)
	}
	return tab.Label
}

func terminalTitle(tab profile.SessionTerminalTab) string {
	if tab.CustomTitle != nil && strings.TrimSpace(*tab.CustomTitle) != "" {
		return strings.TrimSpace(*tab.CustomTitle)
	}
	if tab.GeneratedTitle != nil && strings.TrimSpace(*tab.GeneratedTitle) != "" {
		return strings.TrimSpace(*tab.GeneratedTitle)
	}
	return firstNonempty(tab.Title, tab.DefaultTitle, "Terminal")
}

func savedString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func containsGroup(groups []orcarpc.SessionTabGroup, id string) bool {
	for _, group := range groups {
		if group.ID == id {
			return true
		}
	}
	return false
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func parseDiffTabEntityID(entityID string) (diffSource, rel string, ok bool) {
	if idx := strings.Index(entityID, "::diff::"); idx >= 0 {
		rest := entityID[idx+len("::diff::"):]
		src, relPath, hasSep := strings.Cut(rest, "::")
		if hasSep && (src == "staged" || src == "unstaged") && relPath != "" {
			return src, relPath, true
		}
	}
	if rest, hasPrefix := strings.CutPrefix(entityID, "editor-diff:"); hasPrefix {
		parts := strings.SplitN(rest, ":", 4)
		if len(parts) == 4 && (parts[2] == "staged" || parts[2] == "unstaged") && parts[3] != "" {
			decodedRel := parts[3]
			if unesc, err := urlQueryOrPathUnescape(decodedRel); err == nil && unesc != "" {
				decodedRel = unesc
			}
			return parts[2], decodedRel, true
		}
	}
	return "", "", false
}

func urlQueryOrPathUnescape(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi := unhexByte(s[i+1])
			lo := unhexByte(s[i+2])
			if hi >= 0 && lo >= 0 {
				b.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}

func unhexByte(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}

func (c catalog) openWorkspaceFileOrDiffTab(
	ctx context.Context,
	store *profile.Store,
	tree orcarpc.WorktreeInfo,
	worktreeSelector, rel, targetGroupID string,
	activateSharedFocus, isDiff, staged bool,
) (orcarpc.SessionTabItem, *orcarpc.RPCError) {
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(worktreeSelector, "id:"))
	filePath := filepath.Join(tree.Path, filepath.FromSlash(rel))
	language := "plaintext"
	if ext := strings.ToLower(filepath.Ext(rel)); ext == ".md" || ext == ".markdown" || ext == ".mdx" {
		language = "markdown"
	}
	contentType := "editor"
	mode := "edit"
	diffSource := ""
	entityID := filePath
	openFileKey := filePath
	if isDiff {
		contentType = "diff"
		mode = "diff"
		diffSource = "unstaged"
		if staged {
			diffSource = "staged"
		}
		entityID = wt + "::diff::" + diffSource + "::" + rel
		openFileKey = entityID
	}

	newID, _ := orcad.NewUUIDv4()
	tabID := newID

	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)

		var openFiles map[string][]profile.SessionOpenFile
		_ = json.Unmarshal(sess["openFilesByWorktree"], &openFiles)
		if openFiles == nil {
			openFiles = make(map[string][]profile.SessionOpenFile)
		}
		if !slices.ContainsFunc(openFiles[wt], func(f profile.SessionOpenFile) bool { return f.FilePath == openFileKey }) {
			openFiles[wt] = append(openFiles[wt], profile.SessionOpenFile{
				FilePath:     openFileKey,
				RelativePath: rel,
				WorktreeID:   wt,
				Language:     language,
			})
			sess["openFilesByWorktree"], _ = json.Marshal(openFiles)
		}

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		if unified == nil {
			unified = make(map[string][]profile.SessionUnifiedTab)
		}
		var groupID string
		if i := slices.IndexFunc(unified[wt], func(t profile.SessionUnifiedTab) bool {
			return t.ContentType == contentType && t.EntityID == entityID
		}); i >= 0 {
			tabID, groupID = unified[wt][i].ID, unified[wt][i].GroupID
			if activateSharedFocus {
				var groups map[string][]profile.SessionTabGroup
				_ = json.Unmarshal(sess["tabGroups"], &groups)
				for g := range groups[wt] {
					if groups[wt][g].ID == groupID {
						id := tabID
						groups[wt][g].ActiveTabID = &id
					}
				}
				sess["tabGroups"], _ = json.Marshal(groups)
			}
		} else {
			tabID = newID
			groupID = ensureWorktreeGroup(sess, wt, targetGroupID, tabID, activateSharedFocus)
			unified[wt] = append(unified[wt], profile.SessionUnifiedTab{
				ID:          tabID,
				EntityID:    entityID,
				GroupID:     groupID,
				WorktreeID:  wt,
				ContentType: contentType,
				Label:       filepath.Base(rel),
				SortOrder:   float64(len(unified[wt])),
				CreatedAt:   float64(time.Now().UnixMilli()),
			})
			sess["unifiedTabs"], _ = json.Marshal(unified)
		}
		if activateSharedFocus {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, tabID)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groupID)
			setNestedStringMapEntry(sess, "activeFileIdByWorktree", wt, entityID)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, contentType)
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		return orcarpc.SessionTabItem{}, rpcError("runtime_error", err.Error())
	}
	if c.server != nil {
		c.server.broadcastSessionTabsUpdated(wt)
	}
	itemType := "file"
	if language == "markdown" {
		itemType = "markdown"
	}
	return orcarpc.SessionTabItem{
		Type:         itemType,
		ID:           tabID,
		Title:        filepath.Base(rel),
		FilePath:     filePath,
		RelativePath: rel,
		Mode:         mode,
		DiffSource:   diffSource,
		IsActive:     activateSharedFocus,
	}, nil
}

// mutateOpenFileTab records a file opened on the desktop in the workspace
// session, as Orca's renderer does, so host snapshots list it like any other
// tab instead of dropping a desktop-only tab on the next refresh.
func (c catalog) mutateOpenFileTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before opening files")
	}
	var p struct {
		Worktree      string `json:"worktree"`
		RelativePath  string `json:"relativePath"`
		TargetGroupID string `json:"targetGroupId"`
		Activate      *bool  `json:"activate"`
		Navigation    string `json:"navigation"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree and relativePath are required")
	}
	rel := filepath.ToSlash(p.RelativePath)
	if !fs.ValidPath(rel) || rel == "." || (len(rel) >= 2 && rel[1] == ':') {
		return nil, rpcError("invalid_argument", "invalid_relative_path")
	}
	tree, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}
	activate := p.Activate == nil || *p.Activate
	if strings.TrimSpace(p.Navigation) == "caller" && p.Activate == nil {
		activate = false
	}
	item, rpcErr := c.openWorkspaceFileOrDiffTab(ctx, store, tree, p.Worktree, rel, p.TargetGroupID, activate, false, false)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"tab": item}, nil
}
