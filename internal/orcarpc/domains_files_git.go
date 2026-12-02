package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
)

// DirEntry matches ref/orca/src/shared/file-listing/directory-entry.ts (`name`, `isDirectory`, `isSymlink`).
type DirEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	IsDirectory bool   `json:"isDirectory"`
	IsDir       bool   `json:"isDir,omitempty"` // legacy/test compatibility alias
	IsSymlink   bool   `json:"isSymlink,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Mtime       int64  `json:"mtimeMs,omitempty"`
}

func (d DirEntry) Directory() bool {
	return d.IsDirectory || d.IsDir
}

func (c *Client) FilesReadDir(ctx context.Context, worktreeID, relPath string) ([]DirEntry, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "files.readDir", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
	}, &raw); err != nil {
		return nil, err
	}
	var direct []DirEntry
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Entries []DirEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Entries, nil
}

func (c *Client) FilesWatch(ctx context.Context, worktreeID string) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "files.watch", map[string]any{"worktree": WorktreeSelector(worktreeID)})
}

type FileReadResult struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding,omitempty"`
	MtimeMs  int64  `json:"mtimeMs,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Size     int64  `json:"size,omitempty"`
	IsBinary bool   `json:"isBinary,omitempty"`
}

func (c *Client) FilesRead(ctx context.Context, worktreeID, relPath string) (*FileReadResult, error) {
	var res FileReadResult
	if err := c.Call(ctx, "files.read", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type FileWriteResult struct {
	Written  bool   `json:"written"`
	Conflict bool   `json:"conflict,omitempty"`
	MtimeMs  int64  `json:"mtimeMs,omitempty"`
	Hash     string `json:"hash,omitempty"`
}

// FilesWriteIfUnchanged saves file content only if disk state matches expectedHash/expectedMtimeMs.
func (c *Client) FilesWriteIfUnchanged(ctx context.Context, worktreeID, relPath, content, expectedHash string, expectedMtimeMs int64) (*FileWriteResult, error) {
	if expectedHash == "" && expectedMtimeMs == 0 {
		var res FileWriteResult
		err := c.Call(ctx, "files.write", map[string]any{
			"worktree":     WorktreeSelector(worktreeID),
			"relativePath": relPath,
			"content":      content,
		}, &res)
		if err == nil {
			res.Written = true
		}
		return &res, err
	}
	params := map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
		"content":      content,
	}
	if expectedHash != "" || expectedMtimeMs > 0 {
		pre := map[string]any{}
		if expectedHash != "" {
			pre["hash"] = expectedHash
		}
		if expectedMtimeMs > 0 {
			pre["mtimeMs"] = expectedMtimeMs
		}
		params["diskPrecondition"] = pre
	}
	var res FileWriteResult
	if err := c.Call(ctx, "files.writeIfUnchanged", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) FilesCreateFile(ctx context.Context, worktreeID, relPath, content string) error {
	return c.Call(ctx, "files.createFile", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
		"content":      content,
	}, nil)
}

func (c *Client) FilesCreateDir(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "files.createDir", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
	}, nil)
}

func (c *Client) FilesRename(ctx context.Context, worktreeID, oldPath, newPath string) error {
	return c.Call(ctx, "files.rename", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"oldPath":  oldPath,
		"newPath":  newPath,
	}, nil)
}

func (c *Client) FilesDelete(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "files.delete", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
	}, nil)
}

func (c *Client) FilesSearchPaths(ctx context.Context, worktreeID, query string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 50
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "files.searchPaths", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"query":    query,
		"limit":    limit,
		"mode":     "quick-open",
	}, &raw); err != nil {
		return nil, err
	}
	var res struct {
		Paths []string `json:"paths"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(raw, &res); err == nil {
		if len(res.Paths) > 0 {
			return res.Paths, nil
		}
		if len(res.Files) > 0 {
			return res.Files, nil
		}
	}
	var direct []string
	_ = json.Unmarshal(raw, &direct)
	return direct, nil
}

type SearchMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column,omitempty"`
	Text   string `json:"text"`
}

func (c *Client) FilesSearch(ctx context.Context, worktreeID, query string, limit int) ([]SearchMatch, error) {
	if limit <= 0 {
		limit = 100
	}
	var res struct {
		Matches []SearchMatch `json:"matches"`
	}
	if err := c.Call(ctx, "files.search", map[string]any{
		"worktree":   WorktreeSelector(worktreeID),
		"query":      query,
		"maxResults": limit,
	}, &res); err != nil {
		return nil, err
	}
	return res.Matches, nil
}

type ResolvedTerminalPath struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Col  int    `json:"col,omitempty"`
}

func (c *Client) FilesResolveTerminalPath(ctx context.Context, worktreeID, rawLink string) (*ResolvedTerminalPath, error) {
	var res ResolvedTerminalPath
	if err := c.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"path":     rawLink,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Git domain

type GitStatusEntry struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // "M" | "A" | "D" | "?" | "U" | "R"
	Area    string `json:"area"`   // "staged" | "unstaged" | "untracked" | "conflicted"
	OldPath string `json:"oldPath,omitempty"`
}

type GitStatusResult struct {
	Branch  string           `json:"branch"`
	Ahead   int              `json:"ahead,omitempty"`
	Behind  int              `json:"behind,omitempty"`
	Entries []GitStatusEntry `json:"entries"`
}

func (c *Client) GitStatus(ctx context.Context, worktreeID string) (*GitStatusResult, error) {
	var res GitStatusResult
	if err := c.Call(ctx, "git.status", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) GitLocalBranches(ctx context.Context, worktreeID string) ([]string, error) {
	var res struct {
		Branches []string `json:"branches"`
	}
	if err := c.Call(ctx, "git.localBranches", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res); err != nil {
		return nil, err
	}
	return res.Branches, nil
}

func (c *Client) GitSwitchBranch(ctx context.Context, worktreeID, branch string) error {
	return c.Call(ctx, "git.switchBranch", map[string]any{"worktree": WorktreeSelector(worktreeID), "branch": branch}, nil)
}

func (c *Client) GitCreateBranch(ctx context.Context, worktreeID, branch string) error {
	return c.Call(ctx, "git.createBranch", map[string]any{"worktree": WorktreeSelector(worktreeID), "branch": branch}, nil)
}

func (c *Client) GitStage(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "git.stage", map[string]any{"worktree": WorktreeSelector(worktreeID), "filePath": relPath}, nil)
}

func (c *Client) GitUnstage(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "git.unstage", map[string]any{"worktree": WorktreeSelector(worktreeID), "filePath": relPath}, nil)
}

func (c *Client) GitDiscard(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "git.discard", map[string]any{"worktree": WorktreeSelector(worktreeID), "filePath": relPath}, nil)
}

func (c *Client) GitCommit(ctx context.Context, worktreeID, message string) error {
	return c.Call(ctx, "git.commit", map[string]any{"worktree": WorktreeSelector(worktreeID), "message": message}, nil)
}

func (c *Client) GitPush(ctx context.Context, worktreeID string) error {
	return c.Call(ctx, "git.push", map[string]any{"worktree": WorktreeSelector(worktreeID)}, nil)
}

func (c *Client) GitPull(ctx context.Context, worktreeID string) error {
	return c.Call(ctx, "git.pull", map[string]any{"worktree": WorktreeSelector(worktreeID)}, nil)
}

func (c *Client) GitGenerateCommitMessage(ctx context.Context, worktreeID string) (string, error) {
	var res struct {
		Message string `json:"message"`
	}
	if err := c.Call(ctx, "git.generateCommitMessage", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res); err != nil {
		return "", err
	}
	return res.Message, nil
}

// GitDiffResult mirrors ref/orca/src/shared/git/diff/git-diff-compare-types.ts:47-75.
type GitDiffResult struct {
	Kind                  string `json:"kind"` // "text" | "binary"
	OriginalContent       string `json:"originalContent,omitempty"`
	ModifiedContent       string `json:"modifiedContent,omitempty"`
	OriginalIsBinary      bool   `json:"originalIsBinary,omitempty"`
	ModifiedIsBinary      bool   `json:"modifiedIsBinary,omitempty"`
	TooLarge              bool   `json:"tooLarge,omitempty"`
	TooLargeForConnection bool   `json:"tooLargeForConnection,omitempty"`
	SizeBytes             int64  `json:"sizeBytes,omitempty"`
}

func (c *Client) GitDiff(ctx context.Context, worktreeID, relPath string, staged bool) (*GitDiffResult, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"filePath": relPath,
		"staged":   staged,
	}
	var res GitDiffResult
	if err := c.Call(ctx, "git.diff", params, &res); err != nil {
		return nil, err
	}
	if res.Kind == "binary" && res.TooLargeForConnection && c.Local != nil {
		var localRes GitDiffResult
		if lerr := c.Local.Call(ctx, "git.diff", params, &localRes); lerr == nil {
			return &localRes, nil
		}
	}
	return &res, nil
}

func (c *Client) GitBranchDiff(ctx context.Context, worktreeID, hostKind, baseBranch, relPath string) (*GitDiffResult, error) {
	if hostKind == "ssh" {
		return nil, errors.New("git.branchDiff is unavailable on SSH remote worktrees; use git.diff or git.commitDiff")
	}
	params := map[string]any{
		"worktree":   WorktreeSelector(worktreeID),
		"baseBranch": baseBranch,
		"filePath":   relPath,
	}
	var res GitDiffResult
	if err := c.Call(ctx, "git.branchDiff", params, &res); err != nil {
		return nil, err
	}
	if res.Kind == "binary" && res.TooLargeForConnection && c.Local != nil {
		var localRes GitDiffResult
		if lerr := c.Local.Call(ctx, "git.branchDiff", params, &localRes); lerr == nil {
			return &localRes, nil
		}
	}
	return &res, nil
}

func (c *Client) GitCommitDiff(ctx context.Context, worktreeID, commitHash, relPath string) (*GitDiffResult, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"commit":   commitHash,
		"filePath": relPath,
	}
	var res GitDiffResult
	if err := c.Call(ctx, "git.commitDiff", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
