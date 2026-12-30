package orcarpc

import "context"

// HostDirEntry is a file or folder of a host, as its path is written there.
type HostDirEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDirectory bool   `json:"isDirectory"`
	IsGitRepo   bool   `json:"isGitRepo,omitempty"`
}

// HostDir is a folder of a host.
type HostDir struct {
	Path    string         `json:"path"`
	Entries []HostDirEntry `json:"entries"`
	// Truncated reports that the folder holds more than Entries.
	Truncated bool `json:"truncated,omitempty"`
}

// BrowseServerDir lists a folder of the host; an empty path is its home folder.
func (c *Client) BrowseServerDir(ctx context.Context, path string) (*HostDir, error) {
	var dir HostDir
	if err := c.Call(ctx, "files.browseServerDir", map[string]any{"path": path, "markGitRepos": true}, &dir); err != nil {
		return nil, err
	}
	return &dir, nil
}
