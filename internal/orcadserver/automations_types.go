package orcadserver

import (
	"encoding/json"
	"maps"
	_ "time/tzdata" // Embedded IANA timezone database for pure-Go CGO_ENABLED=0 offline resolution.
)

const (
	DefaultAutomationRunTimeoutMinutes   = 60
	MinAutomationRunTimeoutMinutes       = 1
	MaxAutomationRunTimeoutMinutes       = 1440
	DefaultAutomationKeepCleanWorkspaces = 5
	MinAutomationKeepCleanWorkspaces     = 0
	MaxAutomationKeepCleanWorkspaces     = 100
	DefaultAutomationMissedRunGraceMins  = 720
	DefaultAutomationPrecheckTimeoutSecs = 60
	MaxAutomationPrecheckTimeoutSecs     = 600
	MaxAutomationRunsPerAutomation       = 100
	AutomationRunOutputPreviewCodeUnits  = 8000
	AutomationPreviewReplyMaxBytes       = 4*1024*1024 - 4*1024
)

type AutomationPrecheck struct {
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type AutomationLaunchPreferences struct {
	Model          string            `json:"model,omitempty"`
	PermissionMode string            `json:"permissionMode,omitempty"`
	Options        map[string]string `json:"options,omitempty"`
}

type AutomationLaunchSetup struct {
	Surface           string                       `json:"surface,omitempty"`
	ExtraAgentArgs    string                       `json:"extraAgentArgs,omitempty"`
	LaunchPreferences *AutomationLaunchPreferences `json:"launchPreferences,omitempty"`
	AgentArgs         *string                      `json:"agentArgs,omitempty"`
}

type AutomationArgumentEdit struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

type AutomationLaunchSourceEdits struct {
	Arguments       *AutomationArgumentEdit `json:"arguments,omitempty"`
	LegacyArguments *string                 `json:"legacyArguments,omitempty"`
	ExtraAgentArgs  *string                 `json:"extraAgentArgs,omitempty"`
	RetiredChoices  []string                `json:"retiredChoices,omitempty"`
}

type AutomationLaunchSetupPatch struct {
	Surface   *string                      `json:"surface,omitempty"`
	Choices   *AutomationLaunchPreferences `json:"choices,omitempty"`
	Arguments *AutomationArgumentEdit      `json:"arguments,omitempty"`
	Sources   *AutomationLaunchSourceEdits `json:"sources,omitempty"`
	Copy      *AutomationLaunchSetup       `json:"copy,omitempty"`
}

type WorkspaceRunContext struct {
	Kind               string `json:"kind"`
	ProjectID          string `json:"projectId"`
	HostID             string `json:"hostId"`
	ProjectHostSetupID string `json:"projectHostSetupId"`
	RepoID             string `json:"repoId"`
	Path               string `json:"path"`
}

type AutomationCreator struct {
	Kind      string `json:"kind"`
	PluginKey string `json:"pluginKey"`
	Name      string `json:"name"`
	EndedAt   *int64 `json:"endedAt,omitempty"`
}

// Automation models Orca v3's canonical automation definition plus optional GOrca guardrail extensions,
// preserving unknown fields (such as bot/on/once/sourceContext) losslessly across JSON round-trips.
type Automation struct {
	ID                        string                       `json:"id"`
	CreationKey               string                       `json:"creationKey,omitempty"`
	Name                      string                       `json:"name"`
	Prompt                    string                       `json:"prompt"`
	Precheck                  *AutomationPrecheck          `json:"precheck"`
	AgentID                   string                       `json:"agentId"`
	Surface                   string                       `json:"surface,omitempty"`
	LaunchSetup               *AutomationLaunchSetup       `json:"launchSetup,omitempty"`
	LaunchPreferences         *AutomationLaunchPreferences `json:"launchPreferences,omitempty"`
	AgentArgs                 *string                      `json:"agentArgs,omitempty"`
	ExtraAgentArgs            string                       `json:"extraAgentArgs,omitempty"`
	RunContext                *WorkspaceRunContext         `json:"runContext,omitempty"`
	SourceContext             json.RawMessage              `json:"sourceContext,omitempty"`
	Bot                       json.RawMessage              `json:"bot,omitempty"`
	On                        json.RawMessage              `json:"on,omitempty"`
	Once                      json.RawMessage              `json:"once,omitempty"`
	MadeInChat                string                       `json:"madeInChat,omitempty"`
	WatchPR                   string                       `json:"watchPr,omitempty"`
	ProjectID                 string                       `json:"projectId"`
	ExecutionTargetType       string                       `json:"executionTargetType"`
	ExecutionTargetID         string                       `json:"executionTargetId"`
	ExecutionTargetGeneration *int                         `json:"executionTargetGeneration,omitempty"`
	SchedulerOwner            string                       `json:"schedulerOwner"`
	WorkspaceMode             string                       `json:"workspaceMode"`
	WorkspaceID               *string                      `json:"workspaceId"`
	BaseBranch                *string                      `json:"baseBranch"`
	SetupDecision             string                       `json:"setupDecision,omitempty"`
	SetupTrustHash            string                       `json:"setupTrustHash,omitempty"`
	ReuseSession              bool                         `json:"reuseSession"`
	Timezone                  string                       `json:"timezone"`
	TimezoneExplicit          *bool                        `json:"timezoneExplicit,omitempty"`
	RRule                     string                       `json:"rrule"`
	DTStart                   int64                        `json:"dtstart"`
	Enabled                   bool                         `json:"enabled"`
	NextRunAt                 int64                        `json:"nextRunAt"`
	LastRunAt                 *int64                       `json:"lastRunAt,omitempty"`
	MissedRunPolicy           string                       `json:"missedRunPolicy"`
	MissedRunGraceMinutes     int                          `json:"missedRunGraceMinutes"`
	RunTimeoutMinutes         *int                         `json:"runTimeoutMinutes,omitempty"`
	KeepCleanWorkspaces       *int                         `json:"keepCleanWorkspaces,omitempty"`
	CreatedAt                 int64                        `json:"createdAt"`
	UpdatedAt                 int64                        `json:"updatedAt"`
	CreatedBy                 *AutomationCreator           `json:"createdBy,omitempty"`

	ExtraFields map[string]json.RawMessage `json:"-"`
}

type automationWireAlias Automation

var knownAutomationJSONKeys = map[string]bool{
	"id": true, "creationKey": true, "name": true, "prompt": true, "precheck": true,
	"agentId": true, "surface": true, "launchSetup": true, "launchPreferences": true,
	"agentArgs": true, "extraAgentArgs": true, "runContext": true, "sourceContext": true,
	"bot": true, "on": true, "once": true, "madeInChat": true, "watchPr": true, "projectId": true, "executionTargetType": true,
	"executionTargetId": true, "executionTargetGeneration": true, "schedulerOwner": true,
	"workspaceMode": true, "workspaceId": true, "baseBranch": true, "setupDecision": true,
	"setupTrustHash": true, "reuseSession": true, "timezone": true, "timezoneExplicit": true,
	"rrule": true, "dtstart": true, "enabled": true, "nextRunAt": true, "lastRunAt": true,
	"missedRunPolicy": true, "missedRunGraceMinutes": true, "runTimeoutMinutes": true,
	"keepCleanWorkspaces": true, "createdAt": true, "updatedAt": true, "createdBy": true,
}

func (a *Automation) UnmarshalJSON(data []byte) error {
	var alias automationWireAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err == nil {
		var extras map[string]json.RawMessage
		for k, v := range rawMap {
			if !knownAutomationJSONKeys[k] {
				if extras == nil {
					extras = make(map[string]json.RawMessage)
				}
				extras[k] = append(json.RawMessage(nil), v...)
			}
		}
		alias.ExtraFields = extras
	}
	*a = Automation(alias)
	return nil
}

func (a Automation) MarshalJSON() ([]byte, error) {
	base, err := json.Marshal(automationWireAlias(a))
	if err != nil || len(a.ExtraFields) == 0 {
		return base, err
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(base, &merged); err != nil {
		return base, nil
	}
	for k, v := range a.ExtraFields {
		if _, exists := merged[k]; !exists {
			merged[k] = v
		}
	}
	return json.Marshal(merged)
}

func (a Automation) EffectiveRunTimeoutMinutes() int {
	if a.RunTimeoutMinutes == nil {
		return DefaultAutomationRunTimeoutMinutes
	}
	return clampAutomationInt(*a.RunTimeoutMinutes, MinAutomationRunTimeoutMinutes, MaxAutomationRunTimeoutMinutes)
}

func (a Automation) EffectiveKeepCleanWorkspaces() int {
	if a.KeepCleanWorkspaces == nil {
		return DefaultAutomationKeepCleanWorkspaces
	}
	return clampAutomationInt(*a.KeepCleanWorkspaces, MinAutomationKeepCleanWorkspaces, MaxAutomationKeepCleanWorkspaces)
}

func (a Automation) RunRepoID() string {
	if a.RunContext != nil && a.RunContext.RepoID != "" {
		return a.RunContext.RepoID
	}
	return a.ProjectID
}

func (a Automation) Clone() Automation {
	cp := a
	if a.Precheck != nil {
		pc := *a.Precheck
		cp.Precheck = &pc
	}
	if a.LaunchPreferences != nil {
		lp := *a.LaunchPreferences
		if a.LaunchPreferences.Options != nil {
			lp.Options = maps.Clone(a.LaunchPreferences.Options)
		}
		cp.LaunchPreferences = &lp
	}
	if a.LaunchSetup != nil {
		ls := *a.LaunchSetup
		if a.LaunchSetup.LaunchPreferences != nil {
			lp := *a.LaunchSetup.LaunchPreferences
			if a.LaunchSetup.LaunchPreferences.Options != nil {
				lp.Options = maps.Clone(a.LaunchSetup.LaunchPreferences.Options)
			}
			ls.LaunchPreferences = &lp
		}
		if a.LaunchSetup.AgentArgs != nil {
			aa := *a.LaunchSetup.AgentArgs
			ls.AgentArgs = &aa
		}
		cp.LaunchSetup = &ls
	}
	if a.AgentArgs != nil {
		aa := *a.AgentArgs
		cp.AgentArgs = &aa
	}
	if a.RunContext != nil {
		rc := *a.RunContext
		cp.RunContext = &rc
	}
	if a.WorkspaceID != nil {
		wid := *a.WorkspaceID
		cp.WorkspaceID = &wid
	}
	if a.BaseBranch != nil {
		bb := *a.BaseBranch
		cp.BaseBranch = &bb
	}
	if a.RunTimeoutMinutes != nil {
		rt := *a.RunTimeoutMinutes
		cp.RunTimeoutMinutes = &rt
	}
	if a.KeepCleanWorkspaces != nil {
		kc := *a.KeepCleanWorkspaces
		cp.KeepCleanWorkspaces = &kc
	}
	if a.LastRunAt != nil {
		lr := *a.LastRunAt
		cp.LastRunAt = &lr
	}
	if a.TimezoneExplicit != nil {
		te := *a.TimezoneExplicit
		cp.TimezoneExplicit = &te
	}
	if a.ExecutionTargetGeneration != nil {
		eg := *a.ExecutionTargetGeneration
		cp.ExecutionTargetGeneration = &eg
	}
	if a.ExtraFields != nil {
		cp.ExtraFields = maps.Clone(a.ExtraFields)
	}
	return cp
}

type AutomationListItemSelector struct {
	Kind             string `json:"kind"`
	TargetID         string `json:"targetId,omitempty"`
	TargetGeneration int    `json:"targetGeneration,omitempty"`
	Issue            string `json:"issue,omitempty"`
}

type AutomationOwnerPreconditionSelector struct {
	Kind             string `json:"kind"`
	TargetID         string `json:"targetId,omitempty"`
	TargetGeneration int    `json:"targetGeneration,omitempty"`
}

type AutomationOwnerPrecondition struct {
	Selector AutomationOwnerPreconditionSelector `json:"selector"`
}

type AutomationDestination struct {
	Selector AutomationOwnerPreconditionSelector `json:"selector"`
}

type AutomationListScopeSelector struct {
	Kind                     string `json:"kind"`
	TargetID                 string `json:"targetId,omitempty"`
	ExpectedTargetGeneration int    `json:"expectedTargetGeneration,omitempty"`
}

type SetupTrustMismatch struct {
	SetupScript string `json:"setupScript,omitempty"`
	Content     string `json:"content,omitempty"`
	TrustHash   string `json:"trustHash,omitempty"`
}

type AutomationUsageSummary struct {
	KnownRuns                  int                 `json:"knownRuns"`
	UnavailableRuns            int                 `json:"unavailableRuns"`
	InputTokens                int64               `json:"inputTokens"`
	OutputTokens               int64               `json:"outputTokens"`
	CacheTokens                int64               `json:"cacheTokens"`
	ReasoningOutputTokens      int64               `json:"reasoningOutputTokens"`
	TotalTokens                int64               `json:"totalTokens"`
	EstimatedCostUSD           *float64            `json:"estimatedCostUsd"`
	LastRunStatus              *string             `json:"lastRunStatus,omitempty"`
	LastRunAt                  *int64              `json:"lastRunAt,omitempty"`
	LastRunListedAt            *int64              `json:"lastRunListedAt,omitempty"`
	LastRunSetupSkipped        bool                `json:"lastRunSetupSkipped,omitempty"`
	LastRunSetupSkippedContent *SetupTrustMismatch `json:"lastRunSetupSkippedContent,omitempty"`
}

type AutomationListItem struct {
	AutomationID string                     `json:"automationId"`
	Selector     AutomationListItemSelector `json:"selector"`
	UsageSummary *AutomationUsageSummary    `json:"usageSummary"`
}

type AutomationListResult struct {
	Automations []Automation         `json:"automations"`
	Items       []AutomationListItem `json:"items"`
	OrphanCount int                  `json:"orphanCount"`
}

type AutomationRunUsage struct {
	Status                string   `json:"status"`
	Provider              *string  `json:"provider"`
	Model                 *string  `json:"model"`
	InputTokens           *int64   `json:"inputTokens"`
	OutputTokens          *int64   `json:"outputTokens"`
	CacheReadTokens       *int64   `json:"cacheReadTokens"`
	CacheWriteTokens      *int64   `json:"cacheWriteTokens"`
	ReasoningOutputTokens *int64   `json:"reasoningOutputTokens"`
	TotalTokens           *int64   `json:"totalTokens"`
	EstimatedCostUSD      *float64 `json:"estimatedCostUsd"`
	EstimatedCostSource   *string  `json:"estimatedCostSource"`
	ProviderSessionID     *string  `json:"providerSessionId"`
	Attribution           *string  `json:"attribution"`
	CollectedAt           int64    `json:"collectedAt"`
	UnavailableReason     *string  `json:"unavailableReason"`
	UnavailableMessage    *string  `json:"unavailableMessage"`
}

type AutomationRunOutputSnapshot struct {
	Format     string `json:"format"`
	Content    string `json:"content"`
	CapturedAt int64  `json:"capturedAt"`
	Truncated  bool   `json:"truncated"`
}

type AutomationPrecheckResult struct {
	Command         string  `json:"command"`
	ExitCode        *int    `json:"exitCode"`
	TimedOut        bool    `json:"timedOut"`
	DurationMS      int64   `json:"durationMs"`
	Stdout          string  `json:"stdout"`
	Stderr          string  `json:"stderr"`
	StdoutTruncated bool    `json:"stdoutTruncated"`
	StderrTruncated bool    `json:"stderrTruncated"`
	Error           *string `json:"error"`
	StartedAt       int64   `json:"startedAt"`
	CompletedAt     int64   `json:"completedAt"`
}

type AutomationRun struct {
	ID                   string                       `json:"id"`
	AutomationID         string                       `json:"automationId"`
	RunContext           *WorkspaceRunContext         `json:"runContext,omitempty"`
	SourceContext        json.RawMessage              `json:"sourceContext,omitempty"`
	Title                string                       `json:"title"`
	ScheduledFor         int64                        `json:"scheduledFor"`
	Status               string                       `json:"status"`
	Trigger              string                       `json:"trigger"`
	WorkspaceID          *string                      `json:"workspaceId"`
	WorkspaceDisplayName *string                      `json:"workspaceDisplayName,omitempty"`
	SessionKind          string                       `json:"sessionKind"`
	ChatSessionID        *string                      `json:"chatSessionId"`
	ChatTurnID           string                       `json:"chatTurnId,omitempty"`
	TerminalSessionID    *string                      `json:"terminalSessionId"`
	TerminalPaneKey      *string                      `json:"terminalPaneKey"`
	TerminalPtyID        *string                      `json:"terminalPtyId"`
	TerminalResumed      bool                         `json:"terminalResumed,omitempty"`
	OutputSnapshot       *AutomationRunOutputSnapshot `json:"outputSnapshot"`
	PrecheckResult       *AutomationPrecheckResult    `json:"precheckResult"`
	Usage                *AutomationRunUsage          `json:"usage"`
	Error                *string                      `json:"error"`
	ErrorCode            string                       `json:"errorCode,omitempty"`
	ErrorParams          map[string]any               `json:"errorParams,omitempty"`
	StartedAt            *int64                       `json:"startedAt"`
	DispatchedAt         *int64                       `json:"dispatchedAt"`
	LaunchedAt           *int64                       `json:"launchedAt,omitempty"`
	CreatedAt            int64                        `json:"createdAt"`
	RunNumber            int                          `json:"runNumber,omitempty"`
	OccurrenceCount      int                          `json:"occurrenceCount,omitempty"`
	LastOccurrenceAt     *int64                       `json:"lastOccurrenceAt,omitempty"`
	SetupSkippedReason   string                       `json:"setupSkippedReason,omitempty"`
	SetupSkippedContent  *SetupTrustMismatch          `json:"setupSkippedContent,omitempty"`

	ExtraFields map[string]json.RawMessage `json:"-"`
}

type automationRunWireAlias AutomationRun

var knownAutomationRunJSONKeys = map[string]bool{
	"id": true, "automationId": true, "runContext": true, "sourceContext": true, "title": true,
	"scheduledFor": true, "status": true, "trigger": true, "workspaceId": true,
	"workspaceDisplayName": true, "sessionKind": true, "chatSessionId": true, "chatTurnId": true,
	"terminalSessionId": true, "terminalPaneKey": true, "terminalPtyId": true, "terminalResumed": true,
	"outputSnapshot": true, "precheckResult": true, "usage": true, "error": true,
	"errorCode": true, "errorParams": true, "startedAt": true, "dispatchedAt": true,
	"launchedAt": true, "createdAt": true, "runNumber": true, "occurrenceCount": true,
	"lastOccurrenceAt": true, "setupSkippedReason": true, "setupSkippedContent": true,
}

func (r *AutomationRun) UnmarshalJSON(data []byte) error {
	var alias automationRunWireAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err == nil {
		var extras map[string]json.RawMessage
		for k, v := range rawMap {
			if !knownAutomationRunJSONKeys[k] {
				if extras == nil {
					extras = make(map[string]json.RawMessage)
				}
				extras[k] = append(json.RawMessage(nil), v...)
			}
		}
		alias.ExtraFields = extras
	}
	if alias.SessionKind == "" {
		alias.SessionKind = "terminal"
	}
	*r = AutomationRun(alias)
	return nil
}

func (r AutomationRun) MarshalJSON() ([]byte, error) {
	if r.SessionKind == "" {
		r.SessionKind = "terminal"
	}
	base, err := json.Marshal(automationRunWireAlias(r))
	if err != nil || len(r.ExtraFields) == 0 {
		return base, err
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(base, &merged); err != nil {
		return base, nil
	}
	for k, v := range r.ExtraFields {
		if _, exists := merged[k]; !exists {
			merged[k] = v
		}
	}
	return json.Marshal(merged)
}

func IsFinalAutomationRunStatus(status string) bool {
	switch status {
	case "completed", "dispatch_failed", "skipped_precheck", "skipped_missed", "skipped_unavailable", "skipped_needs_interactive_auth":
		return true
	default:
		return false
	}
}

func IsSkippedAutomationRunStatus(status string) bool {
	switch status {
	case "skipped_precheck", "skipped_missed", "skipped_unavailable", "skipped_needs_interactive_auth":
		return true
	default:
		return false
	}
}

func AutomationRunListedAt(r AutomationRun) int64 {
	if r.OccurrenceCount > 1 && r.LastOccurrenceAt != nil && *r.LastOccurrenceAt > r.ScheduledFor {
		return *r.LastOccurrenceAt
	}
	return r.ScheduledFor
}

func AutomationRunLastRunAt(r AutomationRun) int64 {
	at := r.CreatedAt
	if r.StartedAt != nil {
		at = *r.StartedAt
	}
	if r.DispatchedAt != nil {
		at = *r.DispatchedAt
	}
	if r.OccurrenceCount > 1 && r.LastOccurrenceAt != nil && *r.LastOccurrenceAt > at {
		return *r.LastOccurrenceAt
	}
	return at
}

type AutomationRunsPage struct {
	Runs       []AutomationRun `json:"runs"`
	NextCursor *string         `json:"nextCursor"`
}

func clampAutomationInt(val, minV, maxV int) int {
	if val < minV {
		return minV
	}
	if val > maxV {
		return maxV
	}
	return val
}
