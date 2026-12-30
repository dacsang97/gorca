package orcarpc

import (
	"context"
	"encoding/json"
	"strings"
)

type WorktreeAgentActivity struct {
	Listed  *bool   `json:"listed,omitempty"`
	Title   string  `json:"title,omitempty"`
	Status  string  `json:"status,omitempty"`
	Unread  *bool   `json:"unread,omitempty"`
	SortAt  *int64  `json:"sortAt,omitempty"`
	ChildOf *string `json:"childOf,omitempty"`
}

type WorktreeAgentRow struct {
	PaneKey         string `json:"paneKey"`
	Address         string `json:"address,omitempty"`
	OrcaSessionID   string `json:"orcaSessionId,omitempty"`
	ChatTabID       string `json:"chatTabId,omitempty"`
	CanForkTerminal bool   `json:"canForkTerminal,omitempty"`
	ParentPaneKey   string `json:"parentPaneKey"`
	State           string `json:"state"`
	// WorkingMode is "monitoring" while a working agent only waits on background tasks.
	WorkingMode          string                 `json:"workingMode,omitempty"`
	AgentType            string                 `json:"agentType"`
	Prompt               string                 `json:"prompt"`
	TaskTitle            string                 `json:"taskTitle"`
	DisplayName          string                 `json:"displayName"`
	ConversationName     string                 `json:"conversationName,omitempty"`
	LastAssistantMessage string                 `json:"lastAssistantMessage"`
	ToolName             string                 `json:"toolName"`
	ToolInput            string                 `json:"toolInput"`
	Interrupted          bool                   `json:"interrupted"`
	StateStartedAt       int64                  `json:"stateStartedAt"`
	UpdatedAt            int64                  `json:"updatedAt"`
	HasLivePty           bool                   `json:"hasLivePty,omitempty"`
	StructuredHostOwned  bool                   `json:"structuredHostOwned,omitempty"`
	Activity             *WorktreeAgentActivity `json:"activity,omitempty"`
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r WorktreeAgentRow) MarshalJSON() ([]byte, error) {
	started := r.StateStartedAt
	if started == 0 {
		started = r.UpdatedAt
	}
	m := map[string]any{
		"paneKey":              r.PaneKey,
		"parentPaneKey":        nullableString(r.ParentPaneKey),
		"state":                r.State,
		"agentType":            nullableString(r.AgentType),
		"prompt":               r.Prompt,
		"taskTitle":            nullableString(r.TaskTitle),
		"displayName":          nullableString(r.DisplayName),
		"lastAssistantMessage": nullableString(r.LastAssistantMessage),
		"toolName":             nullableString(r.ToolName),
		"toolInput":            nullableString(r.ToolInput),
		"interrupted":          r.Interrupted,
		"stateStartedAt":       started,
		"updatedAt":            r.UpdatedAt,
	}
	if r.WorkingMode != "" && r.State == "working" {
		m["workingMode"] = r.WorkingMode
	}
	if r.Address != "" {
		m["address"] = r.Address
	}
	if r.OrcaSessionID != "" {
		m["orcaSessionId"] = r.OrcaSessionID
	}
	if r.ChatTabID != "" {
		m["chatTabId"] = r.ChatTabID
	}
	if r.CanForkTerminal {
		m["canForkTerminal"] = true
	}
	if r.ConversationName != "" {
		m["conversationName"] = r.ConversationName
	}
	if r.HasLivePty {
		m["hasLivePty"] = true
	}
	if r.StructuredHostOwned {
		m["structuredHostOwned"] = true
	}
	if r.Activity != nil {
		m["activity"] = r.Activity
	}
	return json.Marshal(m)
}

type WorktreeLinkedPR struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
}

type WorktreePSSummary struct {
	WorkspaceKind          string             `json:"workspaceKind,omitempty"`
	WorktreeID             string             `json:"worktreeId"`
	RepoID                 string             `json:"repoId"`
	HostID                 string             `json:"hostId,omitempty"`
	TerminalPlatform       string             `json:"terminalPlatform,omitempty"`
	Repo                   string             `json:"repo"`
	Path                   string             `json:"path"`
	Branch                 string             `json:"branch"`
	DisplayName            string             `json:"displayName"`
	IsArchived             bool               `json:"isArchived"`
	IsMainWorktree         bool               `json:"isMainWorktree"`
	HasHostSidebarActivity bool               `json:"hasHostSidebarActivity"`
	ParentWorktreeID       *string            `json:"parentWorktreeId"`
	ChildWorktreeIDs       []string           `json:"childWorktreeIds"`
	WorkspaceStatus        string             `json:"workspaceStatus"`
	SortOrder              int                `json:"sortOrder"`
	LinkedIssue            *int               `json:"linkedIssue"`
	LinkedPR               *WorktreeLinkedPR  `json:"linkedPR"`
	LinkedLinearIssue      *string            `json:"linkedLinearIssue"`
	LinkedGitLabMR         *int               `json:"linkedGitLabMR"`
	LinkedGitLabIssue      *int               `json:"linkedGitLabIssue"`
	Comment                string             `json:"comment"`
	IsPinned               bool               `json:"isPinned"`
	IsActive               bool               `json:"isActive"`
	Unread                 bool               `json:"unread"`
	LiveTerminalCount      int                `json:"liveTerminalCount"`
	HasAttachedPty         bool               `json:"hasAttachedPty"`
	LastOutputAt           *int64             `json:"lastOutputAt"`
	Preview                string             `json:"preview"`
	Status                 string             `json:"status"`
	Agents                 []WorktreeAgentRow `json:"agents"`
	// Bot is the bot a workspace belongs to: its home, one nested in it, or a worker's workspace
	// that one of its chats started and still follows.
	Bot *WorktreeBot `json:"bot,omitempty"`
}

// WorktreeBot names a bot in worktree.ps.
type WorktreeBot struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// WorktreeProcess is a flattened agent/session view derived from worktree.ps.
type WorktreeProcess struct {
	ID              string `json:"id"`
	WorktreeID      string `json:"worktreeId"`
	WorktreeName    string `json:"worktreeName,omitempty"`
	HostKind        string `json:"hostKind,omitempty"`
	TerminalHandle  string `json:"terminalHandle,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	ChatTabID       string `json:"chatTabId,omitempty"`
	CanForkTerminal bool   `json:"canForkTerminal,omitempty"`
	Agent           string `json:"agent,omitempty"`
	Name            string `json:"name,omitempty"`
	Status          string `json:"status"` // "blocked" | "done" | "working" | "idle"
	Summary         string `json:"summary,omitempty"`
	ParentID        string `json:"parentId,omitempty"`
	Role            string `json:"role,omitempty"`
	StateStartedAt  int64  `json:"stateStartedAt,omitempty"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

func (c *Client) WorktreePSSummaries(ctx context.Context) ([]WorktreePSSummary, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "worktree.ps", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Worktrees []WorktreePSSummary `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Worktrees, nil
}

// WorktreePS fetches worktree.ps and flattens all live agents into WorktreeProcess rows
// (optionally filtered to a single worktreeID).
func (c *Client) WorktreePS(ctx context.Context, worktreeID string) ([]WorktreeProcess, error) {
	summaries, err := c.WorktreePSSummaries(ctx)
	if err != nil {
		return nil, err
	}
	return WorkspaceProcesses(summaries, worktreeID), nil
}

// WorkspaceProcesses projects an existing worktree.ps response without another host call.
func WorkspaceProcesses(summaries []WorktreePSSummary, worktreeID string) []WorktreeProcess {
	out := make([]WorktreeProcess, 0, len(summaries))
	for _, wt := range summaries {
		if worktreeID != "" && wt.WorktreeID != worktreeID {
			continue
		}
		wtName := wt.DisplayName
		if wtName == "" {
			wtName = wt.Branch
		}
		hostKind := deriveHostKind(wt.HostID, "", wt.Path)
		for _, ag := range wt.Agents {
			id := ag.PaneKey
			var termHandle, sessID string
			if strings.HasPrefix(ag.Address, "term_") {
				termHandle = ag.Address
			} else if strings.HasPrefix(ag.PaneKey, "term_") {
				termHandle = ag.PaneKey
			}
			if ag.OrcaSessionID != "" {
				sessID = ag.OrcaSessionID
			} else if termHandle == "" && ag.Address != "" {
				sessID = ag.Address
			}
			if id == "" {
				id = firstNonEmpty(termHandle, sessID, wt.WorktreeID+":"+ag.AgentType)
			}
			var activityTitle string
			if ag.Activity != nil {
				activityTitle = NormalizeAgentTitle(ag.Activity.Title)
			}
			name := firstNonEmpty(
				activityTitle,
				ConversationTitleOrEmpty(ag.ConversationName, ag.AgentType),
				ConversationTitleOrEmpty(ag.DisplayName, ag.AgentType),
				NormalizeAgentTitle(ag.TaskTitle),
				PromptDerivedTitle(ag.Prompt),
				NormalizeAgentTitle(ag.AgentType),
				"Agent",
			)
			// Like Orca's agent rows, a finished turn's reply describes the agent better than its prompt.
			summary := strings.Join(strings.Fields(firstNonEmpty(ag.ToolName, ag.LastAssistantMessage, ag.Prompt)), " ")
			if r := []rune(summary); len(r) > 72 {
				summary = string(r[:72]) + "…"
			}
			out = append(out, WorktreeProcess{
				ID:              id,
				WorktreeID:      wt.WorktreeID,
				WorktreeName:    wtName,
				HostKind:        hostKind,
				TerminalHandle:  termHandle,
				SessionID:       sessID,
				ChatTabID:       ag.ChatTabID,
				CanForkTerminal: ag.CanForkTerminal,
				Agent:           ag.AgentType,
				Name:            name,
				Status:          ag.State,
				Summary:         summary,
				ParentID:        ag.ParentPaneKey,
				StateStartedAt:  ag.StateStartedAt,
				UpdatedAt:       ag.UpdatedAt,
			})
		}
	}
	return out
}

func (c *Client) OrchestrationWorkerDockSubscribe(ctx context.Context, party string) (<-chan json.RawMessage, error) {
	if party == "" {
		party = "default"
	}
	return c.WS.Subscribe(ctx, "orchestration.workerDockSubscribe", map[string]any{"party": party})
}

func (c *Client) OrchestrationWorkerDockRead(ctx context.Context, party string) (json.RawMessage, error) {
	if party == "" {
		party = "default"
	}
	var raw json.RawMessage
	err := c.Call(ctx, "orchestration.workerDockRead", map[string]any{"party": party}, &raw)
	return raw, err
}

func (c *Client) OrchestrationWorkerDockStop(ctx context.Context, party, dispatchID string) error {
	if party == "" {
		party = "default"
	}
	return c.Call(ctx, "orchestration.workerDockStop", map[string]any{
		"party":    party,
		"dispatch": dispatchID,
	}, nil)
}

func (c *Client) OrchestrationApprovalAnswer(ctx context.Context, dispatchID, promptID, decision, reason string) error {
	params := map[string]any{
		"dispatch": dispatchID,
		"prompt":   promptID,
		"decision": decision,
	}
	if reason != "" {
		params["reason"] = reason
	}
	return c.Call(ctx, "orchestration.approvalAnswer", params, nil)
}
