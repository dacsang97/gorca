package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSplitTerminalGroupTargetsSourcePane(t *testing.T) {
	const wt = "workspace"
	sess := map[string]json.RawMessage{
		"tabGroups": json.RawMessage(`{"workspace":[{"id":"original","worktreeId":"workspace","tabOrder":["source","other"]}]}`),
	}
	if err := splitTerminalGroup(sess, wt, "source", "right", "horizontal", nil); err != nil {
		t.Fatal(err)
	}
	if err := splitTerminalGroup(sess, wt, "right", "below", "vertical", nil); err != nil {
		t.Fatal(err)
	}
	var layouts map[string]profile.SessionTabGroupLayout
	if err := json.Unmarshal(sess["tabGroupLayouts"], &layouts); err != nil {
		t.Fatal(err)
	}
	root := layouts[wt]
	if root.Direction != "horizontal" || root.First == nil || root.First.GroupID != "original" ||
		root.Second == nil || root.Second.Direction != "vertical" || root.Second.First == nil ||
		root.Second.First.GroupID != "right" || root.Second.Second == nil || root.Second.Second.GroupID != "below" {
		t.Fatalf("unexpected split tree: %s", sess["tabGroupLayouts"])
	}
	var groups map[string][]profile.SessionTabGroup
	if err := json.Unmarshal(sess["tabGroups"], &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups[wt]) != 3 || strings.Join(groups[wt][0].TabOrder, ",") != "source,other" ||
		strings.Join(groups[wt][1].TabOrder, ",") != "right" || strings.Join(groups[wt][2].TabOrder, ",") != "below" {
		t.Fatalf("split moved existing tabs or misplaced new ones: %s", sess["tabGroups"])
	}
	if err := splitTerminalGroup(sess, wt, "missing", "invalid", "vertical", nil); err == nil {
		t.Fatal("split accepted a stale source tab")
	}
}

func TestDispatchTabsProjectsSavedGroupsLayoutLabelsAndSafeContent(t *testing.T) {
	customTerminal := "Build shell"
	activeTerminal := "restored-terminal-tab"
	c := catalog{imported: profile.Workspace{Revision: 17, WorkspaceSession: profile.WorkspaceSession{
		SavedTerminalTabs: map[string][]profile.SessionTerminalTab{
			"wt-main": {{ID: "upstream-terminal-entity", WorktreeID: "wt-main", Title: "stale title"}},
		},
		SavedUnifiedTabs: map[string][]profile.SessionUnifiedTab{
			"wt-main": {
				{ID: "restored-terminal-tab", EntityID: "upstream-terminal-entity", GroupID: "group-left", WorktreeID: "wt-main", ContentType: "terminal", Label: "Terminal label", CustomLabel: &customTerminal},
				{ID: "restored-file-tab", EntityID: "/repo/README.md", GroupID: "group-left", WorktreeID: "wt-main", ContentType: "editor", Label: "Project readme"},
				{ID: "restored-browser-tab", EntityID: "browser-workspace-1", GroupID: "group-right", WorktreeID: "wt-main", ContentType: "browser", Label: "Dashboard"},
			},
		},
		SavedTabGroups: map[string][]profile.SessionTabGroup{
			"wt-main": {
				{ID: "group-left", WorktreeID: "wt-main", ActiveTabID: &activeTerminal, TabOrder: []string{"restored-terminal-tab", "restored-file-tab"}},
				{ID: "group-right", WorktreeID: "wt-main", TabOrder: []string{"restored-browser-tab"}},
			},
		},
		SavedTabGroupLayouts: map[string]profile.SessionTabGroupLayout{
			"wt-main": {
				Type: "split", Direction: "horizontal", Ratio: 0.4,
				First:  &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "group-left"},
				Second: &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "group-right"},
			},
		},
		OpenFilesByWorktree: map[string][]profile.SessionOpenFile{
			"wt-main": {{FilePath: "/repo/README.md", RelativePath: "README.md", WorktreeID: "wt-main", Language: "markdown"}},
		},
		BrowserTabsByWorktree: map[string][]profile.SessionBrowserTab{
			"wt-main": {{ID: "browser-workspace-1", WorktreeID: "wt-main", URL: "https://example.test/dashboard", Title: "Persisted browser title"}},
		},
		ActiveGroupIDByWorktree: map[string]json.RawMessage{"wt-main": json.RawMessage(`"group-left"`)},
		ActiveTabIDByWorktree:   map[string]json.RawMessage{"wt-main": json.RawMessage(`"restored-terminal-tab"`)},
	}}}

	params := json.RawMessage(`{"worktree":"id:wt-main"}`)
	got, rpcErr := c.dispatchTabs(localrpc.Request{Method: "session.tabs.list", Params: params})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	snapshot := got.(orcarpc.SessionTabsSnapshot)
	if snapshot.Worktree != "wt-main" || snapshot.ActiveGroupID != "group-left" || snapshot.ActiveTabID != "restored-terminal-tab" {
		t.Fatalf("unexpected active selection: %#v", snapshot)
	}
	if len(snapshot.TabGroups) != 2 || strings.Join(snapshot.TabGroups[0].TabOrder, ",") != "restored-terminal-tab,restored-file-tab" {
		t.Fatalf("saved group order was not preserved: %#v", snapshot.TabGroups)
	}
	if snapshot.TabGroupLayout == nil || snapshot.TabGroupLayout.Direction != "horizontal" || snapshot.TabGroupLayout.Ratio != 0.4 || snapshot.TabGroupLayout.First.GroupID != "group-left" || snapshot.TabGroupLayout.Second.GroupID != "group-right" {
		t.Fatalf("saved group layout was not preserved: %#v", snapshot.TabGroupLayout)
	}
	if len(snapshot.Tabs) != 3 || snapshot.Tabs[0].ID != "restored-terminal-tab" || snapshot.Tabs[0].Title != "Build shell" || !snapshot.Tabs[0].IsActive {
		t.Fatalf("restored terminal identity or label changed: %#v", snapshot.Tabs)
	}
	if snapshot.Tabs[1].Type != "markdown" || snapshot.Tabs[1].FilePath != "/repo/README.md" || snapshot.Tabs[1].RelativePath != "README.md" {
		t.Fatalf("file was not projected from its persisted file record: %#v", snapshot.Tabs[1])
	}
	if snapshot.Tabs[2].Type != "browser" || snapshot.Tabs[2].URL != "https://example.test/dashboard" {
		t.Fatalf("browser was not projected from its persisted browser record: %#v", snapshot.Tabs[2])
	}
}

func TestDispatchTabsRestoresTerminalDormantWithoutLiveIdentity(t *testing.T) {
	c := catalog{imported: profile.Workspace{WorkspaceSession: profile.WorkspaceSession{
		SavedUnifiedTabs: map[string][]profile.SessionUnifiedTab{
			"wt": {{ID: "stable-tab-id", EntityID: "remote-tab-token-must-not-leak", GroupID: "g", WorktreeID: "wt", ContentType: "terminal", Label: "Saved terminal"}},
		},
		SavedTabGroups: map[string][]profile.SessionTabGroup{
			"wt": {{ID: "g", WorktreeID: "wt", TabOrder: []string{"stable-tab-id"}}},
		},
	}}}

	got, rpcErr := c.dispatchTabs(localrpc.Request{Method: "session.tabs.list", Params: json.RawMessage(`{"worktree":"wt"}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	snapshot := got.(orcarpc.SessionTabsSnapshot)
	if len(snapshot.Tabs) != 1 {
		t.Fatalf("expected one dormant terminal, got %#v", snapshot.Tabs)
	}
	tab := snapshot.Tabs[0]
	if tab.ID != "stable-tab-id" || tab.Type != "terminal" || !tab.SavedOnly || tab.ParentTabID != "" || tab.LeafID != "" || tab.PtyID != "" {
		t.Fatalf("terminal was not restored as a dormant stable tab: %#v", tab)
	}
	wire, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"remote-tab-token-must-not-leak", "upstream-pid-4242", "upstream-leaf"} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("live upstream terminal identity %q leaked in %s", forbidden, wire)
		}
	}
}

func TestDispatchTabsListAllIsStableAndIncludesLegacyDormantTabs(t *testing.T) {
	c := catalog{imported: profile.Workspace{WorkspaceSession: profile.WorkspaceSession{
		SavedTerminalTabs: map[string][]profile.SessionTerminalTab{
			"z-worktree": {{ID: "legacy-z", WorktreeID: "z-worktree", Title: "Z"}},
			"a-worktree": {{ID: "legacy-a", WorktreeID: "a-worktree", Title: "A"}},
		},
	}}}
	got, rpcErr := c.dispatchTabs(localrpc.Request{Method: "session.tabs.listAll", Params: json.RawMessage(`{}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	snapshots := got.(map[string]any)["snapshots"].([]orcarpc.SessionTabsSnapshot)
	if len(snapshots) != 2 || snapshots[0].Worktree != "a-worktree" || snapshots[0].Tabs[0].ID != "legacy-a" || snapshots[1].Worktree != "z-worktree" {
		t.Fatalf("listAll order or legacy IDs changed: %#v", snapshots)
	}
}

func TestDetectedWorkspaceMatchesTerminalInventory(t *testing.T) {
	path := t.TempDir()
	id := "project::" + path
	s := &runtimeServer{}
	s.catalog = catalog{
		repos: []orcarpc.RepoInfo{
			{ID: "project", Path: path, Kind: "folder"},
			{ID: "offline", Path: filepath.Join(path, "missing"), Kind: "folder"},
		},
		imported: profile.Workspace{WorkspaceSession: profile.WorkspaceSession{
			SavedTerminalTabs: map[string][]profile.SessionTerminalTab{
				id: {{ID: "terminal", WorktreeID: id}},
			},
		}},
	}
	call := func(method string, params map[string]string, target any) {
		t.Helper()
		out, rpcErr := s.dispatch(context.Background(), nil, localrpc.Request{Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		if err := json.Unmarshal(mustJSON(out), target); err != nil {
			t.Fatal(err)
		}
	}
	var inventory struct {
		Snapshots []orcarpc.SessionTabsSnapshot `json:"snapshots"`
	}
	call("session.tabs.listAll", map[string]string{}, &inventory)
	if len(inventory.Snapshots) != 1 || len(inventory.Snapshots[0].Tabs) != 1 || inventory.Snapshots[0].Tabs[0].ID != "terminal" {
		t.Fatalf("missing terminal inventory: %+v", inventory)
	}
	for _, tc := range []struct {
		repo, source, id string
		authoritative    bool
	}{
		{"project", "session-fallback", inventory.Snapshots[0].Worktree, true},
		{"offline", "metadata-fallback", "offline::" + filepath.Join(path, "missing"), false},
	} {
		var detected struct {
			RepoID        string `json:"repoId"`
			Authoritative bool   `json:"authoritative"`
			Source        string `json:"source"`
			Worktrees     []struct {
				ID      string `json:"id"`
				Visible bool   `json:"visible"`
			} `json:"worktrees"`
		}
		call("worktree.detectedList", map[string]string{"repo": tc.repo}, &detected)
		if detected.RepoID != tc.repo || detected.Authoritative != tc.authoritative || detected.Source != tc.source ||
			len(detected.Worktrees) != 1 || detected.Worktrees[0].ID != tc.id || !detected.Worktrees[0].Visible {
			t.Fatalf("desktop catalog for %s: %+v", tc.repo, detected)
		}
	}
}

func TestEmptyFolderWorkspaceCatalogReturnsArray(t *testing.T) {
	s := &runtimeServer{}
	out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "folderWorkspace.list"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var result struct {
		FolderWorkspaces []profile.FolderWorkspace `json:"folderWorkspaces"`
	}
	if err := json.Unmarshal(mustJSON(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.FolderWorkspaces == nil || len(result.FolderWorkspaces) != 0 {
		t.Fatalf("empty folder catalog is not an array: %s", mustJSON(out))
	}
}

func TestDesktopAttachSelectsFourPanesWithoutChangingHostFocus(t *testing.T) {
	s, host, _, wt := newTestAgentHookEnv(t)
	tabs := []string{"left-top", "left-bottom", "right-top", "right-bottom"}
	for _, tab := range tabs {
		registerSimulatedPTY(t, s, host, "term_"+tab, "inc_"+tab, tab, wt, "", 0)
	}
	call := func(method string, params map[string]any) any {
		t.Helper()
		out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		return out
	}
	broadcasts := 0
	s.tabSubs = []*sessionTabSubscriber{{all: true, sendOverride: func([]byte) { broadcasts++ }}}
	call("session.tabs.activate", map[string]any{"worktree": "id:" + wt, "tabId": tabs[0]})
	if broadcasts != 1 {
		t.Fatalf("host activation should notify other clients once, got %d", broadcasts)
	}
	for _, tab := range tabs {
		row := call("terminal.resolvePane", map[string]any{"worktreeId": wt, "paneKey": tab + ":" + tab})
		resolved, _ := row.(map[string]any)["terminal"].(*orcarpc.TerminalInfo)
		if resolved == nil || resolved.Handle != "term_"+tab {
			t.Fatalf("attach resolved the wrong live PTY for %s: %+v", tab, resolved)
		}
		reply := call("session.tabs.activate", map[string]any{
			"worktree": "id:" + wt, "tabId": tab, "leafId": tab,
			"navigation": "caller", "notifyClients": false,
		}).(orcarpc.SessionTabsSnapshot)
		if reply.ActiveTabID != tab || len(reply.Tabs) != 4 {
			t.Fatalf("caller did not receive the selected pane and its siblings: %+v", reply)
		}
	}
	_, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
		Method: "terminal.resolvePane",
		Params: mustJSON(map[string]any{"worktreeId": wt, "paneKey": tabs[0] + ":missing"}),
	})
	if rpcErr == nil || rpcErr.Code != "terminal_not_found" || rpcErr.Message != "terminal_not_found" {
		t.Fatalf("missing leaf did not return the absence verdict: %+v", rpcErr)
	}
	final := call("session.tabs.list", map[string]any{"worktree": "id:" + wt}).(orcarpc.SessionTabsSnapshot)
	if final.ActiveTabID != tabs[0] || broadcasts != 1 {
		t.Fatalf("desktop attachment changed shared navigation: active=%q broadcasts=%d", final.ActiveTabID, broadcasts)
	}
}

func TestHostActivationPublishesConsistentLiveTabsWithoutRewritingFocus(t *testing.T) {
	s, host, _, wt := newTestAgentHookEnv(t)
	registerSimulatedPTY(t, s, host, "term_one", "inc_one", "one", wt, "", 0)
	registerSimulatedPTY(t, s, host, "term_two", "inc_two", "two", "other", "", 0)
	reads := 0
	s.terminal.listSessionsOverride = func(ctx context.Context) ([]ptyhost.Session, error) {
		reads++
		sessions, err := host.list(ctx)
		for i := range sessions {
			sessions[i].AgentStatus = `{"agentType":"omp","state":"working"}`
			if reads%2 == 0 {
				sessions[i].AgentStatus = `{"agentType":"omp","state":"done"}`
			}
		}
		return sessions, err
	}
	var update struct {
		Snapshot  orcarpc.SessionTabsSnapshot   `json:"snapshot"`
		Snapshots []orcarpc.SessionTabsSnapshot `json:"snapshots"`
	}
	s.tabSubs = []*sessionTabSubscriber{{all: true, sendOverride: func(b []byte) {
		var frame orcarpc.Response
		if json.Unmarshal(b, &frame) != nil || json.Unmarshal(frame.Result, &update) != nil {
			t.Fatal("invalid tabs update")
		}
	}}}
	activate := func() {
		t.Helper()
		reads = 0
		out, rpcErr := s.catalog.dispatchTabsCtx(t.Context(), localrpc.Request{
			Method: "session.tabs.activate",
			Params: mustJSON(map[string]any{"worktree": "id:" + wt, "tabId": "one", "navigation": "host"}),
		})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		snap := out.(orcarpc.SessionTabsSnapshot)
		if reads != 2 || snap.ActiveTabID != "one" || update.Snapshot.Worktree != wt || len(update.Snapshots) != 2 {
			t.Fatalf("expected one validation and one shared publication read; reads=%d reply=%+v update=%+v", reads, snap, update)
		}
		for _, row := range append(update.Snapshots, update.Snapshot, snap) {
			if row.SnapshotVersion != snap.SnapshotVersion || len(row.Tabs) != 1 || row.Tabs[0].AgentStatus == nil || row.Tabs[0].AgentStatus.State != "done" {
				t.Fatalf("mismatched PTY generation in activation: %+v", row)
			}
		}
	}
	activate()
	revision := s.catalog.currentWorkspace().Revision
	activate()
	if s.catalog.currentWorkspace().Revision != revision {
		t.Fatal("reactivating the same host tab rewrote the profile")
	}
}

func TestActivateStructuredChatAcceptsCanonicalAlias(t *testing.T) {
	s, _, _, wt := newTestAgentHookEnv(t)
	s.agentSessions = &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"chat": {SessionID: "chat", WorktreeID: wt, Title: "Live chat", Agent: "codex"},
	}}
	out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
		Method: "session.tabs.activate",
		Params: mustJSON(map[string]any{"worktree": "id:" + wt, "tabId": "agent-session:chat"}),
	})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	snap, ok := out.(orcarpc.SessionTabsSnapshot)
	if !ok {
		t.Fatalf("activation returned %T, want session snapshot", out)
	}
	if snap.ActiveTabID != "chat" {
		t.Fatalf("canonical chat alias did not activate its row: active=%q tabs=%+v", snap.ActiveTabID, snap.Tabs)
	}
}

// A chat opened beside tabs of a saved group is in no saved group yet.
// Selecting it must make it the tab its group shows, or the desktop keeps
// showing the group's earlier tab.
func TestActivateStructuredChatSelectsItInItsSavedGroup(t *testing.T) {
	s, _, _, wt := newTestAgentHookEnv(t)
	s.agentSessions = &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"first": {SessionID: "first", WorktreeID: wt, Title: "Earlier chat", Agent: "omp"},
		"chat":  {SessionID: "chat", WorktreeID: wt, Title: "New chat", Agent: "omp"},
	}}
	saved := mustJSON(map[string]any{
		"tabGroups":             map[string]any{wt: []map[string]any{{"id": "group", "worktreeId": wt, "tabOrder": []string{"first"}, "activeTabId": "first"}}},
		"activeTabIdByWorktree": map[string]string{wt: "first"},
	})
	if _, err := s.catalog.currentStore().MutateDomains(t.Context(), []string{"workspaceSession"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"workspaceSession": saved}, nil
	}); err != nil {
		t.Fatal(err)
	}
	activate := func(tabID string) orcarpc.SessionTabsSnapshot {
		t.Helper()
		out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
			Method: "session.tabs.activate",
			Params: mustJSON(map[string]any{"worktree": "id:" + wt, "tabId": tabID, "navigation": "host"}),
		})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		return out.(orcarpc.SessionTabsSnapshot)
	}
	for _, step := range []struct{ tabID, want string }{
		{"agent-session:chat", "chat"},
		{"agent-session:first", "first"},
		{"agent-session:chat", "chat"},
	} {
		snap := activate(step.tabID)
		if len(snap.TabGroups) != 1 || snap.ActiveTabID != step.want || snap.TabGroups[0].ActiveTabID != step.want ||
			strings.Join(snap.TabGroups[0].TabOrder, ",") != "first,chat" {
			t.Fatalf("after selecting %s: active=%q groups=%+v", step.tabID, snap.ActiveTabID, snap.TabGroups)
		}
	}
}

func TestLiveTabsInventoryAndFlattenedUpdate(t *testing.T) {
	s := &runtimeServer{id: "runtime"}
	s.agentSessions = &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"chat": {SessionID: "chat", WorktreeID: "live-worktree", Title: "Live chat"},
	}}
	s.catalog = catalog{server: s}
	result, rpcErr := s.catalog.dispatchTabs(localrpc.Request{Method: "session.tabs.listAll", Params: json.RawMessage(`{}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	snapshots := result.(map[string]any)["snapshots"].([]orcarpc.SessionTabsSnapshot)
	if len(snapshots) != 1 || snapshots[0].Worktree != "live-worktree" || len(snapshots[0].Tabs) != 1 ||
		len(snapshots[0].TabGroups) != 1 || snapshots[0].TabGroups[0].TabOrder[0] != "chat" {
		t.Fatalf("live-only session missing from inventory: %#v", snapshots)
	}
	var frame orcarpc.Response
	s.tabSubs = []*sessionTabSubscriber{{all: true, reqID: "request", subID: "sub", sendOverride: func(b []byte) {
		if err := json.Unmarshal(b, &frame); err != nil {
			t.Fatal(err)
		}
	}}}
	s.broadcastSessionTabsUpdated("live-worktree")
	var update struct {
		Type     string                   `json:"type"`
		Worktree string                   `json:"worktree"`
		Tabs     []orcarpc.SessionTabItem `json:"tabs"`
	}
	if err := json.Unmarshal(frame.Result, &update); err != nil {
		t.Fatal(err)
	}
	if update.Type != "updated" || update.Worktree != "live-worktree" || len(update.Tabs) != 1 || update.Tabs[0].ID != "chat" {
		t.Fatalf("update is not a flattened snapshot: %#v", update)
	}
}

func TestLiveTabsRetainPublishedGroupLayout(t *testing.T) {
	s := &runtimeServer{id: "runtime"}
	s.agentSessions = &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"one": {SessionID: "one", WorktreeID: "wt"},
		"two": {SessionID: "two", WorktreeID: "wt"},
	}}
	s.catalog = catalog{server: s, imported: profile.Workspace{WorkspaceSession: profile.WorkspaceSession{
		SavedTabGroups: map[string][]profile.SessionTabGroup{"wt": {
			{ID: "left", WorktreeID: "wt", TabOrder: []string{"one"}},
			{ID: "right", WorktreeID: "wt", TabOrder: []string{"two"}},
		}},
		SavedTabGroupLayouts: map[string]profile.SessionTabGroupLayout{"wt": {
			Type: "split", Direction: "horizontal",
			First:  &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "left"},
			Second: &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "right"},
		}},
		ActiveGroupIDByWorktree: map[string]json.RawMessage{"wt": json.RawMessage(`"right"`)},
		ActiveTabIDByWorktree:   map[string]json.RawMessage{"wt": json.RawMessage(`"two"`)},
	}}}
	snap := s.catalog.savedTabsSnapshot("wt")
	if len(snap.TabGroups) != 2 || snap.TabGroupLayout == nil || snap.TabGroupLayout.Direction != "horizontal" ||
		snap.ActiveGroupID != "right" || snap.ActiveTabID != "two" {
		t.Fatalf("live group topology lost: %#v", snap)
	}
}

func TestTerminalCloseTargetsOnlyTheRequestedLeaf(t *testing.T) {
	left := orcarpc.TerminalInfo{Handle: "term_left", TabID: "parent", LeafID: "left"}
	right := orcarpc.TerminalInfo{Handle: "term_right", TabID: "parent", LeafID: "right"}
	for _, selector := range []sessionTabCloseSelector{
		{TabID: "parent", LeafID: "left", Terminal: left.Handle},
		{TabID: "parent::left"},
		{Terminal: left.Handle},
	} {
		closing, ids, stale := selectTerminalTabClose(selector, []orcarpc.TerminalInfo{left, right})
		if stale || len(closing) != 1 || closing[0].Handle != left.Handle || ids["parent"] {
			t.Fatalf("pane selector %+v did not preserve its parent and sibling: %+v, %v, %v", selector, closing, ids, stale)
		}
	}
	_, _, stale := selectTerminalTabClose(sessionTabCloseSelector{TabID: "parent", LeafID: "left", Terminal: right.Handle}, []orcarpc.TerminalInfo{left, right})
	if !stale {
		t.Fatal("mismatched leaf and handle were not rejected")
	}
	for _, selector := range []sessionTabCloseSelector{{TabID: "parent"}, {TabID: "parent", Terminal: left.Handle}} {
		closing, ids, stale := selectTerminalTabClose(selector, []orcarpc.TerminalInfo{left, right})
		if stale || len(closing) != 2 || !ids["parent"] {
			t.Fatalf("explicit parent close omitted a pane or its saved tab: %+v, %v, %v", closing, ids, stale)
		}
	}
}

func TestNativePanelCloseUpdatesConnectedSessionTabSubscribers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	s.tabSnapVersion.Store(1)
	host := newFakeLivePTYHarness()
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), listSessionsOverride: host.list}
	ptyClient, emitExit := newTerminalProtocolFixture(t, ctx, host)
	s.terminal.host = ptyClient

	const direct = "direct-worktree"
	const split = "split-worktree"
	for _, rec := range []orcarpc.TerminalInfo{
		{Handle: "term_direct", WorktreeID: direct, IncarnationID: "direct-incarnation"},
		{Handle: "term_left", WorktreeID: split, TabID: "parent", LeafID: "left", IncarnationID: "left-incarnation"},
		{Handle: "term_right", WorktreeID: split, TabID: "parent", LeafID: "right", IncarnationID: "right-incarnation"},
	} {
		if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, rec.Handle+".json"), mustJSON(rec)); err != nil {
			t.Fatal(err)
		}
		host.upsert(ptyhost.Session{SessionID: rec.Handle, IsAlive: true, IncarnationID: rec.IncarnationID})
	}
	store := s.catalog.currentStore()
	if store == nil {
		t.Fatal("isolated candidate store not active")
	}
	saved := json.RawMessage(`{
		"unifiedTabs":{"split-worktree":[{"id":"parent","entityId":"terminal-entity","groupId":"group","worktreeId":"split-worktree","contentType":"terminal"}]},
		"tabsByWorktree":{"split-worktree":[{"id":"terminal-entity","worktreeId":"split-worktree","title":"Saved terminal"}]},
		"tabGroups":{"split-worktree":[{"id":"group","worktreeId":"split-worktree","tabOrder":["parent"],"activeTabId":"parent"}]}
	}`)
	if _, err := store.MutateDomains(ctx, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"workspaceSession": saved, "workspaceSessionsByHostId": mustJSON(map[string]json.RawMessage{"local": saved})}, nil
	}); err != nil {
		t.Fatal(err)
	}

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	mux := &multiplex{server: s}
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, mux.dispatch))
	defer listener.Close()
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	defer client.Close()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	go mux.routeEvents()
	subscribe := func(method string, params map[string]string) <-chan json.RawMessage {
		t.Helper()
		feed, err := client.Subscribe(ctx, method, params)
		if err != nil {
			t.Fatal(err)
		}
		return feed
	}
	type update struct {
		orcarpc.SessionTabsSnapshot
		Type           string                        `json:"type"`
		SubscriptionID string                        `json:"subscriptionId"`
		Snapshot       orcarpc.SessionTabsSnapshot   `json:"snapshot"`
		Snapshots      []orcarpc.SessionTabsSnapshot `json:"snapshots"`
	}
	next := func(feed <-chan json.RawMessage) update {
		t.Helper()
		select {
		case raw := <-feed:
			var out update
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			return out
		case <-ctx.Done():
			t.Fatal("timed out waiting for tab subscription")
			return update{}
		}
	}
	check := func(frame update, sub, wt string, after int, handle, parent, leaf string, wantTabs int) {
		t.Helper()
		proof := orcarpc.RetiredTerminalSurface{
			ParentTabID: parent, LeafID: leaf, PtyID: handle, Terminal: handle,
			IncarnationID: strings.TrimPrefix(handle, "term_") + "-incarnation",
		}
		if frame.Type != "updated" || frame.SubscriptionID != sub || frame.Worktree != wt ||
			frame.SnapshotVersion <= after || frame.PublicationEpoch != "gorca:"+s.id {
			t.Fatalf("wrong subscription update: %+v", frame)
		}
		for _, snapshot := range []orcarpc.SessionTabsSnapshot{frame.SessionTabsSnapshot, frame.Snapshot} {
			if snapshot.Tabs == nil || len(snapshot.Tabs) != wantTabs ||
				slices.ContainsFunc(snapshot.Tabs, func(tab orcarpc.SessionTabItem) bool { return tab.Terminal == handle }) ||
				!slices.Contains(snapshot.RetiredTerminalSurfaces, proof) {
				t.Fatalf("close did not publish authoritative retirement for %s: %+v", handle, snapshot)
			}
		}
	}
	closePanel := func(params sessionTabCloseSelector) {
		t.Helper()
		if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "native-close", Method: "session.tabs.close", Params: mustJSON(params)}); rpcErr != nil {
			t.Fatal(rpcErr)
		}
	}

	all := subscribe("session.tabs.subscribeAll", nil)
	allInitial := next(all)
	if allInitial.Type != "snapshots" || len(allInitial.Snapshots) != 2 {
		t.Fatalf("paired inventory did not see both worktrees: %+v", allInitial)
	}
	active := subscribe("session.tabs.subscribe", map[string]string{"worktree": "id:" + split})
	activeInitial := next(active)
	if activeInitial.Type != "snapshot" || len(activeInitial.Tabs) != 2 {
		t.Fatalf("paired active subscription did not see the two panes: %+v", activeInitial)
	}

	closePanel(sessionTabCloseSelector{Worktree: "id:" + direct, Terminal: "term_direct"})
	event := next(all)
	check(event, allInitial.SubscriptionID, direct, activeInitial.SnapshotVersion, "term_direct", "term_direct", "term_direct", 0)
	if !slices.ContainsFunc(event.Snapshots, func(snapshot orcarpc.SessionTabsSnapshot) bool {
		return snapshot.Worktree == direct && snapshot.Tabs != nil && len(snapshot.Tabs) == 0
	}) {
		t.Fatalf("last standalone close omitted the workspace from its update inventory: %+v", event.Snapshots)
	}

	closePanel(sessionTabCloseSelector{Worktree: split, TabID: "parent::left", LeafID: "left", Terminal: "term_left"})
	left := next(active)
	check(left, activeInitial.SubscriptionID, split, activeInitial.SnapshotVersion, "term_left", "parent", "left", 1)
	check(next(all), allInitial.SubscriptionID, split, event.SnapshotVersion, "term_left", "parent", "left", 1)
	if left.Tabs[0].Terminal != "term_right" || left.Tabs[0].LeafID != "right" || len(store.Workspace().WorkspaceSession.SavedUnifiedTabs[split]) != 1 {
		t.Fatalf("closing one leaf removed its sibling or durable parent: %+v", left.Tabs)
	}
	// The final pane exits without a close RPC, after terminal.list has already
	// observed it missing. The connected Electron stream still needs proof.
	host.remove("term_right")
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "refresh-terminals", Method: "terminal.list"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	emitExit("term_right")
	last := next(active)
	check(last, activeInitial.SubscriptionID, split, left.SnapshotVersion, "term_right", "parent", "right", 0)
	check(last, activeInitial.SubscriptionID, split, left.SnapshotVersion, "term_left", "parent", "left", 0)
	ws := store.Workspace()
	for _, saved := range []profile.WorkspaceSession{ws.WorkspaceSession, ws.WorkspaceSessionsByHostID["local"]} {
		if len(saved.SavedUnifiedTabs[split]) != 0 || len(saved.SavedTerminalTabs[split]) != 0 {
			t.Fatalf("closed terminal would be restored from saved state: %+v", saved)
		}
	}
}

func TestMobileNewTabLaunchesAgentInWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, host, _, wt := newTestAgentHookEnv(t)
	s.terminal.host, _ = newTerminalProtocolFixture(t, ctx, host)
	worktree, rpcErr := s.catalog.resolveWorktree(ctx, wt)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	principal := &paired.Principal{Scope: "mobile", DeviceID: "test-mobile"}
	for _, tc := range []struct {
		agent  string
		method string
		extra  map[string]any
	}{
		{agent: "omp", method: "agent.launchReplay", extra: map[string]any{"operationId": "mobile-omp"}},
		// An unpicked phone launch follows the host's default surface, a terminal unless set to chat.
		{agent: "claude", method: "agent.launchReplay", extra: map[string]any{"operationId": "mobile-claude"}},
		{agent: "codex", method: "agent.launch", extra: map[string]any{"nativeChatDefault": false}},
		{agent: "antigravity", method: "agent.launchReplay", extra: map[string]any{"operationId": "mobile-antigravity"}},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			params := tc.extra
			params["agent"] = tc.agent
			params["target"] = map[string]string{"kind": "existing", "worktree": "id:" + wt}
			reply, rpcErr := s.dispatch(ctx, principal, localrpc.Request{
				ID: tc.agent, Method: tc.method, Params: mustJSON(params),
			})
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			var result struct {
				WorktreeID string `json:"worktreeId"`
				Outcome    struct {
					Kind    string `json:"kind"`
					Handle  string `json:"handle"`
					PaneKey string `json:"paneKey"`
				} `json:"outcome"`
			}
			if err := json.Unmarshal(mustJSON(reply), &result); err != nil {
				t.Fatal(err)
			}
			if result.WorktreeID != wt || result.Outcome.Kind != "terminal" || result.Outcome.Handle == "" {
				t.Fatalf("unexpected launch result: %+v", result)
			}
			term, ok := s.terminal.readTerminalTabRecord(result.Outcome.Handle)
			if !ok || term.Cwd != worktree.Path || term.WorktreeID != wt || term.LaunchAgent != tc.agent {
				t.Fatalf("unexpected launched terminal: %+v (found: %v)", term, ok)
			}
			if result.Outcome.PaneKey != term.TabID+":"+term.LeafID {
				t.Fatalf("pane key %q does not identify terminal %+v", result.Outcome.PaneKey, term)
			}
		})
	}
}

func TestTerminalCreateTitlesSurviveOSCAndRemainRenamable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	host := newFakeLivePTYHarness()
	const earlyOSC = "Early shell title"
	const laterOSC = "Later shell title"
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, host, earlyOSC)
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: ptyClient, listSessionsOverride: host.list}

	call := func(method string, params any, dst any) {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		if dst != nil {
			if err := json.Unmarshal(mustJSON(out), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}, nil)
	var listed worktreeList
	call("worktree.list", nil, &listed)
	if len(listed.Worktrees) != 1 {
		t.Fatalf("expected one fixture workspace: %+v", listed)
	}
	wt := listed.Worktrees[0].ID
	workspaceParam := "id:" + wt
	var direct struct{ Terminal orcarpc.TerminalInfo }
	call("terminal.create", map[string]string{"worktree": workspaceParam, "title": " Direct title "}, &direct)
	if direct.Terminal.Title != "Direct title" {
		t.Fatalf("direct create title: %+v", direct.Terminal)
	}
	var outer, split, inferred struct{ Tab orcarpc.SessionTabItem }
	call("session.tabs.createTerminal", map[string]string{"worktree": workspaceParam, "title": " Outer title "}, &outer)
	call("session.tabs.createTerminal", map[string]string{
		"worktree": workspaceParam, "afterTabId": outer.Tab.ID, "afterLeafId": outer.Tab.LeafID,
		"splitDirection": "horizontal", "title": " Split title ",
	}, &split)
	call("session.tabs.createTerminal", map[string]string{
		"worktree": workspaceParam, "afterTabId": outer.Tab.ID, "afterLeafId": split.Tab.LeafID,
		"splitDirection": "horizontal", "title": "   ",
	}, &inferred)
	if outer.Tab.Title != "Outer title" || split.Tab.Title != "Split title" || inferred.Tab.Title != earlyOSC || inferred.Tab.CustomTitle != "" {
		t.Fatalf("unexpected create titles: outer=%+v split=%+v inferred=%+v", outer.Tab, split.Tab, inferred.Tab)
	}
	if record, ok := s.terminal.readTerminalTabRecord(inferred.Tab.Terminal); !ok || record.Title != "" || record.CustomTitle != "" {
		t.Fatalf("OSC leaked into persisted record: %+v", record)
	}
	check := func(wantSplit, wantInferred string) {
		t.Helper()
		want := map[string]string{
			direct.Terminal.Handle: "Direct title", outer.Tab.Terminal: "Outer title",
			split.Tab.Terminal: wantSplit, inferred.Tab.Terminal: wantInferred,
		}
		var inventory struct{ Terminals []orcarpc.TerminalInfo }
		call("terminal.list", map[string]string{"worktree": workspaceParam}, &inventory)
		if len(inventory.Terminals) != len(want) {
			t.Fatalf("unexpected terminal inventory: %+v", inventory)
		}
		for _, record := range inventory.Terminals {
			if record.Title != want[record.Handle] {
				t.Fatalf("unexpected record title: %+v", record)
			}
		}
		rows := s.catalog.savedTabsSnapshot(wt).Tabs
		if len(rows) != len(want) {
			t.Fatalf("unexpected projected tabs: %+v", rows)
		}
		for _, row := range rows {
			if row.Title != want[row.Terminal] {
				t.Fatalf("unexpected projected title: %+v", row)
			}
			if row.ParentLayout != nil && row.ParentLayout.TitlesByLeafID[row.LeafID] != row.Title {
				t.Fatalf("layout title disagrees with projected title: %+v", row)
			}
		}
	}
	check("Split title", earlyOSC)
	inventory, err := host.list(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range inventory {
		session.LastTitle = laterOSC
		host.upsert(session)
	}
	call("terminal.rename", map[string]string{"terminal": split.Tab.Terminal, "title": " Renamed "}, nil)
	check("Renamed", laterOSC)
	call("terminal.setPaneTitle", map[string]string{"terminal": split.Tab.Terminal, "title": ""}, nil)
	check(laterOSC, laterOSC)

	// A legacy sleep journal stored an unclassified display title. Waking it
	// must not pin that OSC title, while an explicitly saved title stays manual.
	journal := &terminalSleepJournal{Panes: []sleepingTerminal{
		{
			OldHandle: "term_oldmanual", NewHandle: "term_newmanual", ManualTitle: "Manual wake",
			Launch: orcarpc.TerminalCreateParams{Worktree: workspaceParam},
		},
		{
			OldHandle: "term_oldosc", NewHandle: "term_newosc",
			Launch: orcarpc.TerminalCreateParams{Worktree: workspaceParam, Title: "Stale OSC"},
		},
	}}
	if err := s.terminal.writeSleepJournal(wt, journal); err != nil {
		t.Fatal(err)
	}
	if rpcErr := s.wakeWorkspaceTerminals(ctx, wt); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var woke struct{ Terminals []orcarpc.TerminalInfo }
	call("terminal.list", map[string]string{"worktree": workspaceParam}, &woke)
	wantWoken := map[string]string{"term_newmanual": "Manual wake", "term_newosc": earlyOSC}
	for _, record := range woke.Terminals {
		if wantTitle, ok := wantWoken[record.Handle]; ok {
			if record.Title != wantTitle {
				t.Fatalf("unexpected title after waking: %+v", record)
			}
			delete(wantWoken, record.Handle)
		}
	}
	if len(wantWoken) != 0 {
		t.Fatalf("missing woken terminals: %v", wantWoken)
	}
}

func TestPairedTerminalPaneSplitKeepsOuterTab(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	host := newFakeLivePTYHarness()
	ptyClient, emitExit := newTerminalProtocolFixture(t, ctx, host)
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: ptyClient, listSessionsOverride: host.list}
	local := func(method string, params any) any {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		return out
	}
	local("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"})
	var listed worktreeList
	if err := json.Unmarshal(mustJSON(local("worktree.list", nil)), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Worktrees) != 1 {
		t.Fatalf("expected one fixture workspace, got %+v", listed)
	}
	wt := listed.Worktrees[0].ID
	initial := local("terminal.create", map[string]string{"worktree": "id:" + wt}).(map[string]any)["terminal"].(orcarpc.TerminalInfo)
	if initial.TabID != "" || initial.LeafID != "" {
		t.Fatalf("direct terminal unexpectedly supplied a pane binding: %+v", initial)
	}

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	mux := &multiplex{server: s, streams: make(map[*paired.Connection]map[uint32]*terminalStream)}
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, mux.dispatch))
	defer listener.Close()
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	defer client.Close()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	go mux.routeEvents()
	frames := make(chan orcarpc.TerminalStreamFrame, 32)
	client.SetBinaryHandler(func(raw []byte) {
		if frame, err := orcarpc.DecodeTerminalStreamFrame(raw); err == nil && (frame.Opcode == orcarpc.OpSnapshotEnd || frame.Opcode == orcarpc.OpError) {
			frames <- frame
		}
	})
	events, err := client.Subscribe(ctx, "terminal.multiplex", nil)
	if err != nil {
		t.Fatal(err)
	}
	type streamEvent struct {
		Type     string `json:"type"`
		StreamID uint32 `json:"streamId"`
		Verdict  string `json:"verdict"`
	}
	nextStreamEvent := func(kind string) streamEvent {
		t.Helper()
		for {
			select {
			case raw, ok := <-events:
				if !ok {
					t.Fatal("multiplex subscription closed")
				}
				var event streamEvent
				if err := json.Unmarshal(raw, &event); err != nil {
					t.Fatal(err)
				}
				if event.Type == kind {
					return event
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for multiplex %s", kind)
			}
		}
	}
	nextStreamEvent("ready")
	attach := func(id uint32, handle string) {
		t.Helper()
		p := orcarpc.MultiplexSubscribePayload{StreamID: id, Terminal: handle, Client: &orcarpc.MultiplexClient{Type: "desktop"}}
		if err := client.SendBinary(orcarpc.EncodeTerminalStreamFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSubscribe, Payload: mustJSON(p)})); err != nil {
			t.Fatal(err)
		}
		select {
		case frame := <-frames:
			if frame.Opcode == orcarpc.OpError {
				t.Fatalf("could not attach to stream %d: %s", id, frame.Payload)
			}
			if frame.StreamID != id {
				t.Fatalf("expected snapshot for stream %d, got %d", id, frame.StreamID)
			}
		case <-ctx.Done():
			t.Fatalf("timed out attaching to stream %d", id)
		}
	}
	feed, err := client.Subscribe(ctx, "session.tabs.subscribe", map[string]string{"worktree": "id:" + wt})
	if err != nil {
		t.Fatal(err)
	}
	next := func() orcarpc.SessionTabsSnapshot {
		t.Helper()
		select {
		case raw := <-feed:
			var snapshot orcarpc.SessionTabsSnapshot
			if err := json.Unmarshal(raw, &snapshot); err != nil {
				t.Fatal(err)
			}
			return snapshot
		case <-ctx.Done():
			t.Fatal("timed out waiting for the paired tab subscription")
			return orcarpc.SessionTabsSnapshot{}
		}
	}
	before := next()
	if len(before.Tabs) != 1 || before.Tabs[0].ParentTabID != initial.Handle || before.Tabs[0].LeafID != initial.Handle || len(before.TabGroups) != 1 {
		t.Fatalf("incorrect initial standalone terminal: %+v", before)
	}
	create := func(afterLeaf, direction string) orcarpc.SessionTabItem {
		t.Helper()
		var out struct{ Tab orcarpc.SessionTabItem }
		params := map[string]string{"worktree": "id:" + wt, "afterTabId": initial.Handle, "afterLeafId": afterLeaf, "splitDirection": direction}
		if err := client.Call(ctx, "session.tabs.createTerminal", params, &out); err != nil {
			t.Fatal(err)
		}
		if out.Tab.Terminal == "" || out.Tab.ParentTabID != initial.Handle || out.Tab.LeafID == afterLeaf {
			t.Fatalf("split did not create a sibling pane: %+v", out.Tab)
		}
		return out.Tab
	}
	check := func(snapshot orcarpc.SessionTabsSnapshot, root *orcarpc.TerminalLayoutNode, handles map[string]string, active string) {
		t.Helper()
		if len(snapshot.Tabs) != len(handles) || len(snapshot.TabGroups) != 1 ||
			snapshot.TabGroups[0].ID != before.TabGroups[0].ID ||
			!slices.Equal(snapshot.TabGroups[0].TabOrder, []string{initial.Handle}) ||
			string(mustJSON(snapshot.TabGroupLayout)) != string(mustJSON(before.TabGroupLayout)) {
			t.Fatalf("inner split changed outer tab topology: %+v", snapshot)
		}
		for _, row := range snapshot.Tabs {
			layout := row.ParentLayout
			if row.ParentTabID != initial.Handle || row.Terminal != handles[row.LeafID] ||
				layout == nil || layout.ActiveLeafID != active || row.IsActive != (row.LeafID == active) ||
				string(mustJSON(layout.Root)) != string(mustJSON(root)) ||
				string(mustJSON(layout.PtyIDsByLeafID)) != string(mustJSON(handles)) {
				t.Fatalf("bad pane or mismatched sibling layout: %+v", row)
			}
		}
	}
	right := create(initial.Handle, "horizontal")
	horizontal := &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "vertical", Ratio: 0.5,
		First: terminalPaneLeaf(initial.Handle), Second: terminalPaneLeaf(right.LeafID),
	}
	handles := map[string]string{initial.Handle: initial.Handle, right.LeafID: right.Terminal}
	check(next(), horizontal, handles, right.LeafID)

	// An exact handle can select an already split leaf; the nested split wraps that leaf only.
	bottom := create(right.Terminal, "vertical")
	vertical := &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "horizontal", Ratio: 0.5,
		First: terminalPaneLeaf(right.LeafID), Second: terminalPaneLeaf(bottom.LeafID),
	}
	horizontal.Second = vertical
	handles[bottom.LeafID] = bottom.Terminal
	check(next(), horizontal, handles, bottom.LeafID)

	attach(1, initial.Handle)
	attach(2, right.Terminal)
	attach(3, bottom.Terminal)
	// GOrca sends all three coordinates even when the original leaf doubles as the parent ID.
	if err := client.Call(ctx, "session.tabs.close", map[string]string{
		"worktree": "id:" + wt, "tabId": initial.Handle, "leafId": initial.Handle,
		"terminal": initial.Handle, "reason": "user",
	}, nil); err != nil {
		t.Fatal(err)
	}
	emitExit(initial.Handle)
	delete(handles, initial.Handle)
	assertRetirement := func(snapshot orcarpc.SessionTabsSnapshot, leaf, handle string) {
		t.Helper()
		if !slices.ContainsFunc(snapshot.RetiredTerminalSurfaces, func(proof orcarpc.RetiredTerminalSurface) bool {
			return proof.ParentTabID == initial.Handle && proof.LeafID == leaf && proof.Terminal == handle
		}) {
			t.Fatalf("missing retirement proof for %s/%s: %+v", leaf, handle, snapshot.RetiredTerminalSurfaces)
		}
		err := client.Call(ctx, "terminal.resolvePane", map[string]string{
			"worktreeId": wt, "paneKey": initial.Handle + ":" + leaf,
		}, nil)
		var rpcErr *orcarpc.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != "terminal_not_found" || rpcErr.Message != "terminal_not_found" {
			t.Fatalf("retired pane did not resolve as absent: %v", err)
		}
	}
	if end := nextStreamEvent("end"); end.StreamID != 1 || end.Verdict != "exited" {
		t.Fatalf("ended the wrong PTY or sent a non-exit verdict: %+v", end)
	}
	closed := next()
	check(closed, vertical, handles, bottom.LeafID)
	assertRetirement(closed, initial.Handle, initial.Handle)
	host.remove(bottom.Terminal)
	emitExit(bottom.Terminal)
	delete(handles, bottom.LeafID)
	if end := nextStreamEvent("end"); end.StreamID != 3 || end.Verdict != "exited" {
		t.Fatalf("natural exit ended the wrong PTY or sent a non-exit verdict: %+v", end)
	}
	exited := next()
	check(exited, terminalPaneLeaf(right.LeafID), handles, right.LeafID)
	assertRetirement(exited, bottom.LeafID, bottom.Terminal)

	// The remaining pane is restored from the persisted tree, not a new fallback top-level tab.
	var reloaded orcarpc.SessionTabsSnapshot
	if err := client.Call(ctx, "session.tabs.list", map[string]string{"worktree": "id:" + wt}, &reloaded); err != nil {
		t.Fatal(err)
	}
	check(reloaded, terminalPaneLeaf(right.LeafID), handles, right.LeafID)
	assertRetirement(reloaded, initial.Handle, initial.Handle)
	var surviving struct{ Terminal orcarpc.TerminalInfo }
	if err := client.Call(ctx, "terminal.resolvePane", map[string]string{
		"worktreeId": wt, "paneKey": initial.Handle + ":" + right.LeafID,
	}, &surviving); err != nil || surviving.Terminal.Handle != right.Terminal {
		t.Fatalf("sibling PTY lost after closing its neighbors: %+v, %v", surviving, err)
	}
}

// The fixture runs the terminal control protocol without owning live user PTYs.
func newTerminalProtocolFixture(t *testing.T, ctx context.Context, host *fakeLivePTYHarness, startupTitle ...string) (*ptyhost.Client, func(string)) {
	t.Helper()
	listener, path := listenTerminalProtocolFixture(t)
	t.Cleanup(func() { _ = listener.Close() })
	started, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("cannot identify PTY protocol fixture process")
	}
	identity := ptyhost.Identity{PID: os.Getpid(), StartedAtMS: float64(started), LaunchNonce: "terminal-test-fixture"}
	stream := make(chan net.Conn, 1)
	var (
		streamMu   sync.Mutex
		liveStream net.Conn
		outputSeq  uint64
	)
	emit := func(frame []byte) error {
		streamMu.Lock()
		defer streamMu.Unlock()
		_, err := liveStream.Write(frame)
		return err
	}
	go func() {
		// Input opens its own control socket on first write. Accept it and
		// any replacement control sockets until cleanup closes the listener.
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
				defer stop()
				dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
				var hello struct {
					StreamFraming string `json:"streamFraming"`
				}
				if err := dec.Decode(&hello); err != nil {
					return
				}
				if err := enc.Encode(map[string]any{"type": "hello", "ok": true, "daemonIdentity": identity, "streamFraming": hello.StreamFraming}); err != nil {
					return
				}
				if hello.StreamFraming != "" {
					streamMu.Lock()
					liveStream = conn
					streamMu.Unlock()
					stream <- conn
					<-ctx.Done()
					return
				}
				for {
					var req struct {
						ID      string `json:"id"`
						Type    string `json:"type"`
						Payload struct {
							SessionID string `json:"sessionId"`
							Data      string `json:"data"`
							Cols      int    `json:"cols"`
							Rows      int    `json:"rows"`
						} `json:"payload"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					reply := map[string]any{"id": req.ID, "ok": true, "payload": map[string]any{}}
					switch req.Type {
					case "kill":
						host.remove(req.Payload.SessionID)
					case "createOrAttach":
						handle := req.Payload.SessionID
						incarnation := handle + "-fixture"
						session := ptyhost.Session{SessionID: handle, IsAlive: true, IncarnationID: incarnation}
						if len(startupTitle) != 0 {
							session.LastTitle = startupTitle[0]
						}
						host.upsert(session)
						reply["payload"] = map[string]any{"isNew": true, "incarnationId": incarnation, "snapshot": map[string]string{"lastTitle": session.LastTitle}}
					case "getSnapshot":
						snapshot := map[string]any{"cols": 80, "rows": 24}
						host.mu.Lock()
						sess := host.sessions[req.Payload.SessionID]
						host.mu.Unlock()
						if sess.AgentStatus != "" {
							snapshot["agentStatus"] = sess.AgentStatus
							snapshot["statusAtMs"] = time.Now().UnixMilli()
						}
						reply["payload"] = map[string]any{"snapshot": snapshot}
					case "write":
						if host.onWrite == nil {
							reply["ok"], reply["error"] = false, "unexpected write"
						} else {
							host.onWrite(req.Payload.SessionID, req.Payload.Data)
						}
					case "resize":
						if host.onResize == nil {
							reply["ok"], reply["error"] = false, "unexpected resize"
						} else if out := host.onResize(req.Payload.SessionID, req.Payload.Cols, req.Payload.Rows); len(out) != 0 {
							// The program's redraw can reach the stream before the resize reply.
							streamMu.Lock()
							outputSeq++
							seq := outputSeq
							streamMu.Unlock()
							meta := mustJSON(ptyhost.StreamEvent{Type: "event", Event: "data", SessionID: req.Payload.SessionID, Payload: mustJSON(map[string]uint64{"seq": seq})})
							frame := binary.BigEndian.AppendUint32([]byte{byte(ptyhost.StreamDataFrame)}, uint32(2+len(meta)+len(out)))
							frame = binary.BigEndian.AppendUint16(frame, uint16(len(meta)))
							if err := emit(append(append(frame, meta...), out...)); err != nil {
								reply["ok"], reply["error"] = false, err.Error()
							}
						}
					default:
						reply["ok"], reply["error"] = false, "unexpected PTY fixture request: "+req.Type
					}
					if err := enc.Encode(reply); err != nil {
						return
					}
				}
			}()
		}
	}()
	client, err := ptyhost.Dial(ctx, path, "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	<-stream
	return client, func(handle string) {
		t.Helper()
		body := mustJSON(ptyhost.StreamEvent{Type: "event", Event: "exit", SessionID: handle, Payload: json.RawMessage(`{"exitCode":0}`)})
		frame := binary.BigEndian.AppendUint32([]byte{byte(ptyhost.StreamEventFrame)}, uint32(len(body)))
		if err := emit(append(frame, body...)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSleepingTerminalExitPreservesSavedTab(t *testing.T) {
	s, root := newTestParityServer(t)
	s.catalog.server = s
	host := newFakeLivePTYHarness()
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), listSessionsOverride: host.list}
	const wt, handle = "sleeping-worktree", "term_sleeping"
	rec := orcarpc.TerminalInfo{Handle: handle, WorktreeID: wt, TabID: "saved", LeafID: "leaf"}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, handle+".json"), mustJSON(rec)); err != nil {
		t.Fatal(err)
	}
	if err := s.terminal.writeSleepJournal(wt, &terminalSleepJournal{Generation: 1, Panes: []sleepingTerminal{{
		OldHandle: handle, NewHandle: "term_waking",
		Launch: orcarpc.TerminalCreateParams{Worktree: "id:" + wt, TabID: rec.TabID, LeafID: rec.LeafID},
	}}}); err != nil {
		t.Fatal(err)
	}
	store := s.catalog.currentStore()
	if _, err := store.MutateDomains(t.Context(), []string{"workspaceSession"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"workspaceSession": json.RawMessage(`{"unifiedTabs":{"sleeping-worktree":[{"id":"saved","entityId":"term_sleeping","groupId":"group","worktreeId":"sleeping-worktree","contentType":"terminal"}]}}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if worktree, err := s.applySessionTerminalExit(handle); err != nil || worktree != "" {
		t.Fatalf("sleep exit requested a workspace retirement: %q, %v", worktree, err)
	}
	snapshot := s.catalog.savedTabsSnapshot(wt)
	if !snapshot.TerminalsSleeping || len(snapshot.Tabs) != 1 || snapshot.Tabs[0].ID != "saved" || len(snapshot.RetiredTerminalSurfaces) != 0 {
		t.Fatalf("sleep exit retired rather than preserved the terminal: %+v", snapshot)
	}
}

// A terminal record left behind by a PTY host that died (no exit event ever
// arrived) must not keep its saved tab dormant forever. Only a record from the
// current host can be a PTY exit racing the snapshot.
func TestSnapshotRespawnsTerminalOrphanedByPreviousPTYHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	host := newFakeLivePTYHarness()
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, host)
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: ptyClient, listSessionsOverride: host.list}
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "repo.add", Method: "repo.add", Params: mustJSON(map[string]string{"path": t.TempDir(), "kind": "folder"})}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "worktree.list", Method: "worktree.list"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var listed worktreeList
	if err := json.Unmarshal(mustJSON(out), &listed); err != nil || len(listed.Worktrees) != 1 {
		t.Fatalf("expected one fixture workspace, got %+v, %v", listed, err)
	}
	wt := listed.Worktrees[0].ID
	first, rpcErr := s.catalog.materializeSavedTerminal(ctx, wt, "rebind", "leaf-1", "", nil)
	if rpcErr != nil || first.Handle == "" {
		t.Fatalf("materialize newly restored pane: %+v, %v", first, rpcErr)
	}
	repeated, rpcErr := s.catalog.materializeSavedTerminal(ctx, wt, "rebind", "leaf-1", "", nil)
	if rpcErr != nil || repeated.Handle != first.Handle {
		t.Fatalf("stale second snapshot got %+v, %v; want handle %q", repeated, rpcErr, first.Handle)
	}
	split, rpcErr := s.catalog.materializeSavedTerminal(ctx, wt, "rebind", "leaf-2", "", nil)
	if rpcErr != nil || split.Handle == "" || split.Handle == first.Handle {
		t.Fatalf("different split leaf must get its own handle: %+v, %v", split, rpcErr)
	}

	hostStarted := int64(ptyClient.Identity().StartedAtMS)
	for _, rec := range []orcarpc.TerminalInfo{
		{Handle: "term_older", PtyID: "term_older", IncarnationID: "oldest", WorktreeID: wt, TabID: "orphaned", LeafID: "orphaned", StartedAtMS: hostStarted - 120_000},
		{Handle: "term_orphaned", PtyID: "term_orphaned", IncarnationID: "previous", WorktreeID: wt, TabID: "orphaned", LeafID: "orphaned", StartedAtMS: hostStarted - 60_000, CustomTitle: "Keep this title"},
		{Handle: "term_exiting", PtyID: "term_exiting", WorktreeID: wt, TabID: "exiting", LeafID: "exiting", StartedAtMS: hostStarted + 1},
	} {
		if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, rec.Handle+".json"), mustJSON(rec)); err != nil {
			t.Fatal(err)
		}
	}
	tabs := []map[string]string{
		{"id": "orphaned", "entityId": "term_orphaned", "groupId": "group", "worktreeId": wt, "contentType": "terminal"},
		{"id": "exiting", "entityId": "term_exiting", "groupId": "group", "worktreeId": wt, "contentType": "terminal"},
	}
	session := mustJSON(map[string]any{"unifiedTabs": map[string]any{wt: tabs}})
	if _, err := s.catalog.currentStore().MutateDomains(ctx, []string{"workspaceSession"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"workspaceSession": session}, nil
	}); err != nil {
		t.Fatal(err)
	}

	byID := map[string]orcarpc.SessionTabItem{}
	for _, item := range s.catalog.savedTabsSnapshot(wt).Tabs {
		byID[item.ID] = item
	}
	if got := byID["orphaned"]; got.SavedOnly || got.Status != "ready" || got.Terminal == "" || got.Terminal == "term_orphaned" {
		t.Fatalf("tab orphaned by a dead PTY host stayed dormant: %+v", got)
	}
	if got := byID["orphaned"]; got.Title != "Keep this title" || got.CustomTitle != "Keep this title" {
		t.Fatalf("orphan restore lost the explicit title: %+v", got)
	}
	if got := byID["exiting"]; !got.SavedOnly || got.Terminal != "" {
		t.Fatalf("tab whose PTY just exited on the current host was respawned: %+v", got)
	}
	for _, retired := range []string{"term_older", "term_orphaned"} {
		if _, exists := s.terminal.readTerminalTabRecord(retired); exists {
			t.Fatalf("old terminal %q can still compete for the restored pane", retired)
		}
	}
}

// A file opened on the desktop is part of the host session, so every later
// snapshot lists it (and it stays the active tab) until it is closed.
func TestOpenFileTabPersistsInHostSnapshots(t *testing.T) {
	ctx := t.Context()
	s, _ := newTestParityServer(t)
	s.catalog.server = s
	local := func(method string, params any) any {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return out
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Mobile"), 0o600); err != nil {
		t.Fatal(err)
	}
	local("repo.add", map[string]string{"path": dir, "kind": "folder"})
	var listed worktreeList
	if err := json.Unmarshal(mustJSON(local("worktree.list", nil)), &listed); err != nil || len(listed.Worktrees) != 1 {
		t.Fatalf("expected one fixture workspace, got %+v, %v", listed, err)
	}
	wt := listed.Worktrees[0].ID
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "bad", Method: "session.tabs.openFile", Params: mustJSON(map[string]string{"worktree": "id:" + wt, "relativePath": "../escape.txt"})}); rpcErr == nil {
		t.Fatal("a path outside the workspace was accepted")
	}
	open := func(rel string) orcarpc.SessionTabItem {
		t.Helper()
		var res struct {
			Tab orcarpc.SessionTabItem `json:"tab"`
		}
		if err := json.Unmarshal(mustJSON(local("session.tabs.openFile", map[string]string{"worktree": "id:" + wt, "relativePath": rel})), &res); err != nil {
			t.Fatal(err)
		}
		return res.Tab
	}
	first := open("src/main.go")
	again := open("src/main.go")
	readme := open("README.md")
	if first.ID == "" || again.ID != first.ID || readme.Type != "markdown" {
		t.Fatalf("unexpected open results: %+v %+v %+v", first, again, readme)
	}
	var doc struct {
		Content, Version  string
		IsDirty, Editable *bool
	}
	params := map[string]string{"worktree": "id:" + wt, "tabId": readme.ID}
	if err := json.Unmarshal(mustJSON(local("markdown.readTab", params)), &doc); err != nil || doc.Content != "# Mobile" || doc.Version == "" || doc.IsDirty == nil || *doc.IsDirty || doc.Editable == nil || *doc.Editable {
		t.Fatalf("mobile markdown document: %+v, %v", doc, err)
	}
	for _, tabID := range []string{first.ID, "missing"} {
		if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "bad", Method: "markdown.readTab", Params: mustJSON(map[string]string{"worktree": "id:" + wt, "tabId": tabID, "path": "README.md"})}); rpcErr == nil {
			t.Fatal("invalid tab fell back to an unrelated path")
		}
	}
	params["path"] = "README.md"
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "save", Method: "markdown.saveTab", Params: mustJSON(params)}); rpcErr == nil {
		t.Fatal("read-only tab accepted a write")
	}
	files := func(snap orcarpc.SessionTabsSnapshot) map[string]orcarpc.SessionTabItem {
		out := map[string]orcarpc.SessionTabItem{}
		for _, item := range snap.Tabs {
			if item.Type == "file" || item.Type == "markdown" {
				out[item.RelativePath] = item
			}
		}
		return out
	}
	snap := s.catalog.savedTabsSnapshot(wt)
	got := files(snap)
	if len(got) != 2 || got["src/main.go"].ID != first.ID || snap.ActiveTabID != readme.ID {
		t.Fatalf("host snapshot does not hold the opened files: %+v", snap)
	}
	local("session.tabs.close", map[string]string{"worktree": "id:" + wt, "tabId": first.ID})
	if got = files(s.catalog.savedTabsSnapshot(wt)); len(got) != 1 || got["README.md"].ID != readme.ID {
		t.Fatalf("closing the file tab did not remove it from the host session: %+v", got)
	}
}

func TestSessionTabsActivatePersistsSplitTerminalLeaf(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, _ := newTestParityServer(t)
	s.catalog.server = s
	dir := t.TempDir()
	call := func(method string, params any, out any) {
		t.Helper()
		raw, rErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rErr != nil {
			t.Fatalf("%s: %v", method, rErr)
		}
		if out != nil {
			if err := json.Unmarshal(mustJSON(raw), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("repo.add", map[string]string{"path": dir, "kind": "folder"}, nil)
	var listed worktreeList
	call("worktree.list", nil, &listed)
	if len(listed.Worktrees) != 1 {
		t.Fatalf("expected one worktree, got %+v", listed)
	}
	wt := listed.Worktrees[0].ID

	var first struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	call("session.tabs.createTerminal", map[string]string{"worktree": "id:" + wt}, &first)
	var second, third struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	call("session.tabs.createTerminal", map[string]string{
		"worktree": "id:" + wt, "afterTabId": first.Tab.ID, "afterLeafId": first.Tab.LeafID, "splitDirection": "horizontal",
	}, &second)
	call("session.tabs.createTerminal", map[string]string{
		"worktree": "id:" + wt, "afterTabId": first.Tab.ID, "afterLeafId": second.Tab.LeafID, "splitDirection": "vertical",
	}, &third)

	var other struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	call("session.tabs.createTerminal", map[string]string{"worktree": "id:" + wt}, &other)

	// Focus the first panel in the split tab, switch to the other tab, then switch back.
	var snap orcarpc.SessionTabsSnapshot
	call("session.tabs.activate", map[string]any{
		"worktree": "id:" + wt, "tabId": first.Tab.ID, "leafId": first.Tab.LeafID,
	}, &snap)
	call("session.tabs.activate", map[string]any{
		"worktree": "id:" + wt, "tabId": other.Tab.ID,
	}, &snap)
	call("session.tabs.activate", map[string]any{
		"worktree": "id:" + wt, "tabId": first.Tab.ID,
	}, &snap)

	for _, row := range snap.Tabs {
		if row.ParentTabID == first.Tab.ID {
			if row.ParentLayout == nil || row.ParentLayout.ActiveLeafID != first.Tab.LeafID {
				t.Fatalf("expected active leaf %q after switching back, got %+v", first.Tab.LeafID, row.ParentLayout)
			}
			if row.IsActive != (row.LeafID == first.Tab.LeafID) {
				t.Fatalf("unexpected IsActive for leaf %q: %v", row.LeafID, row.IsActive)
			}
		}
	}
}

// A chat is shown in a group it was never saved in, and a workspace that holds
// only chats has no saved group at all. Splitting from it must still open the
// new terminal beside it.
func TestCreateTerminalSplitsBesideAChatTab(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, _ := newTestParityServer(t)
	s.catalog.server = s
	call := func(method string, params any, dst any) {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		if dst != nil {
			if err := json.Unmarshal(mustJSON(out), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}, nil)
	var listed worktreeList
	call("worktree.list", nil, &listed)
	if len(listed.Worktrees) != 1 {
		t.Fatalf("expected one fixture workspace: %+v", listed)
	}
	wt := listed.Worktrees[0].ID
	s.agentSessions.mu.Lock()
	s.agentSessions.sessions["chat"] = &persistedAgentSession{SessionID: "chat", WorktreeID: wt, Agent: "claude", Status: "idle"}
	s.agentSessions.mu.Unlock()
	listTabs := func() orcarpc.SessionTabsSnapshot {
		var out orcarpc.SessionTabsSnapshot
		call("session.tabs.list", map[string]string{"worktree": "id:" + wt}, &out)
		return out
	}
	groupOf := func(snap orcarpc.SessionTabsSnapshot, tabID string) string {
		for _, group := range snap.TabGroups {
			if slices.Contains(group.TabOrder, tabID) {
				return group.ID
			}
		}
		return ""
	}
	before := listTabs()
	if len(before.Tabs) != 1 || before.Tabs[0].Type != "agent-session" {
		t.Fatalf("expected the chat alone: %+v", before.Tabs)
	}
	chat := before.Tabs[0].ID
	chatGroup := groupOf(before, chat)

	var right, below struct{ Tab orcarpc.SessionTabItem }
	call("session.tabs.createTerminal", map[string]string{"worktree": "id:" + wt, "afterTabId": chat, "splitDirection": "horizontal"}, &right)
	// The chat is still saved in no group but the one this split gave it.
	s.agentSessions.mu.Lock()
	s.agentSessions.sessions["second"] = &persistedAgentSession{SessionID: "second", WorktreeID: wt, Agent: "claude", Status: "idle"}
	second := s.agentSessions.sessions["second"].tabID()
	s.agentSessions.mu.Unlock()
	call("session.tabs.createTerminal", map[string]string{"worktree": "id:" + wt, "afterTabId": second, "splitDirection": "vertical"}, &below)

	after := listTabs()
	layout := after.TabGroupLayout
	if layout == nil || layout.Type != "split" || layout.Direction != "horizontal" || layout.Second == nil || layout.Second.GroupID != groupOf(after, right.Tab.ID) {
		t.Fatalf("the terminal did not open beside the chat: %s", mustJSON(after))
	}
	left := layout.First
	if left == nil || left.Type != "split" || left.Direction != "vertical" || left.First == nil || left.First.GroupID != chatGroup ||
		left.Second == nil || left.Second.GroupID != groupOf(after, below.Tab.ID) {
		t.Fatalf("the second split did not divide the chats' pane: %s", mustJSON(after))
	}
	if groupOf(after, chat) != chatGroup || groupOf(after, second) != chatGroup {
		t.Fatalf("a split moved the chats out of their pane: %s", mustJSON(after))
	}
	var rpcErr *orcarpc.RPCError
	_, rpcErr = s.dispatchLocal(ctx, localrpc.Request{ID: "stale", Method: "session.tabs.createTerminal", Params: mustJSON(map[string]string{
		"worktree": "id:" + wt, "afterTabId": "gone", "splitDirection": "horizontal",
	})})
	if rpcErr == nil {
		t.Fatal("split accepted a tab the workspace does not show")
	}
}

func TestCreateTerminalSplitResolvesSessionTabByTerminalHandle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	host := newFakeLivePTYHarness()
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, host, "zsh")
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: ptyClient, listSessionsOverride: host.list}

	call := func(method string, params any, dst any) {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		if dst != nil {
			if err := json.Unmarshal(mustJSON(out), dst); err != nil {
				t.Fatal(err)
			}
		}
	}

	call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}, nil)
	var listed worktreeList
	call("worktree.list", nil, &listed)
	if len(listed.Worktrees) != 1 {
		t.Fatalf("expected one worktree, got %+v", listed)
	}
	wt := listed.Worktrees[0].ID

	var first, second, third, fourth struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	call("session.tabs.createTerminal", map[string]string{"worktree": "id:" + wt}, &first)
	if first.Tab.ID == first.Tab.Terminal || first.Tab.Terminal == "" {
		t.Fatalf("expected distinct session tab ID and terminal handle, got %+v", first.Tab)
	}
	call("session.tabs.createTerminal", map[string]string{
		"worktree": "id:" + wt, "afterTabId": first.Tab.ID, "afterLeafId": first.Tab.LeafID, "splitDirection": "horizontal",
	}, &second)
	call("session.tabs.createTerminal", map[string]string{
		"worktree": "id:" + wt, "afterTabId": first.Tab.ID, "afterLeafId": second.Tab.LeafID, "splitDirection": "vertical",
	}, &third)

	// A client whose tab has not hydrated its RemoteTabID yet falls back to
	// passing the live terminal handle as both afterTabId and afterLeafId.
	call("session.tabs.createTerminal", map[string]string{
		"worktree": "id:" + wt, "afterTabId": first.Tab.Terminal, "afterLeafId": first.Tab.Terminal, "splitDirection": "horizontal",
	}, &fourth)
	if fourth.Tab.ParentTabID != first.Tab.ID || fourth.Tab.Terminal == "" {
		t.Fatalf("handle-fallback split did not attach under parent tab %q: %+v", first.Tab.ID, fourth.Tab)
	}

	var snap orcarpc.SessionTabsSnapshot
	call("session.tabs.list", map[string]string{"worktree": "id:" + wt}, &snap)
	if len(snap.Tabs) != 4 {
		t.Fatalf("expected all 4 split panes under %q, got %d: %+v", first.Tab.ID, len(snap.Tabs), snap.Tabs)
	}
	for _, row := range snap.Tabs {
		if row.ParentTabID != first.Tab.ID || row.ParentLayout == nil || len(row.ParentLayout.PtyIDsByLeafID) != 4 {
			t.Fatalf("unexpected row layout after handle-fallback split: %+v", row)
		}
	}
}
