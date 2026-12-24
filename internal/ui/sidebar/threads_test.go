package sidebar

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestThreadsSectionGroupsByStatusAndClosesWithoutOpening(t *testing.T) {
	s := NewState()
	at := time.Unix(100, 0)
	working := Thread{
		Agent:         state.AgentItem{Name: "Live request", MachineID: "local", WorktreeID: "docs", SessionID: "shared", Urgency: state.UrgencyWorking},
		WorkspaceName: "Documentation", Latest: at,
	}
	blocked := Thread{
		Agent:         state.AgentItem{Name: "Approve deploy", MachineID: "local", WorktreeID: "docs", TerminalHandle: "term-1", Provider: "codex", Urgency: state.UrgencyBlocked},
		WorkspaceName: "Documentation", Latest: at.Add(-time.Minute),
	}
	saved := Thread{
		Agent:         state.AgentItem{Name: "Earlier incident", MachineID: "studio", WorktreeID: "service", SessionID: "shared"},
		WorkspaceName: "Service", Latest: at.Add(time.Second), Closed: true,
	}
	botChat := Thread{
		Agent:         state.AgentItem{Name: "Bot chatter", MachineID: "local", WorktreeID: "bot-home", SessionID: "bot", Urgency: state.UrgencyWorking},
		WorkspaceName: "Bot", Latest: at,
	}
	rows := []Thread{saved, working, blocked, botChat}
	var opened, closed ThreadKey
	var closedAgent string
	var started [][2]string
	tester := newTester(t, func() {
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
			Palette:  theme.Dark,
			BotHomes: func() map[string]bool { return map[string]bool{BotHomeKey("local", "bot-home"): true} },
			Machines: func() []MachineCatalog {
				return []MachineCatalog{{
					ID: "local", Name: "Laptop", Active: true, Projects: []state.Project{{ID: "p1", Name: "Orbit", Path: "/repos/orbit"}},
					Spaces: []state.Worktree{{ID: "docs", RepoID: "p1", Name: "Documentation", Path: "/repos/orbit/docs"}, {ID: "bot-home", Name: "Bot", Path: "/bots/one"}},
				}}
			},
			OnStartThread: func(machine, workspace string) { started = append(started, [2]string{machine, workspace}) },
			LoadThreads:   func([]MachineCatalog) ([]Thread, bool) { return slices.Clone(rows), false },
			OnOpenThread:  func(row Thread) { opened = row.Key() },
			OnCloseThread: func(row Thread) { closed = row.Key() },
			OnCloseAgent:  func(a *state.AgentItem) { closedAgent = a.TerminalHandle },
		}))
	}, 300, 600)
	tester.Frame()
	// Threads shows beside Projects without a setting or a click.
	needs, seenNeeds := tester.Find("Open thread: Approve deploy")
	live, seenLive := tester.Find("Open thread: Live request")
	if !seenNeeds || !seenLive || !(needs.Y < live.Y) {
		t.Fatalf("what needs the owner should precede what works: needs=%+v live=%+v texts=%v", needs, live, tester.Texts())
	}
	if _, ok := tester.Find("Reopen thread: Earlier incident"); ok {
		t.Fatal("History should start folded")
	}
	projects, _ := tester.Find("Projects")
	threads, _ := tester.Find("Collapse Threads")
	if !(projects.Y < threads.Y) {
		t.Fatalf("Threads should sit under Projects: projects=%+v threads=%+v", projects, threads)
	}
	if !tester.HasText("Documentation") {
		t.Fatalf("a thread should name its workspace by default: %v", tester.Texts())
	}
	if err := tester.Click("Thread display"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Workspace name"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.ThreadDisplay.HideWorkspace || tester.HasText("Documentation") {
		t.Fatalf("the display menu should hide the workspace name: %v", tester.Texts())
	}
	if err := tester.Click("Workspace name"); err != nil || s.ThreadDisplay.HideWorkspace {
		t.Fatalf("the display menu should show the workspace name again, err %v", err)
	}
	s.threadDisplayOpen.Set(false)
	tester.Frame()
	if err := tester.Click("New thread"); err != nil || len(started) != 1 || started[0] != [2]string{} {
		t.Fatalf("New thread should start in Home: %v, err %v", started, err)
	}
	if err := tester.Click("New thread in…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("New thread in Home"); !ok {
		t.Fatalf("the picker should offer Home: %v", tester.Texts())
	}
	if tester.HasText("Bot") {
		t.Fatal("a bot's home is no place to start a thread")
	}
	if err := tester.Click("New thread in Orbit / Documentation"); err != nil || len(started) != 2 || started[1] != [2]string{"local", "docs"} {
		t.Fatalf("the picker should start in the chosen workspace: %v, err %v", started, err)
	}
	tester.Frame()
	if _, ok := tester.Find("Resize projects and threads"); !ok {
		t.Fatal("Threads should have a seam to drag against Projects")
	}
	if tester.HasText("Bot chatter") {
		t.Fatal("a bot's chat belongs to Bots")
	}
	if err := tester.Click("Close thread: Approve deploy"); err != nil || closedAgent != "term-1" {
		t.Fatalf("closing a terminal agent routed to %q, err %v", closedAgent, err)
	}
	if err := tester.Click("Close thread: Live request"); err != nil || closed != working.Key() {
		t.Fatalf("closing a chat routed to %+v, err %v", closed, err)
	}
	if opened != (ThreadKey{}) {
		t.Fatalf("close must not open the thread: %+v", opened)
	}
	if err := tester.Click("Expand History threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Reopen thread: Earlier incident"); err != nil || opened != saved.Key() {
		t.Fatalf("history click routed to %+v, err %v", opened, err)
	}
	if _, ok := tester.Find("Close thread: Earlier incident"); ok {
		t.Fatal("history has no tab to close")
	}
	if err := tester.Click("Collapse Working threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Live request") {
		t.Fatal("a folded status section should hide its threads")
	}
	if err := tester.Click("Search projects and workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Type("live")
	tester.Frame()
	if !tester.HasText("Live request") || tester.HasText("Approve deploy") {
		t.Fatalf("search should narrow threads and unfold their sections: %v", tester.Texts())
	}
	tester.Type(" nothing matching")
	tester.Frame()
	if !tester.HasText("No threads match") {
		t.Fatal("search did not say that no thread matches")
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Collapse Threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.ThreadsFolded || tester.HasText("Approve deploy") {
		t.Fatal("folding Threads should hide its list and be remembered")
	}
	if err := tester.Click("Expand Threads"); err != nil {
		t.Fatal(err)
	}
	rows = nil
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("No threads yet. Agents and chats you start in a workspace show here by status.") {
		t.Fatalf("no conversations should say what will show here: %v", tester.Texts())
	}
}
