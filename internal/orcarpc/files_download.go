package orcarpc

import (
	"context"
	"errors"
	"io"
	"time"
)

// HostFile names a file on the host: one of a worktree by its relative path or, with a GrantID, one
// outside every workspace by its absolute path and the grant files.resolveTerminalPath gave for it.
type HostFile struct {
	WorktreeID, RelativePath string
	AbsolutePath, GrantID    string
}

const (
	// downloadChunkBytes is how much of a file one read asks for, as Orca does.
	downloadChunkBytes   = 384 * 1024
	downloadChunkTimeout = time.Minute
)

var errDownloadStalled = errors.New("the download stopped before the end of the file")

// FilesDownload writes a file of the host to w, whatever its size.
func (c *Client) FilesDownload(ctx context.Context, f HostFile, w io.Writer) error {
	method := "files.readChunk"
	params := map[string]any{"worktree": WorktreeSelector(f.WorktreeID), "length": downloadChunkBytes}
	if f.GrantID != "" {
		method = "files.readTerminalArtifactChunk"
		params["grantId"], params["absolutePath"] = f.GrantID, f.AbsolutePath
	} else {
		params["relativePath"] = f.RelativePath
	}
	for offset := int64(0); ; {
		params["offset"] = offset
		var chunk struct {
			Content []byte `json:"contentBase64"`
			EOF     bool   `json:"eof"`
		}
		readCtx, cancel := context.WithTimeout(ctx, downloadChunkTimeout)
		err := c.Call(readCtx, method, params, &chunk)
		cancel()
		if err != nil {
			return err
		}
		if _, err := w.Write(chunk.Content); err != nil {
			return err
		}
		if chunk.EOF {
			return nil
		}
		if len(chunk.Content) == 0 {
			return errDownloadStalled
		}
		offset += int64(len(chunk.Content))
	}
}
