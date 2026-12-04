package orcadserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSplitTerminalGroupTargetsSourcePane(t *testing.T) {
	const wt = "workspace"
	sess := map[string]json.RawMessage{
		"tabGroups": json.RawMessage(`{"workspace":[{"id":"original","worktreeId":"workspace","tabOrder":["source","other"]}]}`),
	}
	if err := splitTerminalGroup(sess, wt, "source", "right", "horizontal"); err != nil {
		t.Fatal(err)
	}
	if err := splitTerminalGroup(sess, wt, "right", "below", "vertical"); err != nil {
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
	if err := splitTerminalGroup(sess, wt, "missing", "invalid", "vertical"); err == nil {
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
			"wt-main": {Type: "split", Direction: "horizontal", Ratio: 0.4,
				First:  &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "group-left"},
				Second: &profile.SessionTabGroupLayout{Type: "leaf", GroupID: "group-right"}},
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
	snapshots := got.([]orcarpc.SessionTabsSnapshot)
	if len(snapshots) != 2 || snapshots[0].Worktree != "a-worktree" || snapshots[0].Tabs[0].ID != "legacy-a" || snapshots[1].Worktree != "z-worktree" {
		t.Fatalf("listAll order or legacy IDs changed: %#v", snapshots)
	}
}
