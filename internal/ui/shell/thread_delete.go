package shell

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

// The client can recognize the profile-relative path, not the host's root.
// The host checks the exact active profile path before deleting anything.
func isThreadHome(wt state.Worktree) bool {
	if wt.BotID != "" || wt.RepoID != "" || !strings.HasPrefix(wt.ID, "folder:") {
		return false
	}
	dir, ok := strings.CutSuffix(strings.ReplaceAll(wt.Path, `\`, "/"), "/threads/home")
	return ok && path.Base(path.Dir(dir)) == "profiles" && path.Base(dir) != ".." && path.Base(dir) != "."
}

func (a *App) deleteThread(row sidebar.Thread) {
	ag, key := row.Agent, row.Key()
	if !row.ThreadHome || row.Pending || ag.SessionID == "" || ag.TerminalHandle != "" || a.botHomeIDs()[sidebar.BotHomeKey(ag.MachineID, ag.WorktreeID)] || !a.threadPending(key, true) {
		return
	}
	a.InvalidateViews()
	go func() {
		defer func() { a.threadPending(key, false); a.InvalidateViews() }()
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		err := a.withMachineClient(ctx, ag.MachineID, func(ctx context.Context, host *orcarpc.Client) error {
			return host.DeleteHomeThread(ctx, ag.WorktreeID, ag.SessionID, row.HostTabID, row.Closed)
		})
		if err != nil {
			a.PostToast("Could not delete thread: " + err.Error())
			return
		}
		a.forgetClosedThread(ag.MachineID, ag.WorktreeID, ag.SessionID)
		a.removeThreadAgent(ag)
		a.mu.Lock()
		if cached, ok := a.threads.history[ag.MachineID]; ok {
			cached.revision++
			cached.next = time.Time{}
			cached.rows = slices.DeleteFunc(slices.Clone(cached.rows), func(chat orcarpc.AgentHistoryThread) bool {
				return chat.WorktreeID == ag.WorktreeID && chat.SessionID == ag.SessionID
			})
			a.threads.history[ag.MachineID] = cached
		}
		cl, active := a.client, a.activeMachineID == ag.MachineID
		a.mu.Unlock()
		if active && cl != nil {
			a.syncWorktreeSessionTabs(ctx, cl, ag.WorktreeID)
			a.refreshAgents(ctx, cl)
		} else {
			a.requestMachineCatalogRefresh()
		}
	}()
}
