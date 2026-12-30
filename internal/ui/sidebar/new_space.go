package sidebar

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// NewSpace is what the workspace form asks for.
type NewSpace struct {
	MachineID, RepoID string
	Name, BaseBranch  string
	GitWorktree       bool
	Agent             SpaceAgent // to start in it; none without an ID
}

// SpaceAgent is an agent that can start in a new workspace.
type SpaceAgent struct{ ID, Name string }

// newSpaceForm is the workspace form: a project, the machine it is on, and what to make there.
type newSpaceForm struct {
	open       *ui.Signal[bool]
	choice     *ui.Signal[string] // the project, by placeKey
	name, base *ui.Signal[string]
	mode       *ui.Signal[int]
	agent      *ui.Signal[string]
	branchMenu *ui.Signal[bool]

	// Of the fields below, State.Rev tells the changes.
	machineID string
	project   state.Project
	branches  []string
	agents    []SpaceAgent
	pending   bool
	failure   string
	draft     uint64
}

func newNewSpaceForm() newSpaceForm {
	return newSpaceForm{
		open: ui.NewSignal(false), choice: ui.NewSignal(""), name: ui.NewSignal(""), base: ui.NewSignal(""),
		mode: ui.NewSignal(0), agent: ui.NewSignal(""), branchMenu: ui.NewSignal(false),
	}
}

// OpenNewSpace opens a fresh form, defaulting to the shared project directory.
func (s *State) OpenNewSpace(machineID string, project state.Project) {
	f := &s.newSpace
	f.draft++
	f.name.Set("")
	f.mode.Set(0)
	f.pending = false
	s.setNewSpaceTarget(machineID, project)
	f.open.Set(true)
}

// setNewSpaceTarget moves the form to a project of a machine. What only the last one had is dropped.
func (s *State) setNewSpaceTarget(machineID string, project state.Project) {
	f := &s.newSpace
	f.machineID, f.project = machineID, project
	f.choice.Set(placeKey(machineID, project.ID))
	f.base.Set("")
	f.agent.Set("")
	f.branchMenu.Set(false)
	f.branches, f.agents, f.failure = nil, nil, ""
	s.Rev.Touch()
}

// CloseNewSpace drops the form, also when switching projects or execution
// hosts: what it was creating no longer answers to it. The form keeps what it
// shows while it fades out, and OpenNewSpace starts the next one afresh.
func (s *State) CloseNewSpace() {
	s.newSpace.draft++
	s.newSpace.branchMenu.Set(false)
	s.newSpace.open.Set(false)
}

func (s *State) newSpaceIs(machineID, repoID string) bool {
	f := &s.newSpace
	return f.open.Peek() && f.machineID == machineID && f.project.ID == repoID
}

// SetBaseBranches ignores results for a project the form no longer shows.
func (s *State) SetBaseBranches(machineID, repoID string, branches []string) {
	if s.newSpaceIs(machineID, repoID) {
		s.newSpace.branches = branches
		s.Rev.Touch()
	}
}

// SetSpaceAgents ignores results for a project the form no longer shows.
func (s *State) SetSpaceAgents(machineID, repoID string, agents []SpaceAgent) {
	if s.newSpaceIs(machineID, repoID) {
		s.newSpace.agents = agents
		s.Rev.Touch()
	}
}

func placeKey(machineID, projectID string) string {
	return MachineCatalog{ID: machineID}.key() + "/project:" + projectID
}

// projectPlace is a project on one machine.
type projectPlace struct {
	machineID string
	ready     bool // the machine is connected
	project   state.Project
}

// placedProject is a project with every machine that has it. Machines share no identity for a
// project, so its name is what tells that it is the same one.
type placedProject struct {
	label  string
	places []projectPlace
}

// on finds the project on a machine.
func (p placedProject) on(machineID string) (projectPlace, bool) {
	for _, at := range p.places {
		if at.machineID == machineID {
			return at, true
		}
	}
	return projectPlace{}, false
}

// best is the place on machineID, or else on a connected machine.
func (p placedProject) best(machineID string) projectPlace {
	if at, ok := p.on(machineID); ok {
		return at
	}
	for _, at := range p.places {
		if at.ready {
			return at
		}
	}
	return p.places[0]
}

func (p placedProject) has(machineID, projectID string) bool {
	at, ok := p.on(machineID)
	return ok && at.project.ID == projectID
}

// placeProjects merges the machines' projects. The second project of one name on a machine is
// another project, told apart by its path.
func placeProjects(machines []MachineCatalog) []placedProject {
	var out []placedProject
	known := map[string]int{}
	for _, m := range machines {
		count := map[string]int{}
		for _, project := range m.Projects {
			label := ProjectLabel(project)
			name := strings.ToLower(label)
			count[name]++
			key := name + "\x00" + strconv.Itoa(count[name])
			at, ok := known[key]
			if !ok {
				if count[name] > 1 {
					label += " · " + project.Path
				}
				at = len(out)
				known[key] = at
				out = append(out, placedProject{label: label})
			}
			out[at].places = append(out[at].places, projectPlace{m.ID, m.Status == "" || m.Status == "Connected", project})
		}
	}
	return out
}

// newSpaceProject finds the form's project among those of the machines. One just added may not
// be listed yet.
func (v *view) newSpaceProject() placedProject {
	f := &v.s.newSpace
	v.s.Rev.Track()
	all := placeProjects(v.machines())
	for _, p := range all {
		if p.has(f.machineID, f.project.ID) {
			return p
		}
	}
	found := placedProject{label: ProjectLabel(f.project)}
	for _, p := range all {
		if strings.EqualFold(p.label, found.label) {
			found.places = p.places
			break
		}
	}
	return found
}

// startNewSpace opens the form on the project in use, or else the first one.
func (v *view) startNewSpace() {
	machines := v.now().machines
	for _, m := range machines {
		for _, space := range m.Spaces {
			if project, ok := v.project(m.ID, space.RepoID); ok && m.Active && space.Active {
				v.openNewSpace(m.ID, project)
				return
			}
		}
	}
	if all := placeProjects(machines); len(all) > 0 {
		at := all[0].best("")
		v.openNewSpace(at.machineID, at.project)
		return
	}
	run(v.cb.OnBrowseProject)
}

func (v *view) targetNewSpace(machineID string, project state.Project) {
	v.s.setNewSpaceTarget(machineID, project)
	if v.cb.OnNewSpaceTarget != nil {
		v.cb.OnNewSpaceTarget(machineID, project)
	}
}

// placed moves the form to a project that was added for it, unless it closed meanwhile.
func (v *view) placed() func(machineID string, project state.Project) {
	f := &v.s.newSpace
	draft := f.draft
	return func(machineID string, project state.Project) {
		if f.draft == draft && f.open.Peek() && !f.pending {
			v.targetNewSpace(machineID, project)
		}
	}
}

func (v *view) submitNewSpace() {
	st, f := v.s, &v.s.newSpace
	name := strings.TrimSpace(f.name.Peek())
	if name == "" || !f.open.Peek() || f.pending || v.cb.OnCreateSpace == nil || !ui.Untrack(v.newSpaceHostReady) {
		return
	}
	ask := NewSpace{MachineID: f.machineID, RepoID: f.project.ID, Name: name, GitWorktree: f.project.Kind == "git" && f.mode.Peek() == 1}
	if ask.GitWorktree {
		ask.BaseBranch = strings.TrimSpace(f.base.Peek())
	}
	for _, agent := range f.agents {
		if agent.ID == f.agent.Peek() {
			ask.Agent = agent
		}
	}
	draft := f.draft
	f.pending, f.failure = true, ""
	st.Rev.Touch()
	v.cb.OnCreateSpace(ask, func(err error) bool {
		if f.draft != draft || !f.pending {
			return false
		}
		if err != nil {
			f.pending, f.failure = false, err.Error()
			st.Rev.Touch()
		} else {
			st.CloseNewSpace()
		}
		return true
	})
}

// newSpaceHost is the machine the form is on, as the shell knows it.
func (v *view) newSpaceHost() (hostpicker.Host, bool) {
	v.s.Rev.Track()
	return hostpicker.Find(get(v.cb.Hosts), v.s.newSpace.machineID)
}

func (v *view) newSpaceHostReady() bool {
	h, known := v.newSpaceHost()
	return !known || h.Ready
}

func (v *view) renderNewSpaceDialog() {
	st, p, f := v.s, v.p, &v.s.newSpace
	pending := track(v, func() bool { return f.pending })
	gitProject := track(v, func() bool { return f.project.Kind == "git" })
	isGit := func() bool { return gitProject() && f.mode.Get() == 1 }
	uikit.Modal(f.open, p, uikit.ModalProps{
		Title: "New workspace", Width: 480,
		OkTextFunc: func() string {
			if pending() {
				return "Creating…"
			}
			return "Create workspace"
		},
		OkDisabled: func() bool { return strings.TrimSpace(f.name.Get()) == "" || pending() || !v.newSpaceHostReady() },
		OnOk:       v.submitNewSpace, OnClose: st.CloseNewSpace,
	}, func() {
		// The branches and agents of a machine can only be read once it is connected.
		ui.Watch(v.newSpaceHostReady, func(ready, was bool) {
			if ready && !was && v.cb.OnNewSpaceTarget != nil {
				v.cb.OnNewSpaceTarget(f.machineID, f.project)
			}
		})
		ui.Show(pending, func() {
			ui.Text(func() string { return "Creating " + strings.TrimSpace(f.name.Get()) + "…" }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
		}, func() {
			failure := track(v, func() string { return f.failure })
			ui.Show(func() bool { return failure() != "" }, func() {
				ui.Text(failure).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger), style.Pretty(true))
			})
			v.newSpaceProjectField()
			if v.cb.Hosts != nil {
				v.newSpaceHostField()
			}
			v.newSpaceNameField(isGit)
			ui.Show(gitProject, func() {
				uikit.Segmented(f.mode, []string{"Shared folder", "Git worktree"}, p, uikit.SegmentedProps{Block: true})
			})
			ui.Show(isGit, v.newSpaceBaseField)
			ui.Show(track(v, func() bool { return len(f.agents) > 0 }), v.newSpaceAgentField)
		})
	})
}

func (v *view) newSpaceProjectField() {
	p, f := v.p, &v.s.newSpace
	options := func() []uikit.Option[string] {
		v.s.Rev.Track()
		current := f.choice.Get()
		listed := false
		var out []uikit.Option[string]
		for _, project := range placeProjects(v.machines()) {
			at := project.best(f.machineID)
			key := placeKey(at.machineID, at.project.ID)
			listed = listed || key == current
			out = append(out, uikit.Option[string]{Value: key, Label: project.label})
		}
		if !listed {
			out = append(out, uikit.Option[string]{Value: current, Label: ProjectLabel(f.project)})
		}
		return out
	}
	uikit.Field("Project", "", nil, p, func() {
		ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Column().Style(grow).Children(func() {
				uikit.Select(f.choice, options, p, uikit.SelectProps[string]{Label: "Project", Block: true, OnChange: func(key string) {
					for _, project := range placeProjects(v.now().machines) {
						if at := project.best(f.machineID); placeKey(at.machineID, at.project.ID) == key {
							v.targetNewSpace(at.machineID, at.project)
							return
						}
					}
				}})
			})
			if v.cb.OnAddProject != nil {
				uikit.ActionIcon(icons.FolderPlus, p, uikit.ActionIconProps{Title: "Add project", BoxSize: theme.ControlLG, GlyphSize: 15}).
					OnClick(func() { v.cb.OnAddProject(f.machineID, v.placed()) })
			}
		})
	})
}

func (v *view) newSpaceHostField() {
	st, p, cb, f := v.s, v.p, v.cb, &v.s.newSpace
	uikit.Field("Run on", "", nil, p, func() {
		hostpicker.Field(p, hostpicker.Props{
			Label: "Run on", Hosts: cb.Hosts, Selected: track(v, func() string { return f.machineID }), OnConnect: cb.OnConnectHost,
			Note: func(h hostpicker.Host) string {
				project := v.newSpaceProject()
				if _, ok := project.on(h.MachineID); ok || h.MachineID == f.machineID {
					return ""
				}
				return "Set project location"
			},
			OnPick: func(h hostpicker.Host) {
				project := ui.Untrack(v.newSpaceProject)
				if h.MachineID == f.machineID {
					return
				}
				if at, ok := project.on(h.MachineID); ok {
					v.targetNewSpace(at.machineID, at.project)
				} else if cb.OnSetProjectLocation != nil {
					cb.OnSetProjectLocation(h.MachineID, ProjectLabel(f.project), v.placed())
				}
			},
			OnManage: func(add bool) {
				st.CloseNewSpace()
				if cb.OnOpenMachines != nil {
					cb.OnOpenMachines(add)
				}
			},
		})
		ui.Text(func() string {
			if h, known := v.newSpaceHost(); known && !h.Ready {
				return h.Name + " is not connected. Connect it above to create a workspace there."
			}
			return f.project.Path
		}).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Pretty(true))
	})
}

func (v *view) newSpaceNameField(isGit func() bool) {
	p, f := v.p, &v.s.newSpace
	// uikit.Field's hint is fixed, and the field must keep its focus as the
	// hint changes with the kind of workspace.
	uikit.Field("Name", "", nil, p, func() {
		uikit.Input(f.name, p, uikit.InputProps{Label: "Workspace name", Placeholder: "Workspace name", AutoFocus: true}).OnSubmit(v.submitNewSpace)
		ui.Text(track(v, func() string {
			switch {
			case isGit():
				return "Use a separate checkout. An existing local branch with this name will be reused."
			case f.project.Kind == "folder":
				return "This folder has no Git checkout. Workspaces share files and keep separate tabs and terminals."
			}
			return "Use the same files with separate tabs and terminals."
		})).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Pretty(true))
	})
}

func (v *view) newSpaceAgentField() {
	f := &v.s.newSpace
	uikit.Field("Agent (optional)", "", nil, v.p, func() {
		uikit.Select(f.agent, track(v, func() []uikit.Option[string] {
			out := []uikit.Option[string]{{Label: "None"}}
			for _, agent := range f.agents {
				out = append(out, uikit.Option[string]{Value: agent.ID, Label: agent.Name})
			}
			return out
		}), v.p, uikit.SelectProps[string]{Label: "Agent", Block: true})
	})
}

func (v *view) newSpaceBaseField() {
	p, f := v.p, &v.s.newSpace
	branches := track(v, func() []string { return append([]string(nil), f.branches...) })
	uikit.Field("Base branch (optional)", "Leave blank to start a new branch from the current checkout.", nil, p, func() {
		ui.Row().Style(fillWidth, style.Gap(4), style.Align(style.Center)).Children(func() {
			ui.Column().Style(grow).Children(func() {
				uikit.Input(f.base, p, uikit.InputProps{Label: "Base branch", Placeholder: "HEAD"}).OnSubmit(v.submitNewSpace)
			})
			ui.Show(func() bool { return len(branches()) > 0 }, func() {
				btn := uikit.ActionIcon(icons.ChevronDown, p, uikit.ActionIconProps{Title: "Choose base branch", BoxSize: 26, GlyphSize: 14})
				btn.OnClick(func() { f.branchMenu.Set(!f.branchMenu.Peek()) })
				ui.PopoverBase(btn, f.branchMenu, func(panel ui.Element) {
					uikit.StyleMenuPopup(panel, 240, p)
					ui.ScrollView().Style(fillWidth, style.MaxHeight(220)).Children(func() {
						ui.For(branches, func(b string) string { return b }, func(branch string) {
							scopeRow(branch, branch, icons.Branch, func() bool { return f.base.Get() == branch }, false, p).OnClick(func() {
								f.base.Set(branch)
								f.branchMenu.Set(false)
							})
						})
					})
				})
			})
		})
	})
}
