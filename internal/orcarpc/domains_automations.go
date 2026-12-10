package orcarpc

import (
	"context"
	"encoding/json"
	"strings"
)

type AutomationPrecheckSpec struct {
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

type AutomationPrecheckOutcome struct {
	Command         string  `json:"command,omitempty"`
	ExitCode        *int    `json:"exitCode"`
	TimedOut        bool    `json:"timedOut"`
	DurationMS      int64   `json:"durationMs"`
	Stdout          string  `json:"stdout,omitempty"`
	Stderr          string  `json:"stderr,omitempty"`
	StdoutTruncated bool    `json:"stdoutTruncated,omitempty"`
	StderrTruncated bool    `json:"stderrTruncated,omitempty"`
	Error           *string `json:"error,omitempty"`
}

func (p AutomationPrecheckOutcome) CombinedOutputTail() string {
	out := strings.TrimSpace(p.Stdout)
	errOut := strings.TrimSpace(p.Stderr)
	switch {
	case out != "" && errOut != "":
		return out + "\n" + errOut
	case errOut != "":
		return errOut
	default:
		return out
	}
}

type AutomationOutputSnapshot struct {
	Format     string `json:"format"`
	Content    string `json:"content"`
	CapturedAt int64  `json:"capturedAt"`
	Truncated  bool   `json:"truncated"`
}

type AutomationUsageInfo struct {
	Status            string   `json:"status"`
	Provider          *string  `json:"provider,omitempty"`
	Model             *string  `json:"model,omitempty"`
	InputTokens       *int64   `json:"inputTokens,omitempty"`
	OutputTokens      *int64   `json:"outputTokens,omitempty"`
	CacheReadTokens   *int64   `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens  *int64   `json:"cacheWriteTokens,omitempty"`
	TotalTokens       *int64   `json:"totalTokens,omitempty"`
	EstimatedCostUSD  *float64 `json:"estimatedCostUsd,omitempty"`
	ProviderSessionID *string  `json:"providerSessionId,omitempty"`
	CollectedAt       int64    `json:"collectedAt"`
	UnavailableReason *string  `json:"unavailableReason,omitempty"`
}

type AutomationLaunchPrefsWire struct {
	Model          string            `json:"model,omitempty"`
	PermissionMode string            `json:"permissionMode,omitempty"`
	Options        map[string]string `json:"options,omitempty"`
}

type AutomationRunContextWire struct {
	Kind               string `json:"kind,omitempty"`
	ProjectID          string `json:"projectId,omitempty"`
	HostID             string `json:"hostId,omitempty"`
	ProjectHostSetupID string `json:"projectHostSetupId,omitempty"`
	RepoID             string `json:"repoId,omitempty"`
	Path               string `json:"path,omitempty"`
}

type AutomationSelectorWire struct {
	Kind             string `json:"kind"`
	TargetID         string `json:"targetId,omitempty"`
	TargetGeneration int    `json:"targetGeneration,omitempty"`
	Issue            string `json:"issue,omitempty"`
}

type AutomationUsageSummaryWire struct {
	KnownRuns        int      `json:"knownRuns"`
	UnavailableRuns  int      `json:"unavailableRuns"`
	InputTokens      int64    `json:"inputTokens"`
	OutputTokens     int64    `json:"outputTokens"`
	CacheTokens      int64    `json:"cacheTokens"`
	TotalTokens      int64    `json:"totalTokens"`
	EstimatedCostUSD *float64 `json:"estimatedCostUsd,omitempty"`
	LastRunStatus    *string  `json:"lastRunStatus,omitempty"`
	LastRunAt        *int64   `json:"lastRunAt,omitempty"`
}

type AutomationItem struct {
	ID                    string                     `json:"id"`
	CreationKey           string                     `json:"creationKey,omitempty"`
	Name                  string                     `json:"name"`
	Prompt                string                     `json:"prompt"`
	Precheck              *AutomationPrecheckSpec    `json:"precheck"`
	AgentID               string                     `json:"agentId"`
	Surface               string                     `json:"surface,omitempty"`
	LaunchPreferences     *AutomationLaunchPrefsWire `json:"launchPreferences,omitempty"`
	ExtraAgentArgs        string                     `json:"extraAgentArgs,omitempty"`
	RunContext            *AutomationRunContextWire  `json:"runContext,omitempty"`
	ProjectID             string                     `json:"projectId"`
	ExecutionTargetType   string                     `json:"executionTargetType"`
	ExecutionTargetID     string                     `json:"executionTargetId"`
	SchedulerOwner        string                     `json:"schedulerOwner"`
	WorkspaceMode         string                     `json:"workspaceMode"`
	WorkspaceID           *string                    `json:"workspaceId"`
	BaseBranch            *string                    `json:"baseBranch"`
	SetupDecision         string                     `json:"setupDecision,omitempty"`
	SetupTrustHash        string                     `json:"setupTrustHash,omitempty"`
	ReuseSession          bool                       `json:"reuseSession"`
	Timezone              string                     `json:"timezone"`
	RRule                 string                     `json:"rrule"`
	DTStart               int64                      `json:"dtstart"`
	Enabled               bool                       `json:"enabled"`
	NextRunAt             int64                      `json:"nextRunAt"`
	LastRunAt             *int64                     `json:"lastRunAt,omitempty"`
	MissedRunPolicy       string                     `json:"missedRunPolicy"`
	MissedRunGraceMinutes int                        `json:"missedRunGraceMinutes"`
	RunTimeoutMinutes     *int                       `json:"runTimeoutMinutes,omitempty"`
	KeepCleanWorkspaces   *int                       `json:"keepCleanWorkspaces,omitempty"`
	CreatedAt             int64                      `json:"createdAt"`
	UpdatedAt             int64                      `json:"updatedAt"`
}

type AutomationListEntry struct {
	AutomationID string                      `json:"automationId"`
	Selector     AutomationSelectorWire      `json:"selector"`
	UsageSummary *AutomationUsageSummaryWire `json:"usageSummary,omitempty"`
	// Legacy/inline fallback if a caller or test fixture embeds Automation directly
	Automation *AutomationItem `json:"automation,omitempty"`
}

type AutomationRunItem struct {
	ID                   string                     `json:"id"`
	AutomationID         string                     `json:"automationId"`
	Title                string                     `json:"title,omitempty"`
	RunNumber            int                        `json:"runNumber,omitempty"`
	ScheduledFor         int64                      `json:"scheduledFor"`
	StartedAt            *int64                     `json:"startedAt,omitempty"`
	DispatchedAt         *int64                     `json:"dispatchedAt,omitempty"`
	LaunchedAt           *int64                     `json:"launchedAt,omitempty"`
	Trigger              string                     `json:"trigger"`
	Status               string                     `json:"status"`
	OccurrenceCount      int                        `json:"occurrenceCount,omitempty"`
	WorkspaceID          *string                    `json:"workspaceId,omitempty"`
	WorkspaceDisplayName *string                    `json:"workspaceDisplayName,omitempty"`
	SessionKind          string                     `json:"sessionKind,omitempty"`
	ChatSessionID        *string                    `json:"chatSessionId,omitempty"`
	TerminalSessionID    *string                    `json:"terminalSessionId,omitempty"`
	TerminalPaneKey      *string                    `json:"terminalPaneKey,omitempty"`
	TerminalPtyID        *string                    `json:"terminalPtyId,omitempty"`
	Error                *string                    `json:"error,omitempty"`
	ErrorCode            string                     `json:"errorCode,omitempty"`
	SetupSkippedReason   string                     `json:"setupSkippedReason,omitempty"`
	PrecheckResult       *AutomationPrecheckOutcome `json:"precheckResult,omitempty"`
	OutputSnapshot       *AutomationOutputSnapshot  `json:"outputSnapshot,omitempty"`
	Usage                *AutomationUsageInfo       `json:"usage,omitempty"`
	CreatedAt            int64                      `json:"createdAt"`
}

type AutomationListResponse struct {
	Automations []AutomationItem      `json:"automations"`
	Items       []AutomationListEntry `json:"items"`
	OrphanCount int                   `json:"orphanCount,omitempty"`
	LatestRuns  []AutomationRunItem   `json:"latestRuns,omitempty"`
}

type AutomationRunsResponse struct {
	Runs       []AutomationRunItem `json:"runs"`
	NextCursor *string             `json:"nextCursor"`
}

type RepoHooksInfo struct {
	Found          bool
	SetupCommands  []string
	SetupTrustHash string
	TrustContent   string
	ParseError     string
}

func (c *Client) AutomationList(ctx context.Context) (AutomationListResponse, error) {
	var out AutomationListResponse
	err := c.Call(ctx, "automation.list", map[string]any{}, &out)
	return out, err
}

func (c *Client) AutomationRuns(ctx context.Context, automationID, runID string, limit int, preview bool) (AutomationRunsResponse, error) {
	params := map[string]any{}
	if automationID != "" {
		params["automationId"] = automationID
	}
	if runID != "" {
		params["runId"] = runID
	}
	if limit > 0 {
		params["limit"] = limit
	}
	if preview {
		params["preview"] = true
	}
	var raw struct {
		Runs       []AutomationRunItem `json:"runs"`
		Run        *AutomationRunItem  `json:"run"`
		NextCursor *string             `json:"nextCursor"`
	}
	if err := c.Call(ctx, "automation.runs", params, &raw); err != nil {
		return AutomationRunsResponse{}, err
	}
	if len(raw.Runs) == 0 && raw.Run != nil {
		raw.Runs = []AutomationRunItem{*raw.Run}
	}
	return AutomationRunsResponse{
		Runs:       raw.Runs,
		NextCursor: raw.NextCursor,
	}, nil
}

func (c *Client) AutomationCreate(ctx context.Context, payload map[string]any) (AutomationItem, error) {
	var res struct {
		Automation AutomationItem `json:"automation"`
	}
	err := c.Call(ctx, "automation.create", payload, &res)
	return res.Automation, err
}

func (c *Client) AutomationUpdate(ctx context.Context, id string, updates map[string]any, expectedOwner any) (AutomationItem, error) {
	params := map[string]any{
		"id":      id,
		"updates": updates,
	}
	if expectedOwner != nil {
		params["expectedOwner"] = expectedOwner
	}
	var res struct {
		Automation AutomationItem `json:"automation"`
	}
	err := c.Call(ctx, "automation.update", params, &res)
	return res.Automation, err
}

func (c *Client) AutomationDelete(ctx context.Context, id string, expectedOwner any) error {
	params := map[string]any{"id": id}
	if expectedOwner != nil {
		params["expectedOwner"] = expectedOwner
	}
	var raw json.RawMessage
	return c.Call(ctx, "automation.delete", params, &raw)
}

func (c *Client) AutomationRunNow(ctx context.Context, id string, expectedOwner any) (AutomationRunItem, error) {
	params := map[string]any{"id": id}
	if expectedOwner != nil {
		params["expectedOwner"] = expectedOwner
	}
	var res struct {
		Run AutomationRunItem `json:"run"`
	}
	err := c.Call(ctx, "automation.runNow", params, &res)
	return res.Run, err
}

func (c *Client) AutomationCancelRun(ctx context.Context, automationID, runID string, expectedOwner any) (AutomationRunItem, error) {
	params := map[string]any{
		"automationId": automationID,
		"runId":        runID,
	}
	if expectedOwner != nil {
		params["expectedOwner"] = expectedOwner
	}
	var res struct {
		Run AutomationRunItem `json:"run"`
	}
	err := c.Call(ctx, "automation.cancelRun", params, &res)
	return res.Run, err
}

func (c *Client) RepoHooks(ctx context.Context, repoSelector, baseBranch string) (RepoHooksInfo, error) {
	params := map[string]any{"repo": repoSelector}
	if strings.TrimSpace(baseBranch) != "" {
		params["createSource"] = map[string]any{
			"baseBranch": strings.TrimSpace(baseBranch),
		}
	}
	var wire struct {
		HasHooksFile bool `json:"hasHooksFile"`
		Hooks        *struct {
			Scripts struct {
				Setup string `json:"setup"`
			} `json:"scripts"`
		} `json:"hooks"`
		SetupConfig *struct {
			Command string `json:"command"`
			Kind    string `json:"kind"`
		} `json:"setupConfig"`
		SetupTrust *struct {
			ContentHash   string `json:"contentHash"`
			ScriptContent string `json:"scriptContent"`
		} `json:"setupTrust"`
		ParseError string `json:"parseError"`
	}
	if err := c.Call(ctx, "repo.hooks", params, &wire); err != nil {
		return RepoHooksInfo{}, err
	}
	out := RepoHooksInfo{
		Found:      wire.HasHooksFile,
		ParseError: wire.ParseError,
	}
	if wire.SetupTrust != nil {
		out.SetupTrustHash = wire.SetupTrust.ContentHash
		out.TrustContent = wire.SetupTrust.ScriptContent
	}
	if out.TrustContent != "" {
		for _, line := range strings.Split(out.TrustContent, "\n") {
			if strings.TrimSpace(line) != "" {
				out.SetupCommands = append(out.SetupCommands, line)
			}
		}
	} else if wire.SetupConfig != nil && strings.TrimSpace(wire.SetupConfig.Command) != "" {
		out.SetupCommands = []string{wire.SetupConfig.Command}
	}
	return out, nil
}

// OrcaAutomationImportSkip names one Orca automation that was not imported and why.
type OrcaAutomationImportSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// OrcaAutomationImportResult is the result of AutomationImportFromOrca.
type OrcaAutomationImportResult struct {
	SourceRoot     string                     `json:"sourceRoot"`
	Found          int                        `json:"found"`
	Imported       int                        `json:"imported"`
	AlreadyPresent int                        `json:"alreadyPresent"`
	Skipped        []OrcaAutomationImportSkip `json:"skipped"`
}

// AutomationImportFromOrca asks the local GOrca daemon to copy the active Orca profile's
// automations into this profile. Imported automations start paused.
func (c *Client) AutomationImportFromOrca(ctx context.Context) (OrcaAutomationImportResult, error) {
	var res OrcaAutomationImportResult
	err := c.Call(ctx, "gorca.automations.importFromOrca", map[string]any{}, &res)
	return res, err
}
