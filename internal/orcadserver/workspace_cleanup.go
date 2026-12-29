package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	workspaceCleanupHistoryName = "orca-workspace-cleanup-runs.json"
	workspaceCleanupRunLimit    = 20
	workspaceCleanupRowLimit    = 200
	workspaceCleanupDay         = 24 * time.Hour
)

type cleanupRule struct {
	Enabled bool `json:"enabled"`
}

type cleanupTimedRule struct {
	Enabled   bool   `json:"enabled"`
	AfterDays int    `json:"afterDays"`
	Action    string `json:"action,omitempty"`
}

type workspaceCleanupRules struct {
	BotWorkspaces        cleanupRule      `json:"botWorkspaces"`
	Merged               cleanupRule      `json:"merged"`
	Unchanged            cleanupTimedRule `json:"unchanged"`
	Inactive             cleanupTimedRule `json:"inactive"`
	AutomationRuns       cleanupRule      `json:"automationRuns"`
	OrchestrationWorkers cleanupRule      `json:"orchestrationWorkers"`
	KeepWhen             string           `json:"keepWhen"`
}

type workspaceCleanupRepoPolicy struct {
	Mode  string                 `json:"mode"`
	Rules *workspaceCleanupRules `json:"rules,omitempty"`
}

type workspaceCleanupWaiting struct {
	ElapsedDays int `json:"elapsedDays"`
	AfterDays   int `json:"afterDays"`
}

type workspaceCleanupEvaluation struct {
	Action  string                   `json:"action"`
	Reason  string                   `json:"reason,omitempty"`
	Cause   string                   `json:"cause,omitempty"`
	Waiting *workspaceCleanupWaiting `json:"waiting,omitempty"`
}

type workspaceCleanupRef struct {
	WorktreeID      string `json:"worktreeId"`
	ExecutionHostID string `json:"executionHostId,omitempty"`
	RepoID          string `json:"repoId"`
	RepoName        string `json:"repoName"`
	DisplayName     string `json:"displayName"`
	Branch          string `json:"branch"`
	Path            string `json:"path"`
}

type workspaceCleanupPreviewRow struct {
	workspaceCleanupRef
	Evaluation workspaceCleanupEvaluation `json:"evaluation"`
	FolderKey  string                     `json:"folderKey,omitempty"`
}

type workspaceCleanupRunRow struct {
	workspaceCleanupRef
	Outcome       string                   `json:"outcome"`
	Reason        string                   `json:"reason,omitempty"`
	KeepCause     string                   `json:"keepCause,omitempty"`
	Waiting       *workspaceCleanupWaiting `json:"waiting,omitempty"`
	KeptOnRecheck bool                     `json:"keptOnRecheck,omitempty"`
	BranchKept    string                   `json:"branchKept,omitempty"`
	Error         string                   `json:"error,omitempty"`
}

type workspaceCleanupCounts struct {
	Removed  int `json:"removed"`
	Archived int `json:"archived"`
	Kept     int `json:"kept"`
	Failed   int `json:"failed"`
}

type workspaceCleanupRun struct {
	ID         string                   `json:"id"`
	Trigger    string                   `json:"trigger"`
	StartedAt  int64                    `json:"startedAt"`
	FinishedAt int64                    `json:"finishedAt"`
	Counts     workspaceCleanupCounts   `json:"counts"`
	FreedBytes int64                    `json:"freedBytes"`
	Rows       []workspaceCleanupRunRow `json:"rows"`
	Error      string                   `json:"error,omitempty"`
}

type workspaceCleanupRunHistory struct {
	Version int                   `json:"version"`
	Runs    []workspaceCleanupRun `json:"runs"`
}

type workspaceCleanupRunState struct {
	sync.Mutex
	running bool
	done    chan struct{}
	last    workspaceCleanupRun
}

var workspaceCleanupStates sync.Map // map[*profile.Store]*workspaceCleanupRunState

func workspaceCleanupState(store *profile.Store) *workspaceCleanupRunState {
	state, _ := workspaceCleanupStates.LoadOrStore(store, &workspaceCleanupRunState{})
	return state.(*workspaceCleanupRunState)
}

func (c catalog) dispatchWorkspaceCleanup(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before using workspace cleanup")
	}
	switch req.Method {
	case "workspaceCleanup.preview":
		rules, overrideRepo, override, rpcErr := workspaceCleanupPreviewParams(ctx, store, req.Params)
		if rpcErr != nil {
			return nil, rpcErr
		}
		evaluatedAt := time.Now().UnixMilli()
		rows, rpcErr := c.workspaceCleanupRows(ctx, store, rules, overrideRepo, override, evaluatedAt)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"evaluatedAt": evaluatedAt, "rows": rows}, nil
	case "workspaceCleanup.report":
		runs := readWorkspaceCleanupRuns(store)
		state := workspaceCleanupState(store)
		state.Lock()
		running := state.running
		state.Unlock()
		return map[string]any{"runs": runs, "running": running, "nextRunAt": nil}, nil
	case "workspaceCleanup.runNow":
		var p struct {
			Trigger string `json:"trigger"`
		}
		if !decodeOptionalObject(req.Params, &p) || !validObjectKeys(req.Params, "trigger") {
			return nil, rpcError("invalid_argument", "Invalid workspace cleanup run parameters")
		}
		trigger := p.Trigger
		if trigger == "" {
			trigger = "run-now"
		}
		if trigger != "run-now" && trigger != "cli" {
			return nil, rpcError("invalid_argument", "trigger must be run-now or cli")
		}
		if err := ctx.Err(); err != nil {
			return nil, rpcError("runtime_error", "Workspace cleanup run was canceled before it started")
		}
		return c.runWorkspaceCleanup(ctx, store, trigger)
	default:
		return nil, rpcError("method_not_found", "Unknown workspace cleanup method: "+req.Method)
	}
}

func decodeOptionalObject(raw json.RawMessage, target any) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	return json.Unmarshal(raw, target) == nil
}

func validObjectKeys(raw json.RawMessage, allowed ...string) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false
	}
	set := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		set[key] = true
	}
	for key := range fields {
		if !set[key] {
			return false
		}
	}
	return true
}

func defaultWorkspaceCleanupRules() workspaceCleanupRules {
	return workspaceCleanupRules{
		BotWorkspaces: cleanupRule{Enabled: true},
		Unchanged:     cleanupTimedRule{AfterDays: 1},
		Inactive:      cleanupTimedRule{AfterDays: 30, Action: "delete"},
		KeepWhen:      "uncommitted",
	}
}

func cleanupRulesEnabled(rules workspaceCleanupRules) bool {
	return rules.BotWorkspaces.Enabled || rules.Merged.Enabled || rules.Unchanged.Enabled ||
		rules.Inactive.Enabled || rules.AutomationRuns.Enabled || rules.OrchestrationWorkers.Enabled
}

func decodeCleanupRules(raw json.RawMessage, base workspaceCleanupRules, strict bool) (workspaceCleanupRules, error) {
	out := base
	if len(raw) == 0 || string(raw) == "null" {
		return out, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return out, errors.New("rules must be an object")
	}
	known := map[string]bool{
		"botWorkspaces": true, "merged": true, "unchanged": true, "inactive": true,
		"automationRuns": true, "orchestrationWorkers": true, "keepWhen": true,
	}
	if strict {
		for key := range fields {
			if !known[key] {
				return out, fmt.Errorf("unknown cleanup rule %q", key)
			}
		}
		for _, key := range []string{"merged", "unchanged", "inactive", "automationRuns", "orchestrationWorkers", "keepWhen"} {
			if _, ok := fields[key]; !ok {
				return out, fmt.Errorf("cleanup rules require %q", key)
			}
		}
	}
	for name, target := range map[string]*cleanupRule{
		"botWorkspaces":        &out.BotWorkspaces,
		"merged":               &out.Merged,
		"automationRuns":       &out.AutomationRuns,
		"orchestrationWorkers": &out.OrchestrationWorkers,
	} {
		if value, ok := fields[name]; ok {
			if err := decodeEnabledRule(value, target, strict); err != nil {
				return out, fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	if value, ok := fields["unchanged"]; ok {
		if err := decodeTimedRule(value, &out.Unchanged, false, strict); err != nil {
			return out, fmt.Errorf("unchanged: %w", err)
		}
	}
	if value, ok := fields["inactive"]; ok {
		if err := decodeTimedRule(value, &out.Inactive, true, strict); err != nil {
			return out, fmt.Errorf("inactive: %w", err)
		}
	}
	if value, ok := fields["keepWhen"]; ok {
		var keepWhen string
		if json.Unmarshal(value, &keepWhen) != nil || (keepWhen != "uncommitted" && keepWhen != "any-local-files") {
			if strict {
				return out, errors.New("keepWhen must be uncommitted or any-local-files")
			}
		} else {
			out.KeepWhen = keepWhen
		}
	}
	if out.Inactive.Action != "delete" {
		// The reference host disables archive until it can recreate a checkout.
		out.Inactive.Action = "delete"
	}
	return out, nil
}

func decodeEnabledRule(raw json.RawMessage, target *cleanupRule, strict bool) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return errors.New("must be an object")
	}
	if strict && len(fields) != 1 {
		return errors.New("must contain only enabled")
	}
	value, ok := fields["enabled"]
	if !ok || json.Unmarshal(value, &target.Enabled) != nil {
		if strict {
			return errors.New("enabled must be a boolean")
		}
		return nil
	}
	return nil
}

func decodeTimedRule(raw json.RawMessage, target *cleanupTimedRule, inactive, strict bool) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return errors.New("must be an object")
	}
	allowed := map[string]bool{"enabled": true, "afterDays": true}
	if inactive {
		allowed["action"] = true
	}
	if strict {
		for key := range fields {
			if !allowed[key] {
				return fmt.Errorf("unknown field %q", key)
			}
		}
		for _, key := range []string{"enabled", "afterDays"} {
			if _, ok := fields[key]; !ok {
				return fmt.Errorf("%s is required", key)
			}
		}
		if inactive {
			if _, ok := fields["action"]; !ok {
				return errors.New("action is required")
			}
		}
	}
	if value, ok := fields["enabled"]; ok {
		if json.Unmarshal(value, &target.Enabled) != nil && strict {
			return errors.New("enabled must be a boolean")
		}
	}
	if value, ok := fields["afterDays"]; ok {
		var days float64
		if json.Unmarshal(value, &days) == nil && days >= 1 && days <= 3650 && days == float64(int(days)) {
			target.AfterDays = int(days)
		} else if strict {
			return errors.New("afterDays must be an integer from 1 to 3650")
		}
	}
	if value, ok := fields["action"]; ok {
		var action string
		if json.Unmarshal(value, &action) != nil || (action != "delete" && action != "archive") {
			if strict {
				return errors.New("action must be delete or archive")
			}
		} else {
			target.Action = action
		}
	}
	return nil
}

func workspaceCleanupPreviewParams(ctx context.Context, store *profile.Store, raw json.RawMessage) (workspaceCleanupRules, string, *workspaceCleanupRepoPolicy, *orcarpc.RPCError) {
	if !validObjectKeys(raw, "rules", "repoOverride") {
		return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "Invalid workspace cleanup preview parameters")
	}
	base, rpcErr := workspaceCleanupStoredRules(ctx, store)
	if rpcErr != nil {
		return workspaceCleanupRules{}, "", nil, rpcErr
	}
	var fields map[string]json.RawMessage
	if len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "Invalid workspace cleanup preview parameters")
		}
	}
	rules := base
	if incoming, ok := fields["rules"]; ok {
		parsed, err := decodeCleanupRules(incoming, base, true)
		if err != nil {
			return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "Invalid workspace cleanup rules: "+err.Error())
		}
		rules = parsed
	}
	var overrideRepo string
	var override *workspaceCleanupRepoPolicy
	if incoming, ok := fields["repoOverride"]; ok {
		var spec struct {
			RepoID string          `json:"repoId"`
			Policy json.RawMessage `json:"policy"`
		}
		if json.Unmarshal(incoming, &spec) != nil || strings.TrimSpace(spec.RepoID) == "" || !validObjectKeys(incoming, "repoId", "policy") {
			return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "repoOverride requires repoId and policy")
		}
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(incoming, &keys)
		if _, ok := keys["policy"]; !ok {
			return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "repoOverride requires policy")
		}
		overrideRepo = spec.RepoID
		storedPolicies, _ := workspaceCleanupRepoSettings(ctx, store, rules)
		baseForOverride := rules
		if existing := storedPolicies[overrideRepo]; existing != nil {
			baseForOverride = *existing
		}
		if string(spec.Policy) != "null" {
			var mode struct {
				Mode  string          `json:"mode"`
				Rules json.RawMessage `json:"rules"`
			}
			if json.Unmarshal(spec.Policy, &mode) != nil || !validObjectKeys(spec.Policy, "mode", "rules") {
				return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "Invalid repo cleanup policy")
			}
			switch mode.Mode {
			case "off":
				if !validObjectKeys(spec.Policy, "mode") {
					return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "off policy accepts only mode")
				}
				override = &workspaceCleanupRepoPolicy{Mode: "off"}
			case "custom":
				if len(mode.Rules) == 0 {
					return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "custom policy requires rules")
				}
				custom, err := decodeCleanupRules(mode.Rules, baseForOverride, true)
				if err != nil {
					return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "Invalid project cleanup rules: "+err.Error())
				}
				override = &workspaceCleanupRepoPolicy{Mode: "custom", Rules: &custom}
			default:
				return workspaceCleanupRules{}, "", nil, rpcError("invalid_argument", "repo cleanup mode must be off or custom")
			}
		}
	}
	return rules, overrideRepo, override, nil
}

func workspaceCleanupStoredRules(ctx context.Context, store *profile.Store) (workspaceCleanupRules, *orcarpc.RPCError) {
	rules := defaultWorkspaceCleanupRules()
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil {
		return rules, rpcError("runtime_error", err.Error())
	}
	var settings map[string]json.RawMessage
	if len(raw) != 0 && json.Unmarshal(raw, &settings) != nil {
		return rules, rpcError("runtime_error", "Stored settings are invalid")
	}
	if settings != nil {
		if normalized, normalizeErr := decodeCleanupRules(settings["workspaceCleanupPolicy"], rules, false); normalizeErr == nil {
			rules = normalized
		}
	}
	return rules, nil
}

func (c catalog) workspaceCleanupRows(ctx context.Context, store *profile.Store, global workspaceCleanupRules, overrideRepo string, override *workspaceCleanupRepoPolicy, now int64) ([]workspaceCleanupPreviewRow, *orcarpc.RPCError) {
	listedValue, rpcErr := c.worktreeList(ctx, nil)
	if rpcErr != nil {
		return nil, rpcErr
	}
	listed := listedValue.(worktreeList)
	ws := c.currentWorkspace()
	policies, bases := workspaceCleanupRepoSettings(ctx, store, global)
	unavailable := make(map[string]bool, len(listed.Unavailable))
	for _, id := range listed.Unavailable {
		unavailable[id] = true
	}
	rows := make([]workspaceCleanupPreviewRow, 0, len(listed.Worktrees))
	for _, wt := range listed.Worktrees {
		if err := ctx.Err(); err != nil {
			return nil, rpcError("runtime_error", "Workspace cleanup scan was canceled")
		}
		if overrideRepo != "" && wt.RepoID != overrideRepo {
			continue
		}
		repo, ok := c.findLocalRepo("id:" + wt.RepoID)
		if !ok || !isLocalRepo(repo) {
			continue
		}
		rules := policies[repo.ID]
		if rules == nil {
			rules = &global
		}
		if overrideRepo == repo.ID {
			switch {
			case override == nil:
				// Null previews the inherited host policy, as if this repo override were cleared.
				rules = &global
			case override.Mode == "off":
				off := withEveryWorkspaceCleanupRuleOff(*rules)
				rules = &off
			case override.Mode == "custom" && override.Rules != nil:
				rules = override.Rules
			}
		}
		ref := workspaceCleanupRef{
			WorktreeID: wt.ID, RepoID: repo.ID, RepoName: repo.Label(),
			DisplayName: wt.Label(), Branch: strings.TrimPrefix(wt.Branch, "refs/heads/"), Path: wt.Path,
		}
		if wt.HostID != "" {
			ref.ExecutionHostID = wt.HostID
		}
		activity := workspaceCleanupActivityAt(wt, ws)
		baseRef := bases[repo.ID]
		gitEvidence := workspaceCleanupGitEvidence{}
		needsGit := rules.Merged.Enabled || rules.Unchanged.Enabled || rules.Inactive.Enabled
		if needsGit && !unavailable[repo.ID] && wt.Path != "" && !wt.IsMainWorktree && !workspace.PathsEqual(wt.Path, repo.Path) {
			gitEvidence = readWorkspaceCleanupGitEvidence(ctx, repo, wt, baseRef)
		} else if needsGit && unavailable[repo.ID] {
			gitEvidence.Error = "Workspace repository is unavailable"
		}
		evaluation := evaluateWorkspaceCleanupRow(ctx, c.server, wt, repo, *rules, now, activity, gitEvidence, unavailable[repo.ID])
		rows = append(rows, workspaceCleanupPreviewRow{workspaceCleanupRef: ref, Evaluation: evaluation})
	}
	return rows, nil
}

func workspaceCleanupRepoSettings(ctx context.Context, store *profile.Store, global workspaceCleanupRules) (map[string]*workspaceCleanupRules, map[string]string) {
	policies := make(map[string]*workspaceCleanupRules)
	bases := make(map[string]string)
	raw, err := store.ReadRawDomain(ctx, "repos")
	if err != nil || len(raw) == 0 {
		return policies, bases
	}
	var repos []map[string]json.RawMessage
	if json.Unmarshal(raw, &repos) != nil {
		return policies, bases
	}
	for _, entry := range repos {
		var id, base string
		_ = json.Unmarshal(entry["id"], &id)
		for _, key := range []string{"baseBranch", "baseRef", "defaultBranch"} {
			_ = json.Unmarshal(entry[key], &base)
			if strings.TrimSpace(base) != "" {
				break
			}
		}
		if id == "" {
			continue
		}
		bases[id] = strings.TrimSpace(base)
		if len(entry["workspaceCleanupPolicy"]) == 0 || string(entry["workspaceCleanupPolicy"]) == "null" {
			continue
		}
		var rawPolicy struct {
			Mode  string          `json:"mode"`
			Rules json.RawMessage `json:"rules"`
		}
		if json.Unmarshal(entry["workspaceCleanupPolicy"], &rawPolicy) != nil {
			continue
		}
		switch rawPolicy.Mode {
		case "off":
			off := withEveryWorkspaceCleanupRuleOff(global)
			policies[id] = &off
		case "custom":
			custom, parseErr := decodeCleanupRules(rawPolicy.Rules, global, false)
			if parseErr == nil {
				policies[id] = &custom
			}
		}
	}
	return policies, bases
}

func withEveryWorkspaceCleanupRuleOff(rules workspaceCleanupRules) workspaceCleanupRules {
	rules.BotWorkspaces.Enabled = false
	rules.Merged.Enabled = false
	rules.Unchanged.Enabled = false
	rules.Inactive.Enabled = false
	rules.AutomationRuns.Enabled = false
	rules.OrchestrationWorkers.Enabled = false
	return rules
}

func workspaceCleanupActivityAt(wt orcarpc.WorktreeInfo, ws profile.Workspace) int64 {
	activity := wt.LastActivityAt
	for id, meta := range ws.WorktreeMeta {
		if !workspace.WorktreeIDsEqual(id, wt.ID) {
			continue
		}
		if meta.CreatedAt != nil && *meta.CreatedAt > activity {
			activity = *meta.CreatedAt
		}
		break
	}
	if activity <= 0 {
		if info, err := os.Stat(wt.Path); err == nil {
			activity = info.ModTime().UnixMilli()
		}
	}
	return activity
}

type workspaceCleanupGitEvidence struct {
	Checked      bool
	Clean        bool
	Ignored      bool
	Merged       bool
	Ahead        int
	Head         string
	BaseRef      string
	LastCommitAt int64
	Error        string
}

func readWorkspaceCleanupGitEvidence(ctx context.Context, repo orcarpc.RepoInfo, wt orcarpc.WorktreeInfo, configuredBase string) workspaceCleanupGitEvidence {
	evidence := workspaceCleanupGitEvidence{}
	if _, err := os.Stat(wt.Path); err != nil {
		evidence.Error = "Workspace checkout is missing"
		return evidence
	}
	root, _, err := runGitCommand(ctx, wt.Path, 5*time.Second, "rev-parse", "--show-toplevel")
	if err != nil || !workspace.PathsEqual(strings.TrimSpace(string(root)), wt.Path) {
		evidence.Error = "Workspace Git directory could not be verified"
		return evidence
	}
	head, _, err := runGitCommand(ctx, wt.Path, 5*time.Second, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		evidence.Error = "Workspace HEAD could not be verified"
		return evidence
	}
	evidence.Head = strings.TrimSpace(string(head))
	status, _, err := runGitCommand(ctx, wt.Path, 10*time.Second, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		evidence.Error = "Workspace Git status could not be read"
		return evidence
	}
	evidence.Clean = len(status) == 0
	if strings.TrimSpace(configuredBase) == "" {
		remoteHead, _, headErr := runGitCommand(ctx, repo.Path, 5*time.Second, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
		if headErr == nil {
			configuredBase = strings.TrimSpace(string(remoteHead))
		}
	}
	if strings.TrimSpace(configuredBase) == "" {
		mainBranch, _, branchErr := runGitCommand(ctx, repo.Path, 5*time.Second, "symbolic-ref", "--quiet", "--short", "HEAD")
		if branchErr == nil && strings.TrimSpace(string(mainBranch)) != strings.TrimPrefix(wt.Branch, "refs/heads/") {
			configuredBase = strings.TrimSpace(string(mainBranch))
		}
	}
	if configuredBase == "" || !isSafeGitRefOrArg(configuredBase) {
		evidence.Error = "Workspace base branch could not be verified"
		return evidence
	}
	baseOID, _, err := runGitCommand(ctx, repo.Path, 5*time.Second, "rev-parse", "--verify", "--end-of-options", configuredBase+"^{commit}")
	if err != nil {
		evidence.Error = "Workspace base branch could not be verified"
		return evidence
	}
	evidence.BaseRef = configuredBase
	count, _, err := runGitCommand(ctx, wt.Path, 5*time.Second, "rev-list", "--count", strings.TrimSpace(string(baseOID))+"..HEAD")
	if err != nil {
		evidence.Error = "Workspace branch relationship could not be verified"
		return evidence
	}
	evidence.Ahead, err = strconv.Atoi(strings.TrimSpace(string(count)))
	if err != nil {
		evidence.Error = "Workspace branch relationship could not be verified"
		return evidence
	}
	ancestorOut, _, ancestorErr := runGitCommand(ctx, wt.Path, 5*time.Second, "merge-base", "--is-ancestor", "HEAD", strings.TrimSpace(string(baseOID)))
	_ = ancestorOut
	if ancestorErr == nil {
		evidence.Merged = evidence.Head != strings.TrimSpace(string(baseOID))
	} else {
		var exitErr *exec.ExitError
		if !errors.As(ancestorErr, &exitErr) || exitErr.ExitCode() != 1 {
			evidence.Error = "Workspace branch relationship could not be verified"
			return evidence
		}
	}
	commitTime, _, err := runGitCommand(ctx, wt.Path, 5*time.Second, "log", "-1", "--format=%ct", "HEAD")
	if err == nil {
		if sec, parseErr := strconv.ParseInt(strings.TrimSpace(string(commitTime)), 10, 64); parseErr == nil {
			evidence.LastCommitAt = sec * 1000
		}
	}
	evidence.Checked = true
	return evidence
}

func evaluateWorkspaceCleanupRow(ctx context.Context, server *runtimeServer, wt orcarpc.WorktreeInfo, repo orcarpc.RepoInfo, rules workspaceCleanupRules, now, activity int64, git workspaceCleanupGitEvidence, unavailable bool) workspaceCleanupEvaluation {
	keep := func(cause string, reason string) workspaceCleanupEvaluation {
		return workspaceCleanupEvaluation{Action: "keep", Cause: cause, Reason: reason}
	}
	if wt.IsMainWorktree || repo.Kind == "folder" || workspace.PathsEqual(wt.Path, repo.Path) {
		return keep("not-removable", "")
	}
	if !cleanupRulesEnabled(rules) {
		return keep("rules-off", "")
	}
	if wt.IsPinned {
		return keep("pinned", "")
	}
	if rules.BotWorkspaces.Enabled && wt.CreatedByAutomation {
		// GOrca has no bot ownership/hold inventory, so it cannot safely qualify this as idle.
		return keep("bot-storage-unverified", "bot-workspace")
	}
	var matched string
	var waiting *workspaceCleanupWaiting
	if activity <= 0 {
		activity = git.LastCommitAt
	}
	elapsed := int64(0)
	if activity > 0 {
		elapsed = now - activity
	}
	considerTime := func(reason string, days int) {
		if matched != "" || days <= 0 {
			return
		}
		if elapsed >= int64(days)*int64(workspaceCleanupDay/time.Millisecond) {
			matched = reason
			return
		}
		candidate := &workspaceCleanupWaiting{ElapsedDays: max(0, int(elapsed/int64(workspaceCleanupDay/time.Millisecond))), AfterDays: days}
		if waiting == nil || candidate.AfterDays-candidate.ElapsedDays < waiting.AfterDays-waiting.ElapsedDays {
			waiting = candidate
		}
	}
	if matched == "" && rules.Merged.Enabled && (unavailable || !git.Checked) {
		return keep("git-unknown", "")
	}
	if matched == "" && rules.Unchanged.Enabled && (unavailable || !git.Checked) {
		return keep("git-unknown", "")
	}
	if matched == "" && rules.Merged.Enabled && git.Merged {
		matched = "merged"
	}
	if matched == "" && rules.AutomationRuns.Enabled && wt.CreatedByAutomation {
		// GOrca does not have Orca's automation-run completion index; unknown is a hold.
		return keep("bot-storage-unverified", "automation-run")
	}
	if matched == "" && rules.OrchestrationWorkers.Enabled && wt.ParentWorktreeID != "" {
		// Without the orchestration worker DB, a release cannot be proven.
		return keep("bot-storage-unverified", "orchestration-worker")
	}
	if matched == "" && rules.Unchanged.Enabled && git.Ahead == 0 {
		if unavailable || !git.Checked {
			return keep("git-unknown", "")
		}
		if activity <= 0 {
			return keep("git-unknown", "")
		}
		considerTime("unchanged", rules.Unchanged.AfterDays)
	}
	if matched == "" && rules.Inactive.Enabled {
		if unavailable || git.Error != "" {
			return keep("git-unknown", "")
		}
		if activity <= 0 {
			return keep("git-unknown", "")
		}
		considerTime("inactive", rules.Inactive.AfterDays)
	}
	if matched == "" {
		if waiting != nil {
			return workspaceCleanupEvaluation{Action: "keep", Cause: "waiting", Waiting: waiting}
		}
		return keep("no-rule-matched", "")
	}
	if unavailable || !git.Checked || git.Error != "" {
		return keep("git-unknown", matched)
	}
	if activity <= 0 {
		return keep("git-unknown", matched)
	}
	if elapsed < int64(time.Hour/time.Millisecond) {
		return keep("recently-active", matched)
	}
	if wt.Active {
		return keep("active-workspace", matched)
	}
	if wt.PRState != "" && strings.EqualFold(wt.PRState, "open") {
		return keep("open-pr", matched)
	}
	if server != nil && server.automations != nil && server.automations.HasActiveRunInWorkspace(ctx, wt.ID) {
		return keep("agent-running", matched)
	}
	if workspaceCleanupHasOpenFiles(wt.ID, server) {
		return keep("unsaved-editor-changes", matched)
	}
	if cause := workspaceCleanupTerminalBlocker(ctx, server, wt); cause != "" {
		return keep(cause, matched)
	}
	if !git.Clean {
		return keep("uncommitted-changes", matched)
	}
	if rules.KeepWhen == "any-local-files" {
		ignored, _, err := runGitCommand(ctx, wt.Path, 10*time.Second, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
		if err != nil {
			return keep("git-unknown", matched)
		}
		if len(ignored) > 0 {
			return keep("ignored-files", matched)
		}
	}
	if git.Ahead > 0 {
		upstream, _, upstreamErr := runGitCommand(ctx, wt.Path, 5*time.Second, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
		if upstreamErr != nil {
			return keep("unpushed-commits", matched)
		}
		unpushed, _, countErr := runGitCommand(ctx, wt.Path, 5*time.Second, "rev-list", "--count", strings.TrimSpace(string(upstream))+"..HEAD")
		if countErr != nil {
			return keep("git-unknown", matched)
		}
		if count, parseErr := strconv.Atoi(strings.TrimSpace(string(unpushed))); parseErr != nil {
			return keep("git-unknown", matched)
		} else if count > 0 {
			return keep("unpushed-commits", matched)
		}
	}
	return workspaceCleanupEvaluation{Action: "delete", Reason: matched}
}

func workspaceCleanupHasOpenFiles(worktreeID string, server *runtimeServer) bool {
	if server == nil {
		return false
	}
	ws := server.catalog.currentWorkspace()
	for id, files := range ws.WorkspaceSession.OpenFilesByWorktree {
		if workspace.WorktreeIDsEqual(id, worktreeID) && len(files) > 0 {
			return true
		}
	}
	return false
}

func workspaceCleanupTerminalBlocker(ctx context.Context, server *runtimeServer, wt orcarpc.WorktreeInfo) string {
	if server == nil || server.terminal == nil || !server.terminal.hasLiveHost() {
		return ""
	}
	list, err := server.terminal.listSessions(ctx)
	if err != nil {
		return "terminal-unknown"
	}
	for _, session := range list.Sessions {
		if !session.IsAlive {
			continue
		}
		if session.TerminalHandle != "" {
			record, ok := server.terminal.loadDiskRecord(session.TerminalHandle)
			if ok && workspace.WorktreeIDsEqual(strings.TrimPrefix(record.WorktreeID, "id:"), wt.ID) {
				return "terminal-running"
			}
		}
		if session.CWD != nil && workspaceCleanupPathContains(wt.Path, *session.CWD) {
			return "terminal-running"
		}
	}
	return ""
}

func workspaceCleanupPathContains(root, candidate string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(candidate) == "" {
		return false
	}
	root, rootErr := filepath.Abs(root)
	candidate, candidateErr := filepath.Abs(candidate)
	if rootErr != nil || candidateErr != nil {
		return false
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func (c catalog) runWorkspaceCleanup(ctx context.Context, store *profile.Store, trigger string) (any, *orcarpc.RPCError) {
	state := workspaceCleanupState(store)
	state.Lock()
	if state.running {
		done := state.done
		state.Unlock()
		select {
		case <-done:
			state.Lock()
			run := state.last
			state.Unlock()
			return run, nil
		case <-ctx.Done():
			return nil, rpcError("runtime_timeout", "Workspace cleanup is still running on the host")
		}
	}
	state.running = true
	state.done = make(chan struct{})
	done := state.done
	state.Unlock()
	runCtx := context.Background()
	if c.server != nil && c.server.runCtx != nil {
		runCtx = c.server.runCtx
	}
	go func() {
		run := c.executeWorkspaceCleanup(runCtx, store, trigger)
		state.Lock()
		state.last = run
		state.running = false
		close(done)
		state.Unlock()
	}()
	select {
	case <-done:
		state.Lock()
		run := state.last
		state.Unlock()
		return run, nil
	case <-ctx.Done():
		return nil, rpcError("runtime_timeout", "Workspace cleanup is still running on the host")
	}
}

func (c catalog) executeWorkspaceCleanup(ctx context.Context, store *profile.Store, trigger string) workspaceCleanupRun {
	started := time.Now().UnixMilli()
	run := workspaceCleanupRun{
		ID: randomCleanupID(), Trigger: trigger, StartedAt: started,
		Counts: workspaceCleanupCounts{}, Rows: []workspaceCleanupRunRow{},
	}
	rules, rpcErr := workspaceCleanupStoredRules(ctx, store)
	if rpcErr != nil {
		run.Error = rpcErr.Message
		run.FinishedAt = time.Now().UnixMilli()
		return run
	}
	if cleanupRulesEnabled(rules) {
		previewRows, scanErr := c.workspaceCleanupRows(ctx, store, rules, "", nil, started)
		if scanErr != nil {
			run.Error = scanErr.Message
		} else {
			// Remove deeper worktrees before their parents, as the reference runner does.
			sort.SliceStable(previewRows, func(i, j int) bool {
				return len(previewRows[i].Path) > len(previewRows[j].Path)
			})
			for _, row := range previewRows {
				if ctx.Err() != nil {
					run.Error = "Workspace cleanup stopped before the next workspace."
					break
				}
				runRow := workspaceCleanupRunRow{workspaceCleanupRef: row.workspaceCleanupRef}
				if row.Evaluation.Action != "delete" {
					if row.Evaluation.Cause == "rules-off" || row.Evaluation.Cause == "project-off" || row.Evaluation.Cause == "not-removable" {
						continue
					}
					runRow.Outcome = "kept"
					runRow.Reason = row.Evaluation.Reason
					runRow.KeepCause = row.Evaluation.Cause
					runRow.Waiting = row.Evaluation.Waiting
					run.Rows = append(run.Rows, runRow)
					continue
				}
				runRow.Reason = row.Evaluation.Reason
				// Re-list and re-evaluate immediately before removal; branch/path changes invalidate the preview.
				fresh, freshErr := c.workspaceCleanupRows(ctx, store, rules, row.RepoID, nil, time.Now().UnixMilli())
				if freshErr != nil {
					runRow.Outcome = "failed"
					runRow.Error = freshErr.Message
					run.Rows = append(run.Rows, runRow)
					continue
				}
				var current *workspaceCleanupPreviewRow
				for i := range fresh {
					if workspace.WorktreeIDsEqual(fresh[i].WorktreeID, row.WorktreeID) {
						current = &fresh[i]
						break
					}
				}
				if current == nil || current.Path != row.Path || current.Branch != row.Branch || current.Evaluation.Action != "delete" || current.Evaluation.Reason != row.Evaluation.Reason {
					runRow.Outcome = "kept"
					runRow.KeepCause = "git-unknown"
					runRow.KeptOnRecheck = true
					run.Rows = append(run.Rows, runRow)
					continue
				}
				if ctx.Err() != nil {
					run.Error = "Workspace cleanup stopped before the next workspace."
					break
				}
				removed, removeErr, _ := c.dispatchWorkspaceExtras(ctx, localrpc.Request{
					Method: "worktree.rm", Params: mustJSON(map[string]any{"worktree": "id:" + row.WorktreeID}),
				})
				if removeErr != nil {
					runRow.Outcome = "failed"
					runRow.Error = removeErr.Message
				} else if result, ok := removed.(map[string]any); ok && result["removed"] == true {
					runRow.Outcome = "removed"
				} else {
					runRow.Outcome = "failed"
					runRow.Error = "Workspace removal did not complete."
				}
				run.Rows = append(run.Rows, runRow)
			}
		}
	}
	run.FinishedAt = time.Now().UnixMilli()
	run.Counts, run.Rows = summarizeWorkspaceCleanupRows(run.Rows)
	if err := persistWorkspaceCleanupRun(store, run); err != nil && run.Error == "" {
		run.Error = "Could not save the workspace cleanup report: " + err.Error()
	}
	return run
}

func summarizeWorkspaceCleanupRows(rows []workspaceCleanupRunRow) (workspaceCleanupCounts, []workspaceCleanupRunRow) {
	counts := workspaceCleanupCounts{}
	kept := rows[:0]
	for _, row := range rows {
		switch row.Outcome {
		case "removed":
			counts.Removed++
		case "archived":
			counts.Archived++
		case "failed":
			counts.Failed++
		default:
			counts.Kept++
		}
		kept = append(kept, row)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		rank := func(row workspaceCleanupRunRow) int {
			if row.Outcome != "kept" {
				return 0
			}
			if row.Reason != "" || row.KeptOnRecheck || row.KeepCause == "open-pr" || row.KeepCause == "bot-storage-unverified" || row.KeepCause == "bot-work-active" {
				return 1
			}
			if row.KeepCause == "waiting" {
				return 3
			}
			if row.KeepCause == "no-rule-matched" {
				return 4
			}
			return 2
		}
		if rank(kept[i]) != rank(kept[j]) {
			return rank(kept[i]) < rank(kept[j])
		}
		return kept[i].WorktreeID < kept[j].WorktreeID
	})
	if len(kept) > workspaceCleanupRowLimit {
		kept = kept[:workspaceCleanupRowLimit]
	}
	return counts, kept
}

func cleanupHistoryPath(store *profile.Store) string {
	return filepath.Join(store.Root(), "profiles", store.ActiveProfileID(), workspaceCleanupHistoryName)
}

func readWorkspaceCleanupRuns(store *profile.Store) []workspaceCleanupRun {
	raw, err := os.ReadFile(cleanupHistoryPath(store))
	if err != nil {
		return []workspaceCleanupRun{}
	}
	var history workspaceCleanupRunHistory
	if json.Unmarshal(raw, &history) != nil || history.Version != 1 {
		return []workspaceCleanupRun{}
	}
	if history.Runs == nil {
		return []workspaceCleanupRun{}
	}
	if len(history.Runs) > workspaceCleanupRunLimit {
		history.Runs = history.Runs[:workspaceCleanupRunLimit]
	}
	return history.Runs
}

// workspaceCleanupHistoryMu: a scheduled pass and a requested run may save their reports at once.
var workspaceCleanupHistoryMu sync.Mutex

func persistWorkspaceCleanupRun(store *profile.Store, run workspaceCleanupRun) error {
	workspaceCleanupHistoryMu.Lock()
	defer workspaceCleanupHistoryMu.Unlock()
	path := cleanupHistoryPath(store)
	if err := orcad.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	runs := append([]workspaceCleanupRun{run}, readWorkspaceCleanupRuns(store)...)
	if len(runs) > workspaceCleanupRunLimit {
		runs = runs[:workspaceCleanupRunLimit]
	}
	raw, err := json.Marshal(workspaceCleanupRunHistory{Version: 1, Runs: runs})
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(path, raw)
}

func randomCleanupID() string {
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return fmt.Sprintf("cleanup-%d", time.Now().UnixNano())
	}
	return id
}
