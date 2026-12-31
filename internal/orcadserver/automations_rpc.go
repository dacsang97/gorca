package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	automationOwnerFencingCapability = "automation.owner-fencing.v1"

	ownerConflictChanged            = "automation_owner_changed"
	ownerConflictTargetRemoved      = "automation_target_removed"
	ownerConflictFencingRequired    = "automation_owner_fencing_required"
	ownerConflictDestinationInvalid = "automation_destination_invalid"
)

var ownerConflictMessages = map[string]string{
	ownerConflictChanged:            "This automation's host changed. Reload it before continuing.",
	ownerConflictTargetRemoved:      "This automation's SSH host was removed, so it cannot run. Delete it or re-add that host.",
	ownerConflictFencingRequired:    "This automation is pinned to an SSH host, so the request must name the host it expects.",
	ownerConflictDestinationInvalid: "That host is no longer available on this authority. Pick a host and try again.",
}

func automationOwnerConflictRPCError(code, customMsg string) *orcarpc.RPCError {
	msg := customMsg
	if msg == "" {
		msg = ownerConflictMessages[code]
	}
	if !strings.HasSuffix(msg, ": "+code) {
		msg = msg + ": " + code
	}
	return rpcError(code, msg)
}

// AutomationService coordinates automation persistence, `automation.*` RPCs, 24/7 scheduling,
// hybrid agent execution, and retention sweeps on a single `runtimeServer`.
type AutomationService struct {
	s *runtimeServer

	mu             sync.Mutex
	onRunNowFn     func(ctx context.Context, profileID string, auto Automation, run AutomationRun) error
	onCancelFn     func(ctx context.Context, profileID string, auto Automation, run AutomationRun) (*AutomationRun, *orcarpc.RPCError)
	execOverrideFn func(ctx context.Context, profileID string, auto Automation, run AutomationRun, wt orcarpc.WorktreeInfo) (AutomationRun, error)
	retentionNowFn func() time.Time

	alertMu    sync.Mutex
	sentAlerts map[string]bool

	// Serializes interactive terminal takeover, scheduled reuse, and terminal retention.
	terminalOwnershipMu sync.Mutex

	// Lifecycle & scheduler fields (populated/managed by Phase 2-4; safe zero-values in Phase 1).
	schedMu           sync.Mutex
	schedCancel       context.CancelFunc
	schedDone         chan struct{}
	paused            bool
	rolledBackHalted  bool
	activeRunsCount   int
	activeTransitions int
	lanes             map[string]*automationLane
	ptyExitCodes      map[string]int
}

type automationLane struct {
	mu           sync.Mutex
	activeRunID  string
	activeCancel context.CancelFunc
	pendingSched int64
}

func newAutomationService(s *runtimeServer) *AutomationService {
	return &AutomationService{
		s:     s,
		lanes: make(map[string]*automationLane),
	}
}

func (svc *AutomationService) projectItemSelector(ctx context.Context, a Automation) AutomationListItemSelector {
	if a.ExecutionTargetType == "ssh" {
		targetID := strings.TrimSpace(a.ExecutionTargetID)
		if targetID == "" {
			return AutomationListItemSelector{Kind: "orphan", Issue: "Its stored host record is incomplete."}
		}
		dom := svc.s.loadSSHDomain(ctx)
		for _, t := range dom.Targets {
			if t.ID == targetID {
				gen := 1
				if a.ExecutionTargetGeneration != nil && *a.ExecutionTargetGeneration > 0 {
					gen = *a.ExecutionTargetGeneration
				}
				return AutomationListItemSelector{Kind: "ssh", TargetID: targetID, TargetGeneration: gen}
			}
		}
		return AutomationListItemSelector{Kind: "orphan", Issue: "Its SSH host is no longer registered."}
	}
	if a.ExecutionTargetType != "" && a.ExecutionTargetType != "local" {
		return AutomationListItemSelector{Kind: "orphan", Issue: "Its stored host record is incomplete."}
	}
	if len(a.Bot) > 0 && string(a.Bot) != "null" {
		return AutomationListItemSelector{Kind: "self"}
	}
	repoID := a.RunRepoID()
	if repoID == "" && a.WorkspaceID != nil && *a.WorkspaceID != "" {
		if strings.HasPrefix(*a.WorkspaceID, "folder:") {
			return AutomationListItemSelector{Kind: "self"}
		}
		if rid, _, _, ok := workspace.SplitWorktreeID(*a.WorkspaceID); ok {
			repoID = rid
		}
	}
	if repoID == "" {
		return AutomationListItemSelector{Kind: "orphan", Issue: "Its project no longer exists, so its host cannot be resolved."}
	}
	for _, r := range svc.s.catalog.currentRepos() {
		if r.ID == repoID {
			if r.ConnectionID != "" {
				return AutomationListItemSelector{Kind: "orphan", Issue: "Edit this automation and reselect its host before running it."}
			}
			return AutomationListItemSelector{Kind: "self"}
		}
	}
	ws := svc.s.catalog.currentWorkspace()
	for _, fw := range ws.FolderWorkspaces {
		if "folder:"+fw.ID == repoID || fw.ID == repoID {
			return AutomationListItemSelector{Kind: "self"}
		}
	}
	return AutomationListItemSelector{Kind: "orphan", Issue: "Its project no longer exists, so its host cannot be resolved."}
}

func selectorMatchesScope(sel AutomationListItemSelector, scope *AutomationListScopeSelector) bool {
	if scope == nil || scope.Kind == "" {
		return true
	}
	if scope.Kind == "ssh" {
		return sel.Kind == "ssh" && sel.TargetID == scope.TargetID &&
			(scope.ExpectedTargetGeneration <= 0 || sel.TargetGeneration == scope.ExpectedTargetGeneration)
	}
	return sel.Kind == scope.Kind
}

func toOwnerPrecondition(sel AutomationListItemSelector) AutomationOwnerPrecondition {
	if sel.Kind == "ssh" {
		return AutomationOwnerPrecondition{
			Selector: AutomationOwnerPreconditionSelector{
				Kind:             "ssh",
				TargetID:         sel.TargetID,
				TargetGeneration: sel.TargetGeneration,
			},
		}
	}
	return AutomationOwnerPrecondition{
		Selector: AutomationOwnerPreconditionSelector{Kind: sel.Kind},
	}
}

func toChangeSelector(sel AutomationListItemSelector) map[string]any {
	if sel.Kind == "ssh" {
		return map[string]any{"kind": "ssh", "targetId": sel.TargetID}
	}
	return map[string]any{"kind": sel.Kind}
}

func (svc *AutomationService) assertOwnerFence(
	ctx context.Context,
	principal *paired.Principal,
	a Automation,
	expected *AutomationOwnerPrecondition,
	operation string, // "read" | "mutate" | "execute"
) *orcarpc.RPCError {
	stored := svc.projectItemSelector(ctx, a)
	if expected != nil && expected.Selector.Kind != "" {
		if expected.Selector.Kind != stored.Kind {
			return automationOwnerConflictRPCError(ownerConflictChanged, "")
		}
		if expected.Selector.Kind == "ssh" && stored.Kind == "ssh" {
			if expected.Selector.TargetID != stored.TargetID ||
				(expected.Selector.TargetGeneration > 0 && expected.Selector.TargetGeneration != stored.TargetGeneration) {
				return automationOwnerConflictRPCError(ownerConflictChanged, "")
			}
		}
	}
	if stored.Kind == "orphan" && operation == "execute" {
		return automationOwnerConflictRPCError(ownerConflictTargetRemoved, stored.Issue)
	}
	if expected == nil || expected.Selector.Kind == "" {
		clientAdvertisesFencing := principal != nil && principal.HasCapability(automationOwnerFencingCapability)
		if operation != "read" {
			if stored.Kind == "ssh" && a.ExecutionTargetGeneration != nil && *a.ExecutionTargetGeneration > 0 {
				return automationOwnerConflictRPCError(ownerConflictFencingRequired, "")
			}
			if clientAdvertisesFencing && stored.Kind != "self" {
				return automationOwnerConflictRPCError(ownerConflictFencingRequired, "")
			}
		}
	}
	return nil
}

func (svc *AutomationService) assertDestination(ctx context.Context, dest *AutomationDestination) *orcarpc.RPCError {
	if dest == nil || dest.Selector.Kind == "" || dest.Selector.Kind == "self" {
		return nil
	}
	if dest.Selector.Kind != "ssh" || strings.TrimSpace(dest.Selector.TargetID) == "" {
		return automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "")
	}
	// Raw-SSH ssh_bridge scheduling onto hosts without orcad is out-of-scope; verify target registry or refuse cleanly.
	dom := svc.s.loadSSHDomain(ctx)
	for _, t := range dom.Targets {
		if t.ID == dest.Selector.TargetID {
			return automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "Scheduling automations over raw SSH onto hosts without an Orca server is not supported; pair the remote orcad host directly.")
		}
	}
	return automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "")
}

// DispatchRPC handles automation methods with principal-bound fencing.
func (svc *AutomationService) DispatchRPC(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if principal == nil {
		if pCtx, ok := paired.PrincipalFromContext(ctx); ok {
			principal = &pCtx
		}
	}
	if automationCallerMethods[req.Method] {
		if err := svc.authorizeAutomationCall(ctx, principal, req.Method, req.Params); err != nil {
			return nil, err, true
		}
	}
	switch req.Method {
	case "automation.list":
		res, err := svc.handleList(ctx, req.Params)
		return res, err, true
	case "automation.show":
		res, err := svc.handleShow(ctx, principal, req.Params)
		return res, err, true
	case "automation.create":
		res, err := svc.handleCreate(ctx, principal, req.Params)
		return res, err, true
	case "automation.update":
		res, err := svc.handleUpdate(ctx, principal, req.Params)
		return res, err, true
	case "automation.delete":
		res, err := svc.handleDelete(ctx, principal, req.Params)
		return res, err, true
	case "automation.runNow", "automation.rerun":
		res, err := svc.handleManualRun(ctx, principal, req)
		return res, err, true
	case "automation.runs":
		res, err := svc.handleRuns(ctx, principal, req.Params)
		return res, err, true
	case "automation.watchPr":
		res, err := svc.handleWatchPR(ctx, principal, req.Params)
		return res, err, true
	case "automation.triggerOptions":
		res, err := svc.handleTriggerOptions(ctx, req.Params)
		return res, err, true
	case "automation.cancelRun":
		if principal != nil && principal.Scope == "mobile" {
			return nil, rpcError("permission_denied", "automation.cancelRun is not permitted for mobile scope"), true
		}
		res, err := svc.handleCancelRun(ctx, principal, req.Params)
		return res, err, true
	default:
		return nil, nil, false
	}
}

func (svc *AutomationService) handleList(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Selector *AutomationListScopeSelector `json:"selector"`
	}
	if len(bytes.TrimSpace(rawParams)) > 0 && string(bytes.TrimSpace(rawParams)) != "null" {
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, rpcError("invalid_argument", "Invalid automation.list parameters")
		}
		if p.Selector != nil && p.Selector.Kind != "" && p.Selector.Kind != "self" && p.Selector.Kind != "ssh" && p.Selector.Kind != "orphan" {
			return nil, rpcError("invalid_argument", "Invalid automation list scope selector")
		}
	}
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, svc.s.catalog.currentStore())
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	scopedAutos := make([]Automation, 0, len(autos))
	items := make([]AutomationListItem, 0, len(autos))
	orphanCount := 0
	for _, a := range autos {
		sel := svc.projectItemSelector(ctx, a)
		if sel.Kind == "orphan" {
			orphanCount++
		}
		if !selectorMatchesScope(sel, p.Selector) {
			continue
		}
		refreshAutomationLaunchSetupView(&a)
		scopedAutos = append(scopedAutos, a)
		entry := AutomationListItem{AutomationID: a.ID, Selector: sel, UsageSummary: SummarizeAutomationUsage(runs, a.ID)}
		if a.onceWait() != nil {
			claimed := false
			for i := range runs {
				if runs[i].AutomationID == a.ID && runs[i].claimsBotWait() {
					claimed = true
					break
				}
			}
			entry.WaitClaimed = &claimed
		}
		items = append(items, entry)
	}
	return AutomationListResult{
		Automations: scopedAutos,
		Items:       items,
		OrphanCount: orphanCount,
	}, nil
}

func parseAutomationRef(rawParams json.RawMessage, method string) (string, *AutomationOwnerPrecondition, *orcarpc.RPCError) {
	var p struct {
		ID            string                       `json:"id"`
		Automation    string                       `json:"automation"`
		ExpectedOwner *AutomationOwnerPrecondition `json:"expectedOwner"`
	}
	if len(bytes.TrimSpace(rawParams)) > 0 && json.Unmarshal(rawParams, &p) != nil {
		return "", nil, rpcError("invalid_argument", "Invalid automation."+method+" parameters")
	}
	id := strings.TrimSpace(firstNonempty(p.ID, p.Automation))
	if id == "" {
		return "", nil, rpcError("invalid_argument", "Missing automation id")
	}
	return id, p.ExpectedOwner, nil
}

func automationByID(autos []Automation, id string) *Automation {
	for i := range autos {
		if autos[i].ID == id {
			return &autos[i]
		}
	}
	return nil
}

func (svc *AutomationService) handleShow(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	id, expected, parseErr := parseAutomationRef(rawParams, "show")
	if parseErr != nil {
		return nil, parseErr
	}
	autos, _, err := loadAutomationSnapshotFromStore(ctx, svc.s.catalog.currentStore())
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	a := automationByID(autos, id)
	if a == nil {
		return nil, rpcError("not_found", "Automation not found")
	}
	if fenceErr := svc.assertOwnerFence(ctx, principal, *a, expected, "read"); fenceErr != nil {
		return nil, fenceErr
	}
	owner := toOwnerPrecondition(svc.projectItemSelector(ctx, *a))
	refreshAutomationLaunchSetupView(a)
	return map[string]any{"automation": *a, "owner": owner}, nil
}

type resolvedAutomationTarget struct {
	projectID     string
	workspaceMode string
	workspaceID   *string
	runContext    *WorkspaceRunContext
	containRoot   string
}

func (svc *AutomationService) resolveCreateOrUpdateTarget(
	ctx context.Context,
	repoSel string,
	workspaceSel string,
	projectIDParam string,
	runCtxParam *WorkspaceRunContext,
	workspaceModeParam string,
	current *Automation,
) (resolvedAutomationTarget, *orcarpc.RPCError) {
	var out resolvedAutomationTarget
	repos := svc.s.catalog.currentRepos()
	ws := svc.s.catalog.currentWorkspace()

	if runCtxParam != nil {
		if runCtxParam.HostID != "" && runCtxParam.HostID != "local" {
			return out, automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "")
		}
		cp := *runCtxParam
		if cp.Kind == "" || cp.Kind == "repo" {
			cp.Kind = "workspace-run"
		}
		if cp.HostID == "" {
			cp.HostID = "local"
		}
		if cp.ProjectHostSetupID == "" && cp.RepoID != "" {
			cp.ProjectHostSetupID = "setup:local:" + cp.RepoID
		}
		out.runContext = &cp
	}

	// Explicit workspace selector (`--workspace` or `workspaceId`)
	if strings.TrimSpace(workspaceSel) != "" {
		wt, rpcErr := svc.s.catalog.resolveWorktree(ctx, workspaceSel)
		if rpcErr != nil {
			code := rpcErr.Code
			if code == "worktree_not_found" || code == "repo_not_found" || code == "not_found" {
				code = "selector_not_found"
			}
			return out, rpcError(code, rpcErr.Message)
		}
		if wt.DerivedHostKind() != "local" || (wt.HostID != "" && wt.HostID != "local") {
			return out, automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "")
		}
		wid := wt.ID
		out.workspaceID = &wid
		out.projectID = wt.RepoID
		out.containRoot = wt.Path
		out.workspaceMode = firstNonempty(workspaceModeParam, "existing")
		if out.workspaceMode == "new_per_run" {
			// Verify repo is a git repo for new_per_run!
			for _, r := range repos {
				if r.ID == wt.RepoID {
					if r.Kind == "folder" {
						return out, rpcError("invalid_argument", "Folder projects only support existing-workspace automations.")
					}
					out.containRoot = r.Path
				}
			}
			if strings.HasPrefix(wt.ID, "folder:") {
				return out, rpcError("invalid_argument", "Folder workspaces only support existing-workspace automations.")
			}
			out.workspaceID = nil
		}
		if out.runContext == nil {
			for _, r := range repos {
				if r.ID == wt.RepoID {
					out.runContext = &WorkspaceRunContext{
						Kind:               "workspace-run",
						ProjectID:          r.ID,
						HostID:             "local",
						ProjectHostSetupID: "setup:local:" + r.ID,
						RepoID:             r.ID,
						Path:               r.Path,
					}
					break
				}
			}
		}
		return out, nil
	}

	// Explicit repo / projectId / runContext target
	targetRepoSel := firstNonempty(strings.TrimSpace(repoSel), strings.TrimSpace(projectIDParam))
	if out.runContext != nil && out.runContext.RepoID != "" {
		targetRepoSel = "id:" + out.runContext.RepoID
	}
	if targetRepoSel != "" {
		var matched []orcarpc.RepoInfo
		cleanSel := strings.TrimPrefix(targetRepoSel, "id:")
		for _, r := range repos {
			if r.ID == cleanSel {
				matched = []orcarpc.RepoInfo{r}
				break
			}
			if repoMatchesSelector(r, targetRepoSel) || strings.EqualFold(r.Label(), targetRepoSel) || filepath.Clean(r.Path) == filepath.Clean(targetRepoSel) {
				matched = append(matched, r)
			}
		}
		// Check top-level projects mapping to sourceRepoIds
		if len(matched) == 0 {
			for _, proj := range ws.Projects {
				if proj.ID == cleanSel || strings.EqualFold(proj.DisplayName, targetRepoSel) {
					for _, srid := range proj.SourceRepoIDs {
						for _, r := range repos {
							if r.ID == srid && isLocalRepo(r) {
								matched = append(matched, r)
							}
						}
					}
				}
			}
		}
		if len(matched) > 1 {
			return out, rpcError("selector_ambiguous", fmt.Sprintf("Repository selector %q matched %d repositories; pass an explicit repository ID.", targetRepoSel, len(matched)))
		}
		if len(matched) == 1 {
			r := matched[0]
			if !isLocalRepo(r) {
				return out, automationOwnerConflictRPCError(ownerConflictDestinationInvalid, "")
			}
			out.projectID = r.ID
			out.containRoot = r.Path
			out.workspaceMode = firstNonempty(workspaceModeParam, "new_per_run")
			if r.Kind == "folder" {
				if workspaceModeParam == "new_per_run" {
					return out, rpcError("invalid_argument", "Folder projects do not support new_per_run worktrees; use existing workspace mode.")
				}
				out.workspaceMode = "existing"
				mainID := r.ID + "::" + r.Path
				out.workspaceID = &mainID
			} else if out.workspaceMode == "existing" {
				mainID := r.ID + "::" + r.Path
				out.workspaceID = &mainID
			}
			if out.runContext == nil {
				out.runContext = &WorkspaceRunContext{
					Kind:               "workspace-run",
					ProjectID:          r.ID,
					HostID:             "local",
					ProjectHostSetupID: "setup:local:" + r.ID,
					RepoID:             r.ID,
					Path:               r.Path,
				}
			}
			return out, nil
		}
		// Check folderWorkspaces
		for _, fw := range ws.FolderWorkspaces {
			fid := "folder:" + fw.ID
			if fw.ID == cleanSel || fid == targetRepoSel || strings.EqualFold(fw.Name, targetRepoSel) {
				if workspaceModeParam == "new_per_run" {
					return out, rpcError("invalid_argument", "Folder workspaces do not support new_per_run worktrees.")
				}
				out.projectID = fid
				out.workspaceMode = "existing"
				out.workspaceID = &fid
				out.containRoot = fw.FolderPath
				return out, nil
			}
		}
		return out, rpcError("selector_not_found", fmt.Sprintf("No repository or project matches %q.", targetRepoSel))
	}

	if current != nil {
		out.projectID = current.ProjectID
		out.workspaceMode = firstNonempty(workspaceModeParam, current.WorkspaceMode)
		out.workspaceID = current.WorkspaceID
		out.runContext = current.RunContext
		for _, r := range repos {
			if r.ID == current.RunRepoID() {
				out.containRoot = r.Path
				if r.Kind == "folder" && out.workspaceMode == "new_per_run" {
					return out, rpcError("invalid_argument", "Folder projects do not support new_per_run worktrees.")
				}
				break
			}
		}
		if out.workspaceMode == "existing" && (out.workspaceID == nil || *out.workspaceID == "") {
			for _, r := range repos {
				if r.ID == current.RunRepoID() {
					mainID := r.ID + "::" + r.Path
					out.workspaceID = &mainID
					break
				}
			}
			if out.workspaceID == nil {
				return out, rpcError("invalid_argument", "Existing-workspace mode requires a target workspace.")
			}
		}
		if out.workspaceMode == "existing" && out.workspaceID != nil && *out.workspaceID != "" {
			if wt, rpcErr := svc.s.catalog.resolveWorktree(ctx, *out.workspaceID); rpcErr == nil && wt.Path != "" {
				out.containRoot = wt.Path
			}
		}
		if out.workspaceMode == "new_per_run" {
			out.workspaceID = nil
		}
		return out, nil
	}

	return out, rpcError("invalid_argument", "An automation target (--repo, --workspace, or projectId) is required.")
}

type rawPrecheckInput struct {
	Command        string `json:"command"`
	TimeoutSeconds *int   `json:"timeoutSeconds"`
}

func parseAndNormalizePrecheck(raw json.RawMessage, hasField bool, current *AutomationPrecheck) (*AutomationPrecheck, *orcarpc.RPCError) {
	if !hasField {
		return current, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var in rawPrecheckInput
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return nil, rpcError("invalid_argument", "Invalid precheck configuration")
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		return nil, rpcError("invalid_argument", "Missing precheck command")
	}
	timeout := DefaultAutomationPrecheckTimeoutSecs
	if in.TimeoutSeconds != nil {
		if *in.TimeoutSeconds < 1 || *in.TimeoutSeconds > MaxAutomationPrecheckTimeoutSecs {
			return nil, rpcError("invalid_argument", fmt.Sprintf("Precheck timeout must be between 1 and %d seconds.", MaxAutomationPrecheckTimeoutSecs))
		}
		timeout = *in.TimeoutSeconds
	}
	return &AutomationPrecheck{
		Command:        cmd,
		TimeoutSeconds: timeout,
	}, nil
}

func validateAutomationRunLimits(grace, timeout *int) *orcarpc.RPCError {
	if grace != nil && *grace < 1 {
		return rpcError("invalid_argument", "missedRunGraceMinutes must be a positive integer")
	}
	if timeout != nil && (*timeout < MinAutomationRunTimeoutMinutes || *timeout > MaxAutomationRunTimeoutMinutes) {
		return rpcError("invalid_argument", fmt.Sprintf("runTimeoutMinutes must be between %d and %d.", MinAutomationRunTimeoutMinutes, MaxAutomationRunTimeoutMinutes))
	}
	return nil
}

func (svc *AutomationService) handleCreate(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}

	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawParams, &rawFields); err != nil {
		return nil, rpcError("invalid_argument", "Invalid automation.create parameters")
	}
	// Strip forged callerSessionId on paired connections!
	if principal != nil {
		delete(rawFields, "callerSessionId")
	}

	if rawJSONSet(rawFields["bot"]) {
		return svc.handleBotCreate(ctx, principal, rawFields)
	}

	var p struct {
		CreationKey           string                       `json:"creationKey"`
		Name                  string                       `json:"name"`
		Prompt                string                       `json:"prompt"`
		AgentID               string                       `json:"agentId"`
		Provider              string                       `json:"provider"`
		Surface               string                       `json:"surface"`
		ExtraAgentArgs        *string                      `json:"extraAgentArgs"`
		LaunchSetupPatch      *AutomationLaunchSetupPatch  `json:"launchSetupPatch"`
		LaunchPreferences     *AutomationLaunchPreferences `json:"launchPreferences"`
		RunContext            *WorkspaceRunContext         `json:"runContext"`
		SourceContext         json.RawMessage              `json:"sourceContext"`
		Bot                   json.RawMessage              `json:"bot"`
		On                    json.RawMessage              `json:"on"`
		Once                  json.RawMessage              `json:"once"`
		ProjectID             string                       `json:"projectId"`
		Repo                  string                       `json:"repo"`
		Workspace             string                       `json:"workspace"`
		WorkspaceID           *string                      `json:"workspaceId"`
		Worktree              string                       `json:"worktree"`
		WorkspaceMode         string                       `json:"workspaceMode"`
		BaseBranch            *string                      `json:"baseBranch"`
		SetupDecision         string                       `json:"setupDecision"`
		SetupTrustHash        string                       `json:"setupTrustHash"`
		ReuseSession          *bool                        `json:"reuseSession"`
		Timezone              string                       `json:"timezone"`
		TimezoneExplicit      *bool                        `json:"timezoneExplicit"`
		RRule                 string                       `json:"rrule"`
		Schedule              string                       `json:"schedule"`
		DTStart               *int64                       `json:"dtstart"`
		Enabled               *bool                        `json:"enabled"`
		MissedRunGraceMinutes *int                         `json:"missedRunGraceMinutes"`
		RunTimeoutMinutes     *int                         `json:"runTimeoutMinutes"`
		KeepCleanWorkspaces   *int                         `json:"keepCleanWorkspaces"`
		Destination           *AutomationDestination       `json:"destination"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return nil, rpcError("invalid_argument", "Malformed automation.create parameters")
	}

	// Out-of-scope guards (bots, event triggers, once waits)
	if (len(bytes.TrimSpace(p.Bot)) > 0 && string(bytes.TrimSpace(p.Bot)) != "null") ||
		(len(bytes.TrimSpace(p.On)) > 0 && string(bytes.TrimSpace(p.On)) != "null" && string(bytes.TrimSpace(p.On)) != "[]") ||
		(len(bytes.TrimSpace(p.Once)) > 0 && string(bytes.TrimSpace(p.Once)) != "null") {
		if rawJSONSet(p.Once) {
			return nil, rpcError("invalid_argument", "--once needs --bot: a wait runs as a bot.")
		}
		return nil, rpcError("invalid_argument", "--on needs --bot: only a bot's automation starts on GitHub events.")
	}

	if destErr := svc.assertDestination(ctx, p.Destination); destErr != nil {
		return nil, destErr
	}

	svc.mu.Lock()
	defer svc.mu.Unlock()

	creationKey := strings.TrimSpace(p.CreationKey)
	if creationKey != "" {
		autos, _, lErr := loadAutomationSnapshotFromStore(ctx, store)
		if lErr == nil {
			for _, existing := range autos {
				if existing.CreationKey == creationKey {
					refreshAutomationLaunchSetupView(&existing)
					return map[string]any{"automation": existing}, nil
				}
			}
		}
	}

	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, rpcError("invalid_argument", "Missing automation name")
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return nil, rpcError("invalid_argument", "Missing automation prompt")
	}

	rawAgent := firstNonempty(p.AgentID, p.Provider)
	agentID, err := NormalizeAutomationAgentID(rawAgent)
	if err != nil {
		return nil, rpcError("invalid_argument", err.Error())
	}

	if p.WorkspaceMode != "" && p.WorkspaceMode != "existing" && p.WorkspaceMode != "new_per_run" {
		return nil, rpcError("invalid_argument", "Invalid workspaceMode: expected \"existing\" or \"new_per_run\"")
	}

	wsSel := firstNonempty(p.Workspace, "")
	if wsSel == "" && p.WorkspaceID != nil {
		wsSel = *p.WorkspaceID
	}
	if wsSel == "" && p.Worktree != "" && p.Repo == "" && p.ProjectID == "" && p.RunContext == nil {
		wsSel = p.Worktree
	}
	target, tErr := svc.resolveCreateOrUpdateTarget(ctx, p.Repo, wsSel, p.ProjectID, p.RunContext, p.WorkspaceMode, nil)
	if tErr != nil {
		return nil, tErr
	}

	if p.SetupDecision != "" && p.SetupDecision != "inherit" && p.SetupDecision != "run" && p.SetupDecision != "skip" {
		return nil, rpcError("invalid_argument", "Invalid setupDecision: expected \"inherit\", \"run\", or \"skip\"")
	}
	if p.SetupDecision != "" && p.SetupDecision != "inherit" && target.workspaceMode != "new_per_run" {
		return nil, rpcError("invalid_argument", "Repository setup choices (--setup) apply only to new_per_run automations.")
	}
	if len(p.SetupTrustHash) > 128 {
		return nil, rpcError("invalid_argument", "setupTrustHash exceeds 128 bytes")
	}

	reuseSession := false
	if p.ReuseSession != nil {
		reuseSession = *p.ReuseSession
	}
	if reuseSession && target.workspaceMode != "existing" {
		return nil, rpcError("invalid_argument", "Session reuse (--reuse-session) is only supported for existing-workspace automations.")
	}

	var baseBranch *string
	if p.BaseBranch != nil && strings.TrimSpace(*p.BaseBranch) != "" {
		if target.workspaceMode != "new_per_run" {
			return nil, rpcError("invalid_argument", "baseBranch applies only to new_per_run automations.")
		}
		vb, bErr := ValidateAutomationBaseBranch(ctx, *p.BaseBranch)
		if bErr != nil {
			return nil, rpcError("invalid_argument", bErr.Error())
		}
		baseBranch = &vb
	}

	_, hasExtraArgsField := rawFields["extraAgentArgs"]
	extraArgsVal := ""
	if hasExtraArgsField {
		if p.ExtraAgentArgs == nil {
			return nil, rpcError("invalid_argument", "Extra agent arguments must be text.")
		}
		extraArgsVal = *p.ExtraAgentArgs
	}
	launchSetup, lsErr := ApplyAndValidateLaunchSetup(
		agentID,
		principal,
		nil,
		p.Surface,
		hasExtraArgsField,
		extraArgsVal,
		p.LaunchSetupPatch,
		p.LaunchPreferences,
		reuseSession,
		target.containRoot,
		svc.s.root,
	)
	if lsErr != nil {
		return nil, rpcError("invalid_argument", lsErr.Error())
	}

	precheckRaw, hasPrecheck := rawFields["precheck"]
	precheck, pcErr := parseAndNormalizePrecheck(precheckRaw, hasPrecheck, nil)
	if pcErr != nil {
		return nil, pcErr
	}

	tz := strings.TrimSpace(p.Timezone)
	if tz != "" {
		if !IsKnownTimeZone(tz) {
			return nil, rpcError("invalid_argument", fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz))
		}
	} else {
		tz = LocalIANATimezone()
	}

	nowMS := time.Now().UnixMilli()
	dtstart := nowMS
	if p.DTStart != nil && *p.DTStart > 0 {
		dtstart = *p.DTStart
	}

	rawSchedule := firstNonempty(p.RRule, p.Schedule)
	canonSchedule, sErr := ValidateAutomationScheduleInput(rawSchedule, dtstart)
	if sErr != nil {
		return nil, rpcError("invalid_argument", sErr.Error())
	}
	nextRunAt, nErr := NextAutomationOccurrenceAfter(canonSchedule, dtstart, max(nowMS, dtstart-1), tz)
	if nErr != nil {
		return nil, rpcError("invalid_argument", nErr.Error())
	}

	if err := validateAutomationRunLimits(p.MissedRunGraceMinutes, p.RunTimeoutMinutes); err != nil {
		return nil, err
	}
	graceMins := DefaultAutomationMissedRunGraceMins
	if p.MissedRunGraceMinutes != nil {
		graceMins = *p.MissedRunGraceMinutes
	}
	if n := p.KeepCleanWorkspaces; n != nil && (*n < MinAutomationKeepCleanWorkspaces || *n > MaxAutomationKeepCleanWorkspaces) {
		return nil, rpcError("invalid_argument", fmt.Sprintf("keepCleanWorkspaces must be between %d and %d.", MinAutomationKeepCleanWorkspaces, MaxAutomationKeepCleanWorkspaces))
	}

	created := Automation{
		ID:                    newAutomationUUID(),
		CreationKey:           creationKey,
		Name:                  name,
		Prompt:                p.Prompt,
		Precheck:              precheck,
		AgentID:               agentID,
		Surface:               launchSetup.Surface,
		LaunchPreferences:     launchSetup.LaunchPreferences,
		AgentArgs:             launchSetup.AgentArgs,
		ExtraAgentArgs:        launchSetup.ExtraAgentArgs,
		RunContext:            target.runContext,
		SourceContext:         p.SourceContext,
		ProjectID:             target.projectID,
		ExecutionTargetType:   "local",
		ExecutionTargetID:     "local",
		SchedulerOwner:        "remote_host_service",
		WorkspaceMode:         target.workspaceMode,
		WorkspaceID:           target.workspaceID,
		BaseBranch:            baseBranch,
		SetupDecision:         p.SetupDecision,
		SetupTrustHash:        strings.TrimSpace(p.SetupTrustHash),
		ReuseSession:          reuseSession,
		Timezone:              tz,
		TimezoneExplicit:      p.TimezoneExplicit,
		RRule:                 canonSchedule,
		DTStart:               dtstart,
		Enabled:               p.Enabled == nil || *p.Enabled,
		NextRunAt:             nextRunAt,
		MissedRunPolicy:       "run_once_within_grace",
		MissedRunGraceMinutes: graceMins,
		RunTimeoutMinutes:     p.RunTimeoutMinutes,
		KeepCleanWorkspaces:   p.KeepCleanWorkspaces,
		CreatedAt:             nowMS,
		UpdatedAt:             nowMS,
	}
	refreshAutomationLaunchSetupView(&created)

	activeProf := store.ActiveProfileID()
	if err := mutateAutomationsInStore(ctx, store, activeProf, true, false, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		if creationKey != "" {
			for _, ex := range autos {
				if ex.CreationKey == creationKey {
					created = ex
					return autos, runs, false, false, nil
				}
			}
		}
		autos = append(autos, created)
		return autos, runs, true, false, nil
	}); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	sel := svc.projectItemSelector(ctx, created)
	svc.s.emitAutomationsChanged(toChangeSelector(sel), "mutation")
	refreshAutomationLaunchSetupView(&created)
	return map[string]any{"automation": created}, nil
}

func (svc *AutomationService) handleUpdate(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}

	var topFields map[string]json.RawMessage
	if err := json.Unmarshal(rawParams, &topFields); err != nil {
		return nil, rpcError("invalid_argument", "Invalid automation.update parameters")
	}
	if principal != nil {
		delete(topFields, "callerSessionId")
	}

	var env struct {
		ID                    string                       `json:"id"`
		Automation            string                       `json:"automation"`
		Updates               json.RawMessage              `json:"updates"`
		ExpectedOwner         *AutomationOwnerPrecondition `json:"expectedOwner"`
		Destination           *AutomationDestination       `json:"destination"`
		ExpectedWorkspaceMode string                       `json:"expectedWorkspaceMode"`
	}
	if err := json.Unmarshal(rawParams, &env); err != nil {
		return nil, rpcError("invalid_argument", "Malformed automation.update parameters")
	}
	id := strings.TrimSpace(firstNonempty(env.ID, env.Automation))
	if id == "" {
		return nil, rpcError("invalid_argument", "Missing automation id")
	}
	if destErr := svc.assertDestination(ctx, env.Destination); destErr != nil {
		return nil, destErr
	}

	updateRaw := env.Updates
	if len(bytes.TrimSpace(updateRaw)) == 0 {
		// Legacy flat update payload compatibility (`{ id, name, enabled, ... }`).
		updateRaw = rawParams
	}
	var patchFields map[string]json.RawMessage
	if err := json.Unmarshal(updateRaw, &patchFields); err != nil {
		return nil, rpcError("invalid_argument", "Invalid automation.update updates object")
	}

	var patch struct {
		Name                  *string                        `json:"name"`
		Prompt                *string                        `json:"prompt"`
		AgentID               *string                        `json:"agentId"`
		Provider              *string                        `json:"provider"`
		Surface               *string                        `json:"surface"`
		ExtraAgentArgs        *string                        `json:"extraAgentArgs"`
		LaunchSetupPatch      *AutomationLaunchSetupPatch    `json:"launchSetupPatch"`
		LaunchPreferences     *AutomationLaunchPreferences   `json:"launchPreferences"`
		RunContext            *WorkspaceRunContext           `json:"runContext"`
		SourceContext         json.RawMessage                `json:"sourceContext"`
		Bot                   json.RawMessage                `json:"bot"`
		On                    json.RawMessage                `json:"on"`
		Once                  json.RawMessage                `json:"once"`
		ProjectID             *string                        `json:"projectId"`
		Repo                  *string                        `json:"repo"`
		Workspace             *string                        `json:"workspace"`
		WorkspaceID           *string                        `json:"workspaceId"`
		WorkspaceMode         *string                        `json:"workspaceMode"`
		BaseBranch            *string                        `json:"baseBranch"`
		SetupDecision         *string                        `json:"setupDecision"`
		SetupTrustHash        *string                        `json:"setupTrustHash"`
		SetupReview           *orcarpc.AutomationSetupReview `json:"setupReview"`
		ReuseSession          *bool                          `json:"reuseSession"`
		Timezone              *string                        `json:"timezone"`
		TimezoneExplicit      *bool                          `json:"timezoneExplicit"`
		RRule                 *string                        `json:"rrule"`
		Schedule              *string                        `json:"schedule"`
		DTStart               *int64                         `json:"dtstart"`
		Enabled               *bool                          `json:"enabled"`
		MissedRunGraceMinutes *int                           `json:"missedRunGraceMinutes"`
		RunTimeoutMinutes     *int                           `json:"runTimeoutMinutes"`
		KeepCleanWorkspaces   *int                           `json:"keepCleanWorkspaces"`
	}
	if err := json.Unmarshal(updateRaw, &patch); err != nil {
		return nil, rpcError("invalid_argument", "Malformed automation.update fields")
	}

	if rawJSONSet(patch.Bot) || rawJSONSet(patch.Once) || svc.isBotAutomationID(ctx, id) {
		return svc.handleBotUpdate(ctx, principal, topFields, id, patchFields)
	}
	if rawJSONEventsSet(patch.On) {
		return nil, rpcError("invalid_argument", "--on needs --bot: only a bot's automation starts on events.")
	}
	if patch.DTStart != nil && *patch.DTStart >= botEventOnlyDTStart {
		return nil, rpcError("invalid_argument", "A project automation needs a schedule; --trigger none is only for a bot with events.")
	}

	svc.mu.Lock()
	defer svc.mu.Unlock()

	autos, runs, lErr := loadAutomationSnapshotFromStore(ctx, store)
	if lErr != nil {
		return nil, rpcError("runtime_error", lErr.Error())
	}
	current := automationByID(autos, id)
	if current == nil {
		return nil, rpcError("not_found", "Automation not found")
	}
	if fenceErr := svc.assertOwnerFence(ctx, principal, *current, env.ExpectedOwner, "mutate"); fenceErr != nil {
		return nil, fenceErr
	}
	if env.ExpectedWorkspaceMode != "" && current.WorkspaceMode != env.ExpectedWorkspaceMode {
		return nil, rpcError("invalid_argument", "This automation now runs in an existing worktree, so nothing was changed. Pass --workspace-mode new-per-run or omit --setup.")
	}

	// Prevent paired non-owner callers (`principal != nil`) from modifying execution targets, prompts,
	// precheck commands, or launch flags on an owner-approved autonomous-permission automation (`C4`).
	if principal != nil && autonomousPermissionModes[current.effectivePermissionMode()] {
		for _, forbiddenKey := range []string{
			"prompt", "agentId", "provider", "workspace", "workspaceId", "repo", "projectId",
			"runContext", "workspaceMode", "baseBranch", "setupDecision", "setupTrustHash", "setupReview",
			"precheck", "surface", "extraAgentArgs", "agentArgs", "launchSetupPatch",
			"launchPreferences", "reuseSession",
		} {
			if _, touched := patchFields[forbiddenKey]; touched {
				return nil, rpcError("permission_denied", "Paired callers cannot modify prompts, targets, or launch options on an owner-approved unattended automation.")
			}
		}
	}

	beforeSel := svc.projectItemSelector(ctx, *current)
	next := current.Clone()

	if patch.Name != nil {
		n := strings.TrimSpace(*patch.Name)
		if n == "" {
			return nil, rpcError("invalid_argument", "Automation name cannot be empty")
		}
		next.Name = n
	}
	if patch.Prompt != nil {
		if strings.TrimSpace(*patch.Prompt) == "" {
			return nil, rpcError("invalid_argument", "Automation prompt cannot be empty")
		}
		next.Prompt = *patch.Prompt
	}

	rawAgent := next.AgentID
	if patch.AgentID != nil {
		rawAgent = *patch.AgentID
	} else if patch.Provider != nil {
		rawAgent = *patch.Provider
	}
	normAgent, aErr := NormalizeAutomationAgentID(rawAgent)
	if aErr != nil {
		return nil, rpcError("invalid_argument", aErr.Error())
	}
	next.AgentID = normAgent

	wsMode := ""
	if patch.WorkspaceMode != nil {
		if *patch.WorkspaceMode != "existing" && *patch.WorkspaceMode != "new_per_run" {
			return nil, rpcError("invalid_argument", "Invalid workspaceMode: expected \"existing\" or \"new_per_run\"")
		}
		wsMode = *patch.WorkspaceMode
	}
	repoSel := ""
	if patch.Repo != nil {
		repoSel = *patch.Repo
	}
	projSel := ""
	if patch.ProjectID != nil {
		projSel = *patch.ProjectID
	}
	wsSel := ""
	if patch.Workspace != nil {
		wsSel = *patch.Workspace
	} else if patch.WorkspaceID != nil {
		wsSel = *patch.WorkspaceID
	}
	var runCtxParam *WorkspaceRunContext
	if _, hasRC := patchFields["runContext"]; hasRC {
		runCtxParam = patch.RunContext
	}
	target, tErr := svc.resolveCreateOrUpdateTarget(ctx, repoSel, wsSel, projSel, runCtxParam, wsMode, current)
	if tErr != nil {
		return nil, tErr
	}
	next.ProjectID = target.projectID
	next.WorkspaceMode = target.workspaceMode
	next.WorkspaceID = target.workspaceID
	next.RunContext = target.runContext
	if _, hasSC := patchFields["sourceContext"]; hasSC {
		next.SourceContext = patch.SourceContext
	}

	if next.WorkspaceMode == "existing" {
		next.BaseBranch = nil
		next.SetupDecision = ""
		next.SetupTrustHash = ""
	}
	if patch.SetupDecision != nil {
		sd := *patch.SetupDecision
		if sd != "" && sd != "inherit" && sd != "run" && sd != "skip" {
			return nil, rpcError("invalid_argument", "Invalid setupDecision")
		}
		if sd != "" && sd != "inherit" && next.WorkspaceMode != "new_per_run" {
			return nil, rpcError("invalid_argument", "Repository setup choices (--setup) apply only to new_per_run automations.")
		}
		next.SetupDecision = sd
	}
	if patch.SetupTrustHash != nil {
		if len(*patch.SetupTrustHash) > 128 {
			return nil, rpcError("invalid_argument", "setupTrustHash exceeds 128 bytes")
		}
		next.SetupTrustHash = strings.TrimSpace(*patch.SetupTrustHash)
	}

	if patch.ReuseSession != nil {
		next.ReuseSession = *patch.ReuseSession
	}
	if next.ReuseSession && next.WorkspaceMode != "existing" {
		return nil, rpcError("invalid_argument", "Session reuse (--reuse-session) is only supported for existing-workspace automations.")
	}

	if rawBB, hasBB := patchFields["baseBranch"]; hasBB {
		trimmedBB := bytes.TrimSpace(rawBB)
		if bytes.Equal(trimmedBB, []byte("null")) || (patch.BaseBranch != nil && strings.TrimSpace(*patch.BaseBranch) == "") {
			next.BaseBranch = nil
		} else if patch.BaseBranch != nil {
			if next.WorkspaceMode != "new_per_run" {
				return nil, rpcError("invalid_argument", "baseBranch applies only to new_per_run automations.")
			}
			vb, bErr := ValidateAutomationBaseBranch(ctx, *patch.BaseBranch)
			if bErr != nil {
				return nil, rpcError("invalid_argument", bErr.Error())
			}
			next.BaseBranch = &vb
		}
	}

	// A target-only edit must never carry a previous project's or branch's
	// approval forward, even when the new commands happen to have the same hash.
	branch := func(a *Automation) string {
		if a.BaseBranch == nil {
			return ""
		}
		return strings.TrimSpace(*a.BaseBranch)
	}
	targetChanged := current.WorkspaceMode != next.WorkspaceMode || current.RunRepoID() != next.RunRepoID() || branch(current) != branch(&next)
	if next.SetupDecision != "run" || next.WorkspaceMode != "new_per_run" ||
		(patch.SetupTrustHash == nil && (targetChanged || current.SetupDecision != "run")) {
		next.SetupTrustHash = ""
	}
	if review := patch.SetupReview; review != nil {
		// Snapshot runs are newest first. A review only dismisses its own skip;
		// a newer run, changed target or intervening approval needs a fresh review.
		var latest *AutomationRun
		for i := range runs {
			if runs[i].AutomationID == id {
				latest = &runs[i]
				break
			}
		}
		if latest == nil || latest.ID != review.RunID || latest.SetupSkippedReason != "setup-changed" ||
			current.SetupReviewedRunID == review.RunID || current.SetupDecision != "run" || current.WorkspaceMode != "new_per_run" ||
			current.RunRepoID() != review.RepoID || branch(current) != review.BaseBranch ||
			current.SetupTrustHash == "" || current.SetupTrustHash != review.PreviousTrustHash || patch.SetupTrustHash == nil {
			return nil, rpcError("invalid_argument", "Setup changed during review. Reopen the automation and review the current commands.")
		}
		next.SetupReviewedRunID = review.RunID
	}

	_, hasExtraArgsField := patchFields["extraAgentArgs"]
	extraArgsVal := ""
	if hasExtraArgsField {
		if patch.ExtraAgentArgs == nil {
			return nil, rpcError("invalid_argument", "Extra agent arguments must be text.")
		}
		extraArgsVal = *patch.ExtraAgentArgs
	}
	surfIn := ""
	if patch.Surface != nil {
		surfIn = *patch.Surface
	}
	launchSetup, lsErr := ApplyAndValidateLaunchSetup(
		next.AgentID,
		principal,
		current,
		surfIn,
		hasExtraArgsField,
		extraArgsVal,
		patch.LaunchSetupPatch,
		patch.LaunchPreferences,
		next.ReuseSession,
		target.containRoot,
		svc.s.root,
	)
	if lsErr != nil {
		return nil, rpcError("invalid_argument", lsErr.Error())
	}
	next.Surface = launchSetup.Surface
	next.ExtraAgentArgs = launchSetup.ExtraAgentArgs
	next.LaunchPreferences = launchSetup.LaunchPreferences
	next.AgentArgs = launchSetup.AgentArgs

	precheckRaw, hasPrecheck := patchFields["precheck"]
	pc, pcErr := parseAndNormalizePrecheck(precheckRaw, hasPrecheck, next.Precheck)
	if pcErr != nil {
		return nil, pcErr
	}
	next.Precheck = pc

	scheduleChanged := false
	if patch.Timezone != nil {
		tz := strings.TrimSpace(*patch.Timezone)
		if tz == "" || !IsKnownTimeZone(tz) {
			return nil, rpcError("invalid_argument", fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz))
		}
		next.Timezone = tz
		scheduleChanged = true
	}
	if patch.TimezoneExplicit != nil {
		next.TimezoneExplicit = patch.TimezoneExplicit
	}
	if patch.DTStart != nil && *patch.DTStart > 0 {
		next.DTStart = *patch.DTStart
		scheduleChanged = true
	}
	if patch.RRule != nil || patch.Schedule != nil {
		rawSched := ""
		if patch.RRule != nil {
			rawSched = *patch.RRule
		} else if patch.Schedule != nil {
			rawSched = *patch.Schedule
		}
		canonSched, sErr := ValidateAutomationScheduleInput(rawSched, next.DTStart)
		if sErr != nil {
			return nil, rpcError("invalid_argument", sErr.Error())
		}
		next.RRule = canonSched
		scheduleChanged = true
	}

	nowMS := time.Now().UnixMilli()
	if patch.Enabled != nil {
		wasDisabled := !next.Enabled
		next.Enabled = *patch.Enabled
		if wasDisabled && next.Enabled {
			scheduleChanged = true
		}
	}
	if scheduleChanged && IsRunnableAutomationSchedule(next.RRule, next.DTStart) {
		nextAt, nErr := NextAutomationOccurrenceAfter(next.RRule, next.DTStart, nowMS, next.Timezone)
		if nErr != nil {
			return nil, rpcError("invalid_argument", nErr.Error())
		}
		next.NextRunAt = nextAt
	}

	var timeout *int
	if raw, ok := patchFields["runTimeoutMinutes"]; ok {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			next.RunTimeoutMinutes = nil
		} else {
			timeout = patch.RunTimeoutMinutes
		}
	}
	if err := validateAutomationRunLimits(patch.MissedRunGraceMinutes, timeout); err != nil {
		return nil, err
	}
	if patch.MissedRunGraceMinutes != nil {
		next.MissedRunGraceMinutes = *patch.MissedRunGraceMinutes
	}
	if timeout != nil {
		next.RunTimeoutMinutes = timeout
	}
	if rawKC, hasKC := patchFields["keepCleanWorkspaces"]; hasKC {
		if bytes.Equal(bytes.TrimSpace(rawKC), []byte("null")) {
			next.KeepCleanWorkspaces = nil
		} else if patch.KeepCleanWorkspaces != nil {
			if *patch.KeepCleanWorkspaces < MinAutomationKeepCleanWorkspaces || *patch.KeepCleanWorkspaces > MaxAutomationKeepCleanWorkspaces {
				return nil, rpcError("invalid_argument", fmt.Sprintf("keepCleanWorkspaces must be between %d and %d.", MinAutomationKeepCleanWorkspaces, MaxAutomationKeepCleanWorkspaces))
			}
			next.KeepCleanWorkspaces = patch.KeepCleanWorkspaces
		}
	}

	next.UpdatedAt = nowMS
	refreshAutomationLaunchSetupView(&next)

	activeProf := store.ActiveProfileID()
	if err := mutateAutomationsInStore(ctx, store, activeProf, true, false, func(curAutos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range curAutos {
			if curAutos[i].ID == id {
				curAutos[i] = next
				return curAutos, runs, true, false, nil
			}
		}
		return nil, nil, false, false, errors.New("automation not found")
	}); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	afterSel := svc.projectItemSelector(ctx, next)
	svc.s.emitAutomationsChanged(toChangeSelector(afterSel), "mutation")
	if beforeSel.Kind != afterSel.Kind || beforeSel.TargetID != afterSel.TargetID {
		svc.s.emitAutomationsChanged(toChangeSelector(beforeSel), "mutation")
	}
	return map[string]any{"automation": next, "ok": true}, nil
}

func (svc *AutomationService) handleDelete(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	id, expected, parseErr := parseAutomationRef(rawParams, "delete")
	if parseErr != nil {
		return nil, parseErr
	}

	svc.mu.Lock()
	defer svc.mu.Unlock()

	autos, _, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	target := automationByID(autos, id)
	if target == nil {
		return nil, rpcError("not_found", "Automation not found")
	}
	if fenceErr := svc.assertOwnerFence(ctx, principal, *target, expected, "mutate"); fenceErr != nil {
		return nil, fenceErr
	}
	sel := svc.projectItemSelector(ctx, *target)

	// Cancel any active lane run for this deleted automation.
	svc.cancelAutomationLane(id)

	activeProf := store.ActiveProfileID()
	if err := mutateAutomationsInStore(ctx, store, activeProf, true, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		nextAutos := make([]Automation, 0, len(curAutos))
		for _, a := range curAutos {
			if a.ID != id {
				nextAutos = append(nextAutos, a)
			}
		}
		nextRuns := make([]AutomationRun, 0, len(curRuns))
		for _, r := range curRuns {
			if r.AutomationID != id {
				nextRuns = append(nextRuns, r)
			}
		}
		return nextAutos, nextRuns, true, true, nil
	}); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	svc.s.emitAutomationsChanged(toChangeSelector(sel), "mutation")
	return map[string]any{"removed": true, "deleted": true, "id": id, "ok": true}, nil
}

func (svc *AutomationService) cancelAutomationLane(automationID string) {
	svc.schedMu.Lock()
	lane := svc.lanes[automationID]
	delete(svc.lanes, automationID)
	svc.schedMu.Unlock()
	if lane != nil {
		lane.mu.Lock()
		cancel := lane.activeCancel
		lane.pendingSched = 0
		lane.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

func (svc *AutomationService) handleManualRun(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	var p automationRerunRequest
	if req.Method == "automation.rerun" {
		if principal != nil && principal.Scope == "mobile" {
			return nil, rpcError("permission_denied", "Rerun is not available to mobile callers.")
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(req.Params, &fields) != nil {
			return nil, rpcError("invalid_argument", "Invalid rerun parameters.")
		}
		// Match the exact field names used by authorizeAutomationCall.
		p.AutomationID, p.RunID = rawString(fields["automationId"]), rawString(fields["runId"])
		p.ClientWriteID = rawString(fields["clientWriteId"])
		if p.AutomationID == "" || p.RunID == "" || len(p.ClientWriteID) > 256 {
			return nil, rpcError("invalid_argument", "Rerun needs an automationId and a runId.")
		}
		if owner := fields["expectedOwner"]; rawJSONSet(owner) && json.Unmarshal(owner, &p.ExpectedOwner) != nil {
			return nil, rpcError("invalid_argument", "Invalid expected owner.")
		}
	} else {
		var parseErr *orcarpc.RPCError
		p.AutomationID, p.ExpectedOwner, parseErr = parseAutomationRef(req.Params, "runNow")
		if parseErr != nil {
			return nil, parseErr
		}
	}
	id, expected := p.AutomationID, p.ExpectedOwner
	svc.mu.Lock()
	activeProf := store.ActiveProfileID()
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		svc.mu.Unlock()
		return nil, rpcError("runtime_error", err.Error())
	}
	target := automationByID(autos, id)
	if target == nil {
		svc.mu.Unlock()
		return nil, rpcError("not_found", "Automation not found")
	}
	if fenceErr := svc.assertOwnerFence(ctx, principal, *target, expected, "execute"); fenceErr != nil {
		svc.mu.Unlock()
		return nil, fenceErr
	}

	nowMS := time.Now().UnixMilli()
	run := newPendingAutomationRun(target, runs, "manual", nowMS, nowMS)
	if p.RunID != "" {
		existing, rerunErr := p.prepare(&run, runs)
		if rerunErr != nil || existing != nil {
			svc.mu.Unlock()
			if rerunErr != nil {
				return nil, rerunErr
			}
			svc.projectRunOutput(autos, existing)
			return map[string]any{"run": *existing, "ok": true}, nil
		}
	}

	// Enforce 1-queued-manual-run bound per automation to prevent runNow spam floods!
	for _, r := range runs {
		if r.AutomationID == id && r.Trigger == "manual" && r.Status == "pending" {
			svc.mu.Unlock()
			return nil, rpcError("conflict", "A manual run is already queued for this automation.")
		}
	}

	if err := mutateAutomationsInStore(ctx, store, activeProf, true, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		current := automationByID(curAutos, id)
		if current == nil || current.UpdatedAt != target.UpdatedAt {
			return nil, nil, false, false, errors.New("The automation changed. Refresh and try again.")
		}
		current.LastRunAt = &nowMS
		curRuns = append([]AutomationRun{run}, curRuns...)
		return curAutos, curRuns, true, true, nil
	}); err != nil {
		svc.mu.Unlock()
		return nil, rpcError("runtime_error", err.Error())
	}
	sel := svc.projectItemSelector(ctx, *target)
	onRunNow := svc.onRunNowFn
	svc.mu.Unlock()

	svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")

	if onRunNow != nil {
		_ = onRunNow(ctx, activeProf, *target, run)
		// Re-read fresh status if synchronous dispatch already progressed it.
		if _, latestRuns, rErr := loadAutomationSnapshotFromStore(ctx, store); rErr == nil {
			for _, lr := range latestRuns {
				if lr.ID == run.ID {
					run = lr
					break
				}
			}
		}
	}

	return map[string]any{"run": run, "ok": true}, nil
}

// Older bot runs stored raw answers. Clean only the returned rows, before preview truncation.
// A finished one-shot wait can outlive its automation; its chat still identifies the bot.
func (svc *AutomationService) projectRunOutput(autos []Automation, run *AutomationRun) {
	if run.OutputSnapshot == nil || !strings.Contains(run.OutputSnapshot.Content, orcarpc.BotQuietMarker) {
		return
	}
	if a := automationByID(autos, run.AutomationID); a != nil {
		if a.isBotAutomation() {
			run.cleanBotOutput()
		}
	} else if run.ChatSessionID != nil && svc.s.botOfChat(*run.ChatSessionID) != "" {
		run.cleanBotOutput()
	}
}

func (svc *AutomationService) handleRuns(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var rawFields map[string]json.RawMessage
	if len(bytes.TrimSpace(rawParams)) > 0 && string(bytes.TrimSpace(rawParams)) != "null" {
		if err := json.Unmarshal(rawParams, &rawFields); err != nil {
			return nil, rpcError("invalid_argument", "Invalid automation.runs parameters")
		}
	}
	var p struct {
		AutomationID  string                       `json:"automationId"`
		ID            string                       `json:"id"`
		ExpectedOwner *AutomationOwnerPrecondition `json:"expectedOwner"`
		Limit         *int                         `json:"limit"`
		Cursor        *string                      `json:"cursor"`
		Preview       bool                         `json:"preview"`
		RunID         *string                      `json:"runId"`
	}
	if len(bytes.TrimSpace(rawParams)) > 0 && string(bytes.TrimSpace(rawParams)) != "null" {
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, rpcError("invalid_argument", "Malformed automation.runs parameters")
		}
	}
	autoID := strings.TrimSpace(firstNonempty(p.AutomationID, p.ID))
	_, hasRunID := rawFields["runId"]

	autos, runs, err := loadAutomationSnapshotFromStore(ctx, svc.s.catalog.currentStore())
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	if autoID != "" {
		if a := automationByID(autos, autoID); a != nil {
			if fenceErr := svc.assertOwnerFence(ctx, principal, *a, p.ExpectedOwner, "read"); fenceErr != nil {
				return nil, fenceErr
			}
		}
	}

	// Mode 1: Single-run lookup (`{ automationId, runId } -> { run }`)
	if hasRunID && p.RunID != nil {
		if autoID == "" {
			return nil, rpcError("invalid_argument", "A run id requires an automation id.")
		}
		wantRunID := strings.TrimSpace(*p.RunID)
		for _, r := range runs {
			if r.AutomationID == autoID && r.ID == wantRunID {
				svc.projectRunOutput(autos, &r)
				return map[string]any{"run": r}, nil
			}
		}
		return nil, rpcError("not_found", "Automation run not found")
	}

	filtered := runs
	if autoID != "" {
		filtered = make([]AutomationRun, 0, len(runs))
		for _, r := range runs {
			if r.AutomationID == autoID {
				filtered = append(filtered, r)
			}
		}
	}
	sortAutomationRunsNewestFirst(filtered)

	limitVal := 0
	if p.Limit != nil {
		if *p.Limit < 1 {
			return nil, rpcError("invalid_argument", "limit must be a positive integer")
		}
		limitVal = *p.Limit
	}
	cursorVal := ""
	if p.Cursor != nil {
		cursorVal = *p.Cursor
	}

	// Modes 2 and 3: Preview or full page.
	if p.Preview || p.Limit != nil || p.Cursor != nil {
		page := PaginateAutomationRuns(filtered, limitVal, cursorVal)
		for i := range page.Runs {
			svc.projectRunOutput(autos, &page.Runs[i])
		}
		if !p.Preview {
			return page, nil
		}
		previewed, pErr := PreviewAutomationRunsPage(page, AutomationPreviewReplyMaxBytes)
		if pErr != nil {
			return nil, rpcError("runtime_error", pErr.Error())
		}
		return previewed, nil
	}

	// Mode 4: Legacy unscoped/full `{ runs }`
	for i := range filtered {
		svc.projectRunOutput(autos, &filtered[i])
	}
	if filtered == nil {
		filtered = []AutomationRun{}
	}
	return map[string]any{"runs": filtered}, nil
}

func (svc *AutomationService) handleCancelRun(ctx context.Context, principal *paired.Principal, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	var p struct {
		AutomationID  string                       `json:"automationId"`
		ID            string                       `json:"id"`
		RunID         string                       `json:"runId"`
		Run           string                       `json:"run"`
		ExpectedOwner *AutomationOwnerPrecondition `json:"expectedOwner"`
	}
	if len(bytes.TrimSpace(rawParams)) > 0 && json.Unmarshal(rawParams, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid automation.cancelRun parameters")
	}
	autoID := strings.TrimSpace(firstNonempty(p.AutomationID, p.ID))
	runID := strings.TrimSpace(firstNonempty(p.RunID, p.Run))
	if autoID == "" && runID != "" {
		// A run names its automation.
		if _, runs, lErr := loadAutomationSnapshotFromStore(ctx, store); lErr == nil {
			for _, r := range runs {
				if r.ID == runID {
					autoID = r.AutomationID
				}
			}
		}
	}
	if autoID == "" || runID == "" {
		return nil, rpcError("invalid_argument", "Both automationId and runId are required")
	}

	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	targetAuto := automationByID(autos, autoID)
	if targetAuto == nil {
		return nil, rpcError("not_found", "Automation not found")
	}
	if fenceErr := svc.assertOwnerFence(ctx, principal, *targetAuto, p.ExpectedOwner, "mutate"); fenceErr != nil {
		return nil, fenceErr
	}

	var targetRun *AutomationRun
	for i := range runs {
		if runs[i].AutomationID == autoID && runs[i].ID == runID {
			targetRun = &runs[i]
			break
		}
	}
	if targetRun == nil {
		return nil, rpcError("not_found", "Automation run not found")
	}
	if IsFinalAutomationRunStatus(targetRun.Status) {
		svc.projectRunOutput(autos, targetRun)
		return map[string]any{"run": *targetRun, "ok": true, "canceled": false}, nil
	}

	svc.mu.Lock()
	cancelHook := svc.onCancelFn
	svc.mu.Unlock()

	activeProf := store.ActiveProfileID()
	if cancelHook != nil {
		updated, rpcErr := cancelHook(ctx, activeProf, *targetAuto, *targetRun)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if updated != nil {
			return map[string]any{"run": *updated, "ok": true, "canceled": true}, nil
		}
	}

	errMsg := "Cancelled"
	var updatedRun AutomationRun
	if err := mutateAutomationsInStore(ctx, store, activeProf, false, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range curRuns {
			if curRuns[i].ID == runID && curRuns[i].AutomationID == autoID {
				if !IsFinalAutomationRunStatus(curRuns[i].Status) {
					curRuns[i].Status = "dispatch_failed"
					curRuns[i].Error = &errMsg
					curRuns[i].ErrorCode = "runCancelled"
				}
				updatedRun = curRuns[i]
				return curAutos, curRuns, false, true, nil
			}
		}
		return nil, nil, false, false, errors.New("automation run not found")
	}); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}

	sel := svc.projectItemSelector(ctx, *targetAuto)
	svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
	return map[string]any{"run": updatedRun, "ok": true, "canceled": true}, nil
}

func (s *runtimeServer) ensureAutomations() *AutomationService {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if s.automations == nil {
		s.automations = newAutomationService(s)
	}
	return s.automations
}
