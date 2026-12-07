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
)

type Event struct {
	Kind          EventKind
	Runtime       RuntimeStatus
	Projects      []Project
	Worktrees     []Worktree
	Agents        []AgentItem
	Agent         *AgentItem
	Tabs          []SessionTab
	WorktreeID    string
	HostFilter    string
	Settings      map[string]any
	Warn          bool
	PairedMobiles int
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
	snapMu           sync.RWMutex
	version          uint64
	runtime          RuntimeStatus
	activeWorktreeID string
	hostFilter       string
	projects         []Project
	worktrees        []Worktree
	agentsByID       map[string]AgentItem
	tabs             []SessionTab
	settings         map[string]any
	cached           Snapshot
	dirty            bool
}

func NewStore(onInvalidate func()) *Store {
	s := &Store{
		onInvalidate: onInvalidate,
		agentsByID:   make(map[string]AgentItem),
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
			if s.activeWorktreeID == "" && len(s.worktrees) > 0 {
				s.activeWorktreeID = s.worktrees[0].ID
			}
		case EventAgentsReplaced:
			previous := s.agentsByID
			s.agentsByID = make(map[string]AgentItem, len(ev.Agents))
			for _, a := range ev.Agents {
				if a.Urgency == UrgencyIdle && a.Status != "" {
					a.Urgency = ParseUrgency(a.Status)
				}
				if a.UpdatedAt.IsZero() {
					a.UpdatedAt = time.Now()
				}
				stampStateSince(&a, previous)
				s.agentsByID[a.ID] = a
			}
		case EventAgentUpserted:
			if ev.Agent != nil && ev.Agent.ID != "" {
				a := *ev.Agent
				if a.Status != "" {
					a.Urgency = ParseUrgency(a.Status)
				}
				if a.UpdatedAt.IsZero() {
					a.UpdatedAt = time.Now()
				}
				stampStateSince(&a, s.agentsByID)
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

	var rollup func(n *AgentItem, visited map[string]bool) Urgency
	rollup = func(n *AgentItem, visited map[string]bool) Urgency {
		if visited[n.ID] {
			return n.Urgency
		}
		visited[n.ID] = true
		best := n.Urgency
		for _, ch := range n.Children {
			best = MaxUrgency(best, rollup(ch, visited))
		}
		SortAgents(n.Children)
		n.RolledUrgency = best
		return best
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
		nodes[id] = &a
	}
	roots := linkAgentTree(nodes)

	// 2. Roll up urgency per worktree and per project.
	wtUrgency := make(map[string]Urgency)
	for _, n := range nodes {
		if n.WorktreeID != "" {
			wtUrgency[n.WorktreeID] = MaxUrgency(wtUrgency[n.WorktreeID], n.RolledUrgency)
		}
	}

	wtByID := make(map[string]Worktree, len(s.worktrees))
	wts := make([]Worktree, 0, len(s.worktrees))
	projUrgency := make(map[string]Urgency)
	projWTs := make(map[string][]string)

	for _, wt := range s.worktrees {
		wt.RolledUrgency = wtUrgency[wt.ID]
		wt.Active = wt.ID == s.activeWorktreeID
		if wt.HostKind == "" {
			wt.HostKind = "local"
		}
		wtByID[wt.ID] = wt
		wts = append(wts, wt)
		projUrgency[wt.RepoID] = MaxUrgency(projUrgency[wt.RepoID], wt.RolledUrgency)
		projWTs[wt.RepoID] = append(projWTs[wt.RepoID], wt.ID)
	}

	projs := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		p.RolledUrgency = projUrgency[p.ID]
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

// stampStateSince keeps the time an agent entered its status across refreshes,
// so only a status change, not new output or a new title, moves it in the list.
func stampStateSince(a *AgentItem, previous map[string]AgentItem) {
	if !a.StateSince.IsZero() {
		return // The host recorded when this status began.
	}
	if prev, ok := previous[a.ID]; ok && prev.Urgency == a.Urgency && !prev.StateSince.IsZero() {
		a.StateSince = prev.StateSince
		return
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
