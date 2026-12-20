package state

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// EventKind identifies state updates posted into the thread-safe mailbox from background RPC goroutines.
type EventKind int

const (
	EventRuntimeStatus EventKind = iota + 1
	EventProjectsReplaced
	EventWorktreesReplaced
	EventAgentsReplaced
	EventAgentUpserted
	EventTabsReplaced
	EventActiveWorktreeSet
	EventHostFilterSet
	EventSettingsUpdated
	EventSafeStorageWarning
	EventPairedMobilesSet
	EventActiveAgentSet
	EventAgentUnreadSet
)

type Event struct {
	Kind          EventKind
	Runtime       RuntimeStatus
	Projects      []Project
	Worktrees     []Worktree
	Agents        []AgentItem
	Activity      map[string]WorkspaceActivity
	Agent         *AgentItem
	Tabs          []SessionTab
	WorktreeID    string
	HostFilter    string
	Settings      map[string]any
	Warn          bool
	PairedMobiles int
	AgentKey      string
	Unread        bool
	// Cached marks an EventAgentsReplaced list as a last known catalog shown
	// until a live one arrives: it is not the first load, so agents the live
	// list adds are not taken for newly finished ones.
	Cached bool
}

// Store owns the thread-safe event mailbox and normalized UI snapshot.
// Background RPC goroutines call Enqueue (which invokes onInvalidate directly so MyGo's
// native CompareAndSwap VSync coalesces frames at 60/120 Hz without an artificial timer cap).
// The UI goroutine calls Drain() once at the start of each frame and reads Snapshot().
type Store struct {
	mu           sync.Mutex
	mailbox      []Event
	onInvalidate func()

	// UI-thread-owned normalized state (mutated inside Drain under snapMu).
	snapMu            sync.RWMutex
	version           uint64
	runtime           RuntimeStatus
	activeWorktreeID  string
	hostFilter        string
	projects          []Project
	worktrees         []Worktree
	activity          map[string]WorkspaceActivity
	agentsByID        map[string]AgentItem
	unreadAgents      map[string]bool
	seenUrgency       map[string]Urgency
	activeAgentKey    string
	agentsInitialized bool
	tabs              []SessionTab
	settings          map[string]any
	cached            Snapshot
	dirty             bool
}

func NewStore(onInvalidate func()) *Store {
	s := &Store{
		onInvalidate: onInvalidate,
		agentsByID:   make(map[string]AgentItem),
		unreadAgents: make(map[string]bool),
		seenUrgency:  make(map[string]Urgency),
		settings:     make(map[string]any),
		dirty:        true,
	}
	s.rebuildLocked()
	return s
}

func (s *Store) SetInvalidate(fn func()) {
	s.mu.Lock()
	s.onInvalidate = fn
	s.mu.Unlock()
}

// Enqueue appends ev to the thread-safe mailbox and wakes the MyGo window via native Invalidate().
func (s *Store) Enqueue(ev Event) {
	s.mu.Lock()
	s.mailbox = append(s.mailbox, ev)
	inv := s.onInvalidate
	s.mu.Unlock()
	if inv != nil {
		inv()
	}
}

// Drain processes all queued mailbox events in order and rebuilds the immutable Snapshot once per frame.
func (s *Store) Drain() Snapshot {
	s.mu.Lock()
	if len(s.mailbox) == 0 {
		s.mu.Unlock()
		return s.Snapshot()
	}
	batch := s.mailbox
	s.mailbox = make([]Event, 0, min(len(batch), 64))
	s.mu.Unlock()

	s.snapMu.Lock()
	defer s.snapMu.Unlock()

	for _, ev := range batch {
		switch ev.Kind {
		case EventRuntimeStatus:
			s.runtime = ev.Runtime
		case EventProjectsReplaced:
			s.projects = append([]Project(nil), ev.Projects...)
		case EventWorktreesReplaced:
			s.worktrees = append([]Worktree(nil), ev.Worktrees...)
			s.activeWorktreeID = SelectedWorkspace(s.worktrees, s.activeWorktreeID).ID
		case EventAgentsReplaced:
			s.activity = ev.Activity
			previous := s.agentsByID
			prevByKey := indexAgentsByAttentionKey(previous)
			s.agentsByID = make(map[string]AgentItem, len(ev.Agents))
			liveKeys := make(map[string]bool, len(ev.Agents))
			for _, a := range ev.Agents {
				if a.Urgency == UrgencyIdle && a.Status != "" {
					a.Urgency = ParseUrgency(a.Status)
				}
				if a.UpdatedAt.IsZero() {
					a.UpdatedAt = time.Now()
				}
				stampStateSince(&a, previous, prevByKey)
				s.reconcileAgentUnread(&a, s.agentsInitialized && !ev.Cached)
				if key := a.AttentionKey(); key != "" {
					liveKeys[key] = true
				}
				s.agentsByID[a.ID] = a
			}
			// Drop unread/seen entries for agents that are no longer present.
			for k := range s.unreadAgents {
				if !liveKeys[k] {
					delete(s.unreadAgents, k)
				}
			}
			for k := range s.seenUrgency {
				if !liveKeys[k] {
					delete(s.seenUrgency, k)
				}
			}
			s.agentsInitialized = len(ev.Agents) > 0 && !ev.Cached
		case EventAgentUpserted:
			if ev.Agent != nil && ev.Agent.ID != "" {
				a := *ev.Agent
				if a.Status != "" {
					a.Urgency = ParseUrgency(a.Status)
				}
				if a.UpdatedAt.IsZero() {
					a.UpdatedAt = time.Now()
				}
				stampStateSince(&a, s.agentsByID, indexAgentsByAttentionKey(s.agentsByID))
				s.reconcileAgentUnread(&a, s.agentsInitialized)
				s.agentsInitialized = true
				s.agentsByID[a.ID] = a
			}
		case EventTabsReplaced:
			s.tabs = append([]SessionTab(nil), ev.Tabs...)
		case EventActiveWorktreeSet:
			s.activeWorktreeID = ev.WorktreeID
		case EventHostFilterSet:
			s.hostFilter = ev.HostFilter
		case EventSettingsUpdated:
			for k, v := range ev.Settings {
				s.settings[k] = v
			}
		case EventSafeStorageWarning:
			s.runtime.SafeStorageWarn = ev.Warn
		case EventPairedMobilesSet:
			s.runtime.PairedMobiles = ev.PairedMobiles
		case EventActiveAgentSet:
			s.activeAgentKey = ev.AgentKey
			if ev.AgentKey != "" {
				delete(s.unreadAgents, ev.AgentKey)
			}
		case EventAgentUnreadSet:
			if ev.AgentKey != "" {
				if ev.Unread {
					s.unreadAgents[ev.AgentKey] = true
				} else {
					delete(s.unreadAgents, ev.AgentKey)
				}
			}
		}
		s.dirty = true
	}
	if s.dirty {
		s.version++
		s.rebuildLocked()
		s.dirty = false
	}
	return s.cached
}

func (s *Store) Snapshot() Snapshot {
	s.snapMu.RLock()
	defer s.snapMu.RUnlock()
	return s.cached
}

// SelectedWorkspace keeps a visible local selection ahead of the runtime's
// saved selection. Archived workspaces cannot be the startup fallback.
func SelectedWorkspace(rows []Worktree, current string) Worktree {
	var next Worktree
	for _, row := range rows {
		if row.Archived || row.ID == "" {
			continue
		}
		if row.ID == current {
			return row
		}
		if next.ID == "" || row.Active {
			next = row
		}
	}
	return next
}

// BuildAgentTree builds a sidebar inventory for a background machine.
func BuildAgentTree(items []AgentItem) []*AgentItem {
	nodes := make(map[string]*AgentItem, len(items))
	for _, item := range items {
		item.Children = nil
		item.RolledUrgency = item.Urgency
		nodes[item.ID] = &item
	}
	return linkAgentTree(nodes)
}

func linkAgentTree(nodes map[string]*AgentItem) []*AgentItem {
	roots := make([]*AgentItem, 0)
	for _, n := range nodes {
		if n.ParentID != "" && n.ParentID != n.ID {
			if parent, ok := nodes[n.ParentID]; ok {
				parent.Children = append(parent.Children, n)
				continue
			}
		}
		roots = append(roots, n)
	}

	var rollup func(n *AgentItem, visited map[string]bool) (Urgency, bool)
	rollup = func(n *AgentItem, visited map[string]bool) (Urgency, bool) {
		if visited[n.ID] {
			return n.Urgency, n.Unread
		}
		visited[n.ID] = true
		best := n.Urgency
		unread := n.Unread
		for _, ch := range n.Children {
			chUrg, chUnread := rollup(ch, visited)
			best = MaxUrgency(best, chUrg)
			if chUnread {
				unread = true
			}
		}
		SortAgents(n.Children)
		n.RolledUrgency = best
		n.RolledUnread = unread
		return best, unread
	}
	for _, r := range roots {
		rollup(r, make(map[string]bool))
	}
	SortAgents(roots)
	return roots
}

func (s *Store) rebuildLocked() {
	nodes := make(map[string]*AgentItem, len(s.agentsByID))
	for id, a := range s.agentsByID {
		a.Children = nil
		a.RolledUrgency = a.Urgency
		a.Unread = a.Urgency == UrgencyDone && s.unreadAgents[a.AttentionKey()]
		a.RolledUnread = a.Unread
		nodes[id] = &a
	}
	roots := linkAgentTree(nodes)

	// 2. Roll up urgency and unread completion state per worktree and per project.
	wtUrgency := make(map[string]Urgency)
	wtUnread := make(map[string]bool)
	for _, n := range nodes {
		if n.WorktreeID != "" {
			wtUrgency[n.WorktreeID] = MaxUrgency(wtUrgency[n.WorktreeID], n.RolledUrgency)
			if n.RolledUnread {
				wtUnread[n.WorktreeID] = true
			}
		}
	}

	wtByID := make(map[string]Worktree, len(s.worktrees))
	wts := make([]Worktree, 0, len(s.worktrees))
	projUrgency := make(map[string]Urgency)
	projUnread := make(map[string]bool)
	projWTs := make(map[string][]string)

	for _, wt := range s.worktrees {
		wt.RolledUrgency = wtUrgency[wt.ID]
		wt.RolledUnread = wtUnread[wt.ID]
		if activity, ok := s.activity[wt.ID]; ok {
			wt.ApplyActivity(activity)
		}
		wt.Active = wt.ID == s.activeWorktreeID
		if wt.HostKind == "" {
			wt.HostKind = "local"
		}
		wtByID[wt.ID] = wt
		wts = append(wts, wt)
		projUrgency[wt.RepoID] = MaxUrgency(projUrgency[wt.RepoID], wt.RolledUrgency)
		if wt.RolledUnread {
			projUnread[wt.RepoID] = true
		}
		projWTs[wt.RepoID] = append(projWTs[wt.RepoID], wt.ID)
	}

	projs := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		p.RolledUrgency = projUrgency[p.ID]
		p.RolledUnread = projUnread[p.ID]
		p.WorktreeIDs = projWTs[p.ID]
		if p.HostKind == "" {
			p.HostKind = "local"
		}
		projs = append(projs, p)
	}
	sort.SliceStable(projs, func(i, j int) bool {
		if projs[i].RolledUrgency != projs[j].RolledUrgency {
			return projs[i].RolledUrgency > projs[j].RolledUrgency
		}
		return strings.ToLower(projs[i].Name) < strings.ToLower(projs[j].Name)
	})

	settingsCopy := make(map[string]any, len(s.settings))
	for k, v := range s.settings {
		settingsCopy[k] = v
	}

	s.cached = Snapshot{
		Version:          s.version,
		Runtime:          s.runtime,
		ActiveWorktreeID: s.activeWorktreeID,
		HostFilter:       s.hostFilter,
		Projects:         projs,
		Worktrees:        wts,
		WorktreeByID:     wtByID,
		Agents:           roots,
		Tabs:             append([]SessionTab(nil), s.tabs...),
		Settings:         settingsCopy,
	}
}

func indexAgentsByAttentionKey(items map[string]AgentItem) map[string]AgentItem {
	out := make(map[string]AgentItem, len(items))
	for _, a := range items {
		if key := a.AttentionKey(); key != "" {
			out[key] = a
		}
	}
	return out
}

func (s *Store) reconcileAgentUnread(a *AgentItem, initialized bool) {
	key := a.AttentionKey()
	if key == "" {
		return
	}
	prevUrg, hadPrev := s.seenUrgency[key]
	s.seenUrgency[key] = a.Urgency

	if a.Urgency != UrgencyDone {
		// A live working/blocked/idle turn supersedes any prior completion unread.
		delete(s.unreadAgents, key)
		return
	}
	// Explicit unread flag from host or caller.
	if a.Unread {
		if key != s.activeAgentKey {
			s.unreadAgents[key] = true
		}
		return
	}
	// Transition into Done (from a non-Done state, or newly appearing Done after initial load)
	// marks the agent unread unless the user is already viewing it.
	if (hadPrev && prevUrg != UrgencyDone) || (!hadPrev && initialized) {
		if key != s.activeAgentKey {
			s.unreadAgents[key] = true
		}
	}
}

// stampStateSince keeps the time an agent entered its status across refreshes,
// so only a status change, not new output, title ticks, or tab re-keying, moves it in the list.
func stampStateSince(a *AgentItem, previous, prevByKey map[string]AgentItem) {
	prev, ok := previous[a.ID]
	if !ok {
		if key := a.AttentionKey(); key != "" {
			prev, ok = prevByKey[key]
		}
	}
	if ok && prev.Urgency == a.Urgency && !prev.StateSince.IsZero() {
		// Keep previous StateSince when host did not supply one, or when host
		// fabricated stateStartedAt == updatedAt on a refresh.
		if a.StateSince.IsZero() || a.StateSince.Equal(a.UpdatedAt) {
			a.StateSince = prev.StateSince
			return
		}
	}
	if !a.StateSince.IsZero() {
		return // The host recorded when this status began.
	}
	a.StateSince = a.UpdatedAt
}

// SortAgents orders agents by urgency, then by the most recent status change.
// UpdatedAt is not a sort key: it moves on every summary or title update of a
// running agent, which would reshuffle the list on each refresh.
func SortAgents(items []*AgentItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].RolledUrgency != items[j].RolledUrgency {
			return items[i].RolledUrgency > items[j].RolledUrgency
		}
		if !items[i].StateSince.Equal(items[j].StateSince) {
			return items[i].StateSince.After(items[j].StateSince)
		}
		return items[i].ID < items[j].ID
	})
}
