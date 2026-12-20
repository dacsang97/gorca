package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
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

type TerminalLayoutNode struct {
	Type      string              `json:"type"`
	LeafID    string              `json:"leafId,omitempty"`
	Direction string              `json:"direction,omitempty"`
	First     *TerminalLayoutNode `json:"first,omitempty"`
	Second    *TerminalLayoutNode `json:"second,omitempty"`
	Ratio     float64             `json:"ratio,omitempty"`
}

type TerminalParentLayout struct {
	Root           *TerminalLayoutNode `json:"root"`
	ActiveLeafID   string              `json:"activeLeafId"`
	ExpandedLeafID *string             `json:"expandedLeafId"`
	PtyIDsByLeafID map[string]string   `json:"ptyIdsByLeafId,omitempty"`
	TitlesByLeafID map[string]string   `json:"titlesByLeafId,omitempty"`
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
	// WorkingMode is "monitoring" while a working agent only waits on background tasks.
	WorkingMode string `json:"workingMode,omitempty"`
	// LastAssistantMessage is the reply that ended the turn; present only when State is "done".
	LastAssistantMessage string `json:"lastAssistantMessage,omitempty"`
}

type SessionTabItem struct {
	Type               string                 `json:"type"` // "terminal" | "file" | "markdown" | "agent-session" | "browser"
	ID                 string                 `json:"id"`
	Title              string                 `json:"title"`
	CustomTitle        string                 `json:"customTitle,omitempty"`
	ParentTabID        string                 `json:"parentTabId,omitempty"`
	LeafID             string                 `json:"leafId,omitempty"`
	PtyID              string                 `json:"ptyId,omitempty"`
	ParentLayout       *TerminalParentLayout  `json:"parentLayout,omitempty"`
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
	UpdatedAt          int64                  `json:"updatedAt,omitempty"`
	URL                string                 `json:"url,omitempty"`
	BrowserWorkspaceID string                 `json:"browserWorkspaceId,omitempty"`
	BrowserPageID      *string                `json:"browserPageId,omitempty"`
	BrowserProfileID   string                 `json:"browserProfileId,omitempty"`
	ActivePageID       string                 `json:"activePageId,omitempty"`
	Pages              []BrowserPageItem      `json:"pages,omitempty"`
	DocLocation        *BrowserDocLocation    `json:"docLocation,omitempty"`
	Loading            *bool                  `json:"loading,omitempty"`
	CanGoBack          *bool                  `json:"canGoBack,omitempty"`
	CanGoForward       *bool                  `json:"canGoForward,omitempty"`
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
	Worktree                string                   `json:"worktree"`
	PublicationEpoch        string                   `json:"publicationEpoch"`
	SnapshotVersion         int                      `json:"snapshotVersion"`
	ActiveGroupID           string                   `json:"activeGroupId,omitempty"`
	ActiveTabID             string                   `json:"activeTabId,omitempty"`
	ActiveTabType           string                   `json:"activeTabType,omitempty"`
	TabGroups               []SessionTabGroup        `json:"tabGroups,omitempty"`
	TabGroupLayout          *TabGroupLayoutNode      `json:"tabGroupLayout,omitempty"`
	Tabs                    []SessionTabItem         `json:"tabs"`
	RetiredTerminalSurfaces []RetiredTerminalSurface `json:"retiredTerminalSurfaces,omitempty"`
	Removed                 bool                     `json:"removed,omitempty"`
	TerminalsSleeping       bool                     `json:"terminalsSleeping,omitempty"`
}

type RetiredTerminalSurface struct {
	ParentTabID   string `json:"parentTabId"`
	LeafID        string `json:"leafId"`
	PtyID         string `json:"ptyId"`
	Terminal      string `json:"terminal"`
	IncarnationID string `json:"incarnationId,omitempty"`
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
	if len(s.RetiredTerminalSurfaces) != 0 {
		m["retiredTerminalSurfaces"] = s.RetiredTerminalSurfaces
	}
	if s.Removed {
		m["removed"] = true
	}
	if s.TerminalsSleeping {
		m["terminalsSleeping"] = true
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

// SessionTabsPublishLayout publishes a GOrca workbench topology to its host.
func (c *Client) SessionTabsPublishLayout(ctx context.Context, worktreeID string, groups []SessionTabGroup, layout *TabGroupLayoutNode, activeGroupID, activeTabID string) error {
	if c == nil || c.Local == nil {
		return ErrOwnerLocalUnavailable
	}
	return c.Local.Call(ctx, "gorca.sessionTabs.publishLayout", map[string]any{
		"worktree":       WorktreeSelector(worktreeID),
		"tabGroups":      groups,
		"tabGroupLayout": layout,
		"activeGroupId":  activeGroupID,
		"activeTabId":    activeTabID,
	}, nil)
}

// SessionTabsActivate opens a tab in GOrca and on its runtime host, without steering other paired clients.
func (c *Client) SessionTabsActivate(ctx context.Context, worktreeID, tabID, leafID string) (*SessionTabsSnapshot, error) {
	params := map[string]any{
		"worktree":   WorktreeSelector(worktreeID),
		"tabId":      tabID,
		"navigation": "host",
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
	return c.SessionTabsClosePane(ctx, worktreeID, tabID, "", "")
}

// SessionTabsClosePane retires one terminal leaf without closing its siblings.
// Directly created terminals may only have a handle.
func (c *Client) SessionTabsClosePane(ctx context.Context, worktreeID, tabID, leafID, handle string) error {
	if tabID == "" {
		tabID = handle
	}
	params := map[string]string{
		"worktree": WorktreeSelector(worktreeID),
		"tabId":    tabID,
		"reason":   "user",
	}
	if leafID != "" {
		params["leafId"] = leafID
	}
	if handle != "" {
		params["terminal"] = handle
	}
	return c.Call(ctx, "session.tabs.close", params, nil)
}

const (
	SessionTabsCreateTerminalShellCapability  = "session-tabs.create-terminal-shell.v1"
	SessionTabsTerminalShellChoicesCapability = "session-tabs.terminal-shell-choices.v1"
)

// TerminalShellChoice describes one selectable terminal shell option returned by the host.
type TerminalShellChoice struct {
	ID        string `json:"id"`
	Shell     string `json:"shell"`
	Label     string `json:"label"`
	Path      string `json:"path,omitempty"`
	IsDefault bool   `json:"isDefault,omitempty"`
}

// TerminalShellChoicesResult mirrors Orca's session.tabs.terminalShellChoices response
// (canonical `shells` array for mobile/desktop parity plus optional rich `choices` metadata).
type TerminalShellChoicesResult struct {
	Shells           []string              `json:"shells"`
	Choices          []TerminalShellChoice `json:"choices,omitempty"`
	DefaultShell     string                `json:"defaultShell,omitempty"`
	HostPlatform     string                `json:"hostPlatform,omitempty"`
	PwshAvailable    bool                  `json:"pwshAvailable,omitempty"`
	GitBashAvailable bool                  `json:"gitBashAvailable,omitempty"`
	WSLAvailable     bool                  `json:"wslAvailable,omitempty"`
	WSLDistros       []string              `json:"wslDistros,omitempty"`
}

// MenuChoices returns rich choices aligned with the host's selectable `shells` list.
// When talking to an upstream Orca host that only returns `shells: ["powershell.exe", ...]`,
// choices are synthesized with Orca's standard labels and launch targets.
func (r *TerminalShellChoicesResult) MenuChoices() []TerminalShellChoice {
	if r == nil || len(r.Shells) == 0 {
		return nil
	}
	byID := make(map[string]TerminalShellChoice, len(r.Choices))
	for _, ch := range r.Choices {
		if ch.ID != "" {
			byID[strings.ToLower(ch.ID)] = ch
		}
	}
	out := make([]TerminalShellChoice, 0, len(r.Shells))
	for i, sh := range r.Shells {
		sh = strings.TrimSpace(sh)
		if sh == "" {
			continue
		}
		if ch, ok := byID[strings.ToLower(sh)]; ok {
			if ch.Shell == "" {
				ch.Shell = sh
			}
			if ch.Label == "" {
				ch.Label = defaultWindowsShellLabel(sh)
			}
			ch.IsDefault = i == 0
			out = append(out, ch)
			continue
		}
		out = append(out, TerminalShellChoice{
			ID:        sh,
			Shell:     sh,
			Label:     defaultWindowsShellLabel(sh),
			IsDefault: i == 0,
		})
	}
	return out
}

func defaultWindowsShellLabel(shell string) string {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "powershell.exe", "powershell":
		return "PowerShell"
	case "pwsh.exe", "pwsh":
		return "PowerShell 7"
	case "cmd.exe", "cmd":
		return "CMD Prompt"
	case "git-bash":
		return "Git Bash"
	case "wsl.exe", "wsl":
		return "WSL"
	default:
		return shell
	}
}

// SessionTabsTerminalShellChoices queries the workspace execution host for selectable terminal shells.
func (c *Client) SessionTabsTerminalShellChoices(ctx context.Context, worktreeID string) (*TerminalShellChoicesResult, error) {
	params := map[string]any{}
	if wt := strings.TrimSpace(worktreeID); wt != "" {
		params["worktree"] = WorktreeSelector(wt)
	}
	var res TerminalShellChoicesResult
	if err := c.Call(ctx, "session.tabs.terminalShellChoices", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) SessionTabsCreateTerminal(ctx context.Context, worktreeID string, targetGroupID string) (*SessionTabItem, error) {
	return c.sessionTabsCreateTerminal(ctx, worktreeID, targetGroupID, "", "", "")
}

// SessionTabsCreateTerminalWithShell opens a terminal tab using an explicit host shell selection.
func (c *Client) SessionTabsCreateTerminalWithShell(ctx context.Context, worktreeID, targetGroupID, shell string) (*SessionTabItem, error) {
	return c.sessionTabsCreateTerminal(ctx, worktreeID, targetGroupID, shell, "", "")
}

// AgentLaunchPicks is what a terminal agent is started with: each empty
// field leaves that choice to the agent. Prompt is typed in as its opening
// message; the host refuses it for an agent that takes none on its command line.
type AgentLaunchPicks struct {
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	FastMode bool   `json:"fastMode,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

// SessionTabsCreateAgent opens a terminal tab running the agent's CLI on picks.
func (c *Client) SessionTabsCreateAgent(ctx context.Context, worktreeID, targetGroupID, agentID string, picks AgentLaunchPicks) (*SessionTabItem, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"activate": true,
		"select":   true,
		"agent":    agentID,
	}
	if targetGroupID != "" {
		params["targetGroupId"] = targetGroupID
	}
	if picks != (AgentLaunchPicks{}) {
		params["launch"] = picks
	}
	var res struct {
		Tab *SessionTabItem `json:"tab"`
	}
	if err := c.Call(ctx, "session.tabs.createTerminal", params, &res); err != nil {
		return nil, err
	}
	return res.Tab, nil
}

// SessionTabsResumeAutomationRun focuses the run's live terminal tab if still alive,
// or spawns a resumed interactive agent terminal tab in worktreeID for a completed/exited run.
func (c *Client) SessionTabsResumeAutomationRun(ctx context.Context, worktreeID, runID, agentID, title string) (*SessionTabItem, error) {
	params := map[string]any{
		"worktree":              WorktreeSelector(worktreeID),
		"resumeAutomationRunId": runID,
		"activate":              true,
		"select":                true,
	}
	if agentID != "" {
		params["launchAgent"] = agentID
		params["agent"] = agentID
	}
	if title != "" {
		params["title"] = title
	}
	var res struct {
		Tab *SessionTabItem `json:"tab"`
	}
	if err := c.Call(ctx, "session.tabs.createTerminal", params, &res); err != nil {
		return nil, err
	}
	return res.Tab, nil
}

// SessionTabsSplitTerminal starts a terminal beside the group containing sourceTabID.
func (c *Client) SessionTabsSplitTerminal(ctx context.Context, worktreeID, sourceTabID, direction string) error {
	_, err := c.sessionTabsCreateTerminal(ctx, worktreeID, sourceTabID, "", direction, "")
	return err
}

const TerminalInTabSplitCapability = "gorca.terminal.in-tab-split.v1"

// SessionTabsSplitPane adds a leaf to an existing terminal tab, not a tab group.
func (c *Client) SessionTabsSplitPane(ctx context.Context, worktreeID, parentTabID, leafID, direction string) error {
	if worktreeID == "" || parentTabID == "" || leafID == "" || (direction != "horizontal" && direction != "vertical") {
		return errors.New("a workspace, terminal tab, leaf and split direction are required")
	}
	status, err := c.StatusGet(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(status.Capabilities, TerminalInTabSplitCapability) {
		return errors.New("the connected runtime does not support splitting inside a terminal tab")
	}
	_, err = c.sessionTabsCreateTerminal(ctx, worktreeID, parentTabID, "", direction, leafID)
	return err
}

func (c *Client) sessionTabsCreateTerminal(ctx context.Context, worktreeID, targetGroupID, shell, splitDirection, afterLeafID string) (*SessionTabItem, error) {
	params := map[string]any{
		"worktree": WorktreeSelector(worktreeID),
		"activate": true,
		"select":   true,
	}
	if splitDirection != "" {
		params["splitDirection"] = splitDirection
		params["afterTabId"] = targetGroupID
		if afterLeafID != "" {
			params["afterLeafId"] = afterLeafID
		}
	} else if targetGroupID != "" {
		params["targetGroupId"] = targetGroupID
	}
	if strings.TrimSpace(shell) != "" {
		params["shell"] = strings.TrimSpace(shell)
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

// SessionTabsOpenFile records a desktop-opened file in the host's workspace
// session so host snapshots keep listing it.
func (c *Client) SessionTabsOpenFile(ctx context.Context, worktreeID, relativePath string) (*SessionTabItem, error) {
	var res struct {
		Tab *SessionTabItem `json:"tab"`
	}
	if err := c.Call(ctx, "session.tabs.openFile", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"relativePath": relativePath,
		"activate":     true,
	}, &res); err != nil {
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

// BrowserTabPage is one page of a Browser tab, as SessionTabsSetBrowserPages
// saves it; URL is empty for a page showing a workspace document.
type BrowserTabPage struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// SessionTabsSetBrowserPages saves a Browser tab's whole page list and its
// active page on the host.
func (c *Client) SessionTabsSetBrowserPages(ctx context.Context, worktreeID, tabID, activePageID string, pages []BrowserTabPage) error {
	return c.Call(ctx, "session.tabs.updateBrowser", map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"tabId":        tabID,
		"activePageId": activePageID,
		"pages":        pages,
	}, nil)
}

func (c *Client) SessionTabsSubscribeAll(ctx context.Context) (<-chan json.RawMessage, error) {
	if c.WS != nil && c.WS.IsConnected() {
		return c.WS.Subscribe(ctx, "session.tabs.subscribeAll", map[string]any{})
	}
	return nil, nil
}
