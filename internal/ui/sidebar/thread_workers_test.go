package sidebar

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestThreadWorkerMenu(t *testing.T) {
	s := NewState()
	s.ThreadsView = true
	child := &state.AgentItem{ID: "child", TerminalHandle: "term", WorktreeID: "other", Name: "Review", Status: "waiting"}
	middle := &state.AgentItem{ID: "middle", TerminalHandle: "mid", Name: "Research", Status: "working", RolledUrgency: state.UrgencyBlocked, Children: []*state.AgentItem{child}}
	root := &state.AgentItem{ID: "root", SessionID: "s", Children: []*state.AgentItem{middle}}
	var opened *state.AgentItem
	tt := newTester(t, func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
			Palette: theme.Dark,
			Machines: func() []MachineCatalog {
				return []MachineCatalog{{ID: "remote", Agents: []*state.AgentItem{root}}}
			},
			LoadThreads: func([]MachineCatalog) ([]Thread, bool) {
				return []Thread{{Agent: state.AgentItem{ID: "tab", Name: "Ship", MachineID: "remote", SessionID: "s"}}}, false
			},
			OnOpenThread:  func(Thread) { t.Error("opened coordinator") },
			OnJumpToAgent: func(a *state.AgentItem) { opened = a },
		}))
	}, 360, 650)
	tt.Frame()
	if err := tt.RightClick("Open thread: Ship"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	done := slices.Index(tt.Menu(), "Mark as done")
	if done < 0 || tt.SystemMenu().Items[done].Subtitle != "Running" || slices.Contains(tt.Menu(), "Open worker · Research") {
		t.Fatal(tt.Menu())
	}
	if err := tt.ChooseMenuItem("Open worker · Review"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	if opened == nil || opened.MachineID != "remote" || opened.WorktreeID != "other" || opened.TerminalHandle != "term" || child.MachineID != "" {
		t.Fatalf("wrong worker: %+v", opened)
	}
	tt.Frame()
	if err := tt.RightClick("Open thread: Ship"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	opened = nil
	child.SessionID = "replacement"
	s.Rev.Touch()
	tt.Frame()
	if err := tt.ChooseMenuItem("Open worker · Review"); err != nil || opened != nil {
		t.Fatalf("stale menu opened %+v: %v", opened, err)
	}
}

func TestThreadWorkerRequests(t *testing.T) {
	var s State
	now := time.Now()
	first := &state.AgentItem{ID: "one", TerminalHandle: "t1", Status: "blocked", StateSince: now}
	second := &state.AgentItem{ID: "two", TerminalHandle: "t2", Status: "waiting"}
	root := &state.AgentItem{ID: "root", Children: []*state.AgentItem{first, second, {MachineID: "other", Status: "waiting"}}}
	rows := withThreadWorkers([]Thread{
		{Agent: state.AgentItem{ID: "root", MachineID: "other"}},
		{Agent: state.AgentItem{ID: "root", MachineID: "host"}},
		{Agent: state.AgentItem{TerminalHandle: "t1", MachineID: "host"}},
	}, []MachineCatalog{{ID: "host", Agents: []*state.AgentItem{root}}})
	if len(rows) != 2 || len(rows[0].workers) != 0 || len(rows[1].workers) != 2 || rows[1].urgency() != state.UrgencyBlocked {
		t.Fatalf("wrong rollup: %+v", rows)
	}
	row := rows[1]
	s.SnoozeThread(row, now.Add(time.Hour))
	row.workers = row.workers[:1]
	if s.PruneThreadChoices([]Thread{row}, now) {
		t.Fatal("resolved request woke sibling")
	}
	row.workers[0].StateSince = now.Add(time.Minute)
	if !s.PruneThreadChoices([]Thread{row}, now) {
		t.Fatal("new worker request stayed snoozed")
	}
}
