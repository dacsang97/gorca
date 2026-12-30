package shell

import (
	"slices"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// Retain only what can be reopened, never an expired host tab or PTY handle.
type closedTab struct {
	machineID, worktreeID      string
	kind                       splittree.TabKind
	path, url, shell           string
	staged                     bool
	sessionID, provider, title string
	done                       <-chan struct{}
}

func closedAgentTab(ag state.AgentItem) closedTab {
	t := closedTab{machineID: ag.MachineID, worktreeID: ag.WorktreeID, kind: splittree.TabTerminal}
	if ag.TerminalHandle == "" {
		t.kind, t.sessionID, t.provider, t.title = splittree.TabChat, ag.SessionID, ag.Provider, ag.Name
	}
	return t
}

// The caller signals when the sidebar's pending-close guard has been cleared.
func (a *App) rememberClosedThread(row sidebar.Thread) chan struct{} {
	done := make(chan struct{})
	t := closedAgentTab(row.Agent)
	t.done = done
	a.rememberClosedTab(t)
	return done
}

func (a *App) rememberClosedTab(t closedTab) {
	if t.worktreeID == "" && t.kind != splittree.TabTerminal {
		return
	}
	switch t.kind {
	case splittree.TabChat:
		if t.sessionID == "" {
			return
		}
	case splittree.TabEditor, splittree.TabDiff:
		if t.path == "" {
			return
		}
	case splittree.TabTerminal, splittree.TabBrowser:
	default:
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	const limit = 32
	if len(a.closedTabs) == limit {
		a.closedTabs = slices.Delete(a.closedTabs, 0, 1)
	}
	a.closedTabs = append(a.closedTabs, t)
}

func (a *App) forgetClosedThread(machineID, workspaceID, sessionID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closedTabs = slices.DeleteFunc(a.closedTabs, func(t closedTab) bool {
		return t.kind == splittree.TabChat && t.machineID == machineID && t.sessionID == sessionID && workspace.WorktreeIDsEqual(t.worktreeID, workspaceID)
	})
}

func (a *App) finishTabClose(removed ...splittree.Tab) {
	machineID := a.currentActiveMachineID()
	done := make(chan struct{})
	for i, tab := range removed {
		if tab.WorktreeID == "" {
			tab.WorktreeID = a.Layout.ActiveWorkspaceID
			if tab.WorktreeID == "" {
				tab.WorktreeID = a.Store.Snapshot().ActiveWorktreeID
			}
			removed[i].WorktreeID = tab.WorktreeID
		}
		a.rememberClosedTab(closedTab{
			machineID: machineID, worktreeID: tab.WorktreeID, kind: tab.Kind,
			path: tab.FilePath, staged: tab.DiffStaged, url: tab.URL, shell: tab.Shell,
			sessionID: tab.SessionID, provider: tab.Agent, title: tab.Title, done: done,
		})
		a.releaseTabContent(tab)
	}
	a.closeRemoteTabs(done, removed)
	a.persistLayoutAsync()
}

func (a *App) reopenClosedTab() {
	a.mu.Lock()
	n := len(a.closedTabs)
	if n == 0 {
		a.mu.Unlock()
		a.PostToast("No recently closed tabs")
		return
	}
	t := a.closedTabs[n-1]
	a.closedTabs = slices.Delete(a.closedTabs, n-1, n)
	a.mu.Unlock()
	// A fast undo must not reveal a host tab the close RPC is about to retire.
	if t.done != nil {
		select {
		case <-t.done:
		default:
			go func() {
				<-t.done
				a.postUI(func() { a.restoreClosedTab(t) })
			}()
			return
		}
	}
	a.restoreClosedTab(t)
}

func (a *App) restoreClosedTab(t closedTab) {
	if t.kind == splittree.TabChat {
		a.openThread(sidebar.Thread{Closed: true, Agent: state.AgentItem{
			MachineID: t.machineID, WorktreeID: t.worktreeID, SessionID: t.sessionID,
			Provider: t.provider, Name: t.title,
		}})
		return
	}
	open := func() {
		switch t.kind {
		case splittree.TabTerminal:
			a.createTerminalTabWithShellAsync(a.Layout.FocusedPaneID, t.worktreeID, "", t.shell)
		case splittree.TabBrowser:
			a.createBrowserTabAsync(a.Layout.FocusedPaneID, t.worktreeID, t.url)
		case splittree.TabEditor:
			a.openFileAsync(t.worktreeID, t.path, 0, 0)
		case splittree.TabDiff:
			go a.openDiffTab(t.worktreeID, t.path, t.staged)
		}
	}
	a.cancelMachineSwitch()
	a.SetActiveSection(apprail.SectionWorkspaces)
	if t.machineID != a.currentActiveMachineID() {
		if a.OnActivateMachine == nil {
			a.PostToast("Cannot reopen tab: machine unavailable")
			return
		}
		a.OnActivateMachine(MachineActivation{MachineID: t.machineID, SpaceID: t.worktreeID, After: open})
		return
	}
	if !workspace.WorktreeIDsEqual(t.worktreeID, a.Layout.ActiveWorkspaceID) {
		a.activateWorktree(t.worktreeID)
	}
	open()
}
