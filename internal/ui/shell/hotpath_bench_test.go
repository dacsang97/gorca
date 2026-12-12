package shell

import (
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func buildBenchSnapshot(version uint64, agents int) state.Snapshot {
	roots := make([]*state.AgentItem, 0, agents)
	for i := range agents {
		u := state.UrgencyWorking
		if i%4 == 0 {
			u = state.UrgencyBlocked
		}
		roots = append(roots, &state.AgentItem{
			ID:             fmt.Sprintf("ag-%d", i),
			TerminalHandle: fmt.Sprintf("term-%d", i),
			SessionID:      fmt.Sprintf("sess-%d", i),
			Provider:       "claude",
			Urgency:        u,
			Unread:         i%3 == 0,
		})
	}
	return state.Snapshot{
		Version: version,
		Agents:  roots,
	}
}

func TestAgentTabIndexCachesBySnapshotVersion(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	snap1 := buildBenchSnapshot(1, 8)
	idx1 := app.agentTabIndex(snap1)
	idx2 := app.agentTabIndex(snap1)
	if idx1 != idx2 {
		t.Fatalf("expected cached agentTabIndex pointer for unchanged snapshot version")
	}
	snap2 := buildBenchSnapshot(2, 8)
	idx3 := app.agentTabIndex(snap2)
	if idx3 == idx1 {
		t.Fatalf("expected fresh agentTabIndex when snapshot version advances")
	}
}

func TestSyncVisibleTerminalsReusesBuffer(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	pane.Tabs = []splittree.Tab{
		{ID: "t1", Kind: splittree.TabTerminal, TerminalHandle: "term-1"},
	}
	pane.ActiveTab = 0

	var last map[string]bool
	app.TermManager = &TerminalAdapter{
		SetVisibleHandles: func(visible map[string]bool) {
			last = visible
		},
	}

	app.syncVisibleTerminals()
	if !last["term-1"] || len(last) != 1 {
		t.Fatalf("expected term-1 visible, got %v", last)
	}
	pane.Tabs = []splittree.Tab{
		{ID: "t2", Kind: splittree.TabTerminal, TerminalHandle: "term-2"},
	}
	app.syncVisibleTerminals()
	if last["term-1"] || !last["term-2"] || len(last) != 1 {
		t.Fatalf("expected reused map to clear term-1 and contain only term-2, got %v", last)
	}
}

func TestZoomOnlyStreamsTheVisibleTerminal(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	left := app.Layout.FocusedPaneID
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "left"}, nil)
	right, _ := app.Layout.SplitPane(left, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "right"})
	var shown map[string]bool
	app.TermManager = &TerminalAdapter{SetVisibleHandles: func(handles map[string]bool) { shown = handles }}
	app.Layout.ToggleZoom(right)
	app.syncVisibleTerminals()
	if !shown["right"] || shown["left"] {
		t.Fatalf("zoom still streams a covered pane: %v", shown)
	}
	app.Layout.ToggleZoom(right)
	app.syncVisibleTerminals()
	if !shown["left"] || !shown["right"] {
		t.Fatalf("unzoom failed to resume both panes: %v", shown)
	}
}

func BenchmarkShellPerFrameHotPath(b *testing.B) {
	app := NewApp(state.NewStore(nil), nil, "")
	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	pane.Tabs = []splittree.Tab{
		{ID: "t1", Kind: splittree.TabTerminal, TerminalHandle: "term-1"},
	}
	pane.ActiveTab = 0
	app.TermManager = &TerminalAdapter{
		SetVisibleHandles: func(map[string]bool) {},
	}
	app.SetDockBadge = func(string) {}
	snap := buildBenchSnapshot(42, 24)

	// Warm caches once (steady-state frame).
	app.syncVisibleTerminals()
	app.syncDockBadge(snap)
	_ = app.agentTabIndex(snap)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.syncVisibleTerminals()
		app.syncDockBadge(snap)
		_ = app.agentTabIndex(snap)
	}
}
