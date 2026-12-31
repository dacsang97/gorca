package automations

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo/ui"
	"golang.org/x/text/unicode/norm"
)

type BotChatOption struct{ ID, Name string }

type BotOption struct {
	Agent, Model string
	ChatsKnown   bool
	ID, Name     string
	Paused       bool
	Chats        []BotChatOption
	ProfileEpoch uint64
	Events       *EventHealth
}

type MachineInfo struct {
	ID       string // "" is local ("This computer")
	Name     string
	Online   bool
	Projects []state.Project
	Spaces   []state.Worktree
	Bots     []BotOption
}

type HostAutomationRow struct {
	WaitClaimed  bool
	MachineID    string
	MachineName  string
	Automation   orcarpc.AutomationItem
	Selector     orcarpc.AutomationSelectorWire
	UsageSummary *orcarpc.AutomationUsageSummaryWire
	LatestRun    *orcarpc.AutomationRunItem
}

type CrossHostRunEntry struct {
	Row HostAutomationRow
	Run orcarpc.AutomationRunItem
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

// State is the automations page's model. It is used on the UI thread alone:
// goroutines post what they fetched. After changing a plain field, call
// Rev.Touch; the signals tell their own changes.
type State struct {
	Rev rx.Rev
	HistoryState
	CatalogErrors  map[string]string
	CatalogLoading bool
	PendingRecord  RunKey
	ArchivedRun    *HostAutomationRow
	fromRuns       bool

	// PageView drives the Orca RailPage drill-down navigation:
	// "" or "automations" = Automations list, "runs" = Runs table, "detail" = Automation Detail, "run" = Run Details.
	PageView          string
	RunsAutoFilterKey string
	PromptExpanded    *ui.Signal[bool]
	FilterMenuOpen    *ui.Signal[bool]

	SearchQuery *ui.Signal[string]
	// Single selections stay in the singular fields (also the create host).
	// The plural fields hold selections of two or more.
	FilterMachine      string // "__all__" or "" = all; "__local__" = local
	FilterMachines     []string
	FilterAgent        string
	FilterAgents       []string
	FilterBotID        string
	FilterBotMachineID string
	FilterEnabled      string // "" | "enabled" | "paused" | "attention"
	FilterOutcome      string // "" | "completed" | "failed" | "active" | "skipped" | "cancelled" | "never"

	SortBy  string // "lastRun" (default) | "nextRun" | "name"
	SortAsc bool

	Rows           []HostAutomationRow
	SelectedRowKey string
	RunsByRowKey   map[string][]orcarpc.AutomationRunItem
	SelectedRunID  string
	fullRuns       map[RunKey]*FullRunRequest
	BusyByKey      map[string]bool

	SplitX float32

	ConfirmDeleteOpen   *ui.Signal[bool]
	ConfirmDeleteTarget *HostAutomationRow

	Editor EditorDraft
}

func NewState() *State {
	return &State{
		SortBy:            "lastRun",
		SplitX:            0.52,
		RunsByRowKey:      make(map[string][]orcarpc.AutomationRunItem),
		fullRuns:          make(map[RunKey]*FullRunRequest),
		CatalogErrors:     make(map[string]string),
		BusyByKey:         make(map[string]bool),
		Editor:            NewEditorDraft(),
		SearchQuery:       ui.NewSignal(""),
		PromptExpanded:    ui.NewSignal(false),
		FilterMenuOpen:    ui.NewSignal(false),
		ConfirmDeleteOpen: ui.NewSignal(false),
	}
}

func (s *State) EffectivePageView() string {
	if s.PageView == "run" && s.ArchivedRun != nil {
		return "archive"
	}
	switch s.PageView {
	case "runs":
		return "runs"
	case "detail", "run":
		if s.FindRow(s.SelectedRowKey) == nil {
			return "automations"
		}
		if s.PageView == "run" && s.SelectedRunID != "" {
			return "run"
		}
		return "detail"
	case "automations":
		return "automations"
	default:
		// Backward-compatible direct jump when caller/controller sets SelectedRowKey + SelectedRunID (e.g. Run Now).
		if s.SelectedRunID != "" && s.FindRow(s.SelectedRowKey) != nil {
			return "run"
		}
		return "automations"
	}
}

func (s *State) ShowAutomationsList() {
	s.ArchivedRun = nil
	s.fromRuns = false
	s.PendingRecord = RunKey{}
	s.PageView = "automations"
	s.RunsAutoFilterKey = ""
	s.SelectedRunID = ""
}

func (s *State) ShowRunsList(filterRowKey string) {
	s.ArchivedRun = nil
	s.PendingRecord = RunKey{}
	s.fromRuns = true
	s.PageView = "runs"
	s.RunsAutoFilterKey = filterRowKey
	s.SelectedRunID = ""
}

func (s *State) OpenDetail(rowKey string) {
	s.ArchivedRun = nil
	s.PendingRecord = RunKey{}
	s.SelectedRowKey = rowKey
	s.SelectedRunID = ""
	s.PageView = "detail"
	s.PromptExpanded.Set(false)
}

func (s *State) OpenRun(rowKey, runID string) {
	s.ArchivedRun = nil
	s.PendingRecord = RunKey{}
	s.SelectedRowKey = rowKey
	s.SelectedRunID = runID
	s.PageView = "run"
}

func (s *State) FindRow(rowKey string) *HostAutomationRow {
	for i := range s.Rows {
		if s.Rows[i].Key() == rowKey {
			return &s.Rows[i]
		}
	}
	return nil
}

func (s *State) ActiveFilterCount() int {
	n := len(s.machineFilters()) + len(s.agentFilters())
	if s.FilterEnabled != "" {
		n++
	}
	if s.FilterOutcome != "" && !(s.FilterOutcome == "never" && s.PageView == "runs") {
		n++
	}
	if s.FilterBotID != "" {
		n++
	}
	if s.RunsAutoFilterKey != "" {
		n++
	}
	return n
}

func (s *State) ClearFilters() {
	s.FilterMachine, s.FilterMachines = "", nil
	s.FilterAgent, s.FilterAgents = "", nil
	s.FilterBotID, s.FilterBotMachineID = "", ""
	s.FilterEnabled = ""
	s.FilterOutcome = ""
	s.RunsAutoFilterKey = ""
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
	s.RemoveMachine("")
}

func (s *State) RemoveMachine(machineID string) {
	if s.ArchivedRun != nil && s.ArchivedRun.MachineID == machineID {
		s.ShowAutomationsList()
	}
	s.ResetHistory(machineID)
	delete(s.CatalogErrors, machineID)
	prefix := RowKey(machineID, "")
	for key := range s.BusyByKey {
		if strings.HasPrefix(key, prefix) {
			delete(s.BusyByKey, key)
		}
	}
	if s.PendingRecord.MachineID == machineID {
		s.PendingRecord = RunKey{}
	}
	if s.FilterBotID != "" && s.FilterBotMachineID == machineID {
		s.ClearFilters()
	}
	s.Rows = slices.DeleteFunc(s.Rows, func(r HostAutomationRow) bool { return r.MachineID == machineID })
	if strings.HasPrefix(s.SelectedRowKey, prefix) {
		s.clearSelection()
	}
	if s.ConfirmDeleteTarget != nil && s.ConfirmDeleteTarget.MachineID == machineID {
		s.ConfirmDeleteOpen.Set(false)
		s.ConfirmDeleteTarget = nil
	}
	if s.Editor.Open.Peek() && s.Editor.MachineID.Peek() == machineID {
		s.Editor.Open.Set(false)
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
			continue
		}
		// Retargeting an automation also changes the owner of its run reads.
		selector := entryByID[existing.Automation.ID].Selector
		if selector.Kind == "" {
			selector.Kind = "self"
		}
		if existing.Selector != selector {
			s.resetRowHistory(existing)
		}
	}
	for _, id := range orderedIDs {
		autoItem := autoByID[id]
		entry, hasEntry := entryByID[id]
		sel := orcarpc.AutomationSelectorWire{Kind: "self"}
		var usageSum *orcarpc.AutomationUsageSummaryWire
		if hasEntry {
			if entry.Selector.Kind != "" {
				sel = entry.Selector
			}
			if entry.UsageSummary != nil {
				cpSum := *entry.UsageSummary
				usageSum = &cpSum
			}
		}
		row := HostAutomationRow{
			MachineID:    machineID,
			MachineName:  machineName,
			Automation:   autoItem,
			Selector:     sel,
			WaitClaimed:  entry.WaitClaimed != nil && *entry.WaitClaimed,
			UsageSummary: usageSum,
		}
		if lr, ok := latestByAuto[id]; ok {
			latest := s.mergeRunIntoHistory(row.Key(), lr)
			row.LatestRun = &latest
		} else if usageSum != nil && usageSum.LastRunStatus != nil && *usageSum.LastRunStatus != "" {
			ts := autoItem.UpdatedAt
			if usageSum.LastRunAt != nil && *usageSum.LastRunAt > 0 {
				ts = *usageSum.LastRunAt
			}
			latest := orcarpc.AutomationRunItem{ID: usageSum.LastRunID, AutomationID: id, CreatedAt: ts}
			if hist := s.RunsByRowKey[row.Key()]; len(hist) > 0 && hist[0].ID == latest.ID {
				latest = hist[0]
			}
			latest.Status, latest.ErrorCode = *usageSum.LastRunStatus, usageSum.LastRunErrorCode
			row.LatestRun = &latest
		} else if hist := s.RunsByRowKey[row.Key()]; len(hist) > 0 {
			cp := hist[0]
			row.LatestRun = &cp
		}
		next = append(next, row)
	}
	s.Rows = next
	s.CatalogLoading = false
	delete(s.CatalogErrors, machineID)
	s.PruneHistory(machineID)
	s.clearFullRuns(machineID, autoByID)
	s.ensureValidSelection()
}

func (s *State) UpsertRuns(machineID, automationID string, runs []orcarpc.AutomationRunItem) {
	key := RowKey(machineID, automationID)
	hist := s.mergeRunPage(key, runs, true)
	if len(hist) > 0 {
		latest := hist[0]
		for i := range s.Rows {
			if s.Rows[i].Key() == key {
				s.Rows[i].LatestRun = &latest
				break
			}
		}
		if s.PageView == "run" && s.SelectedRowKey == key && s.SelectedRunID == "" {
			s.SelectedRunID = latest.ID
		}
	}
}

type RunKey struct{ MachineID, AutomationID, RunID string }

func (s *State) clearFullRuns(machineID string, kept map[string]orcarpc.AutomationItem) {
	for key := range s.fullRuns {
		if key.MachineID == machineID {
			if _, ok := kept[key.AutomationID]; !ok {
				delete(s.fullRuns, key)
			}
		}
	}
}

func (s *State) UpsertSingleRun(machineID string, run orcarpc.AutomationRunItem) {
	key := RowKey(machineID, run.AutomationID)
	delete(s.fullRuns, RunKey{machineID, run.AutomationID, run.ID})
	run = s.mergeRunIntoHistory(key, run)
	for i := range s.Rows {
		if s.Rows[i].Key() == key {
			if latest := s.Rows[i].LatestRun; latest == nil || latest.ID == run.ID || compareHistoryRuns(run, *latest) < 0 {
				cp := run
				s.Rows[i].LatestRun = &cp
			}
			break
		}
	}
}

func (s *State) clearSelection() {
	s.SelectedRowKey = ""
	s.SelectedRunID = ""
	if s.PageView == "detail" || s.PageView == "run" {
		s.PageView = "automations"
	}
}

func (s *State) ensureValidSelection() {
	if s.ArchivedRun != nil {
		return
	}
	if s.SelectedRowKey != "" {
		if row := s.FindRow(s.SelectedRowKey); row != nil {
			if s.PageView == "run" && s.SelectedRunID == "" {
				s.ensureValidRunSelection(*row)
			}
			return
		}
		s.clearSelection()
	}
	filtered := s.FilteredRows()
	if len(filtered) == 0 {
		s.clearSelection()
		return
	}
	s.SelectedRowKey = filtered[0].Key()
	if s.PageView == "run" {
		s.ensureValidRunSelection(filtered[0])
	} else if s.PageView == "detail" {
		s.PageView = "automations"
		s.SelectedRunID = ""
	}
}

func (s *State) ensureValidRunSelection(row HostAutomationRow) {
	runs := s.RunsByRowKey[row.Key()]
	if len(runs) == 0 {
		if row.LatestRun != nil && row.LatestRun.ID != "" {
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

func (s *State) RowRuns(row HostAutomationRow) []orcarpc.AutomationRunItem {
	if s.ArchivedRun != nil && s.ArchivedRun.Key() == row.Key() {
		return []orcarpc.AutomationRunItem{*s.ArchivedRun.LatestRun}
	}
	runs := s.RunsByRowKey[row.Key()]
	if len(runs) == 0 && row.LatestRun != nil && row.LatestRun.ID != "" {
		return []orcarpc.AutomationRunItem{*row.LatestRun}
	}
	return runs
}

func (s *State) matchesAutomationFilters(r *HostAutomationRow) bool {
	if hosts := s.machineFilters(); len(hosts) > 0 && !slices.Contains(hosts, machineFilterID(r.MachineID)) {
		return false
	}
	if s.FilterBotID != "" && (r.MachineID != s.FilterBotMachineID || r.Automation.Bot == nil || r.Automation.Bot.BotID != s.FilterBotID) {
		return false
	}
	if s.FilterEnabled == "enabled" && !r.Automation.Enabled || s.FilterEnabled == "paused" && r.Automation.Enabled {
		return false
	}
	agents := s.agentFilters()
	return len(agents) == 0 || hasAgent(agents, r.Automation.AgentID)
}

func (s *State) matchesHealth(row *HostAutomationRow, machines []MachineInfo) bool {
	if s.FilterEnabled != "attention" {
		return true
	}
	group, _ := automationHealth(*row, machines)
	return group == needsAttention
}

func containsAllTerms(hay string, terms []string) bool {
	for _, term := range terms {
		if !strings.Contains(hay, term) {
			return false
		}
	}
	return true
}

func (s *State) FilteredRows() []HostAutomationRow {
	return s.filteredRows(nil)
}

func (s *State) filteredRows(machines []MachineInfo) []HostAutomationRow {
	terms := strings.Fields(norm.NFC.String(strings.ToLower(s.SearchQuery.Get())))
	out := make([]HostAutomationRow, 0, len(s.Rows))
	for i := range s.Rows {
		r := &s.Rows[i]
		if !s.matchesAutomationFilters(r) || !s.matchesHealth(r, machines) {
			continue
		}
		if s.FilterOutcome == "never" {
			if !neverRan(r) {
				continue
			}
		} else if s.FilterOutcome != "" && !matchesOutcomeFilter(r.LatestRun, s.FilterOutcome) {
			continue
		}
		if len(terms) > 0 && !matchesRowSearch(r, machines, terms) {
			continue
		}
		out = append(out, *r)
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
		var ti, tj int64
		if s.SortBy == "nextRun" {
			ti, tj = nextRunTime(&out[i]), nextRunTime(&out[j])
			// Event-only and paused schedules have no date to order.
			if (ti == 0) != (tj == 0) {
				return ti != 0
			}
		} else {
			ti, tj = lastRunTime(&out[i]), lastRunTime(&out[j])
		}
		if ti == tj {
			// The key settles full ties, so a poll never swaps equal rows.
			if a, b := strings.ToLower(out[i].Automation.Name), strings.ToLower(out[j].Automation.Name); a != b {
				return a < b
			}
			return out[i].Key() < out[j].Key()
		}
		if s.SortAsc {
			return ti < tj
		}
		return ti > tj
	})
	return out
}

func (s *State) FilteredRunEntries() []CrossHostRunEntry {
	return s.filteredRunEntries(nil)
}

func (s *State) filteredRunEntries(machines []MachineInfo) []CrossHostRunEntry {
	terms := strings.Fields(norm.NFC.String(strings.ToLower(s.SearchQuery.Get())))
	var entries []CrossHostRunEntry
	for i := range s.Rows {
		r := &s.Rows[i]
		if s.RunsAutoFilterKey != "" && r.Key() != s.RunsAutoFilterKey || !s.matchesAutomationFilters(r) || !s.matchesHealth(r, machines) {
			continue
		}
		runs := s.RowRuns(*r)
		// Check the shared automation fields once, not once per retained run.
		var remaining []string
		if len(terms) > 0 && len(runs) > 0 {
			hay := automationSearchText(r, machines)
			for _, term := range terms {
				if !strings.Contains(hay, term) {
					remaining = append(remaining, term)
				}
			}
		}
		for j := range runs {
			run := &runs[j]
			if s.FilterOutcome != "" && s.FilterOutcome != "never" && !matchesOutcomeFilter(run, s.FilterOutcome) {
				continue
			}
			if len(remaining) > 0 && !containsAllTerms(runSearchText(run), remaining) {
				continue
			}
			entries = append(entries, CrossHostRunEntry{Row: *r, Run: *run})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := runListedAt(entries[i].Run), runListedAt(entries[j].Run)
		if left == right {
			return entries[i].Run.ID > entries[j].Run.ID
		}
		return left > right
	})
	return entries
}

func runListedAt(run orcarpc.AutomationRunItem) int64 {
	if run.OccurrenceCount > 1 && run.LastOccurrenceAt != nil &&
		*run.LastOccurrenceAt > max(run.CreatedAt, run.ScheduledFor) {
		return *run.LastOccurrenceAt
	}
	return run.CreatedAt
}

func (s *State) TotalKnownRunsCount() int {
	total := 0
	for _, r := range s.Rows {
		runs := s.RowRuns(r)
		n := len(runs)
		if r.UsageSummary != nil {
			if sum := r.UsageSummary.KnownRuns + r.UsageSummary.UnavailableRuns; sum > n {
				n = sum
			}
		}
		total += n
	}
	return total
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

func replyNeedsAttention(run *orcarpc.AutomationRunItem) bool {
	return run != nil && (run.ErrorCode == "resultDeliveryFailed" || run.ErrorCode == "resultUnconfirmed")
}

func matchesOutcomeFilter(run *orcarpc.AutomationRunItem, filter string) bool {
	if filter == "never" {
		return run == nil
	}
	if run == nil {
		return filter == ""
	}
	switch filter {
	case "completed":
		return run.Status == "completed" && !replyNeedsAttention(run)
	case "failed":
		return replyNeedsAttention(run) || run.Status == "dispatch_failed" && run.ErrorCode != "runCancelled"
	case "cancelled":
		return run.Status == "dispatch_failed" && run.ErrorCode == "runCancelled"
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

// The rail uses catalog evidence without launching connector probes off-page.
func (s *State) HasAttention() bool {
	for _, r := range s.Rows {
		if group, _ := automationHealth(r, nil); group == needsAttention {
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
	if s.PageView == "run" {
		s.SelectedRunID = ""
		s.ensureValidRunSelection(chosen)
	}
	return &chosen
}

func ResolveRowProjectAndWorkspace(row HostAutomationRow, machines []MachineInfo) (projectName, workspaceName string) {
	a := row.Automation
	var mach *MachineInfo
	for i := range machines {
		if machines[i].ID == row.MachineID {
			mach = &machines[i]
			break
		}
	}
	if a.Bot != nil {
		name := filterBotName(machines, row.MachineID, a.Bot.BotID)
		chat := "Home chat"
		if a.Bot.Chat != nil {
			chat = firstNonEmptyStr(a.Bot.Chat.Title, a.Bot.Chat.SessionID)
		} else if a.Bot.RunsIn == "new" {
			chat = "New chat per run"
		}
		return name, chat
	}
	wantRepoID := a.ProjectID
	if a.RunContext != nil && a.RunContext.RepoID != "" {
		wantRepoID = a.RunContext.RepoID
	}
	wantWSID := ""
	if a.WorkspaceID != nil {
		wantWSID = strings.TrimSpace(*a.WorkspaceID)
	}

	if mach != nil {
		if wantWSID != "" {
			for _, sp := range mach.Spaces {
				if sp.ID == wantWSID {
					workspaceName = sp.Name
					if sp.RepoName != "" {
						projectName = sp.RepoName
					}
					if wantRepoID == "" && sp.RepoID != "" {
						wantRepoID = sp.RepoID
					}
					break
				}
			}
		}
		if projectName == "" && wantRepoID != "" {
			for _, pr := range mach.Projects {
				if pr.ID == wantRepoID {
					projectName = pr.Name
					break
				}
			}
		}
	}

	if workspaceName == "" && row.LatestRun != nil && row.LatestRun.WorkspaceDisplayName != nil && *row.LatestRun.WorkspaceDisplayName != "" {
		workspaceName = *row.LatestRun.WorkspaceDisplayName
	}
	if workspaceName == "" && wantWSID != "" {
		if _, after, ok := strings.Cut(wantWSID, "::"); ok && after != "" {
			workspaceName = filepath.Base(after)
		} else {
			workspaceName = filepath.Base(wantWSID)
		}
	}
	if projectName == "" && a.RunContext != nil && a.RunContext.Path != "" {
		projectName = filepath.Base(a.RunContext.Path)
	}
	if projectName == "" && wantWSID != "" {
		if _, after, ok := strings.Cut(wantWSID, "::"); ok && after != "" {
			projectName = filepath.Base(after)
		}
	}
	if projectName == "" && wantRepoID != "" {
		projectName = wantRepoID
	}
	if projectName == "" {
		projectName = workspaceName
	}
	if projectName == "" {
		projectName = "—"
	}
	return projectName, workspaceName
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
