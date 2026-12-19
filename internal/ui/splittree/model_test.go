package splittree

import (
	"path/filepath"
	"testing"
)

func TestSplitTreeInvariantsSplitCloseZoomSwap(t *testing.T) {
	l := NewDefaultLayout()
	p1 := l.FocusedPaneID

	p2, ok := l.SplitPane(p1, AxisHorizontal, Tab{Kind: TabChat, Title: "Chat"})
	if !ok || p2 == "" {
		t.Fatalf("SplitPane horizontal failed")
	}
	p3, ok := l.SplitPane(p2, AxisVertical, Tab{Kind: TabEditor, Title: "main.go", FilePath: "main.go"})
	if !ok || p3 == "" {
		t.Fatalf("SplitPane vertical failed")
	}

	if got := len(l.AllPanes()); got != 3 {
		t.Fatalf("expected 3 panes, got %d", got)
	}
	if l.FocusedPaneID != p3 {
		t.Fatalf("expected focus on newly created pane %s, got %s", p3, l.FocusedPaneID)
	}

	// Percent clamping
	l.Root.Percent = 3
	l.Validate()
	if l.Root.Percent != MinSplitPercent {
		t.Fatalf("expected clamped percent %v, got %v", MinSplitPercent, l.Root.Percent)
	}

	// Zoom / unzoom
	l.ToggleZoom(p2)
	if l.ZoomedPaneID != p2 {
		t.Fatalf("expected zoomed %s, got %s", p2, l.ZoomedPaneID)
	}
	l.ToggleZoom(p2)
	if l.ZoomedPaneID != "" {
		t.Fatalf("expected unzoomed")
	}

	// Swap panes
	if !l.SwapPanes(p1, p3) {
		t.Fatalf("SwapPanes failed")
	}
	if l.FindPane(p1) == nil || l.FindPane(p3) == nil {
		t.Fatalf("panes lost after swap")
	}

	// FocusNext cycle
	l.FocusedPaneID = p1
	next := l.FocusNext(1)
	if next == p1 {
		t.Fatalf("FocusNext did not advance focus")
	}

	// Close middle pane -> sibling promoted, 2 panes left
	if !l.ClosePane(p2) {
		t.Fatalf("ClosePane(%s) failed", p2)
	}
	if got := len(l.AllPanes()); got != 2 {
		t.Fatalf("expected 2 panes after close, got %d", got)
	}
	if l.FindPane(l.FocusedPaneID) == nil {
		t.Fatalf("invalid focus fallback after ClosePane")
	}

	// Close second-to-last -> 1 pane left; closing last must refuse
	if !l.ClosePane(p3) {
		t.Fatalf("ClosePane(%s) failed", p3)
	}
	if l.ClosePane(p1) {
		t.Fatalf("should refuse to close the final pane")
	}
}

func TestSplitTreeTabMoveAndPersistence(t *testing.T) {
	l := NewDefaultLayout()
	p1 := l.FocusedPaneID
	l.OpenOrFocusTab(Tab{Kind: TabEditor, Title: "a.go", FilePath: "a.go"}, nil)
	p2, _ := l.SplitPane(p1, AxisHorizontal, Tab{Kind: TabDiff, Title: "diff"})

	// Reorder within p1
	if !l.MoveTab(p1, 0, p1, 1) {
		t.Fatalf("same-pane reorder failed")
	}
	if l.FindPane(p1).Tabs[0].FilePath != "a.go" {
		t.Fatalf("expected a.go at index 0 after reorder")
	}

	// Move across panes p1 -> p2
	if !l.MoveTab(p1, 0, p2, 0) {
		t.Fatalf("cross-pane move failed")
	}
	if len(l.FindPane(p2).Tabs) != 2 || l.FindPane(p2).Tabs[0].FilePath != "a.go" {
		t.Fatalf("cross-pane tab not placed at dstIdx 0")
	}

	// Atomic JSON roundtrip
	path := filepath.Join(t.TempDir(), "gorca-layout.json")
	if err := l.SaveAtomic(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadLayout(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.AllPanes()) != 2 || loaded.FocusedPaneID != l.FocusedPaneID {
		t.Fatalf("loaded layout mismatch: %+v", loaded)
	}
}

func TestSplitTreeSwitchWorkspaceIsolatesTabsAndSplits(t *testing.T) {
	l := NewDefaultLayout()

	// Space A: split into 2 panes with its own tabs
	l.SwitchWorkspace("wt-a")
	l.OpenOrFocusTab(Tab{Kind: TabTerminal, Title: "term-a", WorktreeID: "wt-a", TerminalHandle: "h-a"}, nil)
	l.SplitPane(l.FocusedPaneID, AxisHorizontal, Tab{Kind: TabEditor, Title: "a.go", WorktreeID: "wt-a", FilePath: "a.go"})
	l.RightPanelVisible = true
	if got := len(l.AllPanes()); got != 2 {
		t.Fatalf("expected 2 panes in wt-a, got %d", got)
	}

	// Switch to Space B: must start with a clean single-pane empty workbench (never inherit wt-a's tabs)
	l.SwitchWorkspace("wt-b")
	if got := len(l.AllPanes()); got != 1 {
		t.Fatalf("expected 1 pane in fresh wt-b, got %d", got)
	}
	if got := len(l.AllPanes()[0].Tabs); got != 0 {
		t.Fatalf("expected 0 tabs in fresh wt-b, got %d", got)
	}
	l.OpenOrFocusTab(Tab{Kind: TabTerminal, Title: "term-b", WorktreeID: "wt-b", TerminalHandle: "h-b"}, nil)
	l.RightPanelVisible = false

	// Switch back to Space A: restores both panes, tabs, and RightPanelVisible=true
	l.SwitchWorkspace("wt-a")
	if got := len(l.AllPanes()); got != 2 || !l.RightPanelVisible {
		t.Fatalf("expected wt-a 2 panes + RightPanelVisible=true restored, got %d panes visible=%v", len(l.AllPanes()), l.RightPanelVisible)
	}
	if l.AllPanes()[0].Tabs[0].TerminalHandle != "h-a" {
		t.Fatalf("expected wt-a terminal h-a restored, got %+v", l.AllPanes()[0].Tabs)
	}
}

func TestLeaveWorkspacePreservesParkedPanes(t *testing.T) {
	l := NewDefaultLayout()
	l.SwitchWorkspace("one")
	root := l.Root
	l.LeaveWorkspace()
	if l.ActiveWorkspaceID != "" || l.Root == root || len(l.Root.Tabs) != 0 {
		t.Fatal("removed workspace remained on screen")
	}
	l.SwitchWorkspace("one")
	if l.Root != root {
		t.Fatal("restore lost its parked panes")
	}
}
