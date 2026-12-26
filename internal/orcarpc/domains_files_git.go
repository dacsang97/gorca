package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
)

// DiskBaselineSignature matches ref/orca/src/shared/file-write/disk-baseline-signature.ts
// (dual FNV-1a lanes over UTF-16 code units + UTF-16 length).
func DiskBaselineSignature(content string) string {
	var hashA uint32 = 2166136261
	var hashB uint32 = 84696351
	units := utf16.Encode([]rune(content))
	for _, code := range units {
		c := uint32(code)
		hashA ^= c
		hashA *= 16777619
		hashB = (hashB ^ c) * 1099511627
	}
	return fmt.Sprintf("%x-%x-%x", hashA, hashB, len(units))
}

// DirEntry matches ref/orca/src/shared/file-listing/directory-entry.ts (`name`, `isDirectory`, `isSymlink`).
type DirEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	IsDirectory bool   `json:"isDirectory"`
	IsDir       bool   `json:"isDir,omitempty"` // legacy/test compatibility alias
	IsSymlink   bool   `json:"isSymlink"`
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

type FileWatchEvent struct {
	Type           string            `json:"type"`
	SubscriptionID string            `json:"subscriptionId"`
	WorktreePath   string            `json:"worktreePath"`
	Events         []FileWatchChange `json:"events"`
}

type FileWatchChange struct {
	Kind string `json:"kind"`
	Path string `json:"absolutePath"`
}

// FilesWatch calls handle serially for the lifetime of a worktree watch.
func (c *Client) FilesWatch(ctx context.Context, worktreeID string, handle func(FileWatchEvent)) {
	ws := c.WS
	if ws == nil {
		return
	}
	// Keep listening briefly on teardown: the server can allocate a lease before
	// the first frame telling us which subscription to unwatch.
	streamCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	var events <-chan json.RawMessage
	for ctx.Err() == nil {
		var err error
		events, err = ws.Subscribe(streamCtx, "files.watch", map[string]string{"worktree": WorktreeSelector(worktreeID)})
		if err == nil {
			break
		}
		if ws.IsConnected() {
			return
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
		case <-ws.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		timer.Stop()
	}
	if events == nil {
		return
	}
	var id string
	for {
		select {
		case raw, ok := <-events:
			if !ok {
				return
			}
			var event FileWatchEvent
			if json.Unmarshal(raw, &event) != nil {
				continue
			}
			if event.SubscriptionID != "" {
				id = event.SubscriptionID
			}
			if event.Type == "ready" || event.Type == "changed" {
				handle(event)
			}
		case <-ctx.Done():
			cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for id == "" {
				select {
				case raw, ok := <-events:
					if !ok {
						return
					}
					var event FileWatchEvent
					if json.Unmarshal(raw, &event) == nil {
						id = event.SubscriptionID
					}
				case <-cleanup.Done():
					return
				}
			}
			stop()
			_ = ws.Call(cleanup, "files.unwatch", map[string]string{"subscriptionId": id}, nil)
			return
		}
	}
}

type FileReadResult struct {
	Worktree     string `json:"worktree,omitempty"`
	RelativePath string `json:"relativePath,omitempty"`
	Content      string `json:"content"`
	Truncated    bool   `json:"truncated,omitempty"`
	ByteLength   int64  `json:"byteLength,omitempty"`
	Size         int64  `json:"size,omitempty"`
	IsBinary     bool   `json:"isBinary,omitempty"`
	Encoding     string `json:"encoding,omitempty"` // "utf-16le" | "utf-16be"; empty means UTF-8
}

func (r FileReadResult) EffectiveSize() int64 {
	if r.ByteLength > 0 {
		return r.ByteLength
	}
	if r.Size > 0 {
		return r.Size
	}
	return int64(len(r.Content))
}

func (r FileReadResult) BaselineSignature() string {
	return DiskBaselineSignature(r.Content)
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
	OK           bool   `json:"ok,omitempty"`
	Unchanged    bool   `json:"unchanged,omitempty"`
	DiskConflict string `json:"diskConflict,omitempty"` // "changed" | "missing" | "not-utf8"
	Written      bool   `json:"written,omitempty"`
	Conflict     bool   `json:"conflict,omitempty"`
	Signature    string `json:"-"`
}

// FilesWriteIfUnchanged saves file content only if disk state matches expectedSignature.
// Passing expectedSignature == "" performs a direct files.write overwrite.
func (c *Client) FilesWriteIfUnchanged(ctx context.Context, worktreeID, relPath, content, expectedSignature string, _ int64) (*FileWriteResult, error) {
	newSig := DiskBaselineSignature(content)
	if expectedSignature == "" {
		err := c.Call(ctx, "files.write", map[string]any{
			"worktree":                WorktreeSelector(worktreeID),
			"relativePath":            relPath,
			"content":                 content,
			"expectedExecutionHostId": "local",
		}, nil)
		if err != nil {
			return nil, err
		}
		return &FileWriteResult{OK: true, Written: true, Signature: newSig}, nil
	}
	var res FileWriteResult
	if err := c.Call(ctx, "files.writeIfUnchanged", map[string]any{
		"worktree":                WorktreeSelector(worktreeID),
		"relativePath":            relPath,
		"content":                 content,
		"expectedExecutionHostId": "local",
		"diskPrecondition": map[string]any{
			"expectedSignature": expectedSignature,
		},
	}, &res); err != nil {
		return nil, err
	}
	res.Written = res.OK
	res.Conflict = res.DiskConflict != ""
	if res.OK {
		res.Signature = newSig
	}
	return &res, nil
}

func (c *Client) FilesCreateFile(ctx context.Context, worktreeID, relPath, content string) error {
	if err := c.Call(ctx, "files.createFile", map[string]any{
		"worktree":                WorktreeSelector(worktreeID),
		"relativePath":            relPath,
		"expectedExecutionHostId": "local",
	}, nil); err != nil {
		return err
	}
	if content != "" {
		return c.Call(ctx, "files.write", map[string]any{
			"worktree":                WorktreeSelector(worktreeID),
			"relativePath":            relPath,
			"content":                 content,
			"expectedExecutionHostId": "local",
		}, nil)
	}
	return nil
}

func (c *Client) FilesCreateDir(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "files.createDir", map[string]any{
		"worktree":                WorktreeSelector(worktreeID),
		"relativePath":            relPath,
		"expectedExecutionHostId": "local",
	}, nil)
}

const FilesRenameNoClobberCapability = "gorca.files.rename-no-clobber.v1"

// FilesRenameNoClobber never falls back to a legacy RPC that may overwrite.
func (c *Client) FilesRenameNoClobber(ctx context.Context, worktreeID, oldRelPath, newRelPath string) error {
	err := c.Call(ctx, "files.renameNoClobber", map[string]any{
		"worktree":                WorktreeSelector(worktreeID),
		"oldRelativePath":         oldRelPath,
		"newRelativePath":         newRelPath,
		"expectedExecutionHostId": "local",
	}, nil)
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == "method_not_found" {
		return errors.New("safe rename is not supported by this server")
	}
	return err
}

func (c *Client) FilesDelete(ctx context.Context, worktreeID, relPath string) error {
	return c.Call(ctx, "files.delete", map[string]any{
		"worktree":                WorktreeSelector(worktreeID),
		"relativePath":            relPath,
		"expectedExecutionHostId": "local",
	}, nil)
}

// FilesSearchPaths searches file paths in worktree (Orca enforces limit 1..32).
func (c *Client) FilesSearchPaths(ctx context.Context, worktreeID, query string, limit int) ([]string, error) {
	if limit <= 0 || limit > 32 {
		limit = 32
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
	var structured struct {
		Files []struct {
			RelativePath string `json:"relativePath"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &structured); err == nil && len(structured.Files) > 0 {
		out := make([]string, 0, len(structured.Files))
		for _, f := range structured.Files {
			if f.RelativePath != "" {
				out = append(out, f.RelativePath)
			}
		}
		return out, nil
	}
	var fallback struct {
		Paths []string `json:"paths"`
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(raw, &fallback); err == nil {
		if len(fallback.Paths) > 0 {
			return fallback.Paths, nil
		}
		if len(fallback.Files) > 0 {
			return fallback.Files, nil
		}
	}
	return nil, nil
}

type SearchMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column,omitempty"`
	Text   string `json:"text"`
}

// FilesSearch executes ripgrep search in worktree and flattens Orca's SearchResult.
func (c *Client) FilesSearch(ctx context.Context, worktreeID, query string, limit int) ([]SearchMatch, error) {
	if limit <= 0 {
		limit = 100
	}
	var res struct {
		Files []struct {
			RelativePath string `json:"relativePath"`
			FilePath     string `json:"filePath"`
			Matches      []struct {
				Line        int    `json:"line"`
				Column      int    `json:"column"`
				LineContent string `json:"lineContent"`
			} `json:"matches"`
		} `json:"files"`
	}
	if err := c.Call(ctx, "files.search", map[string]any{
		"worktree":   WorktreeSelector(worktreeID),
		"query":      query,
		"maxResults": limit,
	}, &res); err != nil {
		return nil, err
	}
	out := make([]SearchMatch, 0, len(res.Files)*2)
	for _, f := range res.Files {
		fp := f.RelativePath
		if fp == "" {
			fp = f.FilePath
		}
		for _, m := range f.Matches {
			out = append(out, SearchMatch{
				Path:   fp,
				Line:   m.Line,
				Column: m.Column,
				Text:   m.LineContent,
			})
		}
	}
	return out, nil
}

type ResolvedTerminalPath struct {
	Worktree     string              `json:"worktree,omitempty"`
	RelativePath string              `json:"relativePath,omitempty"`
	AbsolutePath string              `json:"absolutePath,omitempty"`
	Exists       bool                `json:"exists,omitempty"`
	IsDirectory  bool                `json:"isDirectory,omitempty"`
	Line         int                 `json:"line,omitempty"`
	Col          int                 `json:"col,omitempty"`
	OpenTarget   *TerminalOpenTarget `json:"openTarget,omitempty"`
}

// TerminalOpenTarget says how to read a resolved terminal path. A file outside
// every workspace is "absolute-file" and is read through its read-only grant.
type TerminalOpenTarget struct {
	Kind         string `json:"kind,omitempty"` // "worktree-file" | "absolute-file"
	AbsolutePath string `json:"absolutePath,omitempty"`
	GrantID      string `json:"grantId,omitempty"`
	ReadOnly     bool   `json:"readOnly,omitempty"`
}

// FilePreviewResult is a file read for display: base64 bytes for images and
// PDFs (IsBinary with MimeType), text otherwise, or empty for other binaries.
type FilePreviewResult struct {
	Content    string `json:"content"`
	IsBinary   bool   `json:"isBinary,omitempty"`
	IsImage    bool   `json:"isImage,omitempty"`
	MimeType   string `json:"mimeType,omitempty"`
	ByteLength int64  `json:"byteLength,omitempty"`
}

// Bytes decodes a binary preview's base64 content.
func (r FilePreviewResult) Bytes() ([]byte, error) {
	return base64.StdEncoding.DecodeString(r.Content)
}

func (c *Client) FilesReadPreview(ctx context.Context, worktreeID, relPath string) (*FilePreviewResult, error) {
	var res FilePreviewResult
	if err := c.Call(ctx, "files.readPreview", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relPath,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// FilesReadTerminalArtifactPreview reads a file outside every workspace through
// the read-only grant files.resolveTerminalPath minted for it.
func (c *Client) FilesReadTerminalArtifactPreview(ctx context.Context, worktreeID, grantID, absPath string) (*FilePreviewResult, error) {
	var res FilePreviewResult
	if err := c.Call(ctx, "files.readTerminalArtifactPreview", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"grantId":      grantID,
		"absolutePath": absPath,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) FilesResolveTerminalPath(ctx context.Context, worktreeID, terminalHandle, rawLink string) (*ResolvedTerminalPath, error) {
	var res ResolvedTerminalPath
	params := map[string]any{"worktree": WorktreeSelector(worktreeID), "pathText": rawLink}
	if terminalHandle != "" {
		params["terminal"] = terminalHandle
	}
	if err := c.Call(ctx, "files.resolveTerminalPath", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Git domain

type GitStatusEntry struct {
	Path           string `json:"path"`
	Status         string `json:"status"` // "modified" | "added" | "deleted" | "renamed" | "untracked" | "copied"
	Area           string `json:"area"`   // "staged" | "unstaged" | "untracked"
	OldPath        string `json:"oldPath,omitempty"`
	ConflictKind   string `json:"conflictKind,omitempty"`
	ConflictStatus string `json:"conflictStatus,omitempty"`
}

// ShortMark normalizes Orca's full status words into compact 1-letter git marks.
func (e GitStatusEntry) ShortMark() string {
	if e.ConflictKind != "" || e.ConflictStatus != "" {
		return "U"
	}
	switch strings.ToLower(strings.TrimSpace(e.Status)) {
	case "modified", "m":
		return "M"
	case "added", "a":
		return "A"
	case "deleted", "d":
		return "D"
	case "renamed", "r":
		return "R"
	case "copied", "c":
		return "C"
	case "untracked", "?":
		return "?"
	case "u", "conflicted":
		return "U"
	default:
		if len(e.Status) > 0 {
			return strings.ToUpper(e.Status[:1])
		}
		return "M"
	}
}

type GitUpstreamStatus struct {
	HasUpstream  bool   `json:"hasUpstream"`
	UpstreamName string `json:"upstreamName,omitempty"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
}

type GitStatusResult struct {
	Branch         string             `json:"branch"`
	Head           string             `json:"head,omitempty"`
	Ahead          int                `json:"ahead,omitempty"`
	Behind         int                `json:"behind,omitempty"`
	UpstreamStatus *GitUpstreamStatus `json:"upstreamStatus,omitempty"`
	Entries        []GitStatusEntry   `json:"entries"`
	ReadError      string             `json:"readError,omitempty"`
}

func (r *GitStatusResult) AheadCount() int {
	if r == nil {
		return 0
	}
	if r.UpstreamStatus != nil {
		return r.UpstreamStatus.Ahead
	}
	return r.Ahead
}

func (r *GitStatusResult) BehindCount() int {
	if r == nil {
		return 0
	}
	if r.UpstreamStatus != nil {
		return r.UpstreamStatus.Behind
	}
	return r.Behind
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
	return c.Call(ctx, "git.switchBranch", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"target": map[string]any{
			"kind": "local",
			"name": branch,
		},
	}, nil)
}

// GitCreateBranch creates and switches to a new branch from HEAD via git.switchBranch (kind="new").
func (c *Client) GitCreateBranch(ctx context.Context, worktreeID, branch string) error {
	return c.Call(ctx, "git.switchBranch", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"target": map[string]any{
			"kind": "new",
			"name": branch,
		},
	}, nil)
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

func (c *Client) GitPull(ctx context.Context, worktreeID string) (bool, error) {
	var res struct {
		AutostashConflict bool `json:"autostashConflict"`
	}
	err := c.Call(ctx, "git.pull", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res)
	return res.AutostashConflict, err
}

func (c *Client) GitGenerateCommitMessage(ctx context.Context, worktreeID string) (string, error) {
	var res struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Error   string `json:"error,omitempty"`
	}
	if err := c.Call(ctx, "git.generateCommitMessage", map[string]any{"worktree": WorktreeSelector(worktreeID)}, &res); err != nil {
		return "", err
	}
	if !res.Success && res.Message == "" {
		if res.Error != "" {
			return "", errors.New(res.Error)
		}
		return "", errors.New("commit message generation failed")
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
	var cmp struct {
		Summary struct {
			HeadOid   string `json:"headOid"`
			MergeBase string `json:"mergeBase"`
		} `json:"summary"`
	}
	if err := c.Call(ctx, "git.branchCompare", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"baseRef":  baseBranch,
	}, &cmp); err != nil {
		return nil, err
	}
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"filePath": relPath,
		"compare": map[string]any{
			"baseRef":   baseBranch,
			"headOid":   cmp.Summary.HeadOid,
			"mergeBase": cmp.Summary.MergeBase,
		},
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

func (c *Client) GitCommitDiff(ctx context.Context, worktreeID, commitOid, relPath string) (*GitDiffResult, error) {
	params := map[string]any{
		"worktree":  WorktreeSelector(worktreeID),
		"commitOid": commitOid,
		"filePath":  relPath,
	}
	var res GitDiffResult
	if err := c.Call(ctx, "git.commitDiff", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
