package splittree

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/state"
)

type Axis string

const (
	AxisHorizontal Axis = "horizontal" // left | right (ui.SplitPercent)
	AxisVertical   Axis = "vertical"   // top / bottom (ui.SplitVerticalPercent)
)

const (
	MinSplitPercent float32 = 10
	MaxSplitPercent float32 = 90
	DefaultPercent  float32 = 50
)

type TabKind string

const (
	TabTerminal TabKind = "terminal"
	TabChat     TabKind = "chat"
	TabEditor   TabKind = "editor"
	TabDiff     TabKind = "diff"
	TabBrowser  TabKind = "browser"
)

type BrowserPage struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	DocFilePath string `json:"docFilePath,omitempty"`
}

type Tab struct {
	ID                 string        `json:"id"`
	RemoteTabID        string        `json:"remoteTabId,omitempty"`
	LeafID             string        `json:"leafId,omitempty"`
	Kind               TabKind       `json:"kind"`
	Title              string        `json:"title"`
	CustomTitle        string        `json:"customTitle,omitempty"`
	GeneratedTitle     string        `json:"generatedTitle,omitempty"`
	WorktreeID         string        `json:"worktreeId,omitempty"`
	TerminalHandle     string        `json:"terminalHandle,omitempty"`
	SessionID          string        `json:"sessionId,omitempty"`
	Agent              string        `json:"agent,omitempty"`
	Shell              string        `json:"shell,omitempty"`
	FilePath           string        `json:"filePath,omitempty"`
	URL                string        `json:"url,omitempty"`
	BrowserWorkspaceID string        `json:"browserWorkspaceId,omitempty"`
	ActivePageID       string        `json:"activePageId,omitempty"`
	BrowserPages       []BrowserPage `json:"browserPages,omitempty"`
	DocFilePath        string        `json:"docFilePath,omitempty"`
	DiffStaged         bool          `json:"diffStaged,omitempty"`
	Dirty              bool          `json:"dirty,omitempty"`
	SavedOnly          bool          `json:"savedOnly,omitempty"`
	Urgency            state.Urgency `json:"-"`
}

// CopyID returns the host tab ID when known, or the desktop tab ID.
func (t Tab) CopyID() string {
	if t.Kind == TabTerminal {
		if parent, _, _ := strings.Cut(t.RemoteTabID, "::"); parent != "" {
			return parent
		}
		if t.TerminalHandle != "" {
			return t.TerminalHandle
		}
	}
	if t.RemoteTabID != "" {
		return t.RemoteTabID
	}
	return t.ID
}

// Node is a binary recursive split-tree node: either a Split (First/Second != nil) or a Leaf.
// Percent is stored on MyGo's native 0..100 scale, clamped to [10, 90].
type Node struct {
	ID        string  `json:"id"`
	IsSplit   bool    `json:"isSplit"`
	Axis      Axis    `json:"axis,omitempty"`
	Percent   float32 `json:"percent,omitempty"`
	First     *Node   `json:"first,omitempty"`
	Second    *Node   `json:"second,omitempty"`
	PaneID    string  `json:"paneId,omitempty"`
	Tabs      []Tab   `json:"tabs,omitempty"`
	ActiveTab int     `json:"activeTab,omitempty"`

	// PaneOrderBase is set on the root after a desktop drag. It records the
	// original topology so a data refresh won't undo the drag.
	PaneOrderBase string `json:"paneOrderBase,omitempty"`
}

// CopyID returns an Orca pane key for a host terminal, or the desktop pane ID.
func (n *Node) CopyID() string {
	if i := n.ActiveTab; i >= 0 && i < len(n.Tabs) {
		tab := n.Tabs[i]
		if tab.Kind == TabTerminal && (tab.RemoteTabID != "" || tab.TerminalHandle != "") {
			parent, leaf := tab.CopyID(), tab.LeafID
			if leaf == "" {
				leaf = parent
			}
			return parent + ":" + leaf
		}
	}
	return n.PaneID
}

// WorkspaceLayout stores the independent workbench tree & drawer state for one Space (worktree).
type WorkspaceLayout struct {
	Root              *Node   `json:"root"`
	FocusedPaneID     string  `json:"focusedPaneId"`
	ZoomedPaneID      string  `json:"zoomedPaneId,omitempty"`
	RightPanelVisible bool    `json:"rightPanelVisible,omitempty"`
	RightPanelSplit   float32 `json:"rightPanelSplit,omitempty"`
}

// Layout holds the persisted Gorca workbench geometry (saved to <mygo.PathUserData>/gorca-layout.json).
type Layout struct {
	mu                sync.Mutex
	saveMu            sync.Mutex
	Root              *Node                       `json:"root"`
	FocusedPaneID     string                      `json:"focusedPaneId"`
	ZoomedPaneID      string                      `json:"zoomedPaneId,omitempty"`
	ActiveWorkspaceID string                      `json:"activeWorkspaceId,omitempty"`
	Workspaces        map[string]*WorkspaceLayout `json:"workspaces,omitempty"`
	SidebarWidth      float32                     `json:"sidebarWidth"`
	SidebarCollapsed  bool                        `json:"sidebarCollapsed"`
	SidebarSplitY     float32                     `json:"sidebarSplitY"`
	// SidebarMachineScope keeps the sidebar's machine filter; empty shows all.
	SidebarMachineScope []string `json:"sidebarMachineScope,omitempty"`
	RightPanelWidth     float32  `json:"rightPanelWidth"`
	RightPanelSplit     float32  `json:"rightPanelSplit"`
	RightPanelVisible   bool     `json:"rightPanelVisible"`
	NextSeq             int      `json:"nextSeq"`
}

func (l *Layout) Lock()   { l.mu.Lock() }
func (l *Layout) Unlock() { l.mu.Unlock() }

func NewDefaultLayout() *Layout {
	l := &Layout{
		Workspaces:        make(map[string]*WorkspaceLayout),
		SidebarWidth:      264,
		SidebarSplitY:     320,
		RightPanelWidth:   320,
		RightPanelSplit:   74,
		RightPanelVisible: false,
		NextSeq:           2,
	}
	l.Root = &Node{
		ID:      "leaf-1",
		IsSplit: false,
		PaneID:  "pane-1",
		Tabs: []Tab{
			{ID: "tab-1", Kind: TabTerminal, Title: "Terminal"},
		},
		ActiveTab: 0,
	}
	l.FocusedPaneID = "pane-1"
	return l
}

func (l *Layout) newEmptyRoot() *Node {
	paneID := l.nextID("pane")
	return &Node{
		ID:        "leaf-" + paneID,
		IsSplit:   false,
		PaneID:    paneID,
		Tabs:      nil,
		ActiveTab: 0,
	}
}

// SwitchWorkspace saves the current Space's full workbench (tabs, splits, focus, zoom, right drawer)
// and swaps in the target Space's independent workbench, creating a fresh one if never visited.
func (l *Layout) SwitchWorkspace(worktreeID string) {
	if worktreeID == "" || workspace.WorktreeIDsEqual(l.ActiveWorkspaceID, worktreeID) {
		if l.ActiveWorkspaceID == "" {
			l.ActiveWorkspaceID = worktreeID
		}
		return
	}
	if l.Workspaces == nil {
		l.Workspaces = make(map[string]*WorkspaceLayout)
	}
	if l.ActiveWorkspaceID != "" && l.Root != nil {
		l.Workspaces[l.ActiveWorkspaceID] = &WorkspaceLayout{
			Root:              l.Root,
			FocusedPaneID:     l.FocusedPaneID,
			ZoomedPaneID:      l.ZoomedPaneID,
			RightPanelVisible: l.RightPanelVisible,
			RightPanelSplit:   l.RightPanelSplit,
		}
	}
	matchedKey := worktreeID
	var matchedWS *WorkspaceLayout
	if ws, ok := l.Workspaces[worktreeID]; ok && ws != nil && ws.Root != nil {
		matchedWS = ws
	} else {
		for k, ws := range l.Workspaces {
			if ws != nil && ws.Root != nil && workspace.WorktreeIDsEqual(k, worktreeID) {
				matchedKey = k
				matchedWS = ws
				break
			}
		}
	}
	l.ActiveWorkspaceID = matchedKey
	if matchedWS != nil {
		l.Root = matchedWS.Root
		l.FocusedPaneID = matchedWS.FocusedPaneID
		l.ZoomedPaneID = matchedWS.ZoomedPaneID
		l.RightPanelVisible = matchedWS.RightPanelVisible
		if matchedWS.RightPanelSplit >= 40 && matchedWS.RightPanelSplit <= 85 {
			l.RightPanelSplit = matchedWS.RightPanelSplit
		}
	} else {
		root := l.newEmptyRoot()
		l.Root = root
		l.FocusedPaneID = root.PaneID
		l.ZoomedPaneID = ""
		l.Workspaces[worktreeID] = &WorkspaceLayout{
			Root:              root,
			FocusedPaneID:     root.PaneID,
			RightPanelVisible: l.RightPanelVisible,
			RightPanelSplit:   l.RightPanelSplit,
		}
	}
	l.Validate()
}

// LeaveWorkspace parks the current panes when the last visible workspace
// disappears. Restoring an archived workspace can recover the same layout.
func (l *Layout) LeaveWorkspace() {
	if l.ActiveWorkspaceID == "" {
		return
	}
	if l.Workspaces == nil {
		l.Workspaces = make(map[string]*WorkspaceLayout)
	}
	l.Workspaces[l.ActiveWorkspaceID] = &WorkspaceLayout{Root: l.Root, FocusedPaneID: l.FocusedPaneID, ZoomedPaneID: l.ZoomedPaneID, RightPanelVisible: l.RightPanelVisible, RightPanelSplit: l.RightPanelSplit}
	l.ActiveWorkspaceID = ""
	l.Root = l.newEmptyRoot()
	l.FocusedPaneID = l.Root.PaneID
	l.ZoomedPaneID = ""
}

// AllWorkspacePanes returns every leaf pane across all persisted Space workbenches plus the active root.
func (l *Layout) AllWorkspacePanes() []*Node {
	seen := make(map[*Node]bool)
	var out []*Node
	addRoot := func(r *Node) {
		for _, p := range collectRootPanes(r) {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	addRoot(l.Root)
	for _, ws := range l.Workspaces {
		if ws != nil {
			addRoot(ws.Root)
		}
	}
	return out
}

func collectRootPanes(r *Node) []*Node {
	var out []*Node
	collectPanes(r, &out)
	return out
}

func ClampPercent(p float32) float32 {
	if p < MinSplitPercent {
		return MinSplitPercent
	}
	if p > MaxSplitPercent {
		return MaxSplitPercent
	}
	return p
}

func (l *Layout) nextID(prefix string) string {
	l.NextSeq++
	return fmt.Sprintf("%s-%d", prefix, l.NextSeq)
}

func (l *Layout) FindPane(paneID string) *Node {
	return findPane(l.Root, paneID)
}

func findPane(n *Node, paneID string) *Node {
	if n == nil {
		return nil
	}
	if !n.IsSplit {
		if n.PaneID == paneID {
			return n
		}
		return nil
	}
	if left := findPane(n.First, paneID); left != nil {
		return left
	}
	return findPane(n.Second, paneID)
}

func (l *Layout) AllPanes() []*Node {
	var out []*Node
	collectPanes(l.Root, &out)
	return out
}

// ForEachPane visits every leaf pane in tree order without allocating a slice.
func (l *Layout) ForEachPane(fn func(*Node)) {
	if l == nil || fn == nil {
		return
	}
	walkPanes(l.Root, fn)
}

func walkPanes(n *Node, fn func(*Node)) {
	if n == nil {
		return
	}
	if !n.IsSplit {
		fn(n)
		return
	}
	walkPanes(n.First, fn)
	walkPanes(n.Second, fn)
}

func collectPanes(n *Node, out *[]*Node) {
	if n == nil {
		return
	}
	if !n.IsSplit {
		*out = append(*out, n)
		return
	}
	collectPanes(n.First, out)
	collectPanes(n.Second, out)
}

// SplitPane splits targetPaneID along axis, creating a new sibling leaf with initialTab,
// and focuses the newly created pane.
func (l *Layout) SplitPane(targetPaneID string, axis Axis, initialTab Tab) (string, bool) {
	if targetPaneID == "" {
		targetPaneID = l.FocusedPaneID
	}
	if initialTab.ID == "" {
		initialTab.ID = l.nextID("tab")
	}
	newPaneID := l.nextID("pane")
	splitID := l.nextID("split")
	newLeaf := &Node{
		ID:        "leaf-" + newPaneID,
		IsSplit:   false,
		PaneID:    newPaneID,
		Tabs:      []Tab{initialTab},
		ActiveTab: 0,
	}
	var ok bool
	l.Root, ok = splitNode(l.Root, targetPaneID, splitID, axis, newLeaf, false)
	if !ok {
		return "", false
	}
	l.FocusedPaneID = newPaneID
	l.ZoomedPaneID = ""
	return newPaneID, true
}

func splitNode(n *Node, targetPaneID, splitID string, axis Axis, newLeaf *Node, before bool) (*Node, bool) {
	if n == nil {
		return nil, false
	}
	if !n.IsSplit {
		if n.PaneID != targetPaneID {
			return n, false
		}
		first, second := n, newLeaf
		if before {
			first, second = second, first
		}
		return &Node{
			ID:      splitID,
			IsSplit: true,
			Axis:    axis,
			Percent: DefaultPercent,
			First:   first,
			Second:  second,
		}, true
	}
	if first, ok := splitNode(n.First, targetPaneID, splitID, axis, newLeaf, before); ok {
		n.First = first
		return n, true
	}
	if second, ok := splitNode(n.Second, targetPaneID, splitID, axis, newLeaf, before); ok {
		n.Second = second
		return n, true
	}
	return n, false
}

// ClosePane removes targetPaneID, promoting its sibling in place and deterministically
// selecting a fallback focused pane. Refuses to close the last remaining pane.
func (l *Layout) ClosePane(targetPaneID string) bool {
	if l.Root == nil || !l.Root.IsSplit {
		return false
	}
	nextRoot, sibling := closeNode(l.Root, targetPaneID)
	if sibling == nil {
		return false
	}
	l.Root = nextRoot
	if l.ZoomedPaneID == targetPaneID {
		l.ZoomedPaneID = ""
	}
	if l.FocusedPaneID == targetPaneID || l.FindPane(l.FocusedPaneID) == nil {
		for sibling.IsSplit {
			sibling = sibling.First
		}
		l.FocusedPaneID = sibling.PaneID
	}
	return true
}

func closeNode(n *Node, targetPaneID string) (root, sibling *Node) {
	if n == nil || !n.IsSplit {
		return n, nil
	}
	if n.First != nil && !n.First.IsSplit && n.First.PaneID == targetPaneID {
		return n.Second, n.Second
	}
	if n.Second != nil && !n.Second.IsSplit && n.Second.PaneID == targetPaneID {
		return n.First, n.First
	}
	if first, sibling := closeNode(n.First, targetPaneID); sibling != nil {
		n.First = first
		return n, sibling
	}
	if second, sibling := closeNode(n.Second, targetPaneID); sibling != nil {
		n.Second = second
		return n, sibling
	}
	return n, nil
}

// ToggleZoom zooms or unzooms paneID.
func (l *Layout) ToggleZoom(paneID string) {
	if paneID == "" {
		paneID = l.FocusedPaneID
	}
	if l.ZoomedPaneID == paneID {
		l.ZoomedPaneID = ""
		return
	}
	if l.FindPane(paneID) != nil {
		l.ZoomedPaneID = paneID
		l.FocusedPaneID = paneID
	}
}

// SwapPanes exchanges the Tabs, ActiveTab, and PaneID metadata of two leaves cleanly.
func (l *Layout) SwapPanes(aID, bID string) bool {
	if aID == "" || bID == "" || aID == bID {
		return false
	}
	a := l.FindPane(aID)
	b := l.FindPane(bID)
	if a == nil || b == nil {
		return false
	}
	a.PaneID, b.PaneID = b.PaneID, a.PaneID
	a.ID, b.ID = b.ID, a.ID
	a.Tabs, b.Tabs = b.Tabs, a.Tabs
	a.ActiveTab, b.ActiveTab = b.ActiveTab, a.ActiveTab
	return true
}

type paneDrop struct {
	source, target string
	zone           paneZone
}

type paneZone uint8

const (
	paneCenter paneZone = iota
	paneLeft
	paneRight
	paneTop
	paneBottom
)

// movePane relocates the whole leaf without closing its tabs or changing focus.
func (l *Layout) movePane(drop paneDrop) bool {
	l.Lock()
	defer l.Unlock()
	if drop.source == drop.target || l.ZoomedPaneID != "" {
		return false
	}
	source := l.FindPane(drop.source)
	if source == nil || l.FindPane(drop.target) == nil {
		return false
	}
	base := l.Root.PaneOrderBase
	if base == "" {
		base = paneTopology(l.Root)
	}
	if drop.zone == paneCenter {
		l.SwapPanes(drop.source, drop.target)
	} else {
		axis := AxisHorizontal
		if drop.zone == paneTop || drop.zone == paneBottom {
			axis = AxisVertical
		}
		// The marker belongs to the workspace root, not a promoted subtree.
		l.Root.PaneOrderBase = ""
		root, _ := closeNode(l.Root, drop.source)
		before := drop.zone == paneLeft || drop.zone == paneTop
		l.Root, _ = splitNode(root, drop.target, l.nextID("split"), axis, source, before)
	}
	l.Root.PaneOrderBase = base
	return true
}

// RestorePaneOrder grafts fresh host leaves onto a rearranged desktop tree
// while the host still reports the topology the drag started from.
func RestorePaneOrder(next, previous *Node) *Node {
	if previous == nil || previous.PaneOrderBase == "" || previous.PaneOrderBase != paneTopology(next) {
		return next
	}
	leaves := make(map[string]*Node)
	walkPanes(next, func(leaf *Node) { leaves[leaf.PaneID] = leaf })
	var graft func(*Node) *Node
	graft = func(old *Node) *Node {
		if !old.IsSplit {
			leaf := leaves[old.PaneID]
			delete(leaves, old.PaneID)
			return leaf
		}
		first, second := graft(old.First), graft(old.Second)
		if first == nil || second == nil {
			return nil
		}
		split := *old
		split.First, split.Second = first, second
		return &split
	}
	if root := graft(previous); root != nil && len(leaves) == 0 {
		return root
	}
	return next
}

func paneTopology(root *Node) string {
	var b strings.Builder
	var write func(*Node)
	write = func(n *Node) {
		if n.IsSplit {
			if n.Axis == AxisVertical {
				b.WriteByte('V')
			} else {
				b.WriteByte('H')
			}
			write(n.First)
			write(n.Second)
			return
		}
		// Quote IDs to make the prefix encoding unambiguous.
		b.WriteString(strconv.Quote(n.PaneID))
	}
	write(root)
	return b.String()
}

// FocusNext cycles focus across leaf panes in visual tree order.
func (l *Layout) FocusNext(delta int) string {
	panes := l.AllPanes()
	if len(panes) == 0 {
		return ""
	}
	idx := 0
	for i, p := range panes {
		if p.PaneID == l.FocusedPaneID {
			idx = i
			break
		}
	}
	next := (idx + delta) % len(panes)
	if next < 0 {
		next += len(panes)
	}
	l.FocusedPaneID = panes[next].PaneID
	return l.FocusedPaneID
}

// OpenOrFocusTab activates an existing tab matching matchFn, or appends tab to FocusedPaneID.
func (l *Layout) OpenOrFocusTab(tab Tab, matchFn func(Tab) bool) (paneID string, tabID string) {
	if matchFn != nil {
		for _, p := range l.AllPanes() {
			for i, existing := range p.Tabs {
				if matchFn(existing) {
					p.ActiveTab = i
					l.FocusedPaneID = p.PaneID
					return p.PaneID, existing.ID
				}
			}
		}
	}
	target := l.FindPane(l.FocusedPaneID)
	if target == nil {
		if panes := l.AllPanes(); len(panes) > 0 {
			target = panes[0]
		}
	}
	if target == nil {
		return "", ""
	}
	if tab.ID == "" {
		tab.ID = l.nextID("tab")
	}
	target.Tabs = append(target.Tabs, tab)
	target.ActiveTab = len(target.Tabs) - 1
	l.FocusedPaneID = target.PaneID
	return target.PaneID, tab.ID
}

// CloseTab removes tabIndex from paneID; if it was the last tab in a multi-pane tree, closes the pane.
func (l *Layout) CloseTab(paneID string, tabIndex int) (Tab, bool) {
	p := l.FindPane(paneID)
	if p == nil || tabIndex < 0 || tabIndex >= len(p.Tabs) {
		return Tab{}, false
	}
	removed := p.Tabs[tabIndex]
	p.Tabs = append(p.Tabs[:tabIndex], p.Tabs[tabIndex+1:]...)
	if len(p.Tabs) == 0 {
		if l.Root.IsSplit {
			l.ClosePane(paneID)
		} else {
			p.ActiveTab = 0
		}
		return removed, true
	}
	if tabIndex < p.ActiveTab {
		p.ActiveTab--
	} else if p.ActiveTab >= len(p.Tabs) {
		p.ActiveTab = len(p.Tabs) - 1
	}
	return removed, true
}

// MoveTab moves a tab from srcPane[srcIdx] into dstPane at dstIdx (supports same-pane reorder and cross-pane drag).
func (l *Layout) MoveTab(srcPaneID string, srcIdx int, dstPaneID string, dstIdx int) bool {
	src := l.FindPane(srcPaneID)
	dst := l.FindPane(dstPaneID)
	if src == nil || dst == nil || srcIdx < 0 || srcIdx >= len(src.Tabs) {
		return false
	}
	tab := src.Tabs[srcIdx]
	if src == dst {
		if dstIdx < 0 {
			dstIdx = 0
		}
		if dstIdx >= len(src.Tabs) {
			dstIdx = len(src.Tabs) - 1
		}
		if srcIdx == dstIdx {
			return false
		}
		src.Tabs = append(src.Tabs[:srcIdx], src.Tabs[srcIdx+1:]...)
		src.Tabs = append(src.Tabs[:dstIdx], append([]Tab{tab}, src.Tabs[dstIdx:]...)...)
		src.ActiveTab = dstIdx
		return true
	}

	src.Tabs = append(src.Tabs[:srcIdx], src.Tabs[srcIdx+1:]...)
	if src.ActiveTab >= len(src.Tabs) && len(src.Tabs) > 0 {
		src.ActiveTab = len(src.Tabs) - 1
	}
	if dstIdx < 0 || dstIdx > len(dst.Tabs) {
		dstIdx = len(dst.Tabs)
	}
	dst.Tabs = append(dst.Tabs[:dstIdx], append([]Tab{tab}, dst.Tabs[dstIdx:]...)...)
	dst.ActiveTab = dstIdx
	l.FocusedPaneID = dst.PaneID
	if len(src.Tabs) == 0 && len(l.AllPanes()) > 1 {
		l.ClosePane(srcPaneID)
	}
	return true
}

// Validate clamps all split percentages to [10, 90] and ensures valid focus invariants.
func (l *Layout) Validate() {
	if l.Workspaces == nil {
		l.Workspaces = make(map[string]*WorkspaceLayout)
	}
	if l.Root == nil {
		l.Root = l.newEmptyRoot()
		l.FocusedPaneID = l.Root.PaneID
	}
	validateNode(l.Root)
	if l.FindPane(l.FocusedPaneID) == nil {
		if panes := l.AllPanes(); len(panes) > 0 {
			l.FocusedPaneID = panes[0].PaneID
		}
	}
	if l.ZoomedPaneID != "" && l.FindPane(l.ZoomedPaneID) == nil {
		l.ZoomedPaneID = ""
	}
	for _, ws := range l.Workspaces {
		if ws != nil && ws.Root != nil {
			validateNode(ws.Root)
		}
	}
	if l.SidebarWidth < 160 {
		l.SidebarWidth = 260
	} else if l.SidebarWidth > 420 {
		l.SidebarWidth = 420
	}
	if l.SidebarSplitY < 100 {
		l.SidebarSplitY = 320
	}
	if l.RightPanelWidth < 180 {
		l.RightPanelWidth = 300
	}
	if l.RightPanelSplit < 40 || l.RightPanelSplit > 85 {
		l.RightPanelSplit = 74
	}
}

func validateNode(n *Node) {
	if n == nil {
		return
	}
	if n.IsSplit {
		if n.Axis != AxisHorizontal && n.Axis != AxisVertical {
			n.Axis = AxisHorizontal
		}
		n.Percent = ClampPercent(n.Percent)
		validateNode(n.First)
		validateNode(n.Second)
	} else {
		if n.ActiveTab < 0 || n.ActiveTab >= len(n.Tabs) {
			n.ActiveTab = 0
		}
	}
}

// SaveAtomic writes gorca-layout.json atomically via temp file + rename.
func (l *Layout) SaveAtomic(path string) error {
	l.mu.Lock()
	l.Validate()
	if l.ActiveWorkspaceID != "" && l.Root != nil {
		l.Workspaces[l.ActiveWorkspaceID] = &WorkspaceLayout{
			Root:              l.Root,
			FocusedPaneID:     l.FocusedPaneID,
			ZoomedPaneID:      l.ZoomedPaneID,
			RightPanelVisible: l.RightPanelVisible,
			RightPanelSplit:   l.RightPanelSplit,
		}
	}
	data, err := json.MarshalIndent(l, "", "  ")
	l.mu.Unlock()
	if err != nil {
		return err
	}

	l.saveMu.Lock()
	defer l.saveMu.Unlock()
	return orcad.WritePrivateFileAtomic(path, data)
}

func LoadLayout(path string) (*Layout, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l Layout
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, err
	}
	l.Validate()
	return &l, nil
}
