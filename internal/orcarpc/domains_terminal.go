package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

type TerminalInfo struct {
	Handle        string `json:"handle"`
	ID            string `json:"id,omitempty"`
	WorktreeID    string `json:"worktreeId,omitempty"`
	Title         string `json:"title,omitempty"`
	Cwd           string `json:"cwd,omitempty"`
	Cols          int    `json:"cols,omitempty"`
	Rows          int    `json:"rows,omitempty"`
	Command       string `json:"command,omitempty"`
	ExecutionHost string `json:"executionHost,omitempty"`
	AgentID       string `json:"agentId,omitempty"`
}

type TerminalCreateParams struct {
	Worktree      string            `json:"worktree,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	Title         string            `json:"title,omitempty"`
	Command       string            `json:"command,omitempty"`
	Cols          int               `json:"cols,omitempty"`
	Rows          int               `json:"rows,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	ExecutionHost string            `json:"executionHost,omitempty"`
}

func (c *Client) TerminalList(ctx context.Context, worktreeID string) ([]TerminalInfo, error) {
	params := map[string]any{}
	if worktreeID != "" {
		params["worktree"] = worktreeID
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
	var res TerminalInfo
	if err := c.Call(ctx, "terminal.show", map[string]any{"terminal": handle}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) TerminalCreate(ctx context.Context, params TerminalCreateParams) (*TerminalInfo, error) {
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
	var res TerminalInfo
	if err := c.Call(ctx, "terminal.split", map[string]any{
		"terminal":  handle,
		"direction": direction,
	}, &res); err != nil {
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

// ClipboardSaveImageResult is returned by clipboard.saveImageAsTempFile (keeps git worktrees clean).
type ClipboardSaveImageResult struct {
	Path string `json:"path"`
}

const clipboardSingleShotLimitBytes = 512 * 1024

// ClipboardSaveImageAsTempFile saves pasted clipboard PNG/JPEG bytes to a temp path outside
// the git worktree, automatically falling back to chunked upload for images > 512 KiB.
func (c *Client) ClipboardSaveImageAsTempFile(ctx context.Context, data []byte, mimeType string) (string, error) {
	if mimeType == "" {
		mimeType = "image/png"
	}
	if len(data) <= clipboardSingleShotLimitBytes {
		var res ClipboardSaveImageResult
		err := c.Call(ctx, "clipboard.saveImageAsTempFile", map[string]any{
			"base64":   base64.StdEncoding.EncodeToString(data),
			"mimeType": mimeType,
		}, &res)
		return res.Path, err
	}
	var started struct {
		UploadID string `json:"uploadId"`
	}
	if err := c.Call(ctx, "clipboard.startImageUpload", map[string]any{
		"mimeType":  mimeType,
		"totalSize": len(data),
	}, &started); err != nil {
		return "", err
	}
	const chunkSize = 256 * 1024
	for off := 0; off < len(data); off += chunkSize {
		end := off + chunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := c.Call(ctx, "clipboard.appendImageUploadChunk", map[string]any{
			"uploadId": started.UploadID,
			"chunk":    base64.StdEncoding.EncodeToString(data[off:end]),
		}, nil); err != nil {
			_ = c.Call(ctx, "clipboard.abortImageUpload", map[string]any{"uploadId": started.UploadID}, nil)
			return "", err
		}
	}
	var committed ClipboardSaveImageResult
	if err := c.Call(ctx, "clipboard.commitImageUpload", map[string]any{
		"uploadId": started.UploadID,
	}, &committed); err != nil {
		return "", err
	}
	return committed.Path, nil
}
