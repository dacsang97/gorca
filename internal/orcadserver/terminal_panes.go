package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const terminalLayoutsField = "terminalLayoutsByTabId"

func terminalPaneRowID(parent, leaf string) string {
	if parent == leaf {
		return parent
	}
	return parent + "::" + leaf
}

func terminalPaneLeaf(id string) *orcarpc.TerminalLayoutNode {
	return &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: id}
}

func terminalPaneLeaves(node *orcarpc.TerminalLayoutNode) []string {
	var leaves []string
	var visit func(*orcarpc.TerminalLayoutNode)
	visit = func(n *orcarpc.TerminalLayoutNode) {
		if n == nil {
			return
		}
		if n.Type == "leaf" {
			if n.LeafID != "" {
				leaves = append(leaves, n.LeafID)
			}
			return
		}
		visit(n.First)
		visit(n.Second)
	}
	visit(node)
	return leaves
}

func splitTerminalPane(node *orcarpc.TerminalLayoutNode, source, leaf, direction string) bool {
	if node == nil {
		return false
	}
	if node.Type == "leaf" && node.LeafID == source {
		*node = orcarpc.TerminalLayoutNode{
			Type: "split", Direction: direction, Ratio: 0.5,
			First: terminalPaneLeaf(source), Second: terminalPaneLeaf(leaf),
		}
		return true
	}
	return splitTerminalPane(node.First, source, leaf, direction) || splitTerminalPane(node.Second, source, leaf, direction)
}

func removeTerminalPane(node *orcarpc.TerminalLayoutNode, leaf string) *orcarpc.TerminalLayoutNode {
	if node == nil || node.Type == "leaf" && node.LeafID == leaf {
		return nil
	}
	if node.Type == "leaf" {
		return node
	}
	node.First, node.Second = removeTerminalPane(node.First, leaf), removeTerminalPane(node.Second, leaf)
	if node.First == nil {
		return node.Second
	}
	if node.Second == nil {
		return node.First
	}
	return node
}

func decodeTerminalPaneLayouts(sess map[string]json.RawMessage) map[string]json.RawMessage {
	layouts := make(map[string]json.RawMessage)
	_ = json.Unmarshal(sess[terminalLayoutsField], &layouts)
	if layouts == nil {
		layouts = make(map[string]json.RawMessage)
	}
	return layouts
}

func pruneClosedTerminalPanes(sess map[string]json.RawMessage, wt string, ids map[string]bool, closing []orcarpc.TerminalInfo) {
	if len(sess[terminalLayoutsField]) == 0 {
		return
	}
	layouts := decodeTerminalPaneLayouts(sess)
	var tabs map[string][]profile.SessionUnifiedTab
	_ = json.Unmarshal(sess["unifiedTabs"], &tabs)
	entities := make(map[string]string)
	for _, tab := range lookupSliceByWorktree(tabs, wt) {
		if tab.ContentType == "terminal" {
			entities[tab.ID] = tab.EntityID
		}
	}
	changed := false
	for id := range ids {
		for _, key := range []string{id, entities[id]} {
			if _, ok := layouts[key]; ok {
				delete(layouts, key)
				changed = true
			}
		}
	}
	for _, rec := range closing {
		parent, leaf := terminalTabIdentity(rec)
		if ids[parent] {
			continue
		}
		for _, key := range []string{parent, entities[parent]} {
			raw := layouts[key]
			var layout profile.SessionTerminalLayout
			if json.Unmarshal(raw, &layout) != nil || !slices.Contains(terminalPaneLeaves(layout.Root), leaf) {
				continue
			}
			layout.Root = removeTerminalPane(layout.Root, leaf)
			if layout.Root == nil {
				delete(layouts, key)
				changed = true
				continue
			}
			if layout.ActiveLeafID == leaf {
				layout.ActiveLeafID = ""
				if leaves := terminalPaneLeaves(layout.Root); len(leaves) > 0 {
					layout.ActiveLeafID = leaves[0]
				}
			}
			if layout.ExpandedLeafID != nil && *layout.ExpandedLeafID == leaf {
				layout.ExpandedLeafID = nil
			}
			delete(layout.TitlesByLeafID, leaf)
			layouts[key] = encodeTerminalPaneLayout(raw, layout)
			changed = true
		}
	}
	if changed {
		sess[terminalLayoutsField], _ = json.Marshal(layouts)
	}
}

func encodeTerminalPaneLayout(raw json.RawMessage, layout profile.SessionTerminalLayout) json.RawMessage {
	fields := parseRawSessionMap(raw)
	fields["root"], _ = json.Marshal(layout.Root)
	fields["activeLeafId"], _ = json.Marshal(layout.ActiveLeafID)
	fields["expandedLeafId"], _ = json.Marshal(layout.ExpandedLeafID)
	if len(layout.TitlesByLeafID) > 0 {
		fields["titlesByLeafId"], _ = json.Marshal(layout.TitlesByLeafID)
	} else {
		delete(fields, "titlesByLeafId")
	}
	encoded, _ := json.Marshal(fields)
	return encoded
}

// A split leaf is a session surface, but only its parent belongs to an outer group.
func sessionTabGroupMember(tab orcarpc.SessionTabItem) string {
	if tab.ParentLayout != nil {
		return tab.ParentTabID
	}
	return tab.ID
}

func (s *runtimeServer) closeOwnedTerminal(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	t, store := s.terminal, s.catalog.currentStore()
	if !t.hasLiveHost() || store == nil {
		return t.dispatch(ctx, principal, req, s.catalog)
	}
	var params struct {
		Terminal string `json:"terminal"`
	}
	if len(req.Params) != 0 && json.Unmarshal(req.Params, &params) != nil {
		return nil, rpcError("invalid_argument", "Invalid terminal parameters")
	}
	rec, rpcErr := t.lookupLiveRecord(ctx, params.Terminal)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if rec.WorktreeID == "" {
		return t.dispatch(ctx, principal, req, s.catalog)
	}
	wt := rec.WorktreeID
	parent, leaf := terminalTabIdentity(rec)
	applied, rpcErr := s.catalog.retireSessionTab(ctx, store, wt, sessionTabCloseSelector{TabID: parent, LeafID: leaf, Terminal: rec.Handle})
	if applied {
		s.broadcastSessionTabsUpdated(wt)
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"close": map[string]any{"handle": rec.Handle, "closed": true}}, nil
}

func (c catalog) createTerminalPaneSplit(ctx context.Context, store *profile.Store, wt, sourceTab, sourceLeaf, direction string, launch orcarpc.TerminalCreateParams, activate bool) (orcarpc.SessionTabItem, *orcarpc.RPCError) {
	if c.server == nil || c.server.terminal == nil || c.server.terminal.host == nil {
		return orcarpc.SessionTabItem{}, rpcError("terminal_liveness_unavailable", "Native terminal host is not available")
	}
	s := c.server
	s.tabLifecycleMu.Lock()
	defer s.tabLifecycleMu.Unlock()
	t := s.terminal
	if sleeping, err := t.hasSleepingWorkspace(wt); err != nil {
		return orcarpc.SessionTabItem{}, rpcError("runtime_error", "Could not read workspace sleep state")
	} else if sleeping {
		return orcarpc.SessionTabItem{}, rpcError("worktree_terminals_sleeping", "Open the workspace before splitting terminals")
	}
	inventory, err := t.listSessions(ctx)
	if err != nil {
		return orcarpc.SessionTabItem{}, ptyFailure(err)
	}
	var source orcarpc.TerminalInfo
	for _, sess := range inventory.Sessions {
		rec, ok := t.record(sess)
		if !ok || !workspace.WorktreeIDsEqual(rec.WorktreeID, wt) {
			continue
		}
		parent, leaf := terminalTabIdentity(rec)
		if (sourceTab == parent || sourceTab == terminalPaneRowID(parent, leaf)) && (sourceLeaf == leaf || sourceLeaf == rec.Handle) {
			if source.Handle != "" {
				return orcarpc.SessionTabItem{}, rpcError("invalid_argument", "The terminal split source is ambiguous")
			}
			source = rec
		}
	}
	if source.Handle == "" {
		return orcarpc.SessionTabItem{}, rpcError("terminal_not_found", "The selected terminal pane is no longer attached to this tab")
	}
	parent, leaf := terminalTabIdentity(source)
	spawned, rpcErr := c.spawnTabTerminal(ctx, wt, parent, launch.LeafID, launch.Title, launch.Shell, launch.Command, launch.LaunchAgent, launch.Cwd, launch.Env)
	if rpcErr != nil {
		return orcarpc.SessionTabItem{}, rpcErr
	}
	_, err = store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		hydrateWorktreeFromLocalHostSession(sess, cur["workspaceSessionsByHostId"], wt)
		layouts := decodeTerminalPaneLayouts(sess)
		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		var entity string
		for _, tab := range lookupSliceByWorktree(unified, wt) {
			if tab.ID == parent && tab.ContentType == "terminal" {
				entity = tab.EntityID
				break
			}
		}
		raw := layouts[parent]
		if raw == nil {
			raw = layouts[entity]
		}
		if raw == nil {
			var byHost map[string]json.RawMessage
			_ = json.Unmarshal(cur["workspaceSessionsByHostId"], &byHost)
			local := decodeTerminalPaneLayouts(parseRawSessionMap(byHost["local"]))
			raw = local[parent]
			if raw == nil {
				raw = local[entity]
			}
		}
		var parentLayout profile.SessionTerminalLayout
		_ = json.Unmarshal(raw, &parentLayout)
		if parentLayout.Root == nil {
			parentLayout.Root = terminalPaneLeaf(leaf)
			parentLayout.ActiveLeafID = leaf
		}
		// The RPC names the arrangement; Orca's terminal tree names the divider.
		// A vertical divider places the new pane on the right.
		divider := "vertical"
		if direction == "vertical" {
			divider = "horizontal"
		}
		if !splitTerminalPane(parentLayout.Root, leaf, launch.LeafID, divider) {
			return nil, errors.New("terminal split source no longer belongs to the saved tab layout")
		}
		if activate {
			parentLayout.ActiveLeafID = launch.LeafID
		}
		// A split must be visible even if the old layout was expanded to one leaf.
		parentLayout.ExpandedLeafID = nil
		if parentLayout.TitlesByLeafID == nil {
			parentLayout.TitlesByLeafID = make(map[string]string)
		}
		if parentLayout.TitlesByLeafID[leaf] == "" && source.Title != "" {
			parentLayout.TitlesByLeafID[leaf] = source.Title
		}
		parentLayout.TitlesByLeafID[launch.LeafID] = launch.Title
		layouts[parent] = encodeTerminalPaneLayout(raw, parentLayout)
		sess[terminalLayoutsField], _ = json.Marshal(layouts)

		group := keepTerminalPaneParentInGroup(sess, wt, parent, leaf, activate)
		if entity == "" {
			var terms map[string][]profile.SessionTerminalTab
			_ = json.Unmarshal(sess["tabsByWorktree"], &terms)
			if terms == nil {
				terms = make(map[string][]profile.SessionTerminalTab)
			}
			if !slices.ContainsFunc(lookupSliceByWorktree(terms, wt), func(tab profile.SessionTerminalTab) bool { return tab.ID == parent }) {
				terms[wt] = append(terms[wt], profile.SessionTerminalTab{ID: parent, WorktreeID: wt, Title: firstNonempty(source.Title, "Terminal")})
				sess["tabsByWorktree"], _ = json.Marshal(terms)
			}
		}
		if activate {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, parent)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, group)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, "terminal")
		}
		encoded, err := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, err
	})
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = c.closeTabTerminal(cleanup, spawned)
		return orcarpc.SessionTabItem{}, rpcError("runtime_error", err.Error())
	}
	item := terminalPaneItem(spawned, launch.Title)
	item.IsActive = activate
	return item, nil
}

func keepTerminalPaneParentInGroup(sess map[string]json.RawMessage, wt, parent, sourceLeaf string, active bool) string {
	var byWorktree map[string][]profile.SessionTabGroup
	_ = json.Unmarshal(sess["tabGroups"], &byWorktree)
	groups := lookupSliceByWorktree(byWorktree, wt)
	match := func(id string) bool { return id == parent || id == terminalPaneRowID(parent, sourceLeaf) }
	for i := range groups {
		group := &groups[i]
		for j, id := range group.TabOrder {
			if !match(id) {
				continue
			}
			group.TabOrder[j] = parent
			if active || group.ActiveTabID != nil && match(*group.ActiveTabID) {
				group.ActiveTabID = &parent
			}
			byWorktree[wt] = groups
			sess["tabGroups"], _ = json.Marshal(byWorktree)
			return group.ID
		}
	}
	var focused map[string]json.RawMessage
	_ = json.Unmarshal(sess["activeGroupIdByWorktree"], &focused)
	focus, _ := lookupValueByWorktree(focused, wt)
	target := savedString(focus)
	if len(groups) == 0 {
		target = "default"
	}
	return ensureWorktreeGroup(sess, wt, target, parent, active)
}

func terminalPaneItem(rec orcarpc.TerminalInfo, title string) orcarpc.SessionTabItem {
	parent, leaf := terminalTabIdentity(rec)
	return orcarpc.SessionTabItem{
		Type: "terminal", ID: terminalPaneRowID(parent, leaf), Title: firstNonempty(rec.Title, title, "Terminal"),
		ParentTabID: parent, LeafID: leaf, PtyID: firstNonempty(rec.PtyID, rec.Handle), IncarnationID: rec.IncarnationID,
		Terminal: rec.Handle, Status: "ready", LaunchAgent: rec.LaunchAgent,
	}
}

func snapshotTerminalPaneLayout(saved profile.SessionTerminalLayout, rows []orcarpc.SessionTabItem) *orcarpc.TerminalParentLayout {
	layout := &orcarpc.TerminalParentLayout{
		Root: saved.Root, ActiveLeafID: saved.ActiveLeafID, ExpandedLeafID: saved.ExpandedLeafID,
		TitlesByLeafID: saved.TitlesByLeafID,
	}
	if !slices.ContainsFunc(rows, func(tab orcarpc.SessionTabItem) bool { return tab.LeafID == layout.ActiveLeafID }) {
		layout.ActiveLeafID = rows[0].LeafID
	}
	for i := range rows {
		tab := &rows[i]
		if tab.PtyID == "" {
			continue
		}
		if layout.PtyIDsByLeafID == nil {
			layout.PtyIDsByLeafID = make(map[string]string, len(rows))
		}
		layout.PtyIDsByLeafID[tab.LeafID] = tab.PtyID
	}
	return layout
}

func terminalPaneCloseRecords(journal *terminalSleepJournal, live []orcarpc.TerminalInfo) []orcarpc.TerminalInfo {
	if journal == nil {
		return live
	}
	out := slices.Clone(live)
	for _, pane := range journal.Panes {
		if !slices.ContainsFunc(live, func(rec orcarpc.TerminalInfo) bool {
			return rec.Handle == pane.OldHandle || rec.Handle == pane.NewHandle
		}) {
			out = append(out, orcarpc.TerminalInfo{
				Handle: pane.OldHandle, PtyID: pane.OldHandle,
				TabID: pane.Launch.TabID, LeafID: pane.Launch.LeafID, WorktreeID: strings.TrimPrefix(pane.Launch.Worktree, "id:"),
			})
		}
	}
	return out
}

// A dormant sibling still owns its part of the tree and must survive a leaf close.
func savedTerminalPaneCloseRecords(ws profile.Workspace, wt string, records []orcarpc.TerminalInfo) []orcarpc.TerminalInfo {
	session := mergeLocalWorkspaceSession(ws)
	if len(session.SavedTerminalLayouts) == 0 {
		return records
	}
	add := func(parent, entity string) {
		layout, ok := session.SavedTerminalLayouts[parent]
		if !ok {
			layout = session.SavedTerminalLayouts[entity]
		}
		for _, leaf := range terminalPaneLeaves(layout.Root) {
			if !slices.ContainsFunc(records, func(rec orcarpc.TerminalInfo) bool {
				p, l := terminalTabIdentity(rec)
				return p == parent && l == leaf
			}) {
				records = append(records, orcarpc.TerminalInfo{TabID: parent, LeafID: leaf})
			}
		}
	}
	unified := lookupSliceByWorktree(session.SavedUnifiedTabs, wt)
	for _, tab := range unified {
		if tab.ContentType == "terminal" {
			add(tab.ID, tab.EntityID)
		}
	}
	for _, tab := range lookupSliceByWorktree(session.SavedTerminalTabs, wt) {
		if !slices.ContainsFunc(unified, func(row profile.SessionUnifiedTab) bool {
			return row.ContentType == "terminal" && row.EntityID == tab.ID
		}) {
			add(tab.ID, tab.ID)
		}
	}
	return records
}
