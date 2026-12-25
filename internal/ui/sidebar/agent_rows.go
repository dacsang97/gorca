package sidebar

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

type flatAgentRow struct {
	isHeader    bool
	header      string
	headerKey   string
	headerUrg   state.Urgency
	count       int
	unreadCount int
	colorIdx    int
	agent       *state.AgentItem
	depth       int
	hasKids     bool
	expanded    bool
}

func urgencySectionTitle(u state.Urgency) string {
	switch u {
	case state.UrgencyBlocked:
		return "Needs you"
	case state.UrgencyDone:
		return "Done"
	case state.UrgencyWorking:
		return "Working"
	default:
		return "Idle"
	}
}

func agentMachineKey(machineID, id string) string {
	if machineID == "" {
		return id
	}
	return machineID + "\x00" + id
}

func buildAgentRows(roots []*state.AgentItem, collapsed, pinnedAgents map[string]bool, hostFilter string, showIdle bool, sortMode string) (rows []flatAgentRow, blockedCount, idleCount int) {
	return groupAgentRows(roots, collapsed, pinnedAgents, hostFilter, showIdle, sortMode, nil)
}

func groupAgentRows(roots []*state.AgentItem, collapsed, pinnedAgents map[string]bool, hostFilter string, showIdle bool, sortMode string, projects map[string]state.Worktree) (rows []flatAgentRow, blockedCount, idleCount int) {
	var filtered, pinned []*state.AgentItem
	for _, a := range roots {
		if hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
			continue
		}
		if a.RolledUrgency == state.UrgencyBlocked {
			blockedCount++
		}
		if a.RolledUrgency == state.UrgencyIdle {
			idleCount++
			if !showIdle {
				continue
			}
		}
		if pinnedAgents[agentMachineKey(a.MachineID, a.ID)] {
			pinned = append(pinned, a)
			continue
		}
		filtered = append(filtered, a)
	}

	var appendTree func(items []*state.AgentItem, depth int)
	appendTree = func(items []*state.AgentItem, depth int) {
		for _, a := range items {
			if depth > 0 && hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
				continue
			}
			hasKids := len(a.Children) > 0
			expanded := !collapsed[agentMachineKey(a.MachineID, a.ID)]
			rows = append(rows, flatAgentRow{
				agent:    a,
				depth:    depth,
				hasKids:  hasKids,
				expanded: expanded,
			})
			if hasKids && expanded {
				appendTree(a.Children, depth+1)
			}
		}
	}
	if len(pinned) > 0 {
		rows = append(rows, flatAgentRow{isHeader: true, header: "Pinned", headerKey: "\x00pinned"})
		appendTree(pinned, 0)
	}

	if sortMode == "none" {
		appendTree(filtered, 0)
		return
	}
	if sortMode == "grouped" || sortMode == "agent" || sortMode == "project" {
		type spaceGroup struct {
			key    string
			label  string
			maxUrg state.Urgency
			items  []*state.AgentItem
		}
		bySpace := make(map[string]*spaceGroup)
		var order []*spaceGroup
		for _, a := range filtered {
			k, label := activityGroup(a, sortMode, projects)
			g, ok := bySpace[k]
			if !ok {
				lbl := label
				if lbl == "" {
					lbl = "Other"
				}
				g = &spaceGroup{key: k, label: lbl, maxUrg: a.RolledUrgency}
				bySpace[k] = g
				order = append(order, g)
			}
			if a.RolledUrgency > g.maxUrg {
				g.maxUrg = a.RolledUrgency
			}
			g.items = append(g.items, a)
		}
		// Spaces with the same urgency keep a stable, alphabetical place:
		// ordering by last activity made busy spaces swap on every refresh.
		sort.SliceStable(order, func(i, j int) bool {
			if order[i].maxUrg != order[j].maxUrg {
				return order[i].maxUrg > order[j].maxUrg
			}
			if li, lj := strings.ToLower(order[i].label), strings.ToLower(order[j].label); li != lj {
				return li < lj
			}
			return order[i].key < order[j].key
		})
		for idx, g := range order {
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    fmt.Sprintf("%s · %d", g.label, len(g.items)),
				headerKey: g.key,
				headerUrg: g.maxUrg,
				colorIdx:  idx,
			})
			appendTree(g.items, 0)
		}
		return rows, blockedCount, idleCount
	}

	// Priority mode: group into calm section headers (Needs you, Working, Done, Idle)
	var lastUrg state.Urgency = -1
	headerIndex := 0
	for _, a := range filtered {
		if a.RolledUrgency != lastUrg {
			lastUrg = a.RolledUrgency
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    urgencySectionTitle(a.RolledUrgency),
				headerUrg: a.RolledUrgency,
			})
			headerIndex = len(rows) - 1
		}
		rows[headerIndex].count++
		if a.Unread || a.RolledUnread {
			rows[headerIndex].unreadCount++
		}
		appendTree([]*state.AgentItem{a}, 0)
	}
	return rows, blockedCount, idleCount
}

// flattenAgents is kept for backwards compatibility with unit tests.
func flattenAgents(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string, showIdle bool) (rows []flatAgentRow, blockedCount, idleCount int) {
	all, blocked, idle := buildAgentRows(roots, collapsed, nil, hostFilter, showIdle, "priority")
	for _, r := range all {
		if !r.isHeader {
			rows = append(rows, r)
		}
	}
	return rows, blocked, idle
}

func isAgentActive(a *state.AgentItem, activeMachineID string, cb Callbacks) bool {
	if !workspaceVisible(cb) || a == nil || a.MachineID != activeMachineID {
		return false
	}
	if handle := get(cb.ActiveTerminalHandle); handle != "" && a.TerminalHandle == handle {
		return true
	}
	if session := get(cb.ActiveSessionID); session != "" && a.SessionID == session {
		return true
	}
	if id := get(cb.ActiveAgentID); id != "" && a.ID == id {
		return true
	}
	return false
}

// agentClosable reports whether a row's close button has a tab to close: the
// agent's terminal, or its chat in a known Space. Sub-agents run inside their
// parent's terminal, so closing one would close the parent.
func agentClosable(row flatAgentRow) bool {
	a := row.agent
	return row.depth == 0 && (a.TerminalHandle != "" || a.SessionID != "" && a.WorktreeID != "")
}

func cleanAgentTitle(s string) string {
	return orcarpc.NormalizeAgentTitle(s)
}
