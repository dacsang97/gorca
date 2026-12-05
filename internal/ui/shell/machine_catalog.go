package shell

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func sidebarProject(r orcarpc.RepoInfo) state.Project {
	return state.Project{ID: r.ID, Name: r.Label(), Kind: r.Kind, Path: r.Path, HostKind: r.DerivedHostKind(), HostLabel: r.HostLabel}
}

func sidebarSpace(w orcarpc.WorktreeInfo, repoName string) state.Worktree {
	if w.RepoName != "" {
		repoName = w.RepoName
	}
	return state.Worktree{
		ID: w.ID, RepoID: w.RepoID, RepoName: repoName, Name: w.Label(), Path: w.Path,
		Branch: cleanBranchRef(w.Branch), HostKind: w.DerivedHostKind(), ParentWorktreeID: w.ParentWorktreeID,
		IsMain: w.IsMainWorktree, Archived: w.ArchivedFlag(),
	}
}

// ReadMachineCatalog intentionally never fetches tabs, attaches terminals or restores port forwards.
func ReadMachineCatalog(ctx context.Context, cl *orcarpc.Client) (sidebar.MachineCatalog, error) {
	repos, err := cl.RepoList(ctx)
	if err != nil {
		return sidebar.MachineCatalog{}, err
	}
	spaces, err := cl.WorktreeList(ctx)
	if err != nil {
		return sidebar.MachineCatalog{}, err
	}
	result := sidebar.MachineCatalog{Projects: make([]state.Project, 0, len(repos)), Spaces: make([]state.Worktree, 0, len(spaces))}
	names := make(map[string]string, len(repos))
	for _, repo := range repos {
		result.Projects = append(result.Projects, sidebarProject(repo))
		names[repo.ID] = repo.Label()
	}
	for _, space := range spaces {
		result.Spaces = append(result.Spaces, sidebarSpace(space, names[space.RepoID]))
	}
	return result, nil
}

func (a *App) machineCatalogsForSidebar(snap state.Snapshot) []sidebar.MachineCatalog {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.LoadMachineCatalog == nil {
		return nil
	}
	ids := a.machineOrder
	if len(ids) == 0 {
		ids = []string{""}
	}
	out := make([]sidebar.MachineCatalog, 0, len(ids)+1)
	foundActive := false
	for _, id := range ids {
		m, loaded := a.machineCatalogs[id]
		if !loaded {
			m.Status = "Loading…"
		}
		m.ID = id
		if m.Name == "" && id == "" {
			m.Name = "This computer"
		}
		if id == a.activeMachineID && a.client != nil {
			m.Active = true
			m.Projects, m.Spaces = snap.Projects, snap.Worktrees
			m.Status = "Connected"
			if !snap.Runtime.Connected {
				m.Status = "Offline"
			}
			foundActive = true
		}
		out = append(out, m)
	}
	if !foundActive && a.client != nil {
		name := snap.Runtime.BindHost
		if name == "" {
			name = "Remote machine"
		}
		out = append(out, sidebar.MachineCatalog{ID: a.activeMachineID, Name: name, Active: true, Projects: snap.Projects, Spaces: snap.Worktrees})
	}
	return out
}

func (a *App) WatchMachineCatalogs(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		a.refreshMachineCatalogs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-a.machineRefresh:
		}
	}
}

func (a *App) refreshMachineCatalogs(ctx context.Context) {
	if a.LoadMachineCatalog == nil || a.ListRemoteServers == nil {
		return
	}
	remotes, err := a.ListRemoteServers(ctx)
	machines := []sidebar.MachineCatalog{{Name: "This computer"}}
	for _, remote := range remotes {
		name := remote.Name
		if name == "" {
			name = remote.Host
		}
		if name == "" {
			name = "Remote machine"
		}
		m := sidebar.MachineCatalog{ID: remote.ID, Name: name}
		if remote.Unavailable != "" {
			m.Status = "Unavailable"
		}
		machines = append(machines, m)
	}
	a.mu.Lock()
	if err != nil && len(a.machineOrder) > 0 {
		a.mu.Unlock()
		return // A transient catalog read must not remove saved machines.
	}
	next := make(map[string]sidebar.MachineCatalog, len(machines))
	order := make([]string, 0, len(machines))
	for _, m := range machines {
		if _, exists := next[m.ID]; exists {
			continue
		}
		if cached, ok := a.machineCatalogs[m.ID]; ok && m.Status != "Unavailable" {
			m.Projects, m.Spaces, m.Status = cached.Projects, cached.Spaces, cached.Status
		}
		if m.Status == "" {
			m.Status = "Loading…"
		}
		next[m.ID] = m
		order = append(order, m.ID)
	}
	a.machineOrder, a.machineCatalogs = order, next
	a.mu.Unlock()
	a.InvalidateViews()

	jobs := make(chan string)
	var workers sync.WaitGroup
	for range min(len(order), 4) {
		workers.Go(func() {
			for id := range jobs {
				a.mu.RLock()
				skip := (id == a.activeMachineID && a.client != nil) || a.machineCatalogs[id].Status == "Unavailable"
				a.mu.RUnlock()
				if skip {
					continue
				}
				probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				catalog, err := a.LoadMachineCatalog(probeCtx, id)
				cancel()
				if ctx.Err() != nil {
					return
				}
				a.mu.Lock()
				m := a.machineCatalogs[id]
				if err == nil {
					m.Projects, m.Spaces, m.Status = catalog.Projects, catalog.Spaces, ""
				} else {
					m.Status = "Offline"
				}
				a.machineCatalogs[id] = m
				a.mu.Unlock()
				a.InvalidateViews()
			}
		})
	}
	for _, id := range order {
		select {
		case jobs <- id:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
}

func (a *App) requestMachineCatalogRefresh() {
	select {
	case a.machineRefresh <- struct{}{}:
	default:
	}
}

func machineLayoutPath(basePath, machineID string) string {
	if machineID == "" {
		return basePath
	}
	return profileScopedLayoutPath(basePath, fmt.Sprintf("machine-%x", sha256.Sum256([]byte(machineID))))
}

// SetMachineClient installs the new client and its own layout on the UI thread.
// A pending Space selection is resolved on the destination before this method runs.
func (a *App) SetMachineClient(c *orcarpc.Client, id string, target *orcarpc.WorktreeInfo, project *state.Project) {
	previous := a.Store.Drain()
	a.mu.Lock()
	oldID := a.activeMachineID
	oldClient := a.client
	if oldID != id && oldClient != nil {
		if m, ok := a.machineCatalogs[oldID]; ok {
			m.Projects, m.Spaces, m.Status = previous.Projects, previous.Worktrees, ""
			a.machineCatalogs[oldID] = m
		}
	}
	a.activeMachineID = id
	a.mu.Unlock()
	if oldID != id {
		a.replaceClient(nil)
		if a.LayoutPath != "" && oldClient != nil {
			_ = a.Layout.SaveAtomic(a.LayoutPath)
		}
		if a.BrowserManager != nil && a.BrowserManager.CloseAll != nil {
			a.BrowserManager.CloseAll()
		}
		a.LayoutPath = machineLayoutPath(a.BaseLayoutPath, id)
		if id == "" {
			a.LayoutPath = profileScopedLayoutPath(a.LayoutPath, a.Migration.ActiveProfileID)
		}
		layout, err := splittree.LoadLayout(a.LayoutPath)
		if err != nil || layout == nil {
			layout = splittree.NewDefaultLayout()
		}
		a.Layout = layout
		a.Browsers = make(map[string]*browserpane.State)
		a.Chats = make(map[string]*chatpane.SessionState)
		a.Docs = make(map[string]*editorpane.DocState)
		a.Diffs = make(map[string]*gitpane.DiffReviewState)
		a.Comments = make(map[string][]gitpane.ReviewComment)
		a.Search.QuickOpenVisible = false
		a.Explorer.ResetForWorktree("", "", "")
		a.GitPanel.Status, a.GitPanel.Branches = nil, nil
		a.Sidebar.CloseNewSpace()
		a.AddPathModalOpen = false
		a.AddPathInput = ""
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet})
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced})
		a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced})
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced})
	}
	a.replaceClient(c)
	if target != nil {
		a.activateWorktreeInfo(sidebarSpace(*target, ""))
	}
	if project != nil {
		a.Sidebar.OpenNewSpace(*project)
	}
	a.Store.Drain()
	a.requestMachineCatalogRefresh()
	a.InvalidateViews()
	a.refreshClientViews(c)
}

func (a *App) selectMachineSpace(id string, space state.Worktree) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.activateWorktreeInfo(space)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(id, space.ID, nil)
	}
}

func (a *App) openMachineProject(id string, project state.Project) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.Sidebar.OpenNewSpace(project)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(id, "", &project)
	}
}
