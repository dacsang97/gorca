package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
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
	PaneKey          string  `json:"paneKey,omitempty"`
	WorktreeID       string  `json:"worktreeId,omitempty"`
	Title            string  `json:"title,omitempty"`
	CustomTitle      string  `json:"customTitle,omitempty"`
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

// MaxTerminalAttachmentBytes fits the clipboard upload budget on both Go and Electron hosts.
const MaxTerminalAttachmentBytes = 18 << 20

// StageTerminalAttachment stores a named file on the runtime host using Orca's
// clipboard upload protocol. The returned path is on the terminal's host.
func (c *Client) StageTerminalAttachment(ctx context.Context, data []byte, name string) (string, error) {
	if len(data) > MaxTerminalAttachmentBytes {
		return "", fmt.Errorf("terminal attachment exceeds %d MiB", MaxTerminalAttachmentBytes>>20)
	}
	var started struct {
		UploadID string `json:"uploadId"`
	}
	encoding := base64.StdEncoding
	if err := c.Call(ctx, "clipboard.startImageUpload", map[string]any{
		"expectedBase64Length": encoding.EncodedLen(len(data)),
		"fileName":             name,
	}, &started); err != nil {
		return "", err
	}
	const chunkBytes = 192 * 1024 // divisible by 3: only the final chunk may pad
	for off := 0; off < len(data); off += chunkBytes {
		if err := c.Call(ctx, "clipboard.appendImageUploadChunk", map[string]any{
			"uploadId":      started.UploadID,
			"offset":        encoding.EncodedLen(off),
			"contentBase64": encoding.EncodeToString(data[off:min(off+chunkBytes, len(data))]),
		}, nil); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_ = c.Call(cleanup, "clipboard.abortImageUpload", map[string]any{"uploadId": started.UploadID}, nil)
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
