package shell

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func (a *App) loadResources(cleanup bool, done func(sidebar.ResourceSnapshot, error)) {
	// Capture which native layout is local before leaving the UI thread. A
	// pending write has the most recent layout when we just left this machine.
	a.mu.RLock()
	local := a.activeMachineID == ""
	catalog := a.machineCatalogs[""]
	profileID := a.Migration.ActiveProfileID
	a.mu.RUnlock()
	var layout *splittree.Layout
	var layoutPath string
	if local {
		layout = a.Layout
		snap := a.Store.Snapshot()
		catalog.Projects, catalog.Spaces = snap.Projects, snap.Worktrees
	} else if a.BaseLayoutPath != "" {
		layoutPath = profileScopedLayoutPath(a.BaseLayoutPath, profileID)
		a.persistMu.Lock()
		if pending := a.layoutWrites[layoutPath]; pending != nil {
			layout = pending.layout
		}
		a.persistMu.Unlock()
	}

	out := sidebar.ResourceSnapshot{Surfaces: resourceSurfaces(layout)}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		if layout == nil && layoutPath != "" {
			persisted, _ := splittree.LoadLayout(layoutPath)
			out.Surfaces = resourceSurfaces(persisted)
		}
		pid := os.Getpid()
		startedAtMS, _ := orcad.ProcessStartTimeMS(pid)
		params := orcarpc.ResourceSnapshotParams{DesktopPID: pid, DesktopStartedAtMS: startedAtMS}
		err := a.withHostOwner(ctx, func(cl *orcarpc.LocalClient) error {
			usageErr := cl.Call(ctx, "gorca.resources.snapshot", params, &out.ResourceUsage)
			if cleanup {
				out.WorkspaceErr = cl.Call(ctx, "gorca.resources.worktrees", nil, &out.Worktrees)
			}
			if !cleanup && len(catalog.Spaces) == 0 && (len(out.PTYs) != 0 || len(out.Surfaces) != 0) {
				// The local catalog may not have arrived while browsing a paired
				// machine. Fetch only names, not the terminal or agent inventory.
				owner := orcarpc.Client{Local: cl}
				if spaces, err := owner.WorktreeList(ctx); err == nil {
					catalog.Spaces = make([]state.Worktree, 0, len(spaces))
					for _, wt := range spaces {
						catalog.Spaces = append(catalog.Spaces, sidebarSpace(wt, ""))
					}
				}
			}
			return usageErr
		})
		populateResourceProjects(&out, catalog)
		a.postUI(func() { done(out, err); a.InvalidateViews() })
	}()
}

func (a *App) loadRemoteResources(machineID string, done func(sidebar.ResourceSnapshot, error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		type metric struct {
			CPU    *float64 `json:"cpu"`
			Memory uint64   `json:"memory"`
		}
		var reply struct {
			App *struct {
				metric
				Main, Renderer, Other *metric
			}
			Host      *struct{ TotalMemory uint64 }
			Worktrees []struct {
				WorktreeID, WorktreeName, RepoID, RepoName string
				Sessions                                   []struct {
					metric
					SessionID, Title, Agent string
					PID                     *uint32
				}
			}
		}
		var out sidebar.ResourceSnapshot
		err := a.withMachineClient(ctx, machineID, func(ctx context.Context, cl *orcarpc.Client) error {
			return cl.Call(ctx, "diagnostics.memory", map[string]bool{"includeAgents": true}, &reply)
		})
		if err == nil {
			if reply.App == nil || reply.Host == nil || reply.Worktrees == nil {
				err = errors.New("This machine needs an update to report resources")
			} else {
				out.TotalMemoryKiB = reply.Host.TotalMemory / 1024
				for _, part := range [...]struct {
					title string
					value *metric
				}{
					{"Main", reply.App.Main}, {"Renderer", reply.App.Renderer}, {"Other", reply.App.Other},
				} {
					if part.value != nil {
						out.Processes = append(out.Processes, orcarpc.ResourceProcess{Title: part.title, RSSKiB: part.value.Memory / 1024, CPUPercent: part.value.CPU})
					}
				}
				if len(out.Processes) == 0 {
					out.DaemonRSSKiB = reply.App.Memory / 1024
				}
				out.Projects = make(map[string]sidebar.ResourceProject, len(reply.Worktrees))
				for _, wt := range reply.Worktrees {
					out.Projects[wt.WorktreeID] = sidebar.ResourceProject{ProjectID: wt.RepoID, ProjectName: wt.RepoName, WorktreeName: wt.WorktreeName}
					for _, session := range wt.Sessions {
						out.PTYs = append(out.PTYs, orcarpc.ResourcePTY{
							ID: session.SessionID, PID: session.PID, Title: session.Title, Agent: session.Agent,
							WorktreeID: wt.WorktreeID, RSSKiB: session.Memory / 1024, CPUPercent: session.CPU,
						})
					}
				}
			}
		}
		a.postUI(func() { done(out, err); a.InvalidateViews() })
	}()
}

func populateResourceProjects(out *sidebar.ResourceSnapshot, catalog sidebar.MachineCatalog) {
	names := make(map[string]string, len(catalog.Projects))
	for _, project := range catalog.Projects {
		names[project.ID] = project.Name
	}
	out.Projects = make(map[string]sidebar.ResourceProject, len(catalog.Spaces))
	for _, wt := range catalog.Spaces {
		out.Projects[wt.ID] = sidebar.ResourceProject{
			ProjectID: wt.RepoID, ProjectName: firstNonEmptyString(names[wt.RepoID], wt.RepoName), WorktreeName: wt.Name,
		}
	}
	for _, wt := range out.Worktrees {
		if _, ok := out.Projects[wt.ID]; !ok {
			out.Projects[wt.ID] = sidebar.ResourceProject{
				ProjectID: wt.RepoID, ProjectName: firstNonEmptyString(names[wt.RepoID], wt.RepoName), WorktreeName: wt.Label(),
			}
		}
	}
	// The layout and inventory can spell the same Windows checkout differently.
	for i := range out.PTYs {
		out.PTYs[i].WorktreeID = resourceCatalogWorktreeID(out.Projects, out.PTYs[i].WorktreeID)
	}
	for i := range out.Surfaces {
		out.Surfaces[i].WorktreeID = resourceCatalogWorktreeID(out.Projects, out.Surfaces[i].WorktreeID)
	}
}

func resourceCatalogWorktreeID(projects map[string]sidebar.ResourceProject, worktreeID string) string {
	if _, ok := projects[worktreeID]; worktreeID != "" && !ok {
		for id := range projects {
			if workspace.WorktreeIDsEqual(id, worktreeID) {
				return id
			}
		}
	}
	return worktreeID
}

func resourceSurfaces(layout *splittree.Layout) []sidebar.ResourceSurface {
	if layout == nil {
		return nil
	}
	layout.Lock()
	defer layout.Unlock()
	out := appendResourceSurfaces(nil, layout.Root, layout.ActiveWorkspaceID)
	for id, ws := range layout.Workspaces {
		if ws != nil && ws.Root != layout.Root && !workspace.WorktreeIDsEqual(id, layout.ActiveWorkspaceID) {
			out = appendResourceSurfaces(out, ws.Root, id)
		}
	}
	return out
}

func appendResourceSurfaces(out []sidebar.ResourceSurface, root *splittree.Node, wtID string) []sidebar.ResourceSurface {
	if root == nil || wtID == "" {
		return out
	}
	if root.IsSplit {
		out = appendResourceSurfaces(out, root.First, wtID)
		return appendResourceSurfaces(out, root.Second, wtID)
	}
	for _, tab := range root.Tabs {
		if (tab.Kind != splittree.TabBrowser && (tab.Kind != splittree.TabChat || tab.SessionID == "")) ||
			(tab.WorktreeID != "" && !workspace.WorktreeIDsEqual(tab.WorktreeID, wtID)) {
			continue
		}
		out = append(out, sidebar.ResourceSurface{
			WorktreeID: wtID, PaneID: root.PaneID, TabID: tab.ID, Title: tab.Title,
			Kind: string(tab.Kind), Provider: tab.Agent, SessionID: tab.SessionID,
		})
	}
	return out
}

type resourceTabTarget struct {
	kind      splittree.TabKind
	paneID    string
	tabID     string
	sessionID string
	term      *orcarpc.TerminalInfo
}

func (a *App) openResourceSurface(row sidebar.ResourceSurface) {
	kind := splittree.TabKind(row.Kind)
	if row.WorktreeID == "" || row.TabID == "" || (kind != splittree.TabBrowser && kind != splittree.TabChat) {
		return
	}
	target := resourceTabTarget{kind: kind, paneID: row.PaneID, tabID: row.TabID, sessionID: row.SessionID}
	a.onLocalResourceMachine(func(_ *orcarpc.Client, _ func() bool, switched bool) {
		if !a.focusResourceTab(row.WorktreeID, target, switched) {
			a.PostToast("This tab is no longer open")
		}
	})
}

func (a *App) openResourcePTY(row orcarpc.ResourcePTY) {
	if row.ID == "" || row.WorktreeID == "" || row.Incarnation == "" {
		return
	}
	a.onLocalResourceMachine(func(cl *orcarpc.Client, current func() bool, switched bool) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
			defer cancel()
			var term *orcarpc.TerminalInfo
			err := a.withHostOwnerClient(ctx, func(ctx context.Context, owner *orcarpc.Client) error {
				var err error
				term, err = owner.TerminalShow(ctx, row.ID)
				return err
			})
			a.postUI(func() {
				if !current() {
					return
				}
				if err != nil || !resourcePTYMatches(row, term) {
					a.PostToast("This terminal is no longer available")
					return
				}
				target := resourceTabTarget{kind: splittree.TabTerminal, term: term}
				if a.focusResourceTab(term.WorktreeID, target, switched) {
					return
				}
				// The layout might not yet be hydrated, especially just after
				// returning to this machine. Read it; never manufacture a tab.
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
					defer cancel()
					loaded := a.syncWorktreeSessionTabs(ctx, cl, term.WorktreeID)
					a.postUI(func() {
						if current() && (!loaded || !a.focusResourceTab(term.WorktreeID, target, switched)) {
							a.PostToast("This terminal is no longer open in a workspace")
						}
					})
				}()
			})
		}()
	})
}

func resourcePTYMatches(row orcarpc.ResourcePTY, term *orcarpc.TerminalInfo) bool {
	return term != nil && term.Handle == row.ID && term.IncarnationID == row.Incarnation &&
		term.WorktreeID != "" && workspace.WorktreeIDsEqual(term.WorktreeID, row.WorktreeID)
}

// The machine handoff installs the destination layout first. Do not ask it
// to activate a Space until the requested content has passed its own lookup.
func (a *App) onLocalResourceMachine(open func(cl *orcarpc.Client, current func() bool, switched bool)) {
	a.resourceOpenSeq++
	seq := a.resourceOpenSeq
	run := func(switched bool) {
		cl := a.Client()
		current := func() bool {
			return a.resourceOpenSeq == seq && a.currentActiveMachineID() == "" && a.Client() == cl
		}
		if current() {
			open(cl, current, switched)
		}
	}
	if a.currentActiveMachineID() == "" {
		a.cancelMachineSwitch()
		run(false)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{After: func() { run(true) }})
	}
}

func (a *App) focusResourceTab(wtID string, target resourceTabTarget, switchedMachine bool) bool {
	wt := a.worktreeInfo(wtID)
	if wt.Name == "" {
		for _, candidate := range a.Store.Snapshot().Worktrees {
			if workspace.WorktreeIDsEqual(candidate.ID, wtID) {
				wt = candidate
				break
			}
		}
	}
	if !a.activateWorktreeContent(wt, nil, &target, switchedMachine) {
		return false
	}
	if a.currentSection() != apprail.SectionWorkspaces {
		a.SetActiveSection(apprail.SectionWorkspaces)
	}
	return true
}

// findResourceTabLocked looks in the requested workspace only. A host's
// inactive split tab shows one leaf in the native tree; its other live leaves
// are selectable from the latest host publication without creating tabs.
func (a *App) findResourceTabLocked(wtID string, target resourceTabTarget) (*splittree.Node, int, splittree.Tab) {
	key := a.sessionTabsStoreKeyLocked(wtID)
	var root *splittree.Node
	if a.Layout.ActiveWorkspaceID == key {
		root = a.Layout.Root
	} else if ws := a.Layout.Workspaces[key]; ws != nil {
		root = ws.Root
	}
	pane, index := findResourcePane(root, wtID, target)
	if pane == nil && target.paneID != "" {
		// The native split may have moved this exact tab since the list loaded.
		target.paneID = ""
		pane, index = findResourcePane(root, wtID, target)
	}
	if pane != nil {
		tab := pane.Tabs[index]
		if tab.WorktreeID == "" {
			tab.WorktreeID = wtID
		}
		return pane, index, tab
	}
	if target.term != nil {
		a.mu.RLock()
		cached := a.hostTabSnapshots[key]
		a.mu.RUnlock()
		if cached.snap != nil {
			for _, row := range cached.snap.Tabs {
				if row.Type != "terminal" || row.SavedOnly || row.Status == "pending-handle" ||
					(row.IncarnationID != "" && row.IncarnationID != target.term.IncarnationID) ||
					!resourceLeafMatches(row.LeafID, target.term.LeafID) {
					continue
				}
				if row.Terminal == target.term.Handle || (row.Terminal == "" && row.PtyID == target.term.Handle) {
					return nil, 0, splittree.Tab{
						Kind: splittree.TabTerminal, WorktreeID: wtID, TerminalHandle: target.term.Handle,
						RemoteTabID: row.ID, LeafID: row.LeafID,
					}
				}
			}
		}
	}
	return nil, 0, splittree.Tab{}
}

func findResourcePane(root *splittree.Node, wtID string, target resourceTabTarget) (*splittree.Node, int) {
	if root == nil {
		return nil, 0
	}
	if root.IsSplit {
		if pane, index := findResourcePane(root.First, wtID, target); pane != nil {
			return pane, index
		}
		return findResourcePane(root.Second, wtID, target)
	}
	if target.paneID != "" && root.PaneID != target.paneID {
		return nil, 0
	}
	for i, tab := range root.Tabs {
		if tab.Kind != target.kind || (tab.WorktreeID != "" && !workspace.WorktreeIDsEqual(tab.WorktreeID, wtID)) {
			continue
		}
		if target.term != nil {
			if tab.TerminalHandle == target.term.Handle && resourceLeafMatches(tab.LeafID, target.term.LeafID) {
				return root, i
			}
		} else if tab.ID == target.tabID && tab.SessionID == target.sessionID {
			return root, i
		}
	}
	return nil, 0
}

func resourceLeafMatches(tabLeaf, liveLeaf string) bool {
	return tabLeaf == "" || liveLeaf == "" || tabLeaf == liveLeaf
}

func (a *App) runResourceAction(action, id string, ptys orcarpc.EndResourcePTYs, done func(error)) {
	go func() {
		var err error
		if action == "restart" {
			mode := orcad.BindModeAuto
			if a.Supervisor != nil {
				if info := a.Supervisor.Info(); info != nil && info.BindMode != "" {
					mode = info.BindMode
				}
			}
			err = a.restartLocalRuntime(mode)
		} else {
			wait := machineActionTimeout
			if action == "remove" {
				wait = worktreeRemoveWait
			}
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			err = a.withHostOwner(ctx, func(cl *orcarpc.LocalClient) error {
				switch action {
				case "remove":
					return cl.Call(ctx, "gorca.resources.removeWorktree", map[string]string{"id": id}, nil)
				case "all", "end", "orphans":
					return cl.Call(ctx, "gorca.resources.end", ptys, nil)
				default:
					return errors.New("Unknown resource action")
				}
			})
			cancel()
			if action == "remove" {
				a.requestMachineCatalogRefresh()
				if a.isActiveMachine("") {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					a.RefreshInitialData(ctx)
					cancel()
				}
			}
		}
		a.postUI(func() { done(err); a.InvalidateViews() })
	}()
}
