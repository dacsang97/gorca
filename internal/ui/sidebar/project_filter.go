package sidebar

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
)

// scopeOnline is the machine-scope key that stands for every machine that is
// reachable right now, so the scope follows machines as they come and go.
const scopeOnline = "online"

// projectFilter narrows the Projects list by text and by space status. Its
// zero value lets every row through.
type projectFilter struct {
	scope                                                Scope
	hideSleeping, includeMain, hideDefault, hideDetached bool
	terms                                                []string
	needsAttention                                       bool
	agentsRunning                                        bool
}

func newProjectFilter(query string, needsAttention, agentsRunning bool) projectFilter {
	return projectFilter{
		terms:          strings.Fields(strings.ToLower(query)),
		needsAttention: needsAttention,
		agentsRunning:  agentsRunning,
	}
}

func (f projectFilter) active() bool {
	return len(f.terms) > 0 || f.statusActive() || len(f.scope.Projects) > 0 || f.scope.HideAutomation || f.scope.HideCLI || f.scope.HideOther || f.hideSleeping || f.hideDefault || f.hideDetached
}

func (f projectFilter) statusActive() bool {
	return f.needsAttention || f.agentsRunning
}

// textMatch reports whether every term occurs in at least one field.
func (f projectFilter) textMatch(fields ...string) bool {
	if len(f.terms) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join(fields, "\x00"))
	for _, term := range f.terms {
		if !strings.Contains(hay, term) {
			return false
		}
	}
	return true
}

// statusMatch reports whether a space passes the status toggles; with both
// toggles on, a space passing either one is kept.
func (f projectFilter) statusMatch(wt state.Worktree) bool {
	if !f.statusActive() {
		return true
	}
	attention := wt.RolledUrgency == state.UrgencyBlocked || wt.RolledUnread
	running := wt.RolledUrgency == state.UrgencyWorking
	return (f.needsAttention && attention) || (f.agentsRunning && running)
}

func projectFields(p state.Project) []string {
	fields := []string{p.Name, p.HostLabel}
	if p.Path != "" {
		fields = append(fields, filepath.Base(p.Path))
	}
	return fields
}

func spaceFields(wt state.Worktree) []string {
	fields := []string{wt.Name, wt.Branch, wt.Comment, wt.Path, workspaceStatusLabel(wt.WorkspaceStatus)}
	if wt.Path != "" {
		fields = append(fields, filepath.Base(wt.Path))
	}
	return fields
}

// filterSpaces keeps the spaces of one project that pass f. A project whose
// own fields match the text keeps all its spaces that pass the status
// toggles; otherwise a space must match the text together with its project.
// shown reports whether the project belongs in the filtered list at all.
func (f projectFilter) filterSpaces(proj state.Project, spaces []state.Worktree) (kept []state.Worktree, shown bool) {
	if !f.active() {
		return spaces, true
	}
	var pf []string
	if len(f.terms) > 0 {
		pf = projectFields(proj)
	}
	projectMatches := f.textMatch(pf...)
	for _, wt := range spaces {
		main := wt.IsMain && proj.Kind != "folder" && (wt.Branch != "" || wt.Detached)
		if f.scope.hides(wt) || shouldHideAutomationSpace(wt, f.scope.HideAutomation) ||
			f.hideSleeping && wt.Sleeping && !wt.Active && (!wt.IsMain || f.includeMain) ||
			f.hideDefault && main || f.hideDetached && wt.Detached || !f.statusMatch(wt) {
			continue
		}
		if projectMatches || f.textMatch(append(pf, spaceFields(wt)...)...) {
			kept = append(kept, wt)
		}
	}
	if len(kept) > 0 {
		return kept, true
	}
	// A project without spaces can only be found by its own name.
	return nil, len(spaces) == 0 && projectMatches && !f.statusActive()
}

func machineOnline(m MachineCatalog) bool {
	return m.Status == "" || m.Status == "Connected"
}

// inScope reports whether machine m is part of the scope keys; an empty scope
// holds every machine.
func inScope(scope []string, m MachineCatalog) bool {
	if len(scope) == 0 {
		return true
	}
	if slices.Contains(scope, scopeOnline) && machineOnline(m) {
		return true
	}
	return slices.Contains(scope, m.key())
}

// scopedMachines returns the machines in scope. A scope that names none of
// the known machines (all of them removed since it was saved) shows them all.
func scopedMachines(scope []string, machines []MachineCatalog) []MachineCatalog {
	if len(scope) == 0 {
		return machines
	}
	var out []MachineCatalog
	for _, m := range machines {
		if inScope(scope, m) {
			out = append(out, m)
		}
	}
	if len(out) == 0 && !slices.Contains(scope, scopeOnline) {
		return machines
	}
	return out
}

// toggleScope adds machine m to the scope or removes it. An "online" scope is
// first spelled out as the machines it holds now. Removing the last machine
// leaves an empty scope, which means all machines.
func toggleScope(scope []string, machines []MachineCatalog, m MachineCatalog) []string {
	var keys []string
	for _, other := range machines {
		if len(scope) > 0 && inScope(scope, other) {
			keys = append(keys, other.key())
		}
	}
	if i := slices.Index(keys, m.key()); i >= 0 {
		return slices.Delete(keys, i, i+1)
	}
	return append(keys, m.key())
}

// scopeLabel names the scope for the filter pill; "" means all machines.
func scopeLabel(scope []string, machines []MachineCatalog) string {
	if len(scope) == 0 {
		return ""
	}
	if len(scope) == 1 && scope[0] == scopeOnline {
		return "Online"
	}
	var names []string
	for _, m := range machines {
		if inScope(scope, m) {
			names = append(names, m.Name)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strconv.Itoa(len(names)) + " machines"
}
