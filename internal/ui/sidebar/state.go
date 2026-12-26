package sidebar

import (
	"slices"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// State is what the sidebar keeps between mounts. Make it with NewState. It is
// used on the UI thread only.
type State struct {
	Preferences
	// Rev is touched after a change of the plain fields below, of the
	// Preferences, or of what the callbacks report.
	Rev rx.Rev `json:"-"`

	Activity      bool
	activityQuery string
	// threadFolds are the status sections of Threads toggled from their default.
	threadFolds map[threadGroup]bool

	optionsOpen, statusOpen   *ui.Signal[bool]
	threadDisplayOpen         *ui.Signal[bool]
	threadPickerOpen          *ui.Signal[bool]
	threadPickerQuery         *ui.Signal[string]
	newWorkspaceMenu          *ui.Signal[bool]
	optionsPage, projectQuery *ui.Signal[string]
	// filterCursor is the row the filter field's arrows are on.
	filterCursor *ui.Signal[int]
	// focusWanted counts the requests to focus the filter field, and
	// focusGiven the ones a field has answered: a request outlives a field
	// that goes before it is shown.
	focusWanted *ui.Signal[int]
	focusGiven  int

	CollapsedParents  map[string]bool
	collapsedProjects map[string]bool
	removeTarget      removeTarget // item a Remove menu action waits to confirm
	removeOpen        *ui.Signal[bool]
	renameTarget      renameTarget // Space a Rename menu action is renaming
	renameName        *ui.Signal[string]
	renameOpen        *ui.Signal[bool]
	machineRename     *uikit.MachineRename // machine a Rename Machine action is renaming
	collapsedStatuses map[state.Urgency]bool
	pinnedAgents      map[string]bool

	// MachineScope holds the keys of the machines the sidebar shows. Empty
	// shows every machine; scopeOnline stands for every reachable one.
	MachineScope []string
	// FilterQuery narrows Projects by project, space, branch and path names.
	FilterQuery string

	// HideAutomationWorkspaces hides spaces created by `new_per_run` automations unless active or needing attention.
	HideAutomationWorkspaces bool
	// HideBotWorkspaces lists a bot's created/owned workspaces only under the bot, not in their project (default true, matching Orca).
	HideBotWorkspaces bool

	scopeOwner any
	scopeOpen  *ui.Signal[bool]
	resources  resourceManager

	newSpaceOpen    *ui.Signal[bool]
	newSpaceProject state.Project
	newSpaceName    *ui.Signal[string]
	newSpaceBase    *ui.Signal[string]
	newSpaceMode    *ui.Signal[int]
	createPending   bool
	createError     string
	draftID         uint64
	branchMenu      *ui.Signal[bool]
	baseBranches    []string

	paths pathIndex

	cachedRowsVer        uint64
	cachedRowsHostFilter string
	cachedRows           []projectRow
}

func NewState() *State {
	return &State{
		Preferences:       Preferences{AgentSortMode: "priority", ShowIdleAgents: true},
		HideBotWorkspaces: true,
		CollapsedParents:  make(map[string]bool),
		optionsOpen:       ui.NewSignal(false),
		statusOpen:        ui.NewSignal(false),
		threadDisplayOpen: ui.NewSignal(false),
		threadPickerOpen:  ui.NewSignal(false),
		threadPickerQuery: ui.NewSignal(""),
		newWorkspaceMenu:  ui.NewSignal(false),
		optionsPage:       ui.NewSignal(""),
		projectQuery:      ui.NewSignal(""),
		filterCursor:      ui.NewSignal(0),
		focusWanted:       ui.NewSignal(0),
		removeOpen:        ui.NewSignal(false),
		renameName:        ui.NewSignal(""),
		renameOpen:        ui.NewSignal(false),
		machineRename:     uikit.NewMachineRename(),
		scopeOpen:         ui.NewSignal(false),
		resources:         newResourceManager(),
		newSpaceOpen:      ui.NewSignal(false),
		newSpaceName:      ui.NewSignal(""),
		newSpaceBase:      ui.NewSignal(""),
		newSpaceMode:      ui.NewSignal(0),
		branchMenu:        ui.NewSignal(false),
	}
}

// OpenNewSpace opens a fresh form, defaulting to the shared project directory.
func (s *State) OpenNewSpace(project state.Project) {
	s.draftID++
	s.newSpaceProject = project
	s.newSpaceName.Set("")
	s.newSpaceBase.Set("")
	s.newSpaceMode.Set(0)
	s.createPending = false
	s.createError = ""
	s.baseBranches = nil
	s.branchMenu.Set(false)
	s.Rev.Touch()
	s.newSpaceOpen.Set(true)
}

// CloseNewSpace drops the form, also when switching projects or execution
// hosts: what it was creating no longer answers to it. The form keeps what it
// shows while it fades out, and OpenNewSpace starts the next one afresh.
func (s *State) CloseNewSpace() {
	s.draftID++
	s.branchMenu.Set(false)
	s.newSpaceOpen.Set(false)
}

// SetBaseBranches ignores results for a project whose form has closed.
func (s *State) SetBaseBranches(repoID string, branches []string) {
	if s.newSpaceOpen.Peek() && s.newSpaceProject.ID == repoID {
		s.baseBranches = branches
		s.Rev.Touch()
	}
}

// FocusFilter reveals and focuses search in the current view.
func (s *State) FocusFilter() {
	if s.Activity {
		s.HideSearch = false
		s.Rev.Touch()
	}
	s.focusWanted.Set(s.focusWanted.Peek() + 1)
}

func (s *State) SetActivity(on bool) {
	s.Activity = on
	s.newWorkspaceMenu.Set(false)
	s.statusOpen.Set(false)
	s.optionsOpen.Set(false)
	s.threadDisplayOpen.Set(false)
	s.threadPickerOpen.Set(false)
	s.scopeOpen.Set(false)
	s.filterCursor.Set(0)
	s.Rev.Touch()
}

func (s *State) query() *string {
	if s.Activity {
		return &s.activityQuery
	}
	return &s.FilterQuery
}

func (s *State) scope() *[]string {
	if s.Activity {
		return &s.ActivityMachines
	}
	return &s.MachineScope
}

// FilterActive reports whether the text, status or machine scope narrows the
// sidebar.
func (s *State) FilterActive() bool {
	return *s.query() != "" || s.filterCount() > 0
}

// ClearFilter resets the current view without changing the other view.
func (s *State) ClearFilter() {
	s.filterCursor.Set(0)
	defer s.Rev.Touch()
	if s.Activity {
		s.activityQuery = ""
		s.ActivityMachines = nil
		s.ActivityScope = Scope{}
		s.UnreadOnly = false
		s.ShowIdleAgents = true
		s.Status = ""
		return
	}
	s.ProjectScope = Scope{}
	s.HideAutomationWorkspaces = false
	s.HideBotWorkspaces = true
	s.HideSleeping, s.IncludeSleepingMain, s.HideDefault, s.HideDetached = false, false, false, false
	s.FilterQuery = ""
	s.FilterAttention, s.FilterRunning = false, false
	s.MachineScope = nil
}

// SyncMachineScope loads a saved scope whenever owner, the layout that keeps
// it, changes; within one owner the sidebar's own changes stand.
func (s *State) SyncMachineScope(owner any, scope []string) {
	if owner == s.scopeOwner {
		return
	}
	s.scopeOwner = owner
	s.MachineScope = slices.Clone(scope)
	s.Rev.Touch()
}

func (s *State) filter() projectFilter {
	f := newProjectFilter(s.FilterQuery, s.FilterAttention, s.FilterRunning)
	f.scope = s.ProjectScope
	f.hideSleeping = s.HideSleeping
	f.includeMain = s.IncludeSleepingMain
	f.hideDefault = s.HideDefault
	f.hideDetached = s.HideDetached
	f.scope.HideAutomation = s.HideAutomationWorkspaces
	return f
}

func (s *State) toggleProjectSection(key string) {
	if s.collapsedProjects == nil {
		s.collapsedProjects = make(map[string]bool)
	}
	if s.collapsedProjects[key] {
		delete(s.collapsedProjects, key)
	} else {
		s.collapsedProjects[key] = true
	}
	s.Rev.Touch()
}

func (s *State) RevealCreatedWorkspace(machineID, repoID string) {
	m := MachineCatalog{ID: machineID}
	delete(s.collapsedProjects, m.key())
	delete(s.collapsedProjects, m.key()+"/project:"+repoID)
	delete(s.collapsedProjects, m.key()+"/group:"+s.WorkspaceGroup+"/")
	s.FilterQuery = ""
	s.Rev.Touch()
}

// RevealWorkspacePath expands a project and each grouped-project ancestor so
// the sidebar can show a workspace reached from another part of the shell.
func (s *State) RevealWorkspacePath(machineID string, projects []state.Project, repoID string) {
	machineKey := (MachineCatalog{ID: machineID}).key()
	delete(s.collapsedProjects, machineKey)
	byID := make(map[string]state.Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	seen := make(map[string]bool)
	for id := repoID; id != "" && !seen[id]; {
		seen[id] = true
		delete(s.collapsedProjects, machineKey+"/project:"+id)
		project, ok := byID[id]
		if !ok {
			break
		}
		id = project.ProjectGroupID
	}
	s.FilterQuery = ""
	s.Rev.Touch()
}
