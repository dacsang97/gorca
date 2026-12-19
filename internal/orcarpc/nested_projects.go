package orcarpc

import (
	"context"
	"errors"
	"strings"
)

type NestedScanParams struct {
	ParentPath string `json:"parentPath"`
}

type NestedScanResult struct {
	Repos []RepoInfo `json:"repos"`
}

// NestedImportParams describes membership changes on a registered parent.
// Paths adds folders, DetachIDs unlinks them and Order names existing members.
type NestedImportParams struct {
	ParentID   string   `json:"parentId"`
	Paths      []string `json:"paths,omitempty"`
	DetachIDs  []string `json:"detachIds,omitempty"`
	Order      []string `json:"order,omitempty"`
	CreateName string   `json:"createName,omitempty"`
	InitGit    bool     `json:"initGit,omitempty"`
	CloneURL   string   `json:"cloneUrl,omitempty"`
}

type NestedImportResult struct {
	Repos []RepoInfo `json:"repos"`
}

func (c *Client) ScanNested(ctx context.Context, path string) ([]RepoInfo, error) {
	var out NestedScanResult
	err := c.Call(ctx, "projectGroup.scanNested", NestedScanParams{ParentPath: path}, &out)
	return out.Repos, err
}

func (c *Client) ImportNested(ctx context.Context, params NestedImportParams) ([]RepoInfo, error) {
	var out NestedImportResult
	if err := c.Call(ctx, "projectGroup.importNested", params, &out); err != nil {
		return nil, err
	}
	if out.Repos == nil {
		return nil, errors.New("this host did not confirm workspace membership. Update GOrca on the host and try again")
	}
	return out.Repos, nil
}

func (c *Client) RenameProject(ctx context.Context, repoID, name string) error {
	return c.Call(ctx, "repo.update", map[string]any{"repo": "id:" + strings.TrimPrefix(repoID, "id:"), "updates": map[string]string{"displayName": strings.TrimSpace(name)}}, nil)
}
