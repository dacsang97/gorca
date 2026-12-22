package sidebar

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestThreadsSidebarOpensClosesAndSearchesAcrossWorkspaces(t *testing.T) {
	s := NewState()
	at := time.Unix(100, 0)
	live := Thread{
		Agent:         state.AgentItem{Name: "Live request", MachineID: "local", WorktreeID: "docs", SessionID: "shared"},
		WorkspaceName: "Documentation", Latest: at,
	}
	saved := Thread{
		Agent:         state.AgentItem{Name: "Earlier incident", MachineID: "studio", WorktreeID: "service", SessionID: "shared"},
		WorkspaceName: "Service", Latest: at.Add(time.Second), Closed: true,
	}
	tied := Thread{
		Agent:         state.AgentItem{Name: "Archived request", MachineID: "local", WorktreeID: "docs", SessionID: "another"},
		WorkspaceName: "Documentation", Latest: at, Closed: true,
	}
	rows := []Thread{tied, live, saved}
	var opened, closed ThreadKey
	tester := newTester(t, func() {
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
			Palette: theme.Dark, ThreadsEnabled: rx.Const(true),
			LoadThreads:   func([]MachineCatalog) ([]Thread, bool) { return slices.Clone(rows), false },
			OnOpenThread:  func(row Thread) { opened = row.Key() },
			OnCloseThread: func(row Thread) { closed = row.Key() },
		}))
	}, 300, 500)
	if err := tester.Click("Threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	savedNode, seenSaved := tester.Find("Reopen thread: Earlier incident")
	liveNode, seenLive := tester.Find("Open thread: Live request")
	tiedNode, seenTied := tester.Find("Reopen thread: Archived request")
	if !seenSaved || !seenLive || !seenTied || !(savedNode.Y < liveNode.Y && liveNode.Y < tiedNode.Y) {
		t.Fatalf("newest history should precede the live row, then history on a tie: saved=%+v live=%+v tied=%+v", savedNode, liveNode, tiedNode)
	}
	if err := tester.Click("Reopen thread: Earlier incident"); err != nil || opened != saved.Key() {
		t.Fatalf("history click routed to %+v, err %v", opened, err)
	}
	if err := tester.Click("Close thread: Live request"); err != nil || closed != live.Key() {
		t.Fatalf("close click routed to %+v, err %v", closed, err)
	}
	if err := tester.Click("Search threads"); err != nil {
		t.Fatal(err)
	}
	tester.Type("nothing matching")
	tester.Frame()
	if !tester.HasText("No threads match") || tester.HasText("Live request") {
		t.Fatal("search did not replace nonmatching rows with its empty state")
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatal(err)
	}
	rows = nil
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("No threads yet") {
		t.Fatal("no conversations should show an actionable empty state")
	}
}
