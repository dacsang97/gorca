package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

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
		wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(params.Worktree, "id:"))
		return c.savedTabsSnapshot(wt), nil

	case "session.tabs.listAll":
		if len(req.Params) != 0 {
			var params map[string]json.RawMessage
			if json.Unmarshal(req.Params, &params) != nil || len(params) != 0 {
				return nil, rpcError("invalid_argument", "session.tabs.listAll takes no parameters")
			}
		}
		keys := c.savedTabWorktrees()
		snapshots := make([]orcarpc.SessionTabsSnapshot, 0, len(keys))
		for _, key := range keys {
			snapshots = append(snapshots, c.savedTabsSnapshot(key))
		}
		return snapshots, nil

	case "session.tabs.activate":
		return c.mutateActivateTab(ctx, req.Params)

	case "session.tabs.close", "session.tabs.closeLifecycle":
		return c.mutateCloseTab(ctx, req.Params)

	case "session.tabs.createTerminal":
		return c.mutateCreateTerminalTab(ctx, req.Params)

	case "session.tabs.createBrowser":
		return c.mutateCreateBrowserTab(ctx, req.Params)

	case "session.tabs.updateBrowser":
		return c.mutateUpdateBrowserTab(ctx, req.Params)

	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}

func (c catalog) canonicalSavedWorktreeKey(selector string) string {
	for _, existing := range c.savedTabWorktrees() {
		if workspace.WorktreeIDsEqual(existing, selector) {
			return existing
		}
	}
	return selector
}

func (c catalog) savedTabWorktrees() []string {
	ws := c.currentWorkspace()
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
	session := mergeLocalWorkspaceSession(c.currentWorkspace())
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
	for _, tab := range unified {
		if !workspace.WorktreeIDsEqual(tab.WorktreeID, worktree) {
			continue
		}
		item, ok := savedTabItem(tab, files, browsers, session.BrowserPagesByWorkspace)
		if ok {
			itemsByID[item.ID] = item
		}
	}
	_, hasUnifiedEntry := lookupValueByWorktree(session.SavedUnifiedTabs, worktree)
	if !hasUnifiedEntry && len(unified) == 0 {
		for _, tab := range lookupSliceByWorktree(session.SavedTerminalTabs, worktree) {
			if workspace.WorktreeIDsEqual(tab.WorktreeID, worktree) {
				itemsByID[tab.ID] = orcarpc.SessionTabItem{Type: "terminal", ID: tab.ID, Title: terminalTitle(tab), SavedOnly: true}
			}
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
	snapVer := 1
	if c.server != nil {
		epoch = "gorca:" + c.server.id
		if v := int(c.server.tabSnapVersion.Load()); v > 0 {
			snapVer = v
		}
		items, groups, activeGroup, activeTab, activeType = c.attachLiveSurfacesToSnapshot(worktree, items, groups, activeGroup, activeTab, activeType)
	}

	return orcarpc.SessionTabsSnapshot{
		Worktree: worktree, PublicationEpoch: epoch, SnapshotVersion: snapVer,
		ActiveGroupID: activeGroup, ActiveTabID: activeTab, ActiveTabType: activeType,
		TabGroups: groups, TabGroupLayout: layout, Tabs: items,
	}
}

func (c catalog) attachLiveSurfacesToSnapshot(
	worktree string,
	items []orcarpc.SessionTabItem,
	groups []orcarpc.SessionTabGroup,
	activeGroup, activeTab, activeType string,
) ([]orcarpc.SessionTabItem, []orcarpc.SessionTabGroup, string, string, string) {
	if c.server == nil {
		return items, groups, activeGroup, activeTab, activeType
	}

	type liveTermWithAgent struct {
		rec orcarpc.TerminalInfo
		det *detectedTerminalAgent
	}
	var liveTerms []liveTermWithAgent
	if c.server.terminal.hasLiveHost() {
		if sessions, err := c.server.terminal.listSessions(context.Background()); err == nil {
			for _, sess := range sessions.Sessions {
				if !sess.IsAlive {
					continue
				}
				if rec, ok := c.server.terminal.record(sess); ok && workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) {
					liveTerms = append(liveTerms, liveTermWithAgent{
						rec: rec,
						det: resolveLiveTerminalAgentForServer(c.server, sess, rec),
					})
				}
			}
		}
	}

	matchedHandles := make(map[string]bool, len(liveTerms))
	for i := range items {
		if items[i].Type != "terminal" {
			continue
		}
		var matched *liveTermWithAgent
		for j := range liveTerms {
			lt := &liveTerms[j]
			if !matchedHandles[lt.rec.Handle] && (lt.rec.TabID == items[i].ID || lt.rec.LeafID == items[i].ID || lt.rec.Handle == items[i].ID) {
				matched = lt
				break
			}
		}
		// Materialize a fresh local PTY on demand for persisted terminal tabs in an active candidate store
		// (e.g. a tab created before a daemon restart), while never reusing foreign imported handles.
		if matched == nil && c.currentStore() != nil && c.server.terminal != nil && c.server.terminal.host != nil {
			if spawned, rpcErr := c.spawnTabTerminal(context.Background(), worktree, items[i].ID, items[i].Title, "", "", "", "", nil); rpcErr == nil && spawned.Handle != "" {
				lt := liveTermWithAgent{rec: spawned}
				liveTerms = append(liveTerms, lt)
				matched = &liveTerms[len(liveTerms)-1]
			}
		}
		if matched != nil {
			rec := matched.rec
			matchedHandles[rec.Handle] = true
			items[i].ParentTabID = items[i].ID
			items[i].LeafID = items[i].ID
			items[i].PtyID = rec.Handle
			items[i].IncarnationID = rec.IncarnationID
			items[i].Terminal = rec.Handle
			items[i].Status = "ready"
			items[i].SavedOnly = false
			if rec.LaunchAgent != "" {
				items[i].LaunchAgent = rec.LaunchAgent
			}
			if rec.Title != "" && items[i].CustomTitle == "" {
				items[i].Title = rec.Title
			}
			if matched.det != nil {
				items[i].AgentStatus = buildTabAgentStatusEntry(matched.det, items[i].ID, items[i].ID, rec.Handle, worktree, rec.StartedAtMS)
				if items[i].LaunchAgent == "" {
					items[i].LaunchAgent = matched.det.AgentType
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
		tabID := firstNonempty(rec.TabID, rec.Handle)
		leafID := firstNonempty(rec.LeafID, tabID)
		launchAg := rec.LaunchAgent
		if launchAg == "" && lt.det != nil {
			launchAg = lt.det.AgentType
		}
		items = append(items, orcarpc.SessionTabItem{
			Type:          "terminal",
			ID:            tabID,
			Title:         firstNonempty(rec.Title, "Terminal"),
			ParentTabID:   tabID,
			LeafID:        leafID,
			PtyID:         rec.Handle,
			IncarnationID: rec.IncarnationID,
			Terminal:      rec.Handle,
			Status:        "ready",
			LaunchAgent:   launchAg,
			AgentStatus:   buildTabAgentStatusEntry(lt.det, tabID, leafID, rec.Handle, worktree, rec.StartedAtMS),
			IsActive:      activeTab == "" && len(items) == 0,
		})
	}

	// Surface structured `agentSession` chats belonging to this worktree if not already listed.
	if c.server.agentSessions != nil {
		listedSessions := make(map[string]bool, len(items))
		for _, it := range items {
			if it.SessionID != "" {
				listedSessions[it.SessionID] = true
			}
		}
		c.server.agentSessions.mu.Lock()
		for _, rec := range c.server.agentSessions.sessions {
			if workspace.WorktreeIDsEqual(rec.WorktreeID, worktree) && !listedSessions[rec.SessionID] {
				items = append(items, orcarpc.SessionTabItem{
					Type:      "agent-session",
					ID:        rec.SessionID,
					Title:     firstNonempty(rec.Title, "Chat"),
					SessionID: rec.SessionID,
					Agent:     firstNonempty(rec.Agent, "claude"),
					IsActive:  activeTab == "" && len(items) == 0,
				})
			}
		}
		c.server.agentSessions.mu.Unlock()
	}

	if activeTab == "" && len(items) > 0 {
		activeTab = items[len(items)-1].ID
		items[len(items)-1].IsActive = true
		activeType = items[len(items)-1].Type
	}
	if len(groups) == 0 && len(items) > 0 {
		order := make([]string, len(items))
		for i, it := range items {
			order[i] = it.ID
		}
		groups = []orcarpc.SessionTabGroup{{
			ID:          "default",
			ActiveTabID: activeTab,
			TabOrder:    order,
		}}
		activeGroup = "default"
	}
	return items, groups, activeGroup, activeTab, activeType
}

func (c catalog) spawnTabTerminal(
	ctx context.Context,
	worktree string,
	tabID string,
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
		Title:       firstNonempty(title, "Terminal"),
		Command:     command,
		LaunchAgent: launchAgent,
		TabID:       tabID,
		LeafID:      tabID,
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

func (c catalog) closeTabTerminals(ctx context.Context, ids ...string) {
	if c.server == nil || !c.server.terminal.hasLiveHost() {
		return
	}
	targets := make(map[string]bool, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			targets[trimmed] = true
		}
	}
	if len(targets) == 0 {
		return
	}
	sessions, err := c.server.terminal.listSessions(ctx)
	if err != nil {
		return
	}
	for _, sess := range sessions.Sessions {
		if !sess.IsAlive {
			continue
		}
		if rec, ok := c.server.terminal.record(sess); ok {
			if targets[rec.TabID] || targets[rec.LeafID] || targets[rec.Handle] || targets[rec.PtyID] {
				closeParams, _ := json.Marshal(map[string]string{"terminal": rec.Handle})
				_, _ = c.server.terminal.dispatch(ctx, nil, localrpc.Request{
					ID:     "tab-close-" + rec.Handle,
					Method: "terminal.close",
					Params: closeParams,
				}, c)
			}
		}
	}
}

func (s *runtimeServer) registerSessionTabSubscriber(conn *paired.Connection, reqID, subID, worktree string, all bool) {
	if s == nil || conn == nil {
		return
	}
	sub := &sessionTabSubscriber{
		conn:     conn,
		reqID:    reqID,
		subID:    subID,
		worktree: worktree,
		all:      all,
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
	if s == nil {
		return 1
	}
	ver := int(s.tabSnapVersion.Add(1))
	s.tabSubsMu.Lock()
	subs := make([]*sessionTabSubscriber, len(s.tabSubs))
	copy(subs, s.tabSubs)
	s.tabSubsMu.Unlock()
	if len(subs) == 0 {
		return ver
	}

	snap := s.catalog.savedTabsSnapshot(worktree)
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
			keys := s.catalog.savedTabWorktrees()
			snaps := make([]orcarpc.SessionTabsSnapshot, 0, len(keys))
			for _, k := range keys {
				snaps = append(snaps, s.catalog.savedTabsSnapshot(k))
			}
			updJSON, _ := json.Marshal(map[string]any{
				"type":           "updated",
				"subscriptionId": sub.subID,
				"snapshots":      snaps,
				"worktree":       worktree,
				"snapshot":       snap,
			})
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
	return ver
}

func savedTabItem(
	tab profile.SessionUnifiedTab,
	files map[string]profile.SessionOpenFile,
	browsers map[string]profile.SessionBrowserTab,
	pagesByWorkspace map[string][]profile.SessionBrowserPage,
) (orcarpc.SessionTabItem, bool) {
	title := savedLabel(tab)
	item := orcarpc.SessionTabItem{ID: tab.ID, Title: title}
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
	for _, f := range []string{"unifiedTabs", "tabsByWorktree", "tabGroups", "openFilesByWorktree", "browserTabsByWorktree"} {
		copyKeySlice(f)
	}
}

func (c catalog) mutateActivateTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before mutating tabs")
	}
	var p struct {
		Worktree string `json:"worktree"`
		TabID    string `json:"tabId"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || p.TabID == "" {
		return nil, rpcError("invalid_argument", "worktree and tabId are required")
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))

	// Ignore late activate calls for a tab that was already closed concurrently.
	curSnap := c.savedTabsSnapshot(wt)
	tabExists := false
	for _, it := range curSnap.Tabs {
		if it.ID == p.TabID || it.Terminal == p.TabID || it.PtyID == p.TabID || it.LeafID == p.TabID {
			tabExists = true
			break
		}
	}
	if !tabExists {
		return curSnap, nil
	}

	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)
		setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, p.TabID)

		var groups map[string][]profile.SessionTabGroup
		_ = json.Unmarshal(sess["tabGroups"], &groups)
		if groups != nil {
			for gi := range groups[wt] {
				if slicesContainsStr(groups[wt][gi].TabOrder, p.TabID) {
					tid := p.TabID
					groups[wt][gi].ActiveTabID = &tid
					setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groups[wt][gi].ID)
					break
				}
			}
			sess["tabGroups"], _ = json.Marshal(groups)
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if c.server != nil {
		c.server.broadcastSessionTabsUpdated(wt)
	}
	return c.savedTabsSnapshot(wt), nil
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
		changed := false
		for k, list := range openFiles {
			if !worktreeKeyMatches(k, wt) {
				continue
			}
			kept := make([]profile.SessionOpenFile, 0, len(list))
			for _, f := range list {
				if closedSet[f.FilePath] || closedSet[f.RelativePath] {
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

func (c catalog) mutateCloseTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before closing tabs")
	}
	var p struct {
		Worktree         string `json:"worktree"`
		TabID            string `json:"tabId"`
		LeafID           string `json:"leafId"`
		Terminal         string `json:"terminal"`
		PtyID            string `json:"ptyId"`
		PublicationEpoch string `json:"publicationEpoch"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || (p.TabID == "" && p.Terminal == "" && p.PtyID == "" && p.LeafID == "") {
		return nil, rpcError("invalid_argument", "worktree and tabId are required")
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:"))
	matchIDs := make(map[string]bool, 6)
	for _, rawID := range []string{p.TabID, p.LeafID, p.Terminal, p.PtyID} {
		if trimmed := strings.TrimSpace(rawID); trimmed != "" {
			matchIDs[trimmed] = true
		}
	}

	var extraCloseIDs []string
	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		extraCloseIDs = append(extraCloseIDs, purgeClosedTabFromRawSession(sess, wt, matchIDs)...)
		encodedSess, mErr := json.Marshal(sess)
		if mErr != nil {
			return nil, mErr
		}
		updates := map[string]json.RawMessage{"workspaceSession": encodedSess}

		if len(cur["workspaceSessionsByHostId"]) > 0 {
			var byHost map[string]json.RawMessage
			if json.Unmarshal(cur["workspaceSessionsByHostId"], &byHost) == nil && len(byHost["local"]) > 0 {
				localSess := parseRawSessionMap(byHost["local"])
				extraCloseIDs = append(extraCloseIDs, purgeClosedTabFromRawSession(localSess, wt, matchIDs)...)
				if encLocal, lErr := json.Marshal(localSess); lErr == nil {
					byHost["local"] = encLocal
					if encByHost, hErr := json.Marshal(byHost); hErr == nil {
						updates["workspaceSessionsByHostId"] = encByHost
					}
				}
			}
		}
		return updates, nil
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	allCloseIDs := make([]string, 0, len(matchIDs)+len(extraCloseIDs))
	for id := range matchIDs {
		allCloseIDs = append(allCloseIDs, id)
	}
	allCloseIDs = append(allCloseIDs, extraCloseIDs...)
	c.closeTabTerminals(ctx, allCloseIDs...)

	if c.server != nil && c.server.agentSessions != nil {
		c.server.agentSessions.mu.Lock()
		for _, id := range allCloseIDs {
			if rec, ok := c.server.agentSessions.sessions[id]; ok && workspace.WorktreeIDsEqual(rec.WorktreeID, wt) {
				rec.WorktreeID = ""
			}
		}
		c.server.agentSessions.mu.Unlock()
	}

	epoch := firstNonempty(p.PublicationEpoch, "saved")
	snapVer := 1
	if c.server != nil {
		epoch = "gorca:" + c.server.id
		snapVer = c.server.broadcastSessionTabsUpdated(wt)
	}
	return map[string]any{
		"closed":              true,
		"retirementConfirmed": true,
		"publicationEpoch":    epoch,
		"snapshotVersion":     snapVer,
	}, nil
}

func (c catalog) mutateCreateTerminalTab(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before creating tabs")
	}
	var p struct {
		Worktree       string            `json:"worktree"`
		TargetGroupID  string            `json:"targetGroupId"`
		SplitDirection string            `json:"splitDirection"`
		AfterTabID     string            `json:"afterTabId"`
		Command        string            `json:"command"`
		Shell          string            `json:"shell"`
		Cwd            string            `json:"cwd"`
		Title          string            `json:"title"`
		Agent          string            `json:"agent"`
		LaunchAgent    string            `json:"launchAgent"`
		Env            map[string]string `json:"env"`
		Activate       *bool             `json:"activate"`
		Select         *bool             `json:"select"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree is required")
	}
	if p.SplitDirection != "" && (p.AfterTabID == "" || p.SplitDirection != "horizontal" && p.SplitDirection != "vertical") {
		return nil, rpcError("invalid_argument", "split requires a source tab and horizontal or vertical direction")
	}
	wt := c.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))
	tabID, _ := orcad.NewUUIDv4()
	entityID, _ := orcad.NewUUIDv4()
	nowMS := float64(time.Now().UnixMilli())

	reqAgent := strings.TrimSpace(firstNonempty(p.LaunchAgent, p.Agent))
	cmdStr := strings.TrimSpace(p.Command)
	if cmdStr == "" && reqAgent != "" {
		cmdStr, p.Shell, p.Env = detectedAgentCommand(reqAgent, p.Shell, p.Env)
	}
	title := strings.TrimSpace(p.Title)
	if title == "" {
		if reqAgent != "" {
			title = strings.ToUpper(reqAgent[:1]) + reqAgent[1:]
		} else {
			title = "Terminal"
		}
	}
	makeActive := true
	if p.Activate != nil || p.Select != nil {
		act := p.Activate != nil && *p.Activate
		sel := p.Select != nil && *p.Select
		makeActive = act || sel
	}

	// Spawn a live PTY immediately when the runtime's native terminal host is running!
	var spawned orcarpc.TerminalInfo
	if c.server != nil && c.server.terminal != nil && c.server.terminal.host != nil {
		var ptyErr *orcarpc.RPCError
		spawned, ptyErr = c.spawnTabTerminal(ctx, wt, tabID, title, p.Shell, cmdStr, reqAgent, p.Cwd, p.Env)
		if ptyErr != nil {
			return nil, ptyErr
		}
		if spawned.Handle != "" {
			entityID = spawned.Handle
		}
	}

	_, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)
		var groupID string
		if p.SplitDirection == "" {
			groupID = ensureWorktreeGroup(sess, wt, p.TargetGroupID, tabID, makeActive)
		} else {
			if err := splitTerminalGroup(sess, wt, p.AfterTabID, tabID, p.SplitDirection); err != nil {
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
			ID:         entityID,
			WorktreeID: wt,
			Title:      title,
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
			Label:       title,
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
			c.closeTabTerminals(ctx, tabID)
		}
		return nil, rpcError("runtime_error", err.Error())
	}

	epoch := "saved"
	snapVer := 1
	if c.server != nil {
		epoch = "gorca:" + c.server.id
		snapVer = c.server.broadcastSessionTabsUpdated(wt)
	}

	tabItem := orcarpc.SessionTabItem{
		Type:        "terminal",
		ID:          tabID,
		Title:       title,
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
	nowMS := float64(time.Now().UnixMilli())

	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		groupID := ensureWorktreeGroup(sess, wt, p.TargetGroupID, tabID, p.Activate)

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
			URL:          p.URL,
			Title:        title,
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
			URL:         p.URL,
			Title:       title,
		}}
		sess["browserPagesByWorkspace"], _ = json.Marshal(pages)

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		if unified == nil {
			unified = make(map[string][]profile.SessionUnifiedTab)
		}
		unified[wt] = append(unified[wt], profile.SessionUnifiedTab{
			ID:          tabID,
			EntityID:    wsID,
			GroupID:     groupID,
			WorktreeID:  wt,
			ContentType: "browser",
			Label:       title,
			SortOrder:   float64(len(unified[wt])),
			CreatedAt:   nowMS,
		})
		sess["unifiedTabs"], _ = json.Marshal(unified)
		if p.Activate {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, tabID)
			setNestedStringMapEntry(sess, "activeBrowserTabIdByWorktree", wt, wsID)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groupID)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, "browser")
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	return map[string]any{
		"tab": orcarpc.SessionTabItem{
			Type:               "browser",
			ID:                 tabID,
			Title:              title,
			URL:                p.URL,
			BrowserWorkspaceID: wsID,
			ActivePageID:       pageID,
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
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" || p.TabID == "" || (p.URL != "" && !isAllowedBrowserTabURL(p.URL)) {
		return nil, rpcError("invalid_argument", "worktree, tabId, and safe http/https/about:blank url are required")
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
		if pages != nil && len(pages[entityID]) > 0 {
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

func splitTerminalGroup(sess map[string]json.RawMessage, wt, sourceTabID, newID, direction string) error {
	var groups map[string][]profile.SessionTabGroup
	_ = json.Unmarshal(sess["tabGroups"], &groups)
	var target string
	for _, group := range groups[wt] {
		if slicesContainsStr(group.TabOrder, sourceTabID) {
			target = group.ID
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
	if !ok && len(groups[wt]) == 1 {
		root = profile.SessionTabGroupLayout{Type: "leaf", GroupID: groups[wt][0].ID}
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
		for _, id := range group.TabOrder {
			if _, ok := items[id]; ok && !seen[id] {
				seen[id] = true
				order = append(order, id)
				ordered = append(ordered, id)
			}
		}
		if len(order) == 0 {
			continue
		}
		active := ""
		if group.ActiveTabID != nil && seen[*group.ActiveTabID] {
			active = *group.ActiveTabID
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
