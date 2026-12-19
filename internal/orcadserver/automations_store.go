package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
)

type legacyStubAutomationItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Schedule  string `json:"schedule,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type legacyStubAutomationRun struct {
	ID           string `json:"id"`
	AutomationID string `json:"automationId"`
	Status       string `json:"status"`
	StartedAt    int64  `json:"startedAt"`
	FinishedAt   int64  `json:"finishedAt,omitempty"`
}

type legacyStubAutomationsDomain struct {
	Items []legacyStubAutomationItem `json:"items"`
	Runs  []legacyStubAutomationRun  `json:"runs"`
}

func decodeAutomationsDomain(raw json.RawMessage) ([]Automation, []AutomationRun) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []Automation{}, nil
	}
	if trimmed[0] == '[' {
		var list []Automation
		if json.Unmarshal(trimmed, &list) == nil {
			for i := range list {
				normalizeLoadedAutomation(&list[i])
			}
			return list, nil
		}
		return []Automation{}, nil
	}
	if trimmed[0] == '{' {
		var stub legacyStubAutomationsDomain
		if json.Unmarshal(trimmed, &stub) == nil {
			list := make([]Automation, 0, len(stub.Items))
			for _, it := range stub.Items {
				rrule := strings.TrimSpace(it.Schedule)
				if rrule == "" || !IsRunnableAutomationSchedule(rrule, it.CreatedAt) {
					rrule = "FREQ=DAILY;BYHOUR=9;BYMINUTE=0"
				}
				dtstart := it.CreatedAt
				if dtstart <= 0 {
					dtstart = time.Now().UnixMilli()
				}
				tz := LocalIANATimezone()
				nextAt, err := NextAutomationOccurrenceAfter(rrule, dtstart, time.Now().UnixMilli(), tz)
				if err != nil {
					nextAt = dtstart + automationDayMS
				}
				wsMode := "new_per_run"
				var wsID *string
				projID := ""
				if wt := strings.TrimSpace(it.Worktree); wt != "" {
					wsMode = "existing"
					cleanWT := strings.TrimPrefix(wt, "id:")
					wsID = &cleanWT
					if rid, _, _, ok := workspace.SplitWorktreeID(cleanWT); ok {
						projID = rid
					}
				}
				a := Automation{
					ID:                    it.ID,
					Name:                  firstNonempty(it.Name, "Automation"),
					Prompt:                firstNonempty(it.Prompt, "Run scheduled task"),
					AgentID:               "claude",
					Surface:               "terminal",
					ProjectID:             projID,
					ExecutionTargetType:   "local",
					ExecutionTargetID:     "local",
					SchedulerOwner:        "remote_host_service",
					WorkspaceMode:         wsMode,
					WorkspaceID:           wsID,
					Timezone:              tz,
					RRule:                 rrule,
					DTStart:               dtstart,
					Enabled:               it.Enabled,
					NextRunAt:             nextAt,
					MissedRunPolicy:       "run_once_within_grace",
					MissedRunGraceMinutes: DefaultAutomationMissedRunGraceMins,
					CreatedAt:             dtstart,
					UpdatedAt:             max(it.UpdatedAt, dtstart),
				}
				normalizeLoadedAutomation(&a)
				list = append(list, a)
			}
			var migratedRuns []AutomationRun
			for idx, sr := range stub.Runs {
				started := sr.StartedAt
				if started <= 0 {
					started = time.Now().UnixMilli()
				}
				status := sr.Status
				if status == "" {
					status = "completed"
				}
				migratedRuns = append(migratedRuns, AutomationRun{
					ID:           sr.ID,
					AutomationID: sr.AutomationID,
					Title:        fmt.Sprintf("Run #%d", idx+1),
					ScheduledFor: started,
					Status:       status,
					Trigger:      "manual",
					SessionKind:  "terminal",
					StartedAt:    &started,
					DispatchedAt: &started,
					CreatedAt:    started,
					RunNumber:    idx + 1,
				})
			}
			return list, migratedRuns
		}
	}
	return []Automation{}, nil
}

func decodeAutomationRunsDomain(raw json.RawMessage) []AutomationRun {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []AutomationRun{}
	}
	var list []AutomationRun
	if json.Unmarshal(trimmed, &list) == nil && list != nil {
		return list
	}
	return []AutomationRun{}
}

func normalizeLoadedAutomation(a *Automation) {
	if a.AgentID == "agy" {
		a.AgentID = "antigravity"
	}
	if a.ExecutionTargetType == "" {
		a.ExecutionTargetType = "local"
	}
	if a.ExecutionTargetID == "" {
		a.ExecutionTargetID = "local"
	}
	if a.SchedulerOwner == "" {
		a.SchedulerOwner = "remote_host_service"
	}
	if a.WorkspaceMode != "existing" && a.WorkspaceMode != "new_per_run" {
		if a.WorkspaceID != nil && *a.WorkspaceID != "" {
			a.WorkspaceMode = "existing"
		} else {
			a.WorkspaceMode = "new_per_run"
		}
	}
	if a.MissedRunPolicy == "" {
		a.MissedRunPolicy = "run_once_within_grace"
	}
	if a.MissedRunGraceMinutes <= 0 {
		a.MissedRunGraceMinutes = DefaultAutomationMissedRunGraceMins
	}
	if a.Timezone == "" {
		a.Timezone = LocalIANATimezone()
	}
	if a.Surface == "" && a.LaunchSetup != nil && a.LaunchSetup.Surface != "" {
		a.Surface = a.LaunchSetup.Surface
	}
	if a.Surface == "" {
		a.Surface = "terminal"
	}
	if a.RunTimeoutMinutes != nil {
		clamped := clampAutomationInt(*a.RunTimeoutMinutes, MinAutomationRunTimeoutMinutes, MaxAutomationRunTimeoutMinutes)
		a.RunTimeoutMinutes = &clamped
	}
	if a.KeepCleanWorkspaces != nil {
		clamped := clampAutomationInt(*a.KeepCleanWorkspaces, MinAutomationKeepCleanWorkspaces, MaxAutomationKeepCleanWorkspaces)
		a.KeepCleanWorkspaces = &clamped
	}
	if a.RunContext != nil {
		if a.RunContext.Kind == "" || a.RunContext.Kind == "repo" {
			a.RunContext.Kind = "workspace-run"
		}
		if a.RunContext.HostID == "" {
			a.RunContext.HostID = "local"
		}
		if a.RunContext.ProjectHostSetupID == "" && a.RunContext.RepoID != "" {
			a.RunContext.ProjectHostSetupID = "setup:local:" + a.RunContext.RepoID
		}
	}
	refreshAutomationLaunchSetupView(a)
}

func refreshAutomationLaunchSetupView(a *Automation) {
	surf := a.Surface
	if surf == "" {
		surf = "terminal"
	}
	a.Surface = surf
	ls := &AutomationLaunchSetup{
		Surface:        surf,
		ExtraAgentArgs: a.ExtraAgentArgs,
	}
	if a.LaunchPreferences != nil {
		cp := *a.LaunchPreferences
		ls.LaunchPreferences = &cp
	}
	if a.AgentArgs != nil {
		aa := *a.AgentArgs
		ls.AgentArgs = &aa
	}
	a.LaunchSetup = ls
}

func loadAutomationSnapshotFromStore(ctx context.Context, store *profile.Store) ([]Automation, []AutomationRun, error) {
	if store == nil {
		return []Automation{}, []AutomationRun{}, nil
	}
	rawAuto, err := store.ReadRawDomain(ctx, "automations")
	if err != nil {
		return nil, nil, err
	}
	rawRuns, err := store.ReadRawDomain(ctx, "automationRuns")
	if err != nil {
		return nil, nil, err
	}
	autos, stubRuns := decodeAutomationsDomain(rawAuto)
	runs := decodeAutomationRunsDomain(rawRuns)
	if len(runs) == 0 && len(stubRuns) > 0 {
		runs = stubRuns
	}
	sortAutomationRunsNewestFirst(runs)
	return autos, runs, nil
}

func mutateAutomationsInStore(
	ctx context.Context,
	store *profile.Store,
	expectedProfileID string,
	mutateAutos bool,
	_ bool,
	fn func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error),
) error {
	if store == nil {
		return errors.New("profile store is read-only until migration completes")
	}
	// Always read both so migration from legacy stub object never drops stub runs.
	domains := []string{"automations", "automationRuns"}
	_, err := store.MutateDomainsForProfile(ctx, expectedProfileID, domains, automationDomainMutation(mutateAutos, fn))
	return err
}

func automationDomainMutation(
	mutateAutos bool,
	fn func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error),
) func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	return func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		autos, stubRuns := decodeAutomationsDomain(cur["automations"])
		runs := decodeAutomationRunsDomain(cur["automationRuns"])
		migratedFromStub := false
		if len(runs) == 0 && len(stubRuns) > 0 {
			runs = stubRuns
			migratedFromStub = true
		}
		nextAutos, nextRuns, writeAutos, writeRuns, mErr := fn(autos, runs)
		if mErr != nil {
			return nil, mErr
		}
		updates := make(map[string]json.RawMessage, 2)
		if writeAutos || (mutateAutos && nextAutos != nil) {
			if nextAutos == nil {
				nextAutos = []Automation{}
			}
			for i := range nextAutos {
				refreshAutomationLaunchSetupView(&nextAutos[i])
			}
			b, err := json.Marshal(nextAutos)
			if err != nil {
				return nil, err
			}
			updates["automations"] = b
		}
		if writeRuns || migratedFromStub {
			if nextRuns == nil {
				nextRuns = []AutomationRun{}
			}
			nextRuns = enforceAutomationRunRetention(nextRuns)
			sortAutomationRunsNewestFirst(nextRuns)
			b, err := json.Marshal(nextRuns)
			if err != nil {
				return nil, err
			}
			updates["automationRuns"] = b
		}
		return updates, nil
	}
}

// CompareAutomationRunsNewestFirst orders runs by `createdAt DESC`, then `id ASC` (matching Orca's keyset cursor).
func CompareAutomationRunsNewestFirst(a, b AutomationRun) int {
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt > b.CreatedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func sortAutomationRunsNewestFirst(runs []AutomationRun) {
	slices.SortFunc(runs, CompareAutomationRunsNewestFirst)
}

// enforceAutomationRunRetention keeps at most `MaxAutomationRunsPerAutomation` (100) runs per automation,
// evicting only runs in final statuses (`IsFinalAutomationRunStatus`) so active runs are never lost.
func enforceAutomationRunRetention(runs []AutomationRun) []AutomationRun {
	sortAutomationRunsNewestFirst(runs)
	counts := make(map[string]int)
	out := make([]AutomationRun, 0, len(runs))
	for _, r := range runs {
		c := counts[r.AutomationID]
		if c < MaxAutomationRunsPerAutomation || !IsFinalAutomationRunStatus(r.Status) {
			out = append(out, r)
			counts[r.AutomationID] = c + 1
		}
	}
	return out
}

func nextAutomationRunNumber(runs []AutomationRun, automationID string) int {
	maxNum := 0
	count := 0
	for _, r := range runs {
		if r.AutomationID == automationID {
			count++
			if r.RunNumber > maxNum {
				maxNum = r.RunNumber
			}
		}
	}
	if count > maxNum {
		maxNum = count
	}
	return maxNum + 1
}

// FoldOrAppendSkippedRun coalesces consecutive identical skipped scheduled runs (`occurrenceCount++`, `lastOccurrenceAt = scheduledFor`)
// instead of flooding the 100-run history buffer during prolonged offline or precheck-false intervals.
func FoldOrAppendSkippedRun(runs []AutomationRun, candidate AutomationRun) ([]AutomationRun, AutomationRun, bool) {
	sortAutomationRunsNewestFirst(runs)
	latestIdx := -1
	for i := range runs {
		if runs[i].AutomationID == candidate.AutomationID {
			latestIdx = i
			break
		}
	}
	if latestIdx >= 0 && IsSkippedAutomationRunStatus(candidate.Status) {
		latest := &runs[latestIdx]
		sameErr := (latest.Error == nil && candidate.Error == nil) ||
			(latest.Error != nil && candidate.Error != nil && *latest.Error == *candidate.Error)
		samePrecheck := (latest.PrecheckResult == nil && candidate.PrecheckResult == nil) ||
			(latest.PrecheckResult != nil && candidate.PrecheckResult != nil &&
				latest.PrecheckResult.Command == candidate.PrecheckResult.Command &&
				((latest.PrecheckResult.ExitCode == nil && candidate.PrecheckResult.ExitCode == nil) ||
					(latest.PrecheckResult.ExitCode != nil && candidate.PrecheckResult.ExitCode != nil && *latest.PrecheckResult.ExitCode == *candidate.PrecheckResult.ExitCode)) &&
				latest.PrecheckResult.TimedOut == candidate.PrecheckResult.TimedOut)
		if latest.Trigger == "scheduled" && candidate.Trigger == "scheduled" && latest.Status == candidate.Status && sameErr && samePrecheck {
			if latest.OccurrenceCount < 1 {
				latest.OccurrenceCount = 1
			}
			if candidate.ScheduledFor > latest.ScheduledFor && (latest.LastOccurrenceAt == nil || candidate.ScheduledFor > *latest.LastOccurrenceAt) {
				latest.OccurrenceCount++
				sched := candidate.ScheduledFor
				latest.LastOccurrenceAt = &sched
			}
			return runs, *latest, true
		}
	}
	if candidate.RunNumber <= 0 {
		candidate.RunNumber = nextAutomationRunNumber(runs, candidate.AutomationID)
	}
	if candidate.Title == "" {
		candidate.Title = fmt.Sprintf("Run #%d", candidate.RunNumber)
	}
	runs = append([]AutomationRun{candidate}, runs...)
	runs = enforceAutomationRunRetention(runs)
	return runs, candidate, false
}

func SummarizeAutomationUsage(runs []AutomationRun, automationID string) *AutomationUsageSummary {
	var sum AutomationUsageSummary
	var totalCost float64
	hasKnownCost := false
	var latest *AutomationRun
	for i := range runs {
		r := &runs[i]
		if r.AutomationID != automationID {
			continue
		}
		if latest == nil || r.CreatedAt > latest.CreatedAt {
			latest = r
		}
		if r.Usage == nil || r.Usage.Status != "known" {
			sum.UnavailableRuns++
			continue
		}
		sum.KnownRuns++
		if r.Usage.InputTokens != nil {
			sum.InputTokens += *r.Usage.InputTokens
		}
		if r.Usage.OutputTokens != nil {
			sum.OutputTokens += *r.Usage.OutputTokens
		}
		if r.Usage.CacheReadTokens != nil {
			sum.CacheTokens += *r.Usage.CacheReadTokens
		}
		if r.Usage.CacheWriteTokens != nil {
			sum.CacheTokens += *r.Usage.CacheWriteTokens
		}
		if r.Usage.ReasoningOutputTokens != nil {
			sum.ReasoningOutputTokens += *r.Usage.ReasoningOutputTokens
		}
		if r.Usage.TotalTokens != nil {
			sum.TotalTokens += *r.Usage.TotalTokens
		}
		if r.Usage.EstimatedCostUSD != nil {
			totalCost += *r.Usage.EstimatedCostUSD
			hasKnownCost = true
		}
	}
	if hasKnownCost {
		sum.EstimatedCostUSD = &totalCost
	}
	if latest != nil {
		st := latest.Status
		lastAt := AutomationRunLastRunAt(*latest)
		listedAt := AutomationRunListedAt(*latest)
		sum.LastRunStatus = &st
		sum.LastRunAt = &lastAt
		sum.LastRunListedAt = &listedAt
		if latest.SetupSkippedReason == "setup-changed" {
			sum.LastRunSetupSkipped = true
			if latest.SetupSkippedContent != nil {
				cp := *latest.SetupSkippedContent
				sum.LastRunSetupSkippedContent = &cp
			}
		}
	}
	return &sum
}

func AutomationRunCursor(r AutomationRun) string {
	return strconv.FormatInt(r.CreatedAt, 10) + ":" + r.ID
}

type parsedRunCursor struct {
	kind      string // "key" | "offset"
	createdAt int64
	id        string
	offset    int
}

func decodeAutomationRunCursor(cursor string) *parsedRunCursor {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return nil
	}
	if before, after, hasColon := strings.Cut(cursor, ":"); hasColon {
		ts, err := strconv.ParseInt(before, 10, 64)
		if err == nil && after != "" {
			return &parsedRunCursor{kind: "key", createdAt: ts, id: after}
		}
		return nil
	}
	off, err := strconv.Atoi(cursor)
	if err == nil && off > 0 {
		return &parsedRunCursor{kind: "offset", offset: off}
	}
	return nil
}

func PaginateAutomationRuns(runs []AutomationRun, limit int, cursor string) AutomationRunsPage {
	sortAutomationRunsNewestFirst(runs)
	start := 0
	if cur := decodeAutomationRunCursor(cursor); cur != nil {
		if cur.kind == "offset" {
			start = min(cur.offset, len(runs))
		} else {
			found := -1
			for i, r := range runs {
				if r.ID == cur.id && r.CreatedAt == cur.createdAt {
					found = i
					break
				}
			}
			if found >= 0 {
				start = found + 1
			} else {
				boundary := AutomationRun{CreatedAt: cur.createdAt, ID: cur.id}
				start = len(runs)
				for i, r := range runs {
					if CompareAutomationRunsNewestFirst(boundary, r) < 0 {
						start = i
						break
					}
				}
			}
		}
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	end := min(start+limit, len(runs))
	page := append([]AutomationRun(nil), runs[start:end]...)
	if page == nil {
		page = []AutomationRun{}
	}
	var next *string
	if len(page) > 0 && end < len(runs) {
		c := AutomationRunCursor(page[len(page)-1])
		next = &c
	}
	return AutomationRunsPage{Runs: page, NextCursor: next}
}

// SliceUTF16CodeUnits slices `s` to at most `maxCodeUnits` UTF-16 code units without splitting UTF-8 runes or surrogate pairs.
func SliceUTF16CodeUnits(s string, maxCodeUnits int) (string, bool) {
	if maxCodeUnits <= 0 {
		return "", len(s) > 0
	}
	units := 0
	for idx, r := range s {
		cost := 1
		if r > 0xFFFF {
			cost = 2
		}
		if units+cost > maxCodeUnits {
			return s[:idx], true
		}
		units += cost
	}
	return s, false
}

func utf16CodeUnitLen(s string) int {
	units := 0
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
		i += width
	}
	return units
}

// PreviewAutomationRunsPage slices `outputSnapshot.content` to `8,000` UTF-16 code units (`truncated: true`)
// and bounds the serialized `{ runs, nextCursor }` JSON payload within `maxBytes` (`4 MiB - 4 KiB`).
func PreviewAutomationRunsPage(page AutomationRunsPage, maxBytes int) (AutomationRunsPage, error) {
	if maxBytes <= 0 {
		maxBytes = AutomationPreviewReplyMaxBytes
	}
	runs := make([]AutomationRun, len(page.Runs))
	for i, r := range page.Runs {
		cp := r
		if r.OutputSnapshot != nil && utf16CodeUnitLen(r.OutputSnapshot.Content) > AutomationRunOutputPreviewCodeUnits {
			sliced, _ := SliceUTF16CodeUnits(r.OutputSnapshot.Content, AutomationRunOutputPreviewCodeUnits)
			cp.OutputSnapshot = &AutomationRunOutputSnapshot{
				Format:     firstNonempty(r.OutputSnapshot.Format, "plain_text"),
				Content:    sliced,
				CapturedAt: r.OutputSnapshot.CapturedAt,
				Truncated:  true,
			}
		}
		runs[i] = cp
	}

	rowBytes := 0
	for count := 0; count < len(runs); count++ {
		rb, _ := json.Marshal(runs[count])
		rowBytes += len(rb)
		if count > 0 {
			rowBytes++
		}
		nextCur := page.NextCursor
		if count+1 < len(runs) {
			c := AutomationRunCursor(runs[count])
			nextCur = &c
		}
		envBytes, _ := json.Marshal(AutomationRunsPage{Runs: []AutomationRun{}, NextCursor: nextCur})
		if rowBytes+len(envBytes) <= maxBytes {
			continue
		}
		if count == 0 {
			return AutomationRunsPage{}, errors.New("This automation run is too large to list over this connection.")
		}
		cutCur := AutomationRunCursor(runs[count-1])
		return AutomationRunsPage{
			Runs:       runs[:count],
			NextCursor: &cutCur,
		}, nil
	}
	return AutomationRunsPage{Runs: runs, NextCursor: page.NextCursor}, nil
}

func newAutomationUUID() string {
	uid, err := orcad.NewUUIDv4()
	if err != nil || uid == "" {
		return fmt.Sprintf("auto_%d", time.Now().UnixNano())
	}
	return uid
}
