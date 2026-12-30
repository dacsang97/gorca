package sidebar

import (
	"cmp"
	"slices"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Inventory tabs can replace an agent row (and its Children) or list a worker
// separately. Resolve the live tree before filtering, never across machines.
func withThreadWorkers(rows []Thread, machines []MachineCatalog) []Thread {
	// Some thread sources carry their own tree instead of a live catalog.
	var fallback map[string][]*state.AgentItem
	for i := range rows {
		a := &rows[i].Agent
		if rows[i].Closed || len(a.Children) == 0 || slices.ContainsFunc(machines, func(m MachineCatalog) bool {
			return m.ID == a.MachineID && len(m.Agents) != 0
		}) {
			continue
		}
		if fallback == nil {
			fallback = make(map[string][]*state.AgentItem)
		}
		root := *a
		fallback[a.MachineID] = append(fallback[a.MachineID], &root)
	}
	for id, roots := range fallback {
		rows = appendThreadWorkers(rows, MachineCatalog{ID: id, Agents: roots})
	}
	for _, machine := range machines {
		if slices.ContainsFunc(machine.Agents, func(a *state.AgentItem) bool {
			return a != nil && (len(a.Children) != 0 || a.ParentID != "")
		}) {
			rows = appendThreadWorkers(rows, machine)
		}
	}
	return rows
}

func appendThreadWorkers(rows []Thread, machine MachineCatalog) []Thread {
	panes, terminals, sessions := make(map[string]int), make(map[string]int), make(map[string]int)
	for i := range rows {
		a := &rows[i].Agent
		if a.MachineID == machine.ID && !rows[i].Closed {
			panes[a.ID], terminals[a.TerminalHandle], sessions[a.SessionID] = i, i, i
		}
	}
	delete(panes, "")
	delete(terminals, "")
	delete(sessions, "")
	listed := func(a *state.AgentItem) int {
		i, ok := terminals[a.TerminalHandle]
		if !ok {
			i, ok = sessions[a.SessionID]
		}
		if !ok {
			i, ok = panes[a.ID]
		}
		if !ok || a.WorktreeID != "" && rows[i].Agent.WorktreeID != a.WorktreeID {
			return -1
		}
		return i
	}
	seen := make(map[*state.AgentItem]bool)
	hidden := make(map[int]bool)
	var visit func(*state.AgentItem, int)
	visit = func(a *state.AgentItem, owner int) {
		if a == nil || seen[a] || a.MachineID != "" && a.MachineID != machine.ID {
			return
		}
		seen[a] = true
		index := listed(a)
		if owner < 0 && a.ParentID != "" {
			parent, ok := panes[a.ParentID]
			if !ok {
				parent, ok = terminals[a.ParentID]
			}
			if ok && parent != index {
				owner = parent
			}
		}
		if owner >= 0 && index >= 0 && index != owner {
			hidden[index] = true
		}
		// Only the pane's own state is a request. RolledUrgency also
		// includes its descendants, which each get their own action.
		if (owner >= 0 || a.ParentID != "") && workerWaiting(a) {
			worker := *a
			worker.MachineID = machine.ID
			if owner >= 0 {
				row := &rows[owner]
				row.workers = append(row.workers, worker)
				row.Agent.RolledUrgency = state.UrgencyBlocked
			} else if index < 0 && (worker.TerminalHandle != "" || worker.SessionID != "") {
				for _, wt := range machine.Spaces {
					if wt.ID == a.WorktreeID && !wt.Archived && !wt.CreatedByAutomation {
						rows = append(rows, Thread{Agent: worker, MachineName: machine.Name, WorkspaceName: wt.Name, Latest: cmp.Or(a.StateSince, a.UpdatedAt), HostTabID: a.ChatTabID})
						break
					}
				}
			}
		}
		if owner < 0 {
			owner = index
		}
		for _, child := range a.Children {
			visit(child, owner)
		}
	}
	for _, root := range machine.Agents {
		visit(root, -1)
	}
	if len(hidden) != 0 {
		n := 0
		for i := range rows {
			if !hidden[i] {
				rows[n] = rows[i]
				n++
			}
		}
		clear(rows[n:])
		rows = rows[:n]
	}
	return rows
}

func workerWaiting(a *state.AgentItem) bool {
	if a.Status == "" {
		return a.Urgency == state.UrgencyBlocked
	}
	return !agentFailed(a) && state.ParseUrgency(a.Status) == state.UrgencyBlocked
}

type threadWorkerRequest struct {
	Pane, Session, Terminal string
	Since                   int64
}

func workerRequest(a *state.AgentItem) threadWorkerRequest {
	return threadWorkerRequest{a.ID, a.SessionID, a.TerminalHandle, a.StateSince.UnixMilli()}
}

func sameThreadPane(a, b *state.AgentItem) bool {
	return a.MachineID == b.MachineID && a.WorktreeID == b.WorktreeID && a.ID == b.ID && a.HostKind == b.HostKind &&
		a.SessionID == b.SessionID && a.TerminalHandle == b.TerminalHandle && a.ChatTabID == b.ChatTabID && a.StateSince.Equal(b.StateSince)
}

func (l *threadList) workerMenu(m *ui.Menu, ref threadRef) {
	opened := l.model.Peek().rows[ref]
	for i := range opened.workers {
		worker := &opened.workers[i]
		if worker.SessionID == "" && worker.TerminalHandle == "" {
			continue
		}
		name := cmp.Or(theme.CleanDisplayText(worker.Name), worker.Provider, worker.ID)
		m.Item("Open worker · " + name).OnClick(func() {
			live, ok := l.model.Peek().rows[ref]
			if !ok || live.Pending || live.Closed || live.HostTabID != opened.HostTabID || !sameThreadPane(&opened.Agent, &live.Agent) {
				return
			}
			for j := range live.workers {
				if sameThreadPane(worker, &live.workers[j]) {
					target := live.workers[j]
					l.cb.OnJumpToAgent(&target)
					return
				}
			}
		})
	}
}
