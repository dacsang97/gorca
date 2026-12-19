package orcarpc

// ResourceSnapshotParams optionally identifies the local desktop making the request.
type ResourceSnapshotParams struct {
	DesktopPID         int   `json:"desktopPid,omitempty"`
	DesktopStartedAtMS int64 `json:"desktopStartedAtMs,omitempty"`
}

// ResourceUsage is a snapshot of the local host. DaemonRSSKiB duplicates the
// Orcad row for older clients; it is not an additional process.
type ResourceUsage struct {
	DaemonRSSKiB   uint64            `json:"daemonRssKiB"`
	TotalMemoryKiB uint64            `json:"totalMemoryKiB,omitempty"`
	Processes      []ResourceProcess `json:"processes"`
	PTYs           []ResourcePTY     `json:"ptys"`
}

// ResourceProcess is one GOrca component's usage. CPUPercent is relative to
// one logical core and absent when it cannot be measured.
type ResourceProcess struct {
	Title      string   `json:"title"`
	RSSKiB     uint64   `json:"rssKiB"`
	CPUPercent *float64 `json:"cpuPercent,omitempty"`
}

type ResourcePTY struct {
	ID           string   `json:"id"`
	Incarnation  string   `json:"incarnation"`
	PID          *uint32  `json:"pid,omitempty"`
	Title        string   `json:"title,omitempty"`
	Process      string   `json:"process,omitempty"`
	HostPID      int      `json:"hostPid,omitempty"`
	HostDraining bool     `json:"hostDraining,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Cwd          *string  `json:"cwd,omitempty"`
	WorktreeID   string   `json:"worktreeId,omitempty"`
	RSSKiB       uint64   `json:"rssKiB,omitempty"`
	CPUPercent   *float64 `json:"cpuPercent,omitempty"`
	Orphan       bool     `json:"orphan,omitempty"`
}

type ResourcePTYIdentity struct {
	ID          string `json:"id"`
	Incarnation string `json:"incarnation"`
}

type ResourceWorktree struct {
	WorktreeInfo
	Reason string `json:"reason"`
}

type EndResourcePTYs struct {
	All         bool                  `json:"all,omitempty"`
	OrphansOnly bool                  `json:"orphansOnly,omitempty"`
	PTYs        []ResourcePTYIdentity `json:"ptys,omitempty"`
}
