package state

import (
	"strings"
	"time"
)

// Urgency orders agent/worktree attention: blocked > working > done > idle.
//
// Herdr ranks done above working because its "done" means finished-but-unseen
// and turns idle once looked at. Orca's "done" status persists after the turn
// ends, so ranking it above working would bury running agents under every
// finished one. Needing the person and still running come first here.
type Urgency int

const (
	UrgencyIdle Urgency = iota
	UrgencyDone
	UrgencyWorking
	UrgencyBlocked
)

func (u Urgency) String() string {
	switch u {
	case UrgencyBlocked:
		return "blocked"
	case UrgencyDone:
		return "done"
	case UrgencyWorking:
		return "working"
	default:
		return "idle"
	}
}

func ParseUrgency(status string) Urgency {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "blocked", "waiting", "needs_approval", "approval", "waiting_input", "waiting-for-input", "error", "permission", "question":
		return UrgencyBlocked
	case "done", "completed", "finished":
		return UrgencyDone
	case "working", "running", "streaming", "busy", "monitoring":
		return UrgencyWorking
	default:
		return UrgencyIdle
	}
}

func MaxUrgency(a, b Urgency) Urgency {
	if b > a {
		return b
	}
	return a
}

type Project struct {
	Hidden            bool
	ProjectGroupID    string
	ProjectGroupOrder int
	ID                string
	Name              string
	Path              string
	Kind              string // "folder" | "git"
	HostKind          string // "local" | "ssh" | "wsl"
	HostLabel         string
	BadgeColor        string // Orca repo badgeColor (#rrggbb); empty or neutral means auto
	WorktreeIDs       []string
	RolledUrgency     Urgency
	RolledUnread      bool
}

// WorkspaceActivity is present only after a successful worktree.ps report.
type WorkspaceActivity struct {
	Sleeping               bool
	LastOutputAt           int64
	Status, PRState, BotID string
	Urgency                Urgency
	Unread                 bool
}

func (w *Worktree) ApplyActivity(a WorkspaceActivity) {
	w.Sleeping = a.Sleeping
	w.LastActivityAt = max(w.LastActivityAt, a.LastOutputAt)
	if a.Status != "" {
		w.WorkspaceStatus = a.Status
	}
	w.PRState = a.PRState
	if w.BotID == "" && a.BotID != "" {
		w.BotID = a.BotID
	}
	w.RolledUrgency = MaxUrgency(w.RolledUrgency, a.Urgency)
	w.RolledUnread = w.RolledUnread || a.Unread
}

type Worktree struct {
	Comment                                       string
	PRState                                       string
	BotID                                         string
	Detached, Sleeping, CreatedByCLI, OtherClient bool
	LastActivityAt                                int64
	WorkspaceStatus                               string
	ID                                            string
	RepoID                                        string
	RepoName                                      string
	Name                                          string
	Branch                                        string
	Path                                          string
	HostKind                                      string // "local" | "ssh" | "wsl"
	HostLabel                                     string
	ParentWorktreeID                              string
	IsMain                                        bool
	Archived                                      bool
	Active                                        bool
	CreatedByAutomation                           bool
	AutomationID                                  string
	IsPinned                                      bool
	RolledUrgency                                 Urgency
	RolledUnread                                  bool
}

type AgentItem struct {
	ID              string
	MachineID       string
	Name            string
	Provider        string
	Role            string
	WorktreeID      string
	WorktreeName    string
	HostKind        string
	TerminalHandle  string
	SessionID       string
	ChatTabID       string // Host tab opening; the conversation can outlive it.
	CanForkTerminal bool
	ParentID        string
	Status          string
	Summary         string
	Urgency         Urgency
	RolledUrgency   Urgency
	Unread          bool
	RolledUnread    bool
	Children        []*AgentItem
	UpdatedAt       time.Time
	// StateSince is when the agent entered its current status. Ordering by it
	// keeps a running agent in place while its summary or title keeps changing.
	StateSince time.Time
}

// AgentAttentionKey returns a stable identifier for tracking unread/read
// completion state across refreshes even if a host re-keys PaneKey on tab bind.
func AgentAttentionKey(machineID, termHandle, sessionID, id string) string {
	base := termHandle
	if base == "" {
		base = sessionID
	}
	if base == "" {
		base = id
	}
	if machineID == "" {
		return base
	}
	return machineID + "\x00" + base
}

// AttentionKey returns this agent's stable attention tracking key.
func (a *AgentItem) AttentionKey() string {
	if a == nil {
		return ""
	}
	return AgentAttentionKey(a.MachineID, a.TerminalHandle, a.SessionID, a.ID)
}

type SessionTab struct {
	ID         string
	WorktreeID string
	Kind       string // "terminal" | "chat" | "editor" | "diff"
	Title      string
	Handle     string
	SessionID  string
	FilePath   string
	Dirty      bool
	Urgency    Urgency
}

type RuntimeStatus struct {
	Connected       bool
	Owned           bool
	Bundled         bool
	PID             int
	RuntimeID       string
	UserDataDir     string
	BindHost        string
	BindMode        string
	PairedMobiles   int
	BackgroundBots  int
	SafeStorageWarn bool
	LastError       string
}

// Snapshot is an immutable read-only view of application state rendered per frame.
type Snapshot struct {
	Version          uint64
	Runtime          RuntimeStatus
	ActiveWorktreeID string
	HostFilter       string // "" (all) | "local" | "ssh" | "wsl"
	Projects         []Project
	Worktrees        []Worktree
	WorktreeByID     map[string]Worktree
	Agents           []*AgentItem // Root agents sorted by RolledUrgency desc, with nested Children
	Tabs             []SessionTab
	Settings         map[string]any
}
