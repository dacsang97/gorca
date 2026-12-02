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
