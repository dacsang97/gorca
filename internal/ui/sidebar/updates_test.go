package sidebar

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// busySidebar is a window with 30 workspaces, 16 of them with a working agent.
type busySidebar struct {
	*State
	snap   state.Snapshot
	tester *ui.Tester
}

func busySnapshot() state.Snapshot {
	snap := state.Snapshot{Version: 1, Runtime: state.RuntimeStatus{Connected: true}}
	for p := range 3 {
		snap.Projects = append(snap.Projects, state.Project{ID: fmt.Sprint("p", p), Name: fmt.Sprint("Project ", p), Kind: "git", HostKind: "local"})
	}
	for i := range 30 {
		snap.Worktrees = append(snap.Worktrees, state.Worktree{ID: fmt.Sprint("w", i), RepoID: fmt.Sprint("p", i%3), Name: fmt.Sprint("space-", i), Branch: fmt.Sprint("feat/", i)})
	}
	for i := range 16 {
		snap.Agents = append(snap.Agents, &state.AgentItem{
			ID: fmt.Sprint("a", i), Name: fmt.Sprint("Agent ", i), Provider: "claude", WorktreeID: fmt.Sprint("w", i),
			Status: "working", Urgency: state.UrgencyWorking, RolledUrgency: state.UrgencyWorking, StateSince: time.Now(),
		})
		snap.Worktrees[i].RolledUrgency = state.UrgencyWorking
	}
	return snap
}

func newBusySidebar(t *testing.T, activity bool) *busySidebar {
	t.Helper()
	b := &busySidebar{State: NewState(), snap: busySnapshot()}
	b.AgentSortMode = "none"
	b.SetActivity(activity)
	b.tester = newTester(t, func() {
		Render(b.State, nil, Callbacks{
			Palette: theme.Dark, Snap: func() state.Snapshot { return b.snap },
			// Activity beside the app rail is the inbox; these rows are the grouped list's.
			RailVisible: rx.Const(!activity), OnCloseAgent: func(*state.AgentItem) {}, OnWorkspaceAction: func(string, state.Worktree, string) {},
		})
	}, 280, 1600)
	b.tester.Frame()
	b.tester.Frame()
	return b
}

// touched is the work of one frame after change and a touch.
func (b *busySidebar) touched(change func()) ui.Stats {
	before := b.tester.Stats()
	change()
	b.Rev.Touch()
	b.tester.Frame()
	after := b.tester.Stats()
	return ui.Stats{Made: after.Made - before.Made, Measured: after.Measured - before.Measured, Arranged: after.Arranged - before.Arranged, Shaped: after.Shaped - before.Shaped}
}

func TestEqualSnapshotMakesAndLaysOutNothing(t *testing.T) {
	for _, activity := range []bool{false, true} {
		b := newBusySidebar(t, activity)
		work := b.touched(func() {
			b.snap = busySnapshot()
			b.snap.Version = 2
		})
		if work != (ui.Stats{}) {
			t.Errorf("activity=%v: an equal snapshot cost %+v", activity, work)
		}
		if work := b.touched(func() {}); work != (ui.Stats{}) {
			t.Errorf("activity=%v: an unrelated touch cost %+v", activity, work)
		}
	}
}

func TestAgentStatusUpdatesOnlyItsRow(t *testing.T) {
	b := newBusySidebar(t, true)
	if got := strings.Count(strings.Join(b.tester.Texts(), "\n"), "Agent "); got < 16 {
		t.Fatalf("only %d agents show: %v", got, b.tester.Texts())
	}
	from := len(b.tester.Remakes())
	work := b.touched(func() {
		b.snap.Version++
		b.snap.Agents[5].Status, b.snap.Agents[5].Urgency, b.snap.Agents[5].RolledUrgency = "waiting", state.UrgencyBlocked, state.UrgencyBlocked
	})
	remade := b.tester.Remakes()[from:]
	if len(remade) != 1 || work.Made == 0 || work.Made > 6 {
		t.Fatalf("one agent's status remade %+v and cost %+v, want its mark alone", remade, work)
	}
	if work.Shaped > 1 {
		t.Fatalf("one agent's status shaped %d texts", work.Shaped)
	}
	info, ok := b.tester.AccessByRole(ui.RoleButton, "Agent 5")
	if !ok || !strings.Contains(info.Description, "Needs you") {
		t.Fatalf("row reads %+v", info)
	}
	if other, _ := b.tester.AccessByRole(ui.RoleButton, "Agent 6"); !strings.Contains(other.Description, "Working") {
		t.Fatalf("another row reads %+v", other)
	}
}

// Sorted by status, the agent's row moves to its section as it is.
func TestAgentStatusMovesItsRowBetweenSections(t *testing.T) {
	b := newBusySidebar(t, true)
	b.AgentSortMode = "priority"
	b.touched(func() {})
	from := len(b.tester.Remakes())
	work := b.touched(func() {
		b.snap.Agents[5].Urgency, b.snap.Agents[5].RolledUrgency = state.UrgencyBlocked, state.UrgencyBlocked
	})
	if remade := b.tester.Remakes()[from:]; len(remade) != 1 || work.Made > 20 {
		t.Fatalf("the move remade %+v and cost %+v, want one mark and one section header", remade, work)
	}
	moved, _ := b.tester.Find("Agent 5")
	first, _ := b.tester.Find("Agent 0")
	if !b.tester.HasText("Needs you") || moved.Y >= first.Y {
		t.Fatalf("the agent did not move above the working ones: %+v %+v", moved, first)
	}
}

func TestSpaceStatusUpdatesOnlyItsRow(t *testing.T) {
	b := newBusySidebar(t, false)
	if !b.tester.HasText("space-0") || !b.tester.HasText("space-29") {
		t.Fatal(b.tester.Texts())
	}
	from := len(b.tester.Remakes())
	work := b.touched(func() {
		b.snap = busySnapshot()
		b.snap.Version = 2
		b.snap.Worktrees[4].RolledUrgency = state.UrgencyBlocked
		b.snap.Agents[4].RolledUrgency = state.UrgencyBlocked
	})
	if remade := b.tester.Remakes()[from:]; len(remade) != 1 || work.Made == 0 || work.Made > 3 || work.Shaped != 0 {
		t.Fatalf("one space's status remade %+v and cost %+v, want its mark alone", remade, work)
	}
	work = b.touched(func() {
		b.snap = busySnapshot()
		b.snap.Worktrees[4].Name = "renamed"
	})
	if !b.tester.HasText("renamed") || b.tester.HasText("space-4") || work.Shaped > 2 {
		t.Fatalf("a renamed space cost %+v: %v", work, b.tester.Texts())
	}
}

// A row that comes makes its own nodes, and the rows it joins stay.
func TestNewAgentMakesOneRow(t *testing.T) {
	b := newBusySidebar(t, true)
	row := b.touched(func() {
		b.snap.Agents = append(b.snap.Agents, &state.AgentItem{ID: "new", Name: "Latest", Provider: "claude", RolledUrgency: state.UrgencyWorking, StateSince: time.Now()})
	})
	if !b.tester.HasText("Latest") || row.Made > 60 {
		t.Fatalf("one agent made %d nodes", row.Made)
	}
}

func TestSpinnersCostNoLayout(t *testing.T) {
	b := newBusySidebar(t, true)
	before := b.tester.Stats()
	for range 10 {
		b.tester.Frame()
	}
	after := b.tester.Stats()
	if after.Made != before.Made || after.Measured != before.Measured || after.Arranged != before.Arranged {
		t.Fatalf("16 working agents at rest: before %+v, after %+v", before, after)
	}
}

func TestAgeChangesAtItsTextsBoundaries(t *testing.T) {
	for age, want := range map[time.Duration]time.Duration{
		0:                               time.Minute,
		90 * time.Second:                30 * time.Second,
		90 * time.Minute:                30 * time.Minute,
		36 * time.Hour:                  12 * time.Hour,
		-time.Second:                    time.Minute,
		59*time.Minute + 59*time.Second: time.Second,
	} {
		if got := untilAgeChanges(age); got != want {
			t.Errorf("untilAgeChanges(%v) = %v, want %v", age, got, want)
		}
	}
}

func TestFocusFilterReachesTheFieldThatReplacesTheOneShown(t *testing.T) {
	s := NewState()
	tester := newTester(t, func() { Render(s, nil, withSnap(filterFixture(), Callbacks{Palette: theme.Dark})) }, 300, 600)
	tester.Frame()
	s.FocusFilter()
	tester.Frame()
	if !tester.Focused("Search projects and workspaces") {
		t.Fatal("the shown field did not take the focus")
	}
	s.HideSearch = true
	s.SetActivity(true)
	s.FocusFilter()
	tester.Frame()
	tester.Frame()
	if s.HideSearch || !tester.Focused("Search activity") {
		t.Fatalf("Activity's field did not take the focus: %v", tester.Texts())
	}
	if err := tester.Click("Command Palette"); err != nil {
		t.Fatal(err)
	}
	s.SetActivity(false)
	tester.Frame()
	if tester.Focused("Search projects and workspaces") {
		t.Fatal("an answered request focused another field")
	}
}

func TestFilterArrowsMoveThroughMatches(t *testing.T) {
	s, opened := NewState(), ""
	tester := newTester(t, func() {
		Render(s, nil, withSnap(busySnapshot(), Callbacks{Palette: theme.Dark, OnSelectWorktree: func(id string) { opened = id }}))
	}, 300, 900)
	if err := tester.Click("Search projects and workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Type("space-1")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	first := opened
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyEnter)
	second := opened
	tester.Key(0, ui.KeyUp)
	tester.Key(0, ui.KeyUp)
	tester.Key(0, ui.KeyEnter)
	if first == "" || second == first || opened != first {
		t.Fatalf("opened %q, then %q below it, then %q", first, second, opened)
	}
}

func TestCollapsedRailFollowsItsSpaces(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Version: 1}
	for i := range 9 {
		repo, space := fmt.Sprint("p", i), fmt.Sprint("w", i)
		snap.Projects = append(snap.Projects, state.Project{ID: repo, Name: fmt.Sprint("Project ", i), WorktreeIDs: []string{space}})
		snap.Worktrees = append(snap.Worktrees, state.Worktree{ID: space, RepoID: repo, Name: fmt.Sprint("space-", i)})
	}
	opened, collapsed := "", ui.NewSignal(true)
	tester := newTester(t, func() {
		Render(s, collapsed.Get, Callbacks{Palette: theme.Dark, Snap: func() state.Snapshot { return snap }, OnSelectWorktree: func(id string) { opened = id }, OnRemoveProject: func(string, string) {}})
	}, 300, 700)
	tester.Frame()
	if err := tester.Click("Project 0"); err != nil || opened != "w0" {
		t.Fatalf("rail avatar opened %q: %v", opened, err)
	}
	if _, ok := tester.Find("Project 7"); ok {
		t.Fatal("the rail offers more than seven spaces")
	}
	made := tester.Stats().Made
	snap.Version = 2
	s.Rev.Touch()
	tester.Frame()
	if got := tester.Stats().Made; got != made {
		t.Fatalf("an equal snapshot made %d nodes in the rail", got-made)
	}
	if err := tester.RightClick("Project 0"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Remove Project"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.removeOpen.Peek() || s.removeTarget.kind != removeProject {
		t.Fatalf("the rail's menu asks about %+v", s.removeTarget)
	}
	s.removeOpen.Set(false)
	collapsed.Set(false)
	tester.Advance(time.Second)
	tester.Frame()
	if !tester.HasText("Project 8") {
		t.Fatal(tester.Texts())
	}
}

// The open workspace's row and the focused agent's keep the sidebar's quiet
// fill, under the pointer too, not the accent of a selected list row.
func TestActiveRowsKeepTheSidebarsFill(t *testing.T) {
	want := theme.Dark.BgSidebarActive
	for _, activity := range []bool{false, true} {
		s := NewState()
		s.SetActivity(activity)
		snap, label := busySnapshot(), "space-0"
		snap.Worktrees[0].Active = true
		snap.Agents[0].TerminalHandle, snap.Agents[0].Unread = "open", true
		s.AgentSortMode = "none"
		if activity {
			label = "Agent 0"
		}
		tester := newTester(t, func() {
			Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Dark, ActiveTerminalHandle: rx.Const("open")}))
		}, 300, 1600)
		tester.SetDark(true)
		tester.Frame()
		row, ok := tester.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatal(tester.Texts())
		}
		at := func(state string) {
			tester.Advance(time.Second)
			tester.Frame()
			got := tester.Image().RGBAAt(int(row.Bounds.X+row.Bounds.W/2), int(row.Bounds.Y+3))
			if got.R != want.R || got.G != want.G || got.B != want.B {
				t.Errorf("%s %s is %v, want %v", label, state, got, want)
			}
		}
		at("at rest")
		tester.MoveTo(center(row.Bounds))
		at("under the pointer")
	}
}
