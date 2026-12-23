package sidebar

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSidebarUrgencyOrderingAndRender(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "p1", Name: "gorca", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "w1", RepoID: "p1", Name: "main", Branch: "main", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "a-idle", Name: "Idle", WorktreeID: "w1", Status: "idle"},
			{ID: "a-coord", Name: "Coord", WorktreeID: "w1", Status: "working"},
			{ID: "a-child", Name: "Helper", WorktreeID: "w1", ParentID: "a-coord", Status: "blocked"},
		},
	})
	snap := store.Drain()

	s := NewState()
	rows, blocked, idle := flattenAgents(snap.Agents, s.CollapsedParents, "", true)
	if len(rows) != 3 || blocked == 0 || idle != 1 {
		t.Fatalf("expected 3 flattened agent rows (blocked>0, idle=1), got len=%d blocked=%d idle=%d", len(rows), blocked, idle)
	}
	if rows[0].agent.ID != "a-coord" || rows[1].agent.ID != "a-child" || rows[1].depth != 1 {
		t.Fatalf("expected blocked coordinator + nested child first, got %+v", rows)
	}

	// Collapse parent -> hides child
	s.CollapsedParents["a-coord"] = true
	rows, _, _ = flattenAgents(snap.Agents, s.CollapsedParents, "", true)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows when parent collapsed, got %d", len(rows))
	}

	// Hide idle agents -> leaves only active coordinator
	rows, _, _ = flattenAgents(snap.Agents, s.CollapsedParents, "", false)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row when idle hidden, got %d", len(rows))
	}

	// Render headlessly with ui.NewTester
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Dark}))
	}, 280, 720)
	tester.Frame()
}

func TestSidebarBrandClearsWindowAndSidebarControls(t *testing.T) {
	s := NewState()
	tester := newTester(t, func() {
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{Palette: theme.Dark}))
	}, 200, 600)
	tester.SetTitleBar(ui.TitleBar{Height: 46, Left: 72})
	tester.Frame()
	if runtime.GOOS == "darwin" {
		for _, control := range []string{"Search projects and workspaces", "Command Palette"} {
			if err := tester.Click(control); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	brand, found := tester.Find("GOrca")
	toggle, hasToggle := tester.Find("Toggle sidebar")
	if !found || brand.W < 36 || !hasToggle || brand.X+brand.W > toggle.X {
		t.Fatalf("wordmark must fit before the toggle: brand=%+v toggle=%+v", brand, toggle)
	}
}

func TestProjectTreeMachineCollapseAndSpaceSelection(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{
		Projects: []state.Project{{ID: "repo", Name: "Example Project"}},
		Worktrees: []state.Worktree{
			{ID: "root", RepoID: "repo", IsMain: true, Branch: "main"},
			{ID: "topic", RepoID: "repo", Name: "Topic"},
		},
	}
	selected := ""
	tester := newTester(t, func() {
		renderProjectsSection(s, snap, Callbacks{Palette: theme.Dark, OnSelectWorktree: func(id string) { selected = id }})
	}, 300, 500)
	for _, step := range []struct{ click, hidden string }{
		{"Example Project", "main"},
		{"This computer", "Example Project"},
		{"This computer", "main"},
		{"Example Project", ""},
	} {
		if err := tester.Click(step.click); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if step.hidden != "" && tester.HasText(step.hidden) {
			t.Fatalf("%q still visible after clicking %q", step.hidden, step.click)
		}
	}
	if err := tester.Click("main"); err != nil || selected != "root" {
		t.Fatalf("Space did not open its worktree: selected=%q, err=%v", selected, err)
	}
}

func TestMachineTreeRoutesIdenticalSpaceIDsIndependently(t *testing.T) {
	s := NewState()
	local := []state.Project{{ID: "same-repo", Name: "Local Project"}}
	remote := []state.Project{{ID: "same-repo", Name: "Studio Project"}}
	machines := []MachineCatalog{
		{Name: "This computer", Active: true, Projects: local, Spaces: []state.Worktree{{ID: "same-space", RepoID: "same-repo", Name: "Local Workspace"}}},
		{ID: "saved-remote", Name: "Studio", Projects: remote, Spaces: []state.Worktree{{ID: "same-space", RepoID: "same-repo", Name: "Studio Workspace"}}},
		{ID: "offline", Name: "Laptop", Status: "Offline"},
	}
	var selectedMachine, selectedSpace string
	tester := newTester(t, func() {
		renderProjectsSection(s, state.Snapshot{}, Callbacks{
			Palette: theme.Dark, Machines: rx.Const(machines),
			OnSelectMachineSpace: func(id string, space state.Worktree) { selectedMachine, selectedSpace = id, space.ID },
		})
	}, 320, 600)
	tester.Frame()
	for _, label := range []string{"This computer", "Studio", "Laptop", "Local Project", "Studio Project"} {
		if !tester.HasText(label) {
			t.Fatalf("missing machine tree row %q: %v", label, tester.Texts())
		}
	}
	if tester.HasText("Offline") || tester.HasText("Connected") {
		t.Fatal("machine status should not take up sidebar text space")
	}
	if tester.HasText("Local Workspace") || tester.HasText("Studio Workspace") {
		t.Fatal("single-workspace projects should not show a nested workspace row")
	}
	if err := tester.Click("Local Project"); err != nil || selectedMachine != "" || selectedSpace != "same-space" {
		t.Fatalf("local project did not open its only space: machine=%q space=%q err=%v", selectedMachine, selectedSpace, err)
	}
	if err := tester.Click("This computer"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Local Project") || !tester.HasText("Studio Project") {
		t.Fatal("collapse was not scoped to the local machine")
	}
	if err := tester.Click("Studio Project"); err != nil || selectedMachine != "saved-remote" || selectedSpace != "same-space" {
		t.Fatalf("remote space routed incorrectly: machine=%q space=%q err=%v", selectedMachine, selectedSpace, err)
	}
}

func TestBuildProjectRowsNestsParentWorktreeChildren(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "repo-seller", Name: "m1-seller-ai", Path: "/code/seller-ai", HostKind: "local"},
			{ID: "repo-app", Name: "sale-agent-app", Path: "/code/seller-ai/sale-agent-app", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt-seller", RepoID: "repo-seller", RepoName: "m1-seller-ai", Name: "seller-ai", Path: "/code/seller-ai", IsMain: true},
			{ID: "wt-app", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "feature/niki", Path: "/code/seller-ai/sale-agent-app", IsMain: true},
			{ID: "wt-ci1", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "dep-ci-artifact-299", Path: "/orca/ws/dep-ci-artifact-299", ParentWorktreeID: "wt-seller", IsMain: false},
			{ID: "wt-ci2", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "dep-ci-private-go", Path: "/orca/ws/dep-ci-private-go", ParentWorktreeID: "wt-seller", IsMain: false},
		},
	})
	snap := store.Drain()
	rows := buildProjectRows(snap)
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows (m1-seller-ai + 2 children + standalone sale-agent-app), got %d: %+v", len(rows), rows)
	}
	if rows[0].isNestedWT || rows[0].worktree.ID != "wt-seller" {
		t.Fatalf("expected wt-seller as top-level parent, got %+v", rows[0])
	}
	if !rows[1].isNestedWT || !rows[2].isNestedWT {
		t.Fatalf("expected 2 explicit parentWorktreeId children nested under m1-seller-ai, got %+v", rows[1:3])
	}
	if rows[3].isNestedWT || rows[3].worktree.ID != "wt-app" {
		t.Fatalf("expected sale-agent-app standalone (not nested by path), got %+v", rows[3])
	}
}

func TestBuildAgentRowsPriorityAndGroupedBySpace(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "a-done", Name: "Done task", WorktreeID: "w1", WorktreeName: "seller-ai", Status: "done"},
			{ID: "a-wait", Name: "Wait task", WorktreeID: "w2", WorktreeName: "dep-ci-router", Status: "waiting"},
			{ID: "a-idle", Name: "Idle task", WorktreeID: "w1", WorktreeName: "seller-ai", Status: "idle"},
		},
	})
	snap := store.Drain()

	// Priority mode: Needs you header -> a-wait -> Done header -> a-done -> Idle header -> a-idle (no working agents here)
	prioRows, blocked, idle := buildAgentRows(snap.Agents, nil, nil, "", true, "priority")
	if blocked != 1 || idle != 1 || len(prioRows) != 6 {
		t.Fatalf("expected 6 priority rows (3 headers + 3 agents), got %d (blocked=%d idle=%d)", len(prioRows), blocked, idle)
	}
	if !prioRows[0].isHeader || prioRows[0].header != "Needs you" || prioRows[1].agent.ID != "a-wait" {
		t.Fatalf("unexpected priority top rows: %+v", prioRows[:2])
	}

	// Grouped by space mode: dep-ci-router (blocked) comes before seller-ai (done + idle)
	grpRows, _, _ := buildAgentRows(snap.Agents, nil, nil, "", true, "grouped")
	if len(grpRows) != 5 {
		t.Fatalf("expected 5 grouped rows (2 space headers + 3 agents), got %d", len(grpRows))
	}
	if !grpRows[0].isHeader || grpRows[0].header != "dep-ci-router · 1" {
		t.Fatalf("expected dep-ci-router group first, got %+v", grpRows[0])
	}
	if !grpRows[2].isHeader || grpRows[2].header != "seller-ai · 2" {
		t.Fatalf("expected seller-ai group second, got %+v", grpRows[2])
	}
}

func TestPriorityPutsRunningAgentsAboveDone(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "a-done", Name: "Finished", Status: "done"},
			{ID: "a-idle", Name: "Idle", Status: "idle"},
			{ID: "a-run", Name: "Running", Status: "working"},
			{ID: "a-wait", Name: "Waiting", Status: "waiting"},
			{ID: "a-parent", Name: "Coordinator", Status: "working"},
			{ID: "a-kid", Name: "Helper", ParentID: "a-parent", Status: "done"},
		},
	})
	snap := store.Drain()

	rows, _, _ := buildAgentRows(snap.Agents, nil, nil, "", true, "priority")
	var headers []string
	section := map[string]string{}
	current := ""
	for _, r := range rows {
		if r.isHeader {
			headers = append(headers, r.header)
			current = r.header
			continue
		}
		section[r.agent.ID] = current
	}
	want := []string{"Needs you", "Working", "Done", "Idle"}
	if fmt.Sprint(headers) != fmt.Sprint(want) {
		t.Fatalf("section order = %v, want %v", headers, want)
	}
	for id, sec := range map[string]string{"a-wait": "Needs you", "a-run": "Working", "a-parent": "Working", "a-kid": "Working", "a-done": "Done", "a-idle": "Idle"} {
		if section[id] != sec {
			t.Fatalf("%s in section %q, want %q", id, section[id], sec)
		}
	}
}

func TestMachineScopeRowSelectsOneAndCheckboxSelectsMany(t *testing.T) {
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}}
	s := NewState()
	var saved [][]string
	machines := []MachineCatalog{
		{Name: "This computer", Active: true},
		{ID: "studio", Name: "Studio"},
		{ID: "offline", Name: "Laptop", Status: "Offline"},
	}
	cb := Callbacks{Palette: theme.Dark, Machines: rx.Const(machines), OnMachineScopeChanged: func(scope []string) { saved = append(saved, scope) }}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, cb)) }, 320, 600)

	if err := tester.Click("Filter by machine: All machines"); err != nil {
		t.Fatal(err)
	}
	if !s.scopeOpen.Peek() || len(s.MachineScope) != 0 {
		t.Fatalf("opening the popover changed the scope: open=%v scope=%v", s.scopeOpen.Peek(), s.MachineScope)
	}
	if !tester.HasText("Laptop") {
		t.Fatal("an offline machine must stay listed in the popover")
	}
	if err := tester.Click("Show only Studio"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(s.MachineScope) != fmt.Sprint([]string{machines[1].key()}) || s.scopeOpen.Peek() {
		t.Fatalf("row press must select only Studio and close: scope=%v open=%v", s.MachineScope, s.scopeOpen.Peek())
	}

	if err := tester.Click("Filter by machine: Studio"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Include Laptop"); err != nil {
		t.Fatal(err)
	}
	if len(s.MachineScope) != 2 || !s.scopeOpen.Peek() {
		t.Fatalf("checkbox must add Laptop and keep the popover open: scope=%v open=%v", s.MachineScope, s.scopeOpen.Peek())
	}
	tester.Frame()
	if err := tester.Click("Include Studio"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(s.MachineScope) != fmt.Sprint([]string{machines[2].key()}) {
		t.Fatalf("checkbox must remove Studio: %v", s.MachineScope)
	}
	tester.Frame()
	if err := tester.Click("All machines"); err != nil {
		t.Fatal(err)
	}
	if len(s.MachineScope) != 0 || len(saved) != 4 || saved[3] != nil {
		t.Fatalf("All machines must clear and report the scope: scope=%v saved=%v", s.MachineScope, saved)
	}
}

func TestMachineMenuActionsWorkWithoutConnectedMachines(t *testing.T) {
	s := NewState()
	var actions []bool
	tester := newTester(t, func() {
		renderSidebarFooter(s, state.Snapshot{}, Callbacks{
			OnOpenMachines: func(add bool) { actions = append(actions, add) },
		})
	}, 250, 400)
	for _, action := range []string{"Manage machines", "Add machine"} {
		if err := tester.Click("Filter by machine: All machines"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click(action); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	if len(actions) != 2 || actions[0] || !actions[1] || len(s.MachineScope) != 0 {
		t.Fatalf("wrong settings dispatch or filter changed: actions=%v scope=%v", actions, s.MachineScope)
	}
}

func TestAgentStatusHeadersFoldIndependently(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Agents: []*state.AgentItem{
		{ID: "review", Name: "Review agent", RolledUrgency: state.UrgencyBlocked},
		{ID: "build", Name: "Build agent", RolledUrgency: state.UrgencyWorking},
	}}
	tester := newTester(t, func() {
		renderAgentsSection(s, snap, Callbacks{Palette: theme.Dark})
	}, 320, 500)
	for _, step := range []struct {
		label         string
		review, build bool
	}{
		{"Needs you", false, true},
		{"Working", false, false},
		{"Needs you", true, false},
	} {
		if err := tester.Click(step.label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if tester.HasText("Review agent") != step.review || tester.HasText("Build agent") != step.build {
			t.Fatalf("unexpected agents after toggling %q: %v", step.label, tester.Texts())
		}
		if !tester.HasText("Needs you") || !tester.HasText("Working") {
			t.Fatal("a folded group lost its header")
		}
	}
}

func TestAllMachinesShowsRemoteAgentsWhileLocalIsActive(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}}
	local := MachineCatalog{Name: "This computer", Active: true}
	remote := MachineCatalog{ID: "studio", Name: "Studio", Agents: []*state.AgentItem{
		{ID: "agent", MachineID: "studio", Name: "Remote review", RolledUrgency: state.UrgencyBlocked},
	}}
	offline := MachineCatalog{ID: "offline", Name: "Laptop", Status: "Offline", Agents: []*state.AgentItem{
		{ID: "agent", MachineID: "offline", Name: "Stale agent"},
	}}
	selected := ""
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{
			Palette: theme.Dark, Machines: rx.Const([]MachineCatalog{local, remote, offline}),
			OnJumpToAgent: func(agent *state.AgentItem) { selected = agent.MachineID },
		}))
	}, 320, 640)
	tester.Frame()
	if err := tester.Click("View activity"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Remote review") || tester.HasText("Stale agent") {
		t.Fatalf("All machines should show reachable agents, even with no local agents: %v", tester.Texts())
	}
	if err := tester.Click("Filter by machine: All machines"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Show only This computer"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Remote review") {
		t.Fatal("local filter showed a remote agent")
	}
	if err := tester.Click("Filter by machine: This computer"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Show only Studio"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if selected != "" || !tester.HasText("Remote review") {
		t.Fatal("remote filter must show agents without activating the machine")
	}
	if err := tester.Click("Remote review"); err != nil || selected != "studio" {
		t.Fatalf("agent click lost its owner: %q, %v", selected, err)
	}
}

func TestCompactAgentPinStaysInTrailingColumn(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Agents: []*state.AgentItem{
		{ID: "short", Name: "Review", WorktreeName: "main", RolledUrgency: state.UrgencyBlocked},
		{ID: "long", Name: "Build agent", Summary: "A long task summary that should yield space for status and controls", RolledUrgency: state.UrgencyIdle},
	}}
	var opened string
	tester := newTester(t, func() {
		renderAgentsSection(s, snap, Callbacks{Palette: theme.Light, OnJumpToAgent: func(a *state.AgentItem) { opened = a.ID }})
	}, 250, 320)
	hover := func(title string) ui.Rect {
		t.Helper()
		box, ok := tester.Find(title)
		if !ok {
			t.Fatalf("missing agent row %q", title)
		}
		tester.MoveTo(center(box))
		tester.Frame()
		pin, ok := tester.Find("Pin " + title)
		if !ok {
			t.Fatalf("missing hover action for %q", title)
		}
		return pin
	}
	tester.Frame()
	short, long := hover("Review"), hover("Build agent")
	if short.X != long.X || long.X+long.W > 250 {
		t.Fatalf("pin column shifted with text length: short=%+v long=%+v", short, long)
	}
	if err := tester.Click("Pin Build agent"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if opened != "" || !tester.HasText("Pinned") {
		t.Fatalf("pin should move the row without opening it: opened=%q, %v", opened, tester.Texts())
	}
	if err := tester.Click("Unpin Build agent"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if opened != "" || tester.HasText("Pinned") || !tester.HasText("Idle") {
		t.Fatalf("unpin should restore the status group without opening the row: opened=%q, %v", opened, tester.Texts())
	}
}

func TestAgentRowCloseButtonClosesOnlyOwnTab(t *testing.T) {
	s := NewState()
	parent := &state.AgentItem{ID: "p", Name: "Lead agent", TerminalHandle: "term_1", RolledUrgency: state.UrgencyWorking}
	child := &state.AgentItem{ID: "c", ParentID: "p", Name: "Helper", TerminalHandle: "term_1", RolledUrgency: state.UrgencyWorking}
	parent.Children = []*state.AgentItem{child}
	loose := &state.AgentItem{ID: "l", Name: "Loose chat", SessionID: "sess_1", RolledUrgency: state.UrgencyIdle}
	s.ShowIdleAgents = true
	snap := state.Snapshot{Agents: []*state.AgentItem{parent, loose}}
	var jumped, closed string
	tester := newTester(t, func() {
		renderAgentsSection(s, snap, Callbacks{
			Palette:       theme.Light,
			OnJumpToAgent: func(a *state.AgentItem) { jumped = a.ID },
			OnCloseAgent:  func(a *state.AgentItem) { closed = a.ID },
		})
	}, 280, 360)
	hover := func(title string) {
		t.Helper()
		box, ok := tester.Find(title)
		if !ok {
			t.Fatalf("missing agent row %q: %v", title, tester.Texts())
		}
		tester.MoveTo(center(box))
		tester.Frame()
	}
	tester.Frame()
	if _, ok := tester.Find("Close Lead agent"); ok {
		t.Fatal("close button must wait for hover")
	}
	hover("Helper")
	if _, ok := tester.Find("Close Helper"); ok {
		t.Fatal("a sub-agent shares its parent's terminal and must not offer close")
	}
	hover("Loose chat")
	if _, ok := tester.Find("Close Loose chat"); ok {
		t.Fatal("a chat outside any Space has no tab to close")
	}
	hover("Lead agent")
	if err := tester.Click("Close Lead agent"); err != nil {
		t.Fatal(err)
	}
	if closed != "p" || jumped != "" {
		t.Fatalf("close must close the agent without opening it: closed=%q jumped=%q", closed, jumped)
	}
}

func TestAgentRowActiveAndUnreadBellToggle(t *testing.T) {
	s := NewState()
	a1 := &state.AgentItem{ID: "a1", Name: "Finished unread", TerminalHandle: "term_1", Urgency: state.UrgencyDone, RolledUrgency: state.UrgencyDone, Unread: true, RolledUnread: true}
	a2 := &state.AgentItem{ID: "a2", Name: "Finished read", TerminalHandle: "term_2", Urgency: state.UrgencyDone, RolledUrgency: state.UrgencyDone, Unread: false}
	snap := state.Snapshot{Agents: []*state.AgentItem{a1, a2}}

	var jumped string
	var peeked string
	var toggledID string
	var toggledUnread bool
	tester := newTester(t, func() {
		renderAgentsSection(s, snap, Callbacks{
			Palette:              theme.Dark,
			ActiveTerminalHandle: rx.Const("term_2"),
			OnJumpToAgent:        func(a *state.AgentItem) { jumped = a.ID },
			OnPeekAgent:          func(a *state.AgentItem) { peeked = a.ID },
			OnSetAgentUnread: func(a *state.AgentItem, unread bool) {
				toggledID = a.ID
				toggledUnread = unread
				a.Unread = unread
				a.RolledUnread = unread
				s.Rev.Touch()
			},
		})
	}, 280, 360)
	tester.Frame()

	// Unread bell click marks read without triggering OnJumpToAgent.
	if err := tester.Click("Mark Finished unread as read"); err != nil {
		t.Fatalf("missing unread bell button: %v", err)
	}
	tester.Frame()
	if jumped != "" || toggledID != "a1" || toggledUnread {
		t.Fatalf("mark-read bell failed: jumped=%q toggledID=%q unread=%v", jumped, toggledID, toggledUnread)
	}

	// Hovering a read Done agent reveals both Peek and the mark-unread bell.
	box, ok := tester.Find("Finished read")
	if !ok {
		t.Fatalf("missing read agent row")
	}
	tester.MoveTo(center(box))
	tester.Frame()
	if err := tester.Click("Peek Finished read"); err != nil {
		t.Fatalf("missing hover peek button: %v", err)
	}
	tester.Frame()
	if jumped != "" || peeked != "a2" {
		t.Fatalf("peek button failed: jumped=%q peeked=%q", jumped, peeked)
	}
	if err := tester.Click("Mark Finished read as unread"); err != nil {
		t.Fatalf("missing hover mark-unread bell: %v", err)
	}
	tester.Frame()
	if jumped != "" || toggledID != "a2" || !toggledUnread {
		t.Fatalf("mark-unread bell failed: jumped=%q toggledID=%q unread=%v", jumped, toggledID, toggledUnread)
	}

	// Active helper only matches the active machine.
	remote := &state.AgentItem{ID: "a2", MachineID: "studio", TerminalHandle: "term_2"}
	if isAgentActive(remote, "", Callbacks{ActiveTerminalHandle: rx.Const("term_2")}) {
		t.Fatalf("remote agent should not be marked active on local machine")
	}
	if !isAgentActive(a2, "", Callbacks{ActiveTerminalHandle: rx.Const("term_2")}) {
		t.Fatalf("matching local agent should be marked active")
	}
}

func TestSidebarWidthDoesNotExpandForLongAgentTitles(t *testing.T) {
	s := NewState()
	s.SetActivity(true)
	sidebarWidth := ui.NewSignal(float32(264))
	snap := state.Snapshot{
		Agents: []*state.AgentItem{
			{
				ID:             "a1",
				Name:           "OMP > THREAD: Fix desktop thread chat conflicts with a very long title",
				WorktreeName:   "gchat",
				Summary:        "chat mới không tự mở và nhiều text rất dài nữa",
				TerminalHandle: "term_1",
				Urgency:        state.UrgencyDone,
				RolledUrgency:  state.UrgencyDone,
			},
		},
	}
	tester := newTester(t, func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			theme.Dark.PaneSplitFlush(ui.Split, sidebarWidth,
				func() {
					Render(s, nil, withSnap(snap, Callbacks{
						Palette:              theme.Dark,
						ActiveTerminalHandle: rx.Const("term_1"),
					}))
				},
				func() { ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)) },
			).Gap(0).Limits(ui.SplitLimits{FirstMin: 200, SecondMin: 420}).Style(style.Width(style.Fill), style.Height(style.Fill))
		})
	}, 1200, 720)
	tester.Frame()
	// The search row ends with the Command Palette button, its rightmost control.
	palette, ok := tester.Find("Command Palette")
	if !ok {
		t.Fatalf("missing search row")
	}
	if palette.X+palette.W > 270 || sidebarWidth.Peek() > 270 {
		t.Fatalf("sidebar expanded past 264px: sidebarWidth=%.1f palette=%+v", sidebarWidth.Peek(), palette)
	}
}

// Like Orca's agent rows, a hook-reported last assistant reply is the row's secondary text,
// and an agent kept open only by background tasks reads as monitoring.
func TestAgentRowShowsAssistantReplyAndMonitoring(t *testing.T) {
	s := NewState()
	agy := &state.AgentItem{
		ID: "agy", Name: "Run the job", Provider: "antigravity", TerminalHandle: "term_agy",
		Status: "monitoring", Urgency: state.UrgencyWorking, RolledUrgency: state.UrgencyWorking, Summary: "start the job",
	}
	other := &state.AgentItem{
		ID: "remote", MachineID: "studio", Name: "Remote task", TerminalHandle: "term_agy",
		Status: "done", Urgency: state.UrgencyDone, RolledUrgency: state.UrgencyDone, Summary: "remote prompt",
	}
	snap := state.Snapshot{Agents: []*state.AgentItem{agy, other}}
	tester := newTester(t, func() {
		renderAgentsSection(s, snap, Callbacks{
			Palette: theme.Dark,
			TerminalSummary: func(machineID, handle string) string {
				if machineID == "" && handle == "term_agy" {
					return "The job is still running."
				}
				return ""
			},
		})
	}, 320, 360)
	tester.Frame()
	if !tester.HasText("· The job is still running.") {
		t.Fatalf("assistant reply missing from the row: %q", tester.Texts())
	}
	if tester.HasText("start the job") {
		t.Fatalf("the reply should replace the prompt summary: %q", tester.Texts())
	}
	if !tester.HasText("· remote prompt") {
		t.Fatalf("an agent without a local reply keeps its summary: %q", tester.Texts())
	}
	if _, ok := tester.Find("Run the job"); !ok {
		t.Fatalf("monitoring agent row missing: %q", tester.Texts())
	}
}
