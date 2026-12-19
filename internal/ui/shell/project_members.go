package shell

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Every picker belongs to its originating runtime. A slow scan, native
// folder chooser or save must never update a later picker on another host.
type projectMembersDialog struct {
	open      bool
	busy      bool
	loading   bool
	mode      string
	query     string
	name      string
	path      string
	url       string
	errText   string
	initGit   bool
	parent    state.Project
	repos     []orcarpc.RepoInfo
	members   []state.Project
	selected  map[string]bool
	detached  map[string]bool
	canBrowse bool
	client    *orcarpc.Client
	scanID    int
}

func (a *App) newProjectMembersDialog(client *orcarpc.Client, project state.Project, mode string) *projectMembersDialog {
	return &projectMembersDialog{
		open:      true,
		mode:      mode,
		parent:    project,
		selected:  make(map[string]bool),
		detached:  make(map[string]bool),
		canBrowse: client.Local != nil && a.BrowseFolder != nil,
		client:    client,
	}
}

func projectMembers(projects []state.Project, parentID string) []state.Project {
	var members []state.Project
	for _, repo := range projects {
		if repo.ProjectGroupID == parentID && repo.ID != parentID {
			members = append(members, repo)
		}
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].ProjectGroupOrder < members[j].ProjectGroupOrder })
	return members
}

func (a *App) projectAction(machineID string, project state.Project, action string) {
	if !a.isActiveMachine(machineID) {
		if a.OnActivateMachine != nil {
			a.OnActivateMachine(MachineActivation{MachineID: machineID, After: func() {
				if a.isActiveMachine(machineID) {
					a.openProjectMembers(project, action)
				}
			}})
		}
		return
	}
	a.cancelMachineSwitch()
	a.openProjectMembers(project, action)
}

func (a *App) openProjectMembers(project state.Project, mode string) {
	cl := a.Client()
	if cl == nil || project.ID == "" {
		return
	}
	d := a.newProjectMembersDialog(cl, project, mode)
	d.members = projectMembers(a.Store.Snapshot().Projects, project.ID)
	a.projectDialog = d
	switch mode {
	case "rename":
		d.name = project.Name
	case "add", "initial", "scan", "manage":
		a.scanProjectMembers(d)
	}
	a.InvalidateViews()
}

func (a *App) renderProjectMembers(c *ui.Context, p theme.Palette) {
	d := a.projectDialog
	if d == nil {
		return
	}
	if !a.currentProjectDialog(d) {
		a.projectDialog = nil
		return
	}
	d.render(c, p, func() { a.saveProjectMembers(d) }, func() { a.browseProjectMember(d) }, func() { a.scanProjectMembers(d) })
}

func (a *App) currentProjectDialog(d *projectMembersDialog) bool {
	return a.projectDialog == d && d.open && a.Client() == d.client
}

func (a *App) browseProjectMember(d *projectMembersDialog) {
	if !d.canBrowse || d.busy {
		return
	}
	browse := a.BrowseFolder
	go func() {
		path, err := browse()
		a.postUI(func() {
			if !a.currentProjectDialog(d) || d.busy {
				return
			}
			if err != nil {
				d.errText = err.Error()
			} else if path != "" {
				d.path = path
				d.errText = ""
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) scanProjectMembers(d *projectMembersDialog) {
	d.scanID++
	serial := d.scanID
	d.loading, d.errText = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		repos, err := d.client.ScanNested(ctx, d.parent.Path)
		a.postUI(func() {
			if !a.currentProjectDialog(d) || d.scanID != serial {
				return
			}
			d.loading = false
			if err != nil {
				d.errText = err.Error()
			} else {
				d.repos = repos
				a.acknowledgeRepositories(d.parent.ID, repos)
				if d.mode == "initial" && len(repos) == 0 {
					d.open = false
				}
			}
			a.InvalidateViews()
		})
	}()
}

func (d *projectMembersDialog) changes() (orcarpc.NestedImportParams, error) {
	params := orcarpc.NestedImportParams{ParentID: d.parent.ID}
	switch d.mode {
	case "detach":
		if d.parent.ProjectGroupID == "" {
			return params, errors.New("Workspace is no longer part of a project")
		}
		params.ParentID = d.parent.ProjectGroupID
		params.DetachIDs = []string{d.parent.ID}
	case "clone", "create":
		params.CreateName = strings.TrimSpace(d.name)
		if params.CreateName == "" || strings.ContainsAny(params.CreateName, "/\\") || params.CreateName == "." || params.CreateName == ".." {
			return params, errors.New("Enter a single folder name inside this project")
		}
		if d.mode == "clone" {
			params.CloneURL = strings.TrimSpace(d.url)
			if params.CloneURL == "" {
				return params, errors.New("Enter a repository URL")
			}
		} else {
			params.InitGit = d.initGit
		}
	case "initial", "add", "scan", "manage":
		for _, repo := range d.repos {
			if repo.ProjectGroupID == "" && d.selected[repo.Path] {
				params.Paths = append(params.Paths, repo.Path)
			}
		}
		if path := strings.TrimSpace(d.path); path != "" && !slices.ContainsFunc(params.Paths, func(other string) bool { return workspace.PathsEqual(other, path) }) {
			params.Paths = append(params.Paths, path)
		}
		if d.mode == "manage" {
			for _, member := range d.members {
				if d.detached[member.ID] {
					params.DetachIDs = append(params.DetachIDs, member.ID)
				} else {
					params.Order = append(params.Order, member.ID)
				}
			}
		}
		if len(params.Paths) == 0 && (d.mode == "add" || d.mode == "scan") {
			return params, errors.New("Choose a repository or enter a folder path")
		}
	default:
		return params, errors.New("Unknown project action")
	}
	return params, nil
}

func (a *App) addExplorerWorkspace(parent state.Project, path string) {
	cl := a.Client()
	if parent.ID == "" || path == "" || cl == nil {
		return
	}
	d := a.newProjectMembersDialog(cl, parent, "add")
	d.path = path
	a.projectDialog = d
	a.saveProjectMembers(d)
}

func (a *App) saveProjectMembers(d *projectMembersDialog) {
	if !a.currentProjectDialog(d) || d.busy {
		return
	}
	name := strings.TrimSpace(d.name)
	var params orcarpc.NestedImportParams
	if d.mode == "rename" {
		if name == "" {
			d.errText = "Enter a project name"
			return
		}
	} else {
		changes, err := d.changes()
		if err != nil {
			d.errText = err.Error()
			return
		}
		params = changes
		if len(params.Paths)+len(params.DetachIDs)+len(params.Order) == 0 && params.CreateName == "" {
			d.open = false
			return
		}
	}
	d.busy, d.loading, d.errText = true, false, ""
	d.scanID++
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		var err error
		if d.mode == "rename" {
			err = d.client.RenameProject(ctx, d.parent.ID, name)
		} else {
			_, err = d.client.ImportNested(ctx, params)
		}
		a.postUI(func() {
			current := a.currentProjectDialog(d)
			if current {
				d.busy = false
				if err != nil {
					d.errText = err.Error()
				} else {
					d.open = false
				}
			} else if err != nil {
				a.PostToast("Workspace update failed: " + err.Error())
			}
			if a.Client() == d.client {
				if current && err == nil && (len(params.Paths) > 0 || params.CreateName != "") {
					a.Sidebar.RevealWorkspacePath(a.currentActiveMachineID(), a.Store.Snapshot().Projects, d.parent.ID)
				}
				a.requestActiveCatalogRefresh()
			} else {
				a.requestMachineCatalogRefresh()
			}
			a.InvalidateViews()
		})
	}()
}
