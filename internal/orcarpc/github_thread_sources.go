package orcarpc

import (
	"context"
	"strings"
)

type GitHubThreadSource struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Kind      string `json:"type"`
	State     string `json:"state"`
	UpdatedAt string `json:"updatedAt"`
}

func (c *Client) GitHubThreadSources(ctx context.Context, worktreeID, query string) ([]GitHubThreadSource, error) {
	var result struct {
		Items []GitHubThreadSource `json:"items"`
	}
	params := map[string]any{"repo": worktreeID, "query": strings.TrimSpace(query), "limit": 20}
	if err := c.Call(ctx, "github.listWorkItems", params, &result); err != nil {
		return nil, err
	}
	return result.Items, nil
}
