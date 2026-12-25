package shell

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

type tabSnapshotRevision struct {
	epoch   string
	version int
	hostTab [3]string
}

type hostTabSelection struct {
	client      *orcarpc.Client
	tab         splittree.Tab
	wakeKey     string
	started     bool
	baseline    tabSnapshotRevision
	settleUntil time.Time
}

func (a *App) queueHostTabSelection(tab splittree.Tab, wakeKey string) {
	a.mu.Lock()
	// A terminal can be selected by its live handle before the host's tab
	// inventory has reached this desktop (right after a space switch).
	byHandle := tab.Kind == splittree.TabTerminal && tab.TerminalHandle != ""
	bySession := tab.Kind == splittree.TabChat && tab.SessionID != ""
	if a.client == nil || (tab.RemoteTabID == "" && !byHandle && !bySession) || tab.WorktreeID == "" {
		a.mu.Unlock()
		return
	}
	if wakeKey != "" {
		if restore := a.restoringTabs[wakeKey]; restore != nil && (restore == a.tabSelectionQueued || restore == a.tabSelectionSending) {
			// Re-select the restoring tab without sending its RPC twice.
			// A different queued tab is no longer the user's latest choice.
			if restore == a.tabSelectionSending {
				a.dropQueuedHostTabSelectionLocked()
			}
			a.tabSelection = restore
			a.mu.Unlock()
			return
		}
	}
	a.dropQueuedHostTabSelectionLocked()
	selection := &hostTabSelection{client: a.client, tab: tab, wakeKey: wakeKey}
	if wakeKey != "" {
		if a.restoringTabs == nil {
			a.restoringTabs = make(map[string]*hostTabSelection)
		}
		a.restoringTabs[wakeKey] = selection
	}
	a.tabSelection, a.tabSelectionQueued = selection, selection
	start := !a.tabSelectionRunning
	a.tabSelectionRunning = true
	a.mu.Unlock()
	if wakeKey != "" {
		a.InvalidateViews()
	}
	if start {
		go a.sendQueuedHostTabSelections()
	}
}

func (a *App) dropQueuedHostTabSelectionLocked() {
	if queued := a.tabSelectionQueued; queued != nil {
		if a.restoringTabs[queued.wakeKey] == queued {
			delete(a.restoringTabs, queued.wakeKey)
		}
		a.tabSelectionQueued = nil
	}
}

func (a *App) sendQueuedHostTabSelections() {
	for {
		a.mu.Lock()
		selection := a.tabSelectionQueued
		a.tabSelectionQueued = nil
		if selection == nil {
			a.tabSelectionRunning = false
			a.mu.Unlock()
			return
		}
		a.tabSelectionSending = selection
		selection.started = true
		for wtID, revision := range a.tabSnapshotRevisions {
			if workspace.WorktreeIDsEqual(wtID, selection.tab.WorktreeID) {
				selection.baseline = revision
				break
			}
		}
		limit := 5 * time.Second
		if selection.wakeKey != "" {
			limit = 15 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		a.tabSelectionCancel = cancel
		a.mu.Unlock()

		err := sendHostTabSelection(ctx, selection)
		cancel()

		a.mu.Lock()
		a.tabSelectionCancel = nil
		a.tabSelectionSending = nil
		sameClient := a.client == selection.client
		latest := a.tabSelection == selection
		if latest {
			// A focus receipt can precede publication of the renderer's new tab.
			selection.settleUntil = time.Now().Add(2 * time.Second)
		}
		a.mu.Unlock()
		if err != nil && sameClient && (latest || selection.wakeKey != "") {
			a.PostToast(err.Error())
		}
		if sameClient && selection.wakeKey != "" {
			go func() {
				if err == nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					a.syncWorktreeSessionTabs(ctx, selection.client, selection.tab.WorktreeID)
					cancel()
				}
				a.mu.Lock()
				if a.restoringTabs[selection.wakeKey] == selection {
					delete(a.restoringTabs, selection.wakeKey)
				}
				a.mu.Unlock()
				a.InvalidateViews()
			}()
		}
	}
}

func sendHostTabSelection(ctx context.Context, selection *hostTabSelection) error {
	cl, tab := selection.client, selection.tab
	if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
		// Resolve Electron's pane from the live PTY, not from the viewer's projected tab ID.
		var reply struct {
			Focus *struct {
				Navigated bool `json:"navigated"`
			} `json:"focus"`
		}
		err := cl.Call(ctx, "terminal.focus", map[string]any{
			"terminal": tab.TerminalHandle, "navigation": "host",
		}, &reply)
		if err == nil && reply.Focus != nil {
			if !reply.Focus.Navigated {
				return errors.New("Orca did not confirm the terminal switch")
			}
			return nil
		}
		if err != nil {
			var rpcErr *orcarpc.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != "method_not_found" {
				return errors.New("Could not switch tab on the host: " + err.Error())
			}
		}
	}
	if tab.RemoteTabID == "" && tab.Kind == splittree.TabChat {
		// Native hosts name ungrouped structured chats `agent-session:<id>`.
		// GOrca accepts the legacy bare session ID as well, but the canonical
		// alias is the only form understood by a paired Orca before inventory.
		tab.RemoteTabID = "agent-session:" + tab.SessionID
	}
	if tab.RemoteTabID == "" && tab.Kind == splittree.TabTerminal {
		// Native hosts lack renderer focus (`terminal.focus` returns no `focus`
		// receipt) and resolve `session.tabs.activate` by live PTY handle too.
		tab.RemoteTabID = tab.TerminalHandle
	}
	if tab.RemoteTabID == "" {
		return nil
	}
	// Native hosts lack renderer focus. Pending tabs also need activation to start their PTY.
	_, err := cl.SessionTabsActivate(ctx, tab.WorktreeID, tab.RemoteTabID, tab.LeafID)
	if err == nil {
		return nil
	}
	if selection.wakeKey != "" {
		return errors.New("Could not restore terminal: " + err.Error())
	}
	return errors.New("Could not switch tab on the host: " + err.Error())
}

// projectTabSelection merges the latest host inventory without letting old host
// focus overwrite a newer click. A matching publication releases the local pick.
func (a *App) projectTabSelection(wtID string, snap *orcarpc.SessionTabsSnapshot) (*orcarpc.SessionTabsSnapshot, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	revision := tabSnapshotRevision{snap.PublicationEpoch, snap.SnapshotVersion, snapshotHostFocus(snap)}
	previous, hasPrevious := a.tabSnapshotRevisions[wtID]
	hostFocusChanged := !hasPrevious || previous.hostTab != revision.hostTab
	if revision.epoch != "" && revision.version > 0 {
		if hasPrevious && previous.epoch == revision.epoch && previous.version > revision.version {
			return nil, false
		}
	}
	if a.tabSnapshotRevisions == nil {
		a.tabSnapshotRevisions = make(map[string]tabSnapshotRevision)
	}
	a.tabSnapshotRevisions[wtID] = revision
	selection := a.tabSelection
	if selection == nil || !workspace.WorktreeIDsEqual(wtID, selection.tab.WorktreeID) {
		return snap, hostFocusChanged
	}
	if !selection.settleUntil.IsZero() && time.Now().After(selection.settleUntil) && revision.hostTab != selection.baseline.hostTab {
		// A new host selection after our request settled is independent navigation.
		// The prior snapshot may already carry this host focus while the local
		// pick was still projected, so releasing that projection is itself the
		// focus transition even when the raw host focus is unchanged now.
		a.tabSelection = nil
		return snap, true
	}
	for i, row := range snap.Tabs {
		if !selectionMatchesRow(selection.tab, row) {
			continue
		}
		confirmed := snap.ActiveTabID == row.ID
		// The first leaf can share its ID with the parent. A publication
		// naming that parent alone does not confirm a pane switch.
		if row.ParentTabID != "" && row.ParentLayout != nil && snap.ActiveTabID == row.ParentTabID {
			confirmed = row.ParentLayout.ActiveLeafID == row.LeafID
		}
		if confirmed && selection.started && (revision.epoch != selection.baseline.epoch || revision.version == 0 || revision.version > selection.baseline.version) {
			a.tabSelection = nil
			return snap, hostFocusChanged
		}
		return projectSelectedTab(snap, i), hostFocusChanged
	}
	// A real close must remove the selected tab even if navigation hasn't settled.
	return snap, hostFocusChanged
}

func snapshotHostFocus(snap *orcarpc.SessionTabsSnapshot) [3]string {
	focus := [3]string{snap.ActiveGroupID, snap.ActiveTabID, ""}
	for _, row := range snap.Tabs {
		if row.ParentLayout == nil {
			continue
		}
		if row.ParentTabID == snap.ActiveTabID || row.ID == snap.ActiveTabID || row.LeafID == snap.ActiveTabID {
			focus[2] = row.ParentLayout.ActiveLeafID
			break
		}
	}
	return focus
}

func selectionMatchesRow(tab splittree.Tab, row orcarpc.SessionTabItem) bool {
	if tab.RemoteTabID == "" {
		if tab.Kind == splittree.TabChat {
			return tab.SessionID != "" && row.Type == "agent-session" && row.SessionID == tab.SessionID
		}
		h := tab.TerminalHandle
		return h != "" && row.Type == "terminal" && (row.Terminal == h || row.PtyID == h)
	}
	return row.ID == tab.RemoteTabID && (tab.LeafID == "" || row.LeafID == tab.LeafID)
}

func projectSelectedTab(snap *orcarpc.SessionTabsSnapshot, index int) *orcarpc.SessionTabsSnapshot {
	row := snap.Tabs[index]
	projected := *snap
	projected.ActiveTabID, projected.ActiveTabType = row.ID, row.Type
	for i, group := range snap.TabGroups {
		if slices.Contains(group.TabOrder, row.ID) || row.ParentTabID != "" && slices.Contains(group.TabOrder, row.ParentTabID) {
			projected.ActiveGroupID = group.ID
			projected.TabGroups = slices.Clone(snap.TabGroups)
			projected.TabGroups[i].ActiveTabID = row.ID
			break
		}
	}
	if row.ParentTabID != "" && row.ParentLayout != nil && row.ParentLayout.ActiveLeafID != row.LeafID {
		layout := *row.ParentLayout
		layout.ActiveLeafID = row.LeafID
		projected.Tabs = slices.Clone(snap.Tabs)
		for i := range projected.Tabs {
			if projected.Tabs[i].ParentTabID == row.ParentTabID {
				projected.Tabs[i].ParentLayout = &layout
			}
		}
	}
	return &projected
}
