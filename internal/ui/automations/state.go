package automations

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

type MachineInfo struct {
	ID       string // "" is local ("This computer")
	Name     string
	Online   bool
	Projects []state.Project
	Spaces   []state.Worktree
}

type HostAutomationRow struct {
	MachineID   string
	MachineName string
	Automation  orcarpc.AutomationItem
	Selector    orcarpc.AutomationSelectorWire
	LatestRun   *orcarpc.AutomationRunItem
}

func RowKey(machineID, automationID string) string {
	return machineID + "::" + automationID
}

func (r HostAutomationRow) Key() string {
	return RowKey(r.MachineID, r.Automation.ID)
}

func (r HostAutomationRow) ExpectedOwner() any {
	if r.Selector.Kind == "" || r.Selector.Kind == "orphan" {
		return nil
	}
	sel := map[string]any{"kind": r.Selector.Kind}
	if r.Selector.TargetID != "" {
		sel["targetId"] = r.Selector.TargetID
	}
	if r.Selector.TargetGeneration > 0 {
		sel["targetGeneration"] = r.Selector.TargetGeneration
	}
	return map[string]any{"selector": sel}
}

type EditorDraft struct {
	Open            bool
	IsEdit          bool
	EditID          string
	ExpectedOwner   any
	CreationKey     string
	MachineID       string
	Name            string
	AgentID         string
	SurfaceIndex    int // 0 = Terminal (default), 1 = Chat (Zero-PTY Relay opt-in)
	PermissionMode  string
	Model           string
	ExtraAgentArgs  string
	PromptBuf       *ui.TextBuffer
	WorkspaceIndex  int // 0 = Existing workspace, 1 = New worktree per run
	WorkspaceID     string
	RepoID          string
	BaseBranch      string
	SetupIndex      int // 0 = Skip orca.yaml setup, 1 = Run & pin setupTrustHash
	HooksLoadedFor  string
	HooksLoading    bool
	HooksInfo       *orcarpc.RepoHooksInfo
	HooksErr        string
	ReuseSession    bool
	Preset          string // "daily" | "weekdays" | "hourly" | "weekly" | "custom"
	TimeHHMM        string
	IntervalHours   string
	Weekday         string
	CustomSchedule  string // 5-field cron or RRULE
	Timezone        string
	PrecheckCommand string
	TimeoutMinutes  string
	KeepWorkspaces  string
	Enabled         bool
	ValidationErr   string
	Submitting      bool
}

type EditorSubmission struct {
	IsEdit        bool
	MachineID     string
	AutomationID  string
	ExpectedOwner any
	Payload       map[string]any
}

type State struct {
	SearchQuery   string
	FilterMachine string // "__all__" or "" = all; "__local__" = local; else paired machineID
	FilterEnabled string // "" | "enabled" | "paused"
	FilterOutcome string // "" | "completed" | "failed" | "active" | "skipped"
	FilterAgent   string // "" or agent slug

	SortBy  string // "lastRun" (default) | "name"
	SortAsc bool

	Rows           []HostAutomationRow
	SelectedRowKey string
	RunsByRowKey   map[string][]orcarpc.AutomationRunItem
	SelectedRunID  string
	FullRunFetched map[string]bool
	BusyByKey      map[string]bool

	SplitX float32

	ConfirmDeleteOpen   bool
	ConfirmDeleteTarget *HostAutomationRow

	Editor EditorDraft
}

func NewState() *State {
	return &State{
		SortBy:         "lastRun",
		SplitX:         0.52,
		RunsByRowKey:   make(map[string][]orcarpc.AutomationRunItem),
		FullRunFetched: make(map[string]bool),
		BusyByKey:      make(map[string]bool),
		Editor: EditorDraft{
			PromptBuf: ui.NewTextBuffer(""),
		},
	}
}

func newCreationUUID() string {
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return fmt.Sprintf("auto-%d", time.Now().UnixNano())
	}
	return id
}

func defaultIANATimezone() string {
	loc := time.Now().Location()
	if loc != nil && loc.String() != "" && loc.String() != "Local" {
		return loc.String()
	}
	return "UTC"
}

// ResetForProfileSwitch clears local profile-bound automations, run caches, and open dialogs
// when `profile.setActive` switches the local authority to another profile.
func (s *State) ResetForProfileSwitch() {
	kept := make([]HostAutomationRow, 0, len(s.Rows))
	for _, r := range s.Rows {
		if r.MachineID != "" {
			kept = append(kept, r)
		} else {
			delete(s.RunsByRowKey, r.Key())
		}
	}
	s.Rows = kept
	if strings.HasPrefix(s.SelectedRowKey, "::") {
		s.SelectedRowKey = ""
		s.SelectedRunID = ""
	}
	s.ConfirmDeleteOpen = false
	s.ConfirmDeleteTarget = nil
	if s.Editor.Open && s.Editor.MachineID == "" {
		s.Editor.Open = false
	}
}

func (s *State) UpsertMachineCatalog(machineID, machineName string, resp orcarpc.AutomationListResponse) {
	if machineName == "" {
		if machineID == "" {
			machineName = "This computer"
		} else {
			machineName = machineID
		}
	}
	latestByAuto := make(map[string]orcarpc.AutomationRunItem, len(resp.LatestRuns))
	for _, lr := range resp.LatestRuns {
		latestByAuto[lr.AutomationID] = lr
	}

	autoByID := make(map[string]orcarpc.AutomationItem, len(resp.Automations))
	orderedIDs := make([]string, 0, len(resp.Automations))
	for _, a := range resp.Automations {
		if a.ID != "" {
			autoByID[a.ID] = a
			orderedIDs = append(orderedIDs, a.ID)
		}
	}
	entryByID := make(map[string]orcarpc.AutomationListEntry, len(resp.Items))
	for _, it := range resp.Items {
		id := it.AutomationID
		if id == "" && it.Automation != nil {
			id = it.Automation.ID
			if _, exists := autoByID[id]; !exists && id != "" {
				autoByID[id] = *it.Automation
				orderedIDs = append(orderedIDs, id)
			}
		}
		if id != "" {
			entryByID[id] = it
		}
	}

	next := make([]HostAutomationRow, 0, len(s.Rows)+len(orderedIDs))
	for _, existing := range s.Rows {
		if existing.MachineID != machineID {
			next = append(next, existing)
		}
	}
	for _, id := range orderedIDs {
		autoItem := autoByID[id]
		entry, hasEntry := entryByID[id]
		sel := orcarpc.AutomationSelectorWire{Kind: "self"}
		if hasEntry && entry.Selector.Kind != "" {
			sel = entry.Selector
		}
		row := HostAutomationRow{
			MachineID:   machineID,
			MachineName: machineName,
			Automation:  autoItem,
			Selector:    sel,
		}
		if lr, ok := latestByAuto[id]; ok {
			cp := lr
			row.LatestRun = &cp
			s.mergeRunIntoHistory(row.Key(), cp)
		} else if hist := s.RunsByRowKey[row.Key()]; len(hist) > 0 {
			cp := hist[0]
			row.LatestRun = &cp
		} else if hasEntry && entry.UsageSummary != nil && entry.UsageSummary.LastRunStatus != nil && *entry.UsageSummary.LastRunStatus != "" {
			ts := autoItem.UpdatedAt
			if entry.UsageSummary.LastRunAt != nil && *entry.UsageSummary.LastRunAt > 0 {
				ts = *entry.UsageSummary.LastRunAt
			}
			row.LatestRun = &orcarpc.AutomationRunItem{
				AutomationID: id,
				Status:       *entry.UsageSummary.LastRunStatus,
				CreatedAt:    ts,
			}
		}
		next = append(next, row)
	}
	s.Rows = next
	s.ensureValidSelection()
}

func (s *State) mergeRunIntoHistory(rowKey string, incoming orcarpc.AutomationRunItem) {
	if s.RunsByRowKey == nil {
		s.RunsByRowKey = make(map[string][]orcarpc.AutomationRunItem)
	}
	cur := s.RunsByRowKey[rowKey]
	for i := range cur {
		if cur[i].ID == incoming.ID {
			// Preserve an already-fetched untruncated outputSnapshot if the list preview was truncated!
			if incoming.OutputSnapshot != nil && incoming.OutputSnapshot.Truncated &&
				cur[i].OutputSnapshot != nil && !cur[i].OutputSnapshot.Truncated &&
				len(cur[i].OutputSnapshot.Content) >= len(incoming.OutputSnapshot.Content) {
				incoming.OutputSnapshot = cur[i].OutputSnapshot
			}
			cur[i] = incoming
			s.RunsByRowKey[rowKey] = cur
			return
		}
	}
	cur = append([]orcarpc.AutomationRunItem{incoming}, cur...)
	sort.SliceStable(cur, func(i, j int) bool {
		return cur[i].CreatedAt > cur[j].CreatedAt
	})
	s.RunsByRowKey[rowKey] = cur
}

func (s *State) UpsertRuns(machineID, automationID string, runs []orcarpc.AutomationRunItem) {
	key := RowKey(machineID, automationID)
	for _, r := range runs {
		s.mergeRunIntoHistory(key, r)
	}
	hist := s.RunsByRowKey[key]
	if len(hist) > 0 {
		latest := hist[0]
		for i := range s.Rows {
			if s.Rows[i].Key() == key {
				s.Rows[i].LatestRun = &latest
				break
			}
		}
		if s.SelectedRowKey == key && s.SelectedRunID == "" {
			s.SelectedRunID = latest.ID
		}
	}
}

func (s *State) UpsertSingleRun(machineID string, run orcarpc.AutomationRunItem) {
	key := RowKey(machineID, run.AutomationID)
	if s.FullRunFetched == nil {
		s.FullRunFetched = make(map[string]bool)
	}
	s.FullRunFetched[run.ID] = true
	s.mergeRunIntoHistory(key, run)
	for i := range s.Rows {
		if s.Rows[i].Key() == key {
			if s.Rows[i].LatestRun == nil || s.Rows[i].LatestRun.ID == run.ID || run.CreatedAt >= s.Rows[i].LatestRun.CreatedAt {
				cp := run
				s.Rows[i].LatestRun = &cp
			}
			break
		}
	}
}

func (s *State) ensureValidSelection() {
	filtered := s.FilteredRows()
	if len(filtered) == 0 {
		return
	}
	for _, r := range filtered {
		if r.Key() == s.SelectedRowKey {
			s.ensureValidRunSelection(r)
			return
		}
	}
	s.SelectedRowKey = filtered[0].Key()
	s.SelectedRunID = ""
	s.ensureValidRunSelection(filtered[0])
}

func (s *State) ensureValidRunSelection(row HostAutomationRow) {
	runs := s.RunsByRowKey[row.Key()]
	if len(runs) == 0 {
		if row.LatestRun != nil {
			s.SelectedRunID = row.LatestRun.ID
		} else {
			s.SelectedRunID = ""
		}
		return
	}
	for _, r := range runs {
		if r.ID == s.SelectedRunID {
			return
		}
	}
	s.SelectedRunID = runs[0].ID
}

func (s *State) FilteredRows() []HostAutomationRow {
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(s.SearchQuery)))
	out := make([]HostAutomationRow, 0, len(s.Rows))
	for _, r := range s.Rows {
		if s.FilterMachine != "" && s.FilterMachine != "__all__" {
			wantID := s.FilterMachine
			if wantID == "__local__" {
				wantID = ""
			}
			if r.MachineID != wantID {
				continue
			}
		}
		switch s.FilterEnabled {
		case "enabled":
			if !r.Automation.Enabled {
				continue
			}
		case "paused":
			if r.Automation.Enabled {
				continue
			}
		}
		if s.FilterAgent != "" && !strings.EqualFold(r.Automation.AgentID, s.FilterAgent) {
			continue
		}
		if s.FilterOutcome != "" {
			if !matchesOutcomeFilter(r.LatestRun, s.FilterOutcome) {
				continue
			}
		}
		if len(terms) > 0 {
			hay := strings.ToLower(strings.Join([]string{
				r.Automation.Name,
				r.MachineName,
				r.Automation.AgentID,
				r.Automation.Prompt,
				r.Automation.RRule,
			}, "\x00"))
			matched := true
			for _, t := range terms {
				if !strings.Contains(hay, t) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, r)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if s.SortBy == "name" {
			cmp := strings.Compare(strings.ToLower(out[i].Automation.Name), strings.ToLower(out[j].Automation.Name))
			if cmp == 0 {
				cmp = strings.Compare(out[i].Key(), out[j].Key())
			}
			if s.SortAsc {
				return cmp < 0
			}
			return cmp > 0
		}
		ti := rowLastActivityMS(out[i])
		tj := rowLastActivityMS(out[j])
		if ti == tj {
			return strings.ToLower(out[i].Automation.Name) < strings.ToLower(out[j].Automation.Name)
		}
		if s.SortAsc {
			return ti < tj
		}
		return ti > tj
	})
	return out
}

func rowLastActivityMS(r HostAutomationRow) int64 {
	if r.LatestRun != nil && r.LatestRun.CreatedAt > 0 {
		return r.LatestRun.CreatedAt
	}
	if r.Automation.LastRunAt != nil && *r.Automation.LastRunAt > 0 {
		return *r.Automation.LastRunAt
	}
	return r.Automation.UpdatedAt
}

func matchesOutcomeFilter(run *orcarpc.AutomationRunItem, filter string) bool {
	if run == nil {
		return false
	}
	switch filter {
	case "completed":
		return run.Status == "completed"
	case "failed":
		return run.Status == "dispatch_failed"
	case "active":
		return IsActiveRunStatus(run.Status)
	case "skipped":
		return strings.HasPrefix(run.Status, "skipped")
	}
	return true
}

func IsActiveRunStatus(status string) bool {
	return status == "pending" || status == "dispatching" || status == "dispatched"
}

// HasAttention reports whether any automation has an uncancelled failure or orphaned SSH selector,
// driving the attention indicator dot on the Left App Rail's Automations icon.
func (s *State) HasAttention() bool {
	for _, r := range s.Rows {
		if r.Selector.Kind == "orphan" {
			return true
		}
		if r.LatestRun != nil && r.LatestRun.Status == "dispatch_failed" && r.LatestRun.ErrorCode != "runCancelled" {
			return true
		}
	}
	return false
}

// HasActiveRemoteRun reports whether any non-local paired host currently has an automation run
// in `pending`, `dispatching`, or `dispatched` state so the shell switches from 15s idle poll to 3s fast-poll.
func (s *State) HasActiveRemoteRun() bool {
	for _, r := range s.Rows {
		if r.MachineID != "" && r.LatestRun != nil && IsActiveRunStatus(r.LatestRun.Status) {
			return true
		}
	}
	return false
}

func (s *State) MoveSelection(delta int) *HostAutomationRow {
	rows := s.FilteredRows()
	if len(rows) == 0 {
		return nil
	}
	idx := 0
	for i, r := range rows {
		if r.Key() == s.SelectedRowKey {
			idx = i
			break
		}
	}
	nextIdx := max(0, min(len(rows)-1, idx+delta))
	chosen := rows[nextIdx]
	s.SelectedRowKey = chosen.Key()
	s.SelectedRunID = ""
	s.ensureValidRunSelection(chosen)
	return &chosen
}

func (s *State) OpenCreateModal(defaultMachineID string, machines []MachineInfo) {
	tz := defaultIANATimezone()
	wsID := ""
	repoID := ""
	for _, m := range machines {
		if m.ID == defaultMachineID {
			if len(m.Spaces) > 0 {
				wsID = m.Spaces[0].ID
			}
			for _, p := range m.Projects {
				if p.Kind != "folder" {
					repoID = p.ID
					break
				}
			}
			break
		}
	}
	s.Editor = EditorDraft{
		Open:           true,
		IsEdit:         false,
		CreationKey:    newCreationUUID(),
		MachineID:      defaultMachineID,
		AgentID:        "claude",
		SurfaceIndex:   0, // Default: Terminal (PTY + Hooks) for Orca Mobile Open-agent parity!
		PermissionMode: "default",
		PromptBuf:      ui.NewTextBuffer(""),
		WorkspaceIndex: 0,
		WorkspaceID:    wsID,
		RepoID:         repoID,
		SetupIndex:     0,
		Preset:         "daily",
		TimeHHMM:       "09:00",
		IntervalHours:  "4",
		Weekday:        "MO",
		Timezone:       tz,
		TimeoutMinutes: "60",
		KeepWorkspaces: "5",
		Enabled:        true,
	}
}

func (s *State) OpenEditModal(row HostAutomationRow) {
	a := row.Automation
	surfIdx := 0
	if strings.EqualFold(a.Surface, "chat") && SupportsStructuredChat(a.AgentID) {
		surfIdx = 1
	}
	permMode := "default"
	model := ""
	if a.LaunchPreferences != nil {
		if a.LaunchPreferences.PermissionMode != "" {
			permMode = a.LaunchPreferences.PermissionMode
		}
		model = a.LaunchPreferences.Model
	}
	wsIdx := 0
	if a.WorkspaceMode == "new_per_run" {
		wsIdx = 1
	}
	wsID := ""
	if a.WorkspaceID != nil {
		wsID = *a.WorkspaceID
	}
	repoID := a.ProjectID
	if a.RunContext != nil && a.RunContext.RepoID != "" {
		repoID = a.RunContext.RepoID
	}
	baseBranch := ""
	if a.BaseBranch != nil {
		baseBranch = *a.BaseBranch
	}
	setupIdx := 0
	if a.SetupDecision == "run" {
		setupIdx = 1
	}
	precheckCmd := ""
	if a.Precheck != nil {
		precheckCmd = a.Precheck.Command
	}
	timeoutStr := "60"
	if a.RunTimeoutMinutes != nil && *a.RunTimeoutMinutes > 0 {
		timeoutStr = strconv.Itoa(*a.RunTimeoutMinutes)
	}
	keepStr := "5"
	if a.KeepCleanWorkspaces != nil && *a.KeepCleanWorkspaces >= 0 {
		keepStr = strconv.Itoa(*a.KeepCleanWorkspaces)
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(a.RRule)

	s.Editor = EditorDraft{
		Open:            true,
		IsEdit:          true,
		EditID:          a.ID,
		ExpectedOwner:   row.ExpectedOwner(),
		MachineID:       row.MachineID,
		Name:            a.Name,
		AgentID:         firstNonEmptyStr(a.AgentID, "claude"),
		SurfaceIndex:    surfIdx,
		PermissionMode:  permMode,
		Model:           model,
		ExtraAgentArgs:  a.ExtraAgentArgs,
		PromptBuf:       ui.NewTextBuffer(a.Prompt),
		WorkspaceIndex:  wsIdx,
		WorkspaceID:     wsID,
		RepoID:          repoID,
		BaseBranch:      baseBranch,
		SetupIndex:      setupIdx,
		ReuseSession:    a.ReuseSession,
		Preset:          preset,
		TimeHHMM:        hhmm,
		IntervalHours:   interval,
		Weekday:         weekday,
		CustomSchedule:  custom,
		Timezone:        firstNonEmptyStr(a.Timezone, defaultIANATimezone()),
		PrecheckCommand: precheckCmd,
		TimeoutMinutes:  timeoutStr,
		KeepWorkspaces:  keepStr,
		Enabled:         a.Enabled,
	}
	if a.SetupTrustHash != "" {
		s.Editor.HooksLoadedFor = row.MachineID + "::" + repoID + "::" + strings.TrimSpace(baseBranch)
		s.Editor.HooksInfo = &orcarpc.RepoHooksInfo{
			Found:          true,
			SetupTrustHash: a.SetupTrustHash,
		}
	}
}

func SupportsStructuredChat(agentID string) bool {
	a := strings.ToLower(strings.TrimSpace(agentID))
	return a == "claude" || a == "codex"
}

func inferDraftScheduleFromRRule(rrule string) (preset, hhmm, interval, weekday, custom string) {
	hhmm = "09:00"
	interval = "4"
	weekday = "MO"
	raw := strings.TrimSpace(rrule)
	if raw == "" {
		return "daily", hhmm, interval, weekday, ""
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "CRON:") {
		raw = strings.TrimSpace(raw[5:])
	}
	if !strings.Contains(raw, "=") {
		fields := strings.Fields(raw)
		if len(fields) == 5 && fields[0] == "0" && fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
			if fields[1] == "*" {
				return "hourly", hhmm, "1", weekday, ""
			}
			if strings.HasPrefix(fields[1], "*/") {
				if iv, err := strconv.Atoi(strings.TrimPrefix(fields[1], "*/")); err == nil && iv >= 1 && iv <= 24 {
					return "hourly", hhmm, strconv.Itoa(iv), weekday, ""
				}
			}
		}
		return "custom", hhmm, interval, weekday, raw
	}
	trimmed := raw
	if len(trimmed) >= 6 && strings.EqualFold(trimmed[:6], "RRULE:") {
		trimmed = strings.TrimSpace(trimmed[6:])
	}
	upper := strings.ToUpper(trimmed)
	parts := strings.Split(upper, ";")
	kv := make(map[string]string, len(parts))
	for _, p := range parts {
		if k, v, ok := strings.Cut(p, "="); ok {
			kv[k] = v
		}
	}
	if h, err1 := strconv.Atoi(kv["BYHOUR"]); err1 == nil {
		m, _ := strconv.Atoi(kv["BYMINUTE"])
		if h >= 0 && h <= 23 && m >= 0 && m <= 59 {
			hhmm = fmt.Sprintf("%02d:%02d", h, m)
		}
	}
	switch kv["FREQ"] {
	case "HOURLY":
		if iv := kv["INTERVAL"]; iv != "" {
			interval = iv
		} else {
			interval = "1"
		}
		if kv["BYMINUTE"] == "" || kv["BYMINUTE"] == "0" {
			return "hourly", hhmm, interval, weekday, ""
		}
	case "DAILY":
		if kv["INTERVAL"] == "" || kv["INTERVAL"] == "1" {
			return "daily", hhmm, interval, weekday, ""
		}
	case "WEEKLY":
		if kv["BYDAY"] == "MO,TU,WE,TH,FR" {
			return "weekdays", hhmm, interval, weekday, ""
		}
		if slices.Contains([]string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}, kv["BYDAY"]) {
			return "weekly", hhmm, interval, kv["BYDAY"], ""
		}
	}
	return "custom", hhmm, interval, weekday, raw
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
