package orcarpc

import (
	"context"
	"encoding/json"
)

type StatusResult struct {
	RuntimeID   string `json:"runtimeId"`
	PID         int    `json:"pid"`
	Version     string `json:"version,omitempty"`
	UserDataDir string `json:"userDataPath,omitempty"`
}

func (c *Client) StatusGet(ctx context.Context) (*StatusResult, error) {
	var res StatusResult
	if err := c.Call(ctx, "status.get", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type RepoInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	DisplayName   string `json:"displayName,omitempty"`
	Path          string `json:"path"`
	Kind          string `json:"kind,omitempty"`
	ExecutionHost string `json:"executionHost,omitempty"`
	HostLabel     string `json:"hostLabel,omitempty"`
}

func (r RepoInfo) Label() string {
	if r.DisplayName != "" {
		return r.DisplayName
	}
	if r.Name != "" {
		return r.Name
	}
	return r.Path
}

type WorktreeInfo struct {
	ID            string          `json:"id"`
	RepoID        string          `json:"repoId"`
	RepoName      string          `json:"repoName,omitempty"`
	Name          string          `json:"name,omitempty"`
	DisplayName   string          `json:"displayName,omitempty"`
	Branch        string          `json:"branch,omitempty"`
	Path          string          `json:"path"`
	ExecutionHost string          `json:"executionHost,omitempty"`
	HostKind      string          `json:"hostKind,omitempty"` // "local" | "ssh" | "wsl"
	Archived      bool            `json:"archived,omitempty"`
	IsArchived    bool            `json:"isArchived,omitempty"`
	Active        bool            `json:"active,omitempty"`
	DiffComments  json.RawMessage `json:"diffComments,omitempty"`
}

func (w WorktreeInfo) Label() string {
	if w.DisplayName != "" {
		return w.DisplayName
	}
	if w.Name != "" {
		return w.Name
	}
	if w.Branch != "" {
		return w.Branch
	}
	return w.Path
}

func (w WorktreeInfo) ArchivedFlag() bool {
	return w.Archived || w.IsArchived
}

// RepoAdd registers a local git repository or plain project folder with orcad.
// If auto-detection rejects a non-git directory, it retries with kind="folder".
func (c *Client) RepoAdd(ctx context.Context, path string) (*RepoInfo, error) {
	var wrapped struct {
		Repo RepoInfo `json:"repo"`
	}
	if err := c.Call(ctx, "repo.add", map[string]any{"path": path}, &wrapped); err != nil {
		// Retry as a plain folder workspace if the chosen directory is not a git repo.
		if err2 := c.Call(ctx, "repo.add", map[string]any{"path": path, "kind": "folder"}, &wrapped); err2 != nil {
			return nil, err
		}
	}
	return &wrapped.Repo, nil
}

func (c *Client) RepoList(ctx context.Context) ([]RepoInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "repo.list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []RepoInfo
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Repos []RepoInfo `json:"repos"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Repos, nil
}

func (c *Client) WorktreeList(ctx context.Context) ([]WorktreeInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "worktree.list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []WorktreeInfo
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Worktrees []WorktreeInfo `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Worktrees, nil
}

func WorktreeSelector(worktreeID string) string {
	if worktreeID == "" {
		return ""
	}
	if len(worktreeID) >= 3 && worktreeID[:3] == "id:" {
		return worktreeID
	}
	if worktreeID[0] == '/' || worktreeID[0] == '\\' || (len(worktreeID) >= 2 && worktreeID[1] == ':') {
		return worktreeID
	}
	return "id:" + worktreeID
}

func (c *Client) WorktreeShow(ctx context.Context, worktreeID string) (*WorktreeInfo, error) {
	var res WorktreeInfo
	if err := c.Call(ctx, "worktree.show", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type WorktreeCreateParams struct {
	Repo          string `json:"repo"`
	Name          string `json:"name,omitempty"`
	Branch        string `json:"branch,omitempty"`
	BaseBranch    string `json:"baseBranch,omitempty"`
	ExecutionHost string `json:"executionHost,omitempty"`
}

func (c *Client) WorktreeCreate(ctx context.Context, params WorktreeCreateParams) (*WorktreeInfo, error) {
	var res WorktreeInfo
	if err := c.Call(ctx, "worktree.create", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) WorktreeRemove(ctx context.Context, worktreeID string, force bool) error {
	return c.Call(ctx, "worktree.rm", map[string]any{"worktree": WorktreeSelector(worktreeID), "force": force}, nil)
}

func (c *Client) WorktreeArchive(ctx context.Context, worktreeID string, archived bool) error {
	return c.Call(ctx, "worktree.archive", map[string]any{"worktree": WorktreeSelector(worktreeID), "archived": archived}, nil)
}

func (c *Client) WorktreeActivate(ctx context.Context, worktreeID string) error {
	return c.Call(ctx, "worktree.activate", map[string]any{"worktree": WorktreeSelector(worktreeID)}, nil)
}

// WorktreeSetDiffComments updates persistent inline review comments synced with Orca, CLI, and Mobile.
func (c *Client) WorktreeSetDiffComments(ctx context.Context, worktreeID string, diffComments any, base any) error {
	params := map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"diffComments": diffComments,
	}
	if base != nil {
		params["diffCommentsBase"] = base
	}
	return c.Call(ctx, "worktree.set", params, nil)
}

func (c *Client) SubscribeClientEvents(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "runtime.clientEvents.subscribe", map[string]any{})
}

func (c *Client) SubscribeAllSessionTabs(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "session.tabs.subscribeAll", map[string]any{})
}

type WSLDistro struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Default bool   `json:"default,omitempty"`
	Version int    `json:"version,omitempty"`
}

func (c *Client) HostWSLListDistros(ctx context.Context) ([]WSLDistro, error) {
	var res struct {
		Distros []WSLDistro `json:"distros"`
	}
	if err := c.Call(ctx, "host.wsl.listDistros", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Distros, nil
}
