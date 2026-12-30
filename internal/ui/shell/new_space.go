package shell

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
)

// createSpaceWait covers connecting to the machine and a checkout there.
const createSpaceWait = 60 * time.Second

// openWorkspaceForm offers a new workspace in a project of any machine. The machine in use stays
// the same until the workspace is made.
func (a *App) openWorkspaceForm(machineID string, project state.Project) {
	a.cancelMachineSwitch()
	a.Sidebar.OpenNewSpace(machineID, project)
	a.watchProjectHosts()
	go a.loadNewSpaceChoices(machineID, project)
}

// loadNewSpaceChoices gives the form the branches of project and the agents of its machine. The
// form works without them, so a failure is not told.
func (a *App) loadNewSpaceChoices(machineID string, project state.Project) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	_ = a.withMachineClient(ctx, machineID, func(ctx context.Context, cl *orcarpc.Client) error {
		if agents, err := cl.InstalledAgents(ctx, ""); err == nil {
			var choices []sidebar.SpaceAgent
			for _, agent := range launcherAgents(agents, nil, orcarpc.AgentSurfaces{}) {
				choices = append(choices, sidebar.SpaceAgent{ID: agent.ID, Name: agent.Name})
			}
			a.postUI(func() { a.Sidebar.SetSpaceAgents(machineID, project.ID, choices) })
		}
		if project.Kind != "git" {
			return nil
		}
		spaces, err := cl.WorktreeList(ctx)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(spaces, func(w orcarpc.WorktreeInfo) bool { return w.RepoID == project.ID && sidebarSpace(w, "").IsMain })
		if at < 0 {
			return nil
		}
		branches, err := cl.GitLocalBranches(ctx, spaces[at].ID)
		if err == nil {
			a.postUI(func() { a.Sidebar.SetBaseBranches(machineID, project.ID, branches) })
		}
		return err
	})
}

// createSpace makes a workspace on its machine and opens it there, unless the form was closed
// while it was made.
func (a *App) createSpace(ask sidebar.NewSpace, finish func(error) bool) {
	ctx, cancel := context.WithTimeout(context.Background(), createSpaceWait)
	defer cancel()
	var wt *orcarpc.WorktreeInfo
	err := a.withMachineClient(ctx, ask.MachineID, func(ctx context.Context, cl *orcarpc.Client) (err error) {
		wt, err = cl.WorkspaceCreate(ctx, ask.RepoID, ask.Name, ask.BaseBranch, ask.GitWorktree)
		return err
	})
	if err == nil && (wt == nil || wt.ID == "") {
		err = errors.New("the machine did not return the new workspace")
	}
	a.postUI(func() {
		current := finish(err)
		a.InvalidateViews()
		if err != nil {
			return
		}
		space := sidebarSpace(*wt, "")
		opened := func() {
			if !a.isActiveMachine(ask.MachineID) {
				return
			}
			a.Sidebar.RevealCreatedWorkspace(ask.MachineID, wt.RepoID)
			a.Sidebar.RevealWorkspacePath(ask.MachineID, a.Store.Snapshot().Projects, wt.RepoID)
			if cl := a.Client(); ask.Agent.ID != "" && cl != nil {
				agent := tabstrip.LauncherAgent{ID: ask.Agent.ID, Name: ask.Agent.Name}
				go a.launchInstalledAgent(cl, wt.ID, "", agent, orcarpc.AgentLaunchPicks{})
			}
		}
		if a.isActiveMachine(ask.MachineID) {
			if current {
				a.activateWorktreeInfo(space)
				opened()
			}
			a.Store.Drain()
			go a.RefreshInitialData(context.Background())
			return
		}
		a.requestMachineCatalogRefresh()
		if current && a.OnActivateMachine != nil {
			a.OnActivateMachine(MachineActivation{MachineID: ask.MachineID, SpaceID: wt.ID, After: opened})
		}
	})
}
