package orcarpc

import (
	"context"
	"encoding/json"
)

type SessionTabGroup struct {
	ID          string   `json:"id"`
	ActiveTabID string   `json:"activeTabId,omitempty"`
	TabOrder    []string `json:"tabOrder"`
}

type TabGroupLayoutNode struct {
	Type      string              `json:"type"` // "leaf" | "split"
	GroupID   string              `json:"groupId,omitempty"`
	Direction string              `json:"direction,omitempty"` // "horizontal" | "vertical"
	First     *TabGroupLayoutNode `json:"first,omitempty"`
	Second    *TabGroupLayoutNode `json:"second,omitempty"`
	Ratio     float64             `json:"ratio,omitempty"`
}

type BrowserDocLocation struct {
	Kind       string `json:"kind"`
	WorktreeID string `json:"worktreeId"`
	FilePath   string `json:"filePath"`
}

type BrowserPageItem struct {
	ID          string              `json:"id"`
	WorkspaceID string              `json:"workspaceId,omitempty"`
	WorktreeID  string              `json:"worktreeId,omitempty"`
	URL         string              `json:"url"`
	Title       string              `json:"title,omitempty"`
	DocLocation *BrowserDocLocation `json:"docLocation,omitempty"`
}

type SessionTabAgentStatus struct {
	State          string `json:"state"` // "working" | "blocked" | "waiting" | "done"
	Prompt         string `json:"prompt"`
	UpdatedAt      int64  `json:"updatedAt"`
	StateStartedAt int64  `json:"stateStartedAt"`
	PaneKey        string `json:"paneKey"`
	TerminalHandle string `json:"terminalHandle,omitempty"`
	WorktreeID     string `json:"worktreeId,omitempty"`
	AgentType      string `json:"agentType,omitempty"`
	Model          string `json:"model,omitempty"`
	ToolName       string `json:"toolName,omitempty"`
}

type SessionTabItem struct {
	Type               string                 `json:"type"` // "terminal" | "file" | "markdown" | "agent-session" | "browser"
	ID                 string                 `json:"id"`
	Title              string                 `json:"title"`
	CustomTitle        string                 `json:"customTitle,omitempty"`
	ParentTabID        string                 `json:"parentTabId,omitempty"`
	LeafID             string                 `json:"leafId,omitempty"`
	PtyID              string                 `json:"ptyId,omitempty"`
	IncarnationID      string                 `json:"incarnationId,omitempty"`
	Terminal           string                 `json:"terminal,omitempty"`
	Status             string                 `json:"status,omitempty"` // "ready" | "pending-handle"
	AgentStatus        *SessionTabAgentStatus `json:"agentStatus,omitempty"`
	LaunchAgent        string                 `json:"launchAgent,omitempty"`
	FilePath           string                 `json:"filePath,omitempty"`
	RelativePath       string                 `json:"relativePath,omitempty"`
	Mode               string                 `json:"mode,omitempty"`       // "edit" | "diff" | "markdown-preview"
	DiffSource         string                 `json:"diffSource,omitempty"` // "staged" | "unstaged"
	SessionID          string                 `json:"sessionId,omitempty"`
	Agent              string                 `json:"agent,omitempty"`
	URL                string                 `json:"url,omitempty"`
	BrowserWorkspaceID string                 `json:"browserWorkspaceId,omitempty"`
	ActivePageID       string                 `json:"activePageId,omitempty"`
	Pages              []BrowserPageItem      `json:"pages,omitempty"`
	DocLocation        *BrowserDocLocation    `json:"docLocation,omitempty"`
	IsDirty            bool                   `json:"isDirty,omitempty"`
	IsActive           bool                   `json:"isActive"`
	SavedOnly          bool                   `json:"savedOnly,omitempty"` // metadata imported without an activatable runtime session
}

// EffectiveTerminalHandle returns the terminal handle usable with terminal.multiplex.
// On Orca hosts, terminal tab leafId/parentTabId/id or ptyId map to terminal.list rows;
// if Handle is resolved via terminal.list, caller can match by LeafID/TabID/PtyID.
func (t SessionTabItem) DisplayTitle() string {
	if t.CustomTitle != "" {
		return t.CustomTitle
	}
	return t.Title
}

type SessionTabsSnapshot struct {
	Worktree         string              `json:"worktree"`
	PublicationEpoch string              `json:"publicationEpoch"`
	SnapshotVersion  int                 `json:"snapshotVersion"`
	ActiveGroupID    string              `json:"activeGroupId,omitempty"`
	ActiveTabID      string              `json:"activeTabId,omitempty"`
	ActiveTabType    string              `json:"activeTabType,omitempty"`
	TabGroups        []SessionTabGroup   `json:"tabGroups,omitempty"`
	TabGroupLayout   *TabGroupLayoutNode `json:"tabGroupLayout,omitempty"`
	Tabs             []SessionTabItem    `json:"tabs"`
	Removed          bool                `json:"removed,omitempty"`
}

func (s SessionTabsSnapshot) MarshalJSON() ([]byte, error) {
	tabs := s.Tabs
	if tabs == nil {
		tabs = []SessionTabItem{}
	}
	epoch := s.PublicationEpoch
	if epoch == "" {
		epoch = "saved"
	}
	ver := s.SnapshotVersion
	if ver == 0 {
		ver = 1
	}
	m := map[string]any{
		"worktree":         s.Worktree,
		"publicationEpoch": epoch,
		"snapshotVersion":  ver,
		"activeGroupId":    nullableString(s.ActiveGroupID),
		"activeTabId":      nullableString(s.ActiveTabID),
		"activeTabType":    nullableString(s.ActiveTabType),
		"tabs":             tabs,
	}
	if len(s.TabGroups) > 0 {
		groups := make([]SessionTabGroup, len(s.TabGroups))
		copy(groups, s.TabGroups)
		for i := range groups {
			if groups[i].TabOrder == nil {
				groups[i].TabOrder = []string{}
			}
		}
		m["tabGroups"] = groups
	}
	if s.TabGroupLayout != nil {
		m["tabGroupLayout"] = s.TabGroupLayout
	}
	if s.Removed {
		m["removed"] = true
	}
	return json.Marshal(m)
}

func (c *Client) SessionTabsList(ctx context.Context, worktreeID string) (*SessionTabsSnapshot, error) {
	var snap SessionTabsSnapshot
	err := c.Call(ctx, "session.tabs.list", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
	}, &snap)
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

func (c *Client) SessionTabsListAll(ctx context.Context) ([]SessionTabsSnapshot, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "session.tabs.listAll", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []SessionTabsSnapshot
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Worktrees []SessionTabsSnapshot `json:"worktrees"`
		Snapshots []SessionTabsSnapshot `json:"snapshots"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	if len(wrapped.Worktrees) > 0 {
		return wrapped.Worktrees, nil
	}
	return wrapped.Snapshots, nil
}

func (c *Client) SessionTabsActivate(ctx context.Context, worktreeID, tabID, leafID string) (*SessionTabsSnapshot, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"tabId":    tabID,
	}
	if leafID != "" {
		params["leafId"] = leafID
	}
	var snap SessionTabsSnapshot
	if err := c.Call(ctx, "session.tabs.activate", params, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (c *Client) SessionTabsClose(ctx context.Context, worktreeID, tabID string) error {
	return c.Call(ctx, "session.tabs.close", map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"tabId":    tabID,
		"reason":   "user",
	}, nil)
}

func (c *Client) SessionTabsCreateTerminal(ctx context.Context, worktreeID string, targetGroupID string) (*SessionTabItem, error) {
	return c.sessionTabsCreateTerminal(ctx, worktreeID, targetGroupID, "", "")
}

// SessionTabsCreateAgent opens a terminal tab for an installed agent on the workspace host.
func (c *Client) SessionTabsCreateAgent(ctx context.Context, worktreeID, targetGroupID, agentID string) (*SessionTabItem, error) {
	return c.sessionTabsCreateTerminal(ctx, worktreeID, targetGroupID, agentID, "")
}

// SessionTabsSplitTerminal starts a terminal beside the group containing sourceTabID.
func (c *Client) SessionTabsSplitTerminal(ctx context.Context, worktreeID, sourceTabID, direction string) error {
	_, err := c.sessionTabsCreateTerminal(ctx, worktreeID, sourceTabID, "", direction)
	return err
}

func (c *Client) sessionTabsCreateTerminal(ctx context.Context, worktreeID, targetGroupID, agentID, splitDirection string) (*SessionTabItem, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"activate": true,
		"select":   true,
	}
	if splitDirection != "" {
		params["splitDirection"] = splitDirection
		params["afterTabId"] = targetGroupID
	} else if targetGroupID != "" {
		params["targetGroupId"] = targetGroupID
	}
	if agentID != "" {
		params["agent"] = agentID
	}
	var res struct {
		Tab *SessionTabItem `json:"tab"`
	}
	if err := c.Call(ctx, "session.tabs.createTerminal", params, &res); err != nil {
		return nil, err
	}
	return res.Tab, nil
}

func (c *Client) SessionTabsCreateBrowser(ctx context.Context, worktreeID, url, title, targetGroupID string) (*SessionTabItem, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"url":      url,
		"title":    title,
		"activate": true,
	}
	if targetGroupID != "" {
		params["targetGroupId"] = targetGroupID
	}
	var res struct {
		Tab *SessionTabItem `json:"tab"`
	}
	if err := c.Call(ctx, "session.tabs.createBrowser", params, &res); err != nil {
		return nil, err
	}
	return res.Tab, nil
}

func (c *Client) SessionTabsUpdateBrowser(ctx context.Context, worktreeID, tabID, url, title, activePageID string) error {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"tabId":    tabID,
	}
	if url != "" {
		params["url"] = url
	}
	if title != "" {
		params["title"] = title
	}
	if activePageID != "" {
		params["activePageId"] = activePageID
	}
	return c.Call(ctx, "session.tabs.updateBrowser", params, nil)
}

func (c *Client) SessionTabsSubscribeAll(ctx context.Context) (<-chan json.RawMessage, error) {
	if c.WS != nil && c.WS.IsConnected() {
		return c.WS.Subscribe(ctx, "session.tabs.subscribeAll", map[string]any{})
	}
	return nil, nil
}
