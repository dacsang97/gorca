package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

type TerminalInfo struct {
	Handle           string  `json:"handle"`
	PtyID            string  `json:"ptyId,omitempty"`
	IncarnationID    string  `json:"incarnationId,omitempty"`
	PID              *uint32 `json:"pid,omitempty"`
	PIDStartIdentity string  `json:"pidStartIdentity,omitempty"`
	StartedAtMS      int64   `json:"startedAtMs,omitempty"`
	TabID            string  `json:"tabId,omitempty"`
	LeafID           string  `json:"leafId,omitempty"`
	WorktreeID       string  `json:"worktreeId,omitempty"`
	Title            string  `json:"title,omitempty"`
	Cwd              string  `json:"cwd,omitempty"`
	WorktreePath     string  `json:"worktreePath,omitempty"`
	Shell            string  `json:"shell,omitempty"`
	Command          string  `json:"command,omitempty"`
	ExecutionHostID  string  `json:"executionHostId,omitempty"`
	AgentIdentity    string  `json:"agentIdentity,omitempty"`
	LaunchAgent      string  `json:"launchAgent,omitempty"`
	Connected        bool    `json:"connected,omitempty"`
}

func (t TerminalInfo) DisplayCwd() string {
	if t.Cwd != "" {
		return t.Cwd
	}
	return t.WorktreePath
}

type TerminalCreateParams struct {
	Worktree    string            `json:"worktree,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	Shell       string            `json:"shell,omitempty"`
	Cols        int               `json:"cols,omitempty"`
	Rows        int               `json:"rows,omitempty"`
	Title       string            `json:"title,omitempty"`
	Command     string            `json:"command,omitempty"`
	LaunchAgent string            `json:"launchAgent,omitempty"`
	TabID       string            `json:"tabId,omitempty"`
	LeafID      string            `json:"leafId,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
}

func (c *Client) TerminalList(ctx context.Context, worktreeID string) ([]TerminalInfo, error) {
	// Layout hydration needs terminal handles, not screen contents or render layouts.
	params := map[string]any{"includePreview": false, "includeVisualLayouts": false}
	if worktreeID != "" {
		params["worktree"] = WorktreeSelector(worktreeID)
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "terminal.list", params, &raw); err != nil {
		return nil, err
	}
	var direct []TerminalInfo
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Terminals []TerminalInfo `json:"terminals"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Terminals, nil
}

func (c *Client) TerminalShow(ctx context.Context, handle string) (*TerminalInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "terminal.show", map[string]any{"terminal": handle}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Terminal *TerminalInfo `json:"terminal"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Terminal != nil && wrapped.Terminal.Handle != "" {
		return wrapped.Terminal, nil
	}
	var res TerminalInfo
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) TerminalCreate(ctx context.Context, params TerminalCreateParams) (*TerminalInfo, error) {
	if params.Worktree != "" {
		params.Worktree = WorktreeSelector(params.Worktree)
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "terminal.create", params, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Terminal *TerminalInfo `json:"terminal"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Terminal != nil && wrapped.Terminal.Handle != "" {
		return wrapped.Terminal, nil
	}
	var res TerminalInfo
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) TerminalSplit(ctx context.Context, handle, direction string) (*TerminalInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "terminal.split", map[string]any{
		"terminal":  handle,
		"direction": direction,
	}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Split *TerminalInfo `json:"split"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Split != nil && wrapped.Split.Handle != "" {
		return wrapped.Split, nil
	}
	var res TerminalInfo
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) TerminalClose(ctx context.Context, handle string) error {
	return c.Call(ctx, "terminal.close", map[string]any{"terminal": handle}, nil)
}

func (c *Client) TerminalRename(ctx context.Context, handle, title string) error {
	return c.Call(ctx, "terminal.rename", map[string]any{"terminal": handle, "title": title}, nil)
}

func (c *Client) TerminalClearBuffer(ctx context.Context, handle string) error {
	return c.Call(ctx, "terminal.clearBuffer", map[string]any{"terminal": handle}, nil)
}

func (c *Client) TerminalRestoreFit(ctx context.Context, handle string, viewport *ViewportSize) (bool, error) {
	params := map[string]any{"terminal": handle}
	if viewport != nil && viewport.Cols > 0 && viewport.Rows > 0 {
		params["viewport"] = viewport
	}
	var out struct {
		Restored bool `json:"restored"`
	}
	if err := c.Call(ctx, "terminal.restoreFit", params, &out); err != nil {
		return false, err
	}
	return out.Restored, nil
}

func (c *Client) TerminalRestoreAllFits(ctx context.Context) (bool, error) {
	var out struct {
		Restored bool `json:"restored"`
	}
	if err := c.Call(ctx, "terminal.restoreFit", map[string]any{"terminal": "*", "all": true}, &out); err != nil {
		return false, err
	}
	return out.Restored, nil
}

const clipboardMaxBase64ChunkChars = 512 * 1024 // Orca clipboard-params.ts limit (multiple of 4)

// ClipboardSaveImageAsTempFile saves pasted clipboard PNG/JPEG bytes to a temp path outside
// the git worktree, automatically falling back to chunked upload when base64 exceeds 512 KiB chars.
func (c *Client) ClipboardSaveImageAsTempFile(ctx context.Context, data []byte, _ string) (string, error) {
	b64 := base64.StdEncoding.EncodeToString(data)
	if len(b64) <= clipboardMaxBase64ChunkChars {
		var savedPath string
		err := c.Call(ctx, "clipboard.saveImageAsTempFile", map[string]any{
			"contentBase64": b64,
		}, &savedPath)
		return savedPath, err
	}
	var started struct {
		UploadID string `json:"uploadId"`
	}
	if err := c.Call(ctx, "clipboard.startImageUpload", map[string]any{
		"expectedBase64Length": len(b64),
	}, &started); err != nil {
		return "", err
	}
	const chunkChars = 256 * 1024 // multiple of 4
	for off := 0; off < len(b64); off += chunkChars {
		end := off + chunkChars
		if end > len(b64) {
			end = len(b64)
		}
		if err := c.Call(ctx, "clipboard.appendImageUploadChunk", map[string]any{
			"uploadId":      started.UploadID,
			"offset":        off,
			"contentBase64": b64[off:end],
		}, nil); err != nil {
			_ = c.Call(ctx, "clipboard.abortImageUpload", map[string]any{"uploadId": started.UploadID}, nil)
			return "", err
		}
	}
	var savedPath string
	if err := c.Call(ctx, "clipboard.commitImageUpload", map[string]any{
		"uploadId": started.UploadID,
	}, &savedPath); err != nil {
		return "", err
	}
	return savedPath, nil
}
