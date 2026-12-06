package state

import (
	"strings"
	"time"
)

// Urgency orders agent/worktree attention identically to Herdr: blocked > done > working > idle.
type Urgency int

const (
	UrgencyIdle Urgency = iota
	UrgencyWorking
	UrgencyDone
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
	ID            string
	Name          string
	Path          string
	Kind          string // "folder" | "git"
	HostKind      string // "local" | "ssh" | "wsl"
	HostLabel     string
	WorktreeIDs   []string
	RolledUrgency Urgency
}

type Worktree struct {
	ID               string
	RepoID           string
	RepoName         string
	Name             string
	Branch           string
	Path             string
	HostKind         string // "local" | "ssh" | "wsl"
	HostLabel        string
	ParentWorktreeID string
	IsMain           bool
	Archived         bool
	Active           bool
	RolledUrgency    Urgency
}

type AgentItem struct {
	ID             string
	MachineID      string
	Name           string
	Provider       string
	Role           string
	WorktreeID     string
	WorktreeName   string
	HostKind       string
	TerminalHandle string
	SessionID      string
	ParentID       string
	Status         string
	Summary        string
	Urgency        Urgency
	RolledUrgency  Urgency
	Children       []*AgentItem
	UpdatedAt      time.Time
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
