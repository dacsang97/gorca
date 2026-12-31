package shell

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

// Updated only on the window thread. A repository the user declined in
// the picker stays available without repeatedly lighting up the badge.
type projectDiscovery struct {
	client *orcarpc.Client
	seen   map[string]map[string]bool
	counts map[string]int
}

func (a *App) projectBadges() map[string]int {
	cl := a.Client()
	if a.discovery.client != cl || a.discovery.seen == nil {
		a.discovery = projectDiscovery{client: cl, seen: map[string]map[string]bool{}, counts: map[string]int{}}
	}
	return a.discovery.counts
}

func repositoryPaths(repos []orcarpc.RepoInfo) map[string]bool {
	paths := make(map[string]bool)
	for _, r := range repos {
		if r.Path != "" {
			paths[workspace.NormalizePathForComparison(r.Path)] = true
		}
	}
	return paths
}

func (a *App) acknowledgeRepositories(id string, repos []orcarpc.RepoInfo) {
	counts := a.projectBadges()
	a.discovery.seen[id] = repositoryPaths(repos)
	delete(counts, id)
}

func (a *App) applyDiscovery(id string, repos []orcarpc.RepoInfo) {
	counts := a.projectBadges()
	paths := repositoryPaths(repos)
	seen := a.discovery.seen[id]
	if seen == nil {
		a.acknowledgeRepositories(id, repos)
		return
	}
	for path := range seen {
		if !paths[path] {
			delete(seen, path)
		}
	}
	// Detaching an existing workspace does not make it a new clone.
	for _, repo := range repos {
		if repo.ProjectGroupID != "" && repo.Path != "" {
			seen[workspace.NormalizePathForComparison(repo.Path)] = true
		}
	}
	n := len(paths) - len(seen)
	if counts[id] != n {
		counts[id] = n
		a.InvalidateViews()
	}
}

// Reuse the machine refresh loop. A bounded pass runs against the active
// host only and never registers a directory without a user action.
func (a *App) discoverProjectRepos(ctx context.Context) {
	if !a.discoveryRunning.CompareAndSwap(false, true) {
		return
	}
	defer a.discoveryRunning.Store(false)
	cl := a.Client()
	if cl == nil {
		return
	}
	snap := a.Store.Snapshot()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, project := range snap.Projects {
		if project.Kind != "folder" || project.Path == "" || (project.HostKind != "" && project.HostKind != "local") {
			continue
		}
		if ctx.Err() != nil || a.Client() != cl {
			return
		}
		repos, err := cl.ScanNested(ctx, project.Path)
		if err != nil {
			continue
		}
		a.postUI(func() {
			if a.Client() == cl {
				a.applyDiscovery(project.ID, repos)
			}
		})
	}
}

func (a *App) workspaceAction(machineID string, wt state.Worktree, action string) {
	if wt.ID == "" || wt.Archived {
		return
	}
	switch action {
	case "automate":
		a.newWorkspaceAutomation(machineID, wt)
		return
	case "automation-source":
		a.openAutomationRecord(machineID, wt.AutomationID, "")
		return
	}
	launch := func() {
		if !a.isActiveMachine(machineID) || a.selectedCheckoutID() != wt.ID {
			return
		}
		a.Layout.Lock()
		pane := a.Layout.FocusedPaneID
		a.Layout.Unlock()
		switch action {
		case "terminal":
			a.createTerminalTabAsync(pane, wt.ID)
		case "agent":
			a.createChatTabAsync(pane, wt.ID)
		}
	}
	if a.isActiveMachine(machineID) {
		a.selectMachineSpace(machineID, wt)
		launch()
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{MachineID: machineID, SpaceID: wt.ID, After: launch})
	}
}
