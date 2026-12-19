package orcarpc

// ResourceUsage is a snapshot of the local daemon and its PTY host.
type ResourceUsage struct {
	DaemonRSSKiB uint64        `json:"daemonRssKiB"`
	PTYs         []ResourcePTY `json:"ptys"`
}

type ResourcePTY struct {
	ID          string  `json:"id"`
	Incarnation string  `json:"incarnation"`
	PID         *uint32 `json:"pid,omitempty"`
	Title       string  `json:"title,omitempty"`
	Process     string  `json:"process,omitempty"`
	Cwd         *string `json:"cwd,omitempty"`
	WorktreeID  string  `json:"worktreeId,omitempty"`
	RSSKiB      uint64  `json:"rssKiB,omitempty"`
	Orphan      bool    `json:"orphan,omitempty"`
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
