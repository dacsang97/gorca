package sidebar

import (
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func filterFixture() state.Snapshot {
	return state.Snapshot{
		Projects: []state.Project{
			{ID: "api", Name: "api-server", Path: "/code/api-server"},
			{ID: "bill", Name: "billing"},
			{ID: "empty", Name: "notes"},
		},
		Worktrees: []state.Worktree{
			{ID: "api-main", RepoID: "api", IsMain: true, Branch: "main"},
			{ID: "api-web", RepoID: "api", Name: "web-ui", Branch: "feat/web"},
			{ID: "bill-main", RepoID: "bill", Name: "billing", Branch: "main", RolledUrgency: state.UrgencyWorking},
			{ID: "stray", RepoID: "gone", Name: "scratch", RolledUnread: true},
		},
	}
}

func rowIDs(rows []projectRow) []string {
	var ids []string
	for _, r := range rows {
		if r.isHeader {
			ids = append(ids, "p:"+r.project.Name)
		}
		if r.worktree.ID != "" && !r.isHeader {
			ids = append(ids, "s:"+r.worktree.ID)
		}
	}
	return ids
}

func TestProjectTreeRowsFilter(t *testing.T) {
	snap := filterFixture()
	plain, _, total := projectTreeRows(snap, nil, "m", projectFilter{})
	unfiltered, shown, _ := projectTreeRows(snap, nil, "m", newProjectFilter("  ", false, false))
	if fmt.Sprint(rowIDs(plain)) != fmt.Sprint(rowIDs(unfiltered)) || shown != total || total != 4 {
		t.Fatalf("a blank query must not change the rows: %v vs %v (%d/%d)", rowIDs(plain), rowIDs(unfiltered), shown, total)
	}

	collapsed := map[string]bool{"m": true, "m/project:api": true}
	for _, tc := range []struct {
		name           string
		f              projectFilter
		want           string
		shown          int
		collapsedInput bool
	}{
		{"terms across project and space", newProjectFilter("API web", false, false), "[p:api-server s:api-web]", 1, true},
		{"project name keeps all spaces", newProjectFilter("server", false, false), "[p:api-server s:api-main s:api-web]", 1, false},
		{"branch matches", newProjectFilter("feat/", false, false), "[p:api-server s:api-web]", 1, false},
		{"project without spaces by name", newProjectFilter("notes", false, false), "[p:notes]", 1, false},
		{"no match", newProjectFilter("zzz", false, false), "[]", 0, false},
		{"agents running", newProjectFilter("", false, true), "[p:billing]", 1, false},
		{"needs attention", newProjectFilter("", true, false), "[p:Other Spaces s:stray]", 1, false},
	} {
		in := map[string]bool(nil)
		if tc.collapsedInput {
			in = collapsed
		}
		rows, shown, _ := projectTreeRows(snap, in, "m", tc.f)
		if got := fmt.Sprint(rowIDs(rows)); got != tc.want || shown != tc.shown {
			t.Errorf("%s: rows %s shown %d, want %s shown %d", tc.name, got, shown, tc.want, tc.shown)
		}
	}
	if !collapsed["m"] || !collapsed["m/project:api"] {
		t.Fatal("filtering must not change the stored collapse state")
	}
	if rows, _, _ := projectTreeRows(snap, collapsed, "m", projectFilter{}); len(rows) != 0 {
		t.Fatalf("collapse must apply again once the filter is cleared: %v", rowIDs(rows))
	}
}

func TestFilterAgentsKeepsMatchingTrees(t *testing.T) {
	helper := &state.AgentItem{ID: "h", Name: "Helper", WorktreeName: "web-ui"}
	roots := []*state.AgentItem{
		{ID: "c", Name: "Coordinator", Children: []*state.AgentItem{helper}},
		{ID: "o", Name: "Other", Provider: "codex"},
	}
	s := NewState()
	s.FilterAttention, s.FilterRunning = true, true
	filtered := func(query string) []*state.AgentItem {
		s.activityQuery = query
		return s.activitySnapshot(state.Snapshot{}, Callbacks{Machines: rx.Const([]MachineCatalog{{Agents: roots}})}).Agents
	}
	if got := filtered("web"); len(got) != 1 || got[0].ID != "c" || len(got[0].Children) != 1 {
		t.Fatalf("a matching helper must keep its coordinator tree: %+v", got)
	}
	if got := filtered("CODEX"); len(got) != 1 || got[0].ID != "o" {
		t.Fatalf("provider must match case-insensitively: %+v", got)
	}
	if got := filtered(""); len(got) != 2 {
		t.Fatal("status toggles must not hide agents")
	}
}

func TestMachineScopeHelpers(t *testing.T) {
	machines := []MachineCatalog{
		{Name: "This computer", Active: true},
		{ID: "pc", Name: "PCWin", Status: "Connected"},
		{ID: "mini", Name: "mini", Status: "Offline"},
	}
	names := func(ms []MachineCatalog) string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Name)
		}
		return fmt.Sprint(out)
	}
	if got := names(scopedMachines([]string{scopeOnline}, machines)); got != "[This computer PCWin]" {
		t.Fatalf("online scope = %s", got)
	}
	if got := names(scopedMachines([]string{"machine:paired:removed"}, machines)); got != "[This computer PCWin mini]" {
		t.Fatalf("a stale scope must show every machine: %s", got)
	}
	scope := toggleScope([]string{scopeOnline}, machines, machines[2])
	if fmt.Sprint(scope) != "[machine:local machine:paired:pc machine:paired:mini]" {
		t.Fatalf("toggling from online must spell out its machines: %v", scope)
	}
	if got := scopeLabel(scope, machines); got != "3 machines" {
		t.Fatalf("label = %q", got)
	}
	if got := toggleScope([]string{"machine:paired:pc"}, machines, machines[1]); len(got) != 0 {
		t.Fatalf("removing the last machine must mean all machines: %v", got)
	}
}

func TestSidebarSearchFiltersProjectsAndAgentsAndOpensMatch(t *testing.T) {
	snap := filterFixture()
	snap.Runtime.Connected = true
	snap.Agents = []*state.AgentItem{
		{ID: "a1", Name: "Billing agent", WorktreeName: "billing", RolledUrgency: state.UrgencyWorking},
		{ID: "a2", Name: "Web agent", WorktreeName: "web-ui", RolledUrgency: state.UrgencyWorking},
	}
	s := NewState()
	selected := ""
	dismissed := 0
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{
			Palette:           theme.Dark,
			OnSelectWorktree:  func(id string) { selected = id },
			OnFilterDismissed: func() { dismissed++ },
		}))
	}, 320, 720)
	tester.Frame()
	if err := tester.Click("Search projects and workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Type("web")
	tester.Frame()
	if !tester.HasText("web-ui") || tester.HasText("billing") || tester.HasText("Billing agent") || tester.HasText("Web agent") {
		t.Fatalf("Projects search must narrow workspaces and keep agents in Activity: %v", tester.Texts())
	}
	if !tester.HasText("1 / 4") {
		t.Fatalf("header must show matched / total: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEnter)
	if selected != "api-web" {
		t.Fatalf("Enter must open the first match, got %q", selected)
	}

	tester.Type("zzz")
	tester.Frame()
	if !tester.HasText("Clear filter") {
		t.Fatalf("an empty result must offer Clear filter: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if s.FilterQuery != "" || dismissed != 0 || !tester.HasText("billing") {
		t.Fatalf("first Escape must clear the query: %q dismissed=%d", s.FilterQuery, dismissed)
	}
	tester.Key(0, ui.KeyEscape)
	if dismissed != 1 {
		t.Fatal("Escape on an empty field must hand focus back to the workspace")
	}
	for _, label := range []string{"View activity", "Search activity"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	tester.Type("web")
	tester.Frame()
	if !tester.HasText("Web agent") || tester.HasText("Billing agent") || tester.HasText("api-server") {
		t.Fatalf("Activity search: %v", tester.Texts())
	}
	if err := tester.Click("Turn off activity view"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("billing") || s.activityQuery != "web" || s.FilterQuery != "" {
		t.Fatalf("search state crossed views: %v", tester.Texts())
	}
}

func TestHideAutomationSpacesPreservesActiveAndBlocked(t *testing.T) {
	snap := state.Snapshot{
		Projects: []state.Project{{ID: "repo", Name: "gorca", Kind: "git"}},
		Worktrees: []state.Worktree{
			{ID: "wt-main", RepoID: "repo", Name: "main", Branch: "main", IsMain: true},
			{ID: "wt-auto-idle", RepoID: "repo", Name: "auto-r1", CreatedByAutomation: true, AutomationID: "a1"},
			{ID: "wt-auto-active", RepoID: "repo", Name: "auto-r2", CreatedByAutomation: true, AutomationID: "a1", Active: true},
			{ID: "wt-auto-blocked", RepoID: "repo", Name: "auto-r3", CreatedByAutomation: true, AutomationID: "a1", RolledUrgency: state.UrgencyBlocked},
			{ID: "wt-auto-unread", RepoID: "repo", Name: "auto-r4", CreatedByAutomation: true, AutomationID: "a1", RolledUnread: true},
		},
	}

	rowsAll, _, _ := projectTreeRowsWithOpts(snap, nil, "machine:local", projectFilter{}, false)
	if len(rowsAll) != 6 { // 1 project header + 5 spaces
		t.Fatalf("expected 6 rows when hideAutomations=false, got %d", len(rowsAll))
	}

	rowsHidden, _, _ := projectTreeRowsWithOpts(snap, nil, "machine:local", projectFilter{}, true)
	if len(rowsHidden) != 5 { // 1 project header + main + active + blocked + unread (idle automation space hidden!)
		t.Fatalf("expected idle automation space hidden while active/blocked/unread stay visible, got %d rows", len(rowsHidden))
	}
	for _, r := range rowsHidden {
		if r.worktree.ID == "wt-auto-idle" {
			t.Fatal("wt-auto-idle should have been hidden when HideAutomationWorkspaces=true")
		}
	}
}
