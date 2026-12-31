package automations

import (
	"cmp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// An empty AutomationID pages all runs on the machine. Host-wide and
// automation-specific cursors are independent, but share the run cache.
type HistoryScope struct {
	MachineID, AutomationID string
}

type HistoryState struct {
	history map[HistoryScope]*historyPage
}

type historyPage struct {
	pending *HistoryRequest
	loaded  bool
	head    string // newest run on the last first page
	next    string
	failure string
	retry   string // cursor of the failed request, including "" for a refresh
}

// HistoryRequest identifies a single in-flight read. A response can only be
// applied by the state and scope which issued this exact request.
type HistoryRequest struct {
	scope         HistoryScope
	Cursor        string
	ExpectedOwner any
}

// HistoryScopes lists the feeds needed by the visible page. The server can
// read a host's history in one call, without one connection per automation.
func (s *State) HistoryScopes() []HistoryScope {
	switch s.EffectivePageView() {
	case "detail", "run":
		if r := s.FindRow(s.SelectedRowKey); r != nil {
			return []HistoryScope{{r.MachineID, r.Automation.ID}}
		}
	case "runs":
		if s.RunsAutoFilterKey != "" {
			if r := s.FindRow(s.RunsAutoFilterKey); r != nil {
				return []HistoryScope{{r.MachineID, r.Automation.ID}}
			}
			return nil
		}
		var scopes []HistoryScope
		seen := make(map[string]bool)
		for i := range s.Rows {
			r := &s.Rows[i]
			if !seen[r.MachineID] && s.matchesAutomationFilters(r) {
				seen[r.MachineID] = true
				scopes = append(scopes, HistoryScope{MachineID: r.MachineID})
			}
		}
		slices.SortFunc(scopes, func(a, b HistoryScope) int { return strings.Compare(a.MachineID, b.MachineID) })
		return scopes
	}
	return nil
}

func (s *State) ResetHistory(machineID string) {
	s.clearFullRuns(machineID, nil)
	if strings.HasPrefix(s.RunsAutoFilterKey, RowKey(machineID, "")) {
		s.RunsAutoFilterKey = ""
	}
	for scope := range s.history {
		if scope.MachineID == machineID {
			delete(s.history, scope)
		}
	}
	prefix := RowKey(machineID, "")
	for key := range s.RunsByRowKey {
		if strings.HasPrefix(key, prefix) {
			delete(s.RunsByRowKey, key)
		}
	}
}

func (s *State) resetRowHistory(row HostAutomationRow) {
	delete(s.RunsByRowKey, row.Key())
	delete(s.history, HistoryScope{row.MachineID, row.Automation.ID})
	// A host-wide page may also carry previews from the previous owner.
	delete(s.history, HistoryScope{MachineID: row.MachineID})
	for key := range s.fullRuns {
		if key.MachineID == row.MachineID && key.AutomationID == row.Automation.ID {
			delete(s.fullRuns, key)
		}
	}
}

// PruneHistory runs after the catalog is replaced, before selection repair.
func (s *State) PruneHistory(machineID string) {
	kept := make(map[string]bool)
	for i := range s.Rows {
		if r := &s.Rows[i]; r.MachineID == machineID {
			kept[r.Key()] = true
		}
	}
	if len(kept) == 0 {
		s.ResetHistory(machineID)
		return
	}
	prefix := RowKey(machineID, "")
	for key := range s.RunsByRowKey {
		if strings.HasPrefix(key, prefix) && !kept[key] {
			delete(s.RunsByRowKey, key)
		}
	}
	for scope := range s.history {
		if scope.MachineID == machineID && scope.AutomationID != "" && !kept[RowKey(machineID, scope.AutomationID)] {
			delete(s.history, scope)
		}
	}
	if strings.HasPrefix(s.RunsAutoFilterKey, prefix) && !kept[s.RunsAutoFilterKey] {
		s.RunsAutoFilterKey = ""
	}
}

// BeginHistory, called on the UI thread, coalesces refreshes and retries the
// exact failed page rather than advancing past unread runs.
func (s *State) BeginHistory(scope HistoryScope, more bool) *HistoryRequest {
	p := s.history[scope]
	if p != nil && p.pending != nil && (!more || p.pending.Cursor != "") {
		return nil
	}
	req := &HistoryRequest{scope: scope}
	if more {
		switch {
		case p == nil:
			return nil
		case p.failure != "":
			req.Cursor = p.retry
		case p.next != "":
			req.Cursor = p.next
		default:
			return nil
		}
	}
	if scope.AutomationID != "" {
		row := s.FindRow(RowKey(scope.MachineID, scope.AutomationID))
		if row == nil {
			return nil
		}
		req.ExpectedOwner = row.ExpectedOwner()
	}
	if p == nil {
		if s.history == nil {
			s.history = make(map[HistoryScope]*historyPage)
		}
		p = &historyPage{}
		s.history[scope] = p
	}
	// A new host-wide read supersedes any pending detail read on that host
	// and vice versa. Neither can overwrite newer results from the other.
	for key, other := range s.history {
		if key.MachineID == scope.MachineID && (scope.AutomationID == "" || key.AutomationID == "") {
			other.pending = nil
		}
	}
	p.pending = req
	if more || p.retry == "" {
		p.failure, p.retry = "", ""
	}
	return req
}

func (s *State) FinishHistory(req *HistoryRequest, page orcarpc.AutomationRunsResponse, err error) bool {
	scope := req.scope
	p := s.history[scope]
	if p == nil || p.pending != req {
		return false
	}
	p.pending = nil
	if err != nil {
		p.failure, p.retry = err.Error(), req.Cursor
		return true
	}
	if scope.AutomationID != "" && slices.ContainsFunc(page.Runs, func(r orcarpc.AutomationRunItem) bool {
		return r.AutomationID != scope.AutomationID
	}) {
		p.failure, p.retry = "The host returned history for a different automation.", req.Cursor
		return true
	}
	next := ""
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	if next != "" && next == req.Cursor {
		p.failure, p.retry = "The host returned the same history cursor.", req.Cursor
		return true
	}
	if req.Cursor == "" {
		// Keep the older-page boundary through polling only when the fresh
		// head overlaps the previous one. Otherwise there may be a gap.
		if next != "" && p.head != "" && slices.ContainsFunc(page.Runs, func(r orcarpc.AutomationRunItem) bool { return r.ID == p.head }) {
			next = p.next
		}
		p.head = ""
		if len(page.Runs) != 0 {
			p.head = page.Runs[0].ID
		}
	}
	p.loaded, p.next = true, next
	if next == "" || req.Cursor != "" {
		p.failure, p.retry = "", ""
	}
	if scope.AutomationID != "" {
		s.UpsertRuns(scope.MachineID, scope.AutomationID, page.Runs)
		return true
	}

	// The host stream is interleaved. Group it in place and ignore runs of
	// deleted automations, which may outlive their catalog entries.
	slices.SortFunc(page.Runs, func(a, b orcarpc.AutomationRunItem) int { return strings.Compare(a.AutomationID, b.AutomationID) })
	for runs := page.Runs; len(runs) > 0; {
		id, end := runs[0].AutomationID, 1
		for end < len(runs) && runs[end].AutomationID == id {
			end++
		}
		if row := s.FindRow(RowKey(scope.MachineID, id)); row != nil {
			hist := s.mergeRunPage(row.Key(), runs[:end], true)
			if len(hist) > 0 {
				latest := hist[0]
				row.LatestRun = &latest
			}
		}
		runs = runs[end:]
	}
	return true
}

func (s *State) mergeRunIntoHistory(key string, run orcarpc.AutomationRunItem) orcarpc.AutomationRunItem {
	// Keep the merged report in LatestRun too, not just in the history.
	runs := []orcarpc.AutomationRunItem{run}
	s.mergeRunPage(key, runs, false)
	return runs[0]
}

// mergeRunPage indexes the existing slice once per batch. A catalog poll
// usually replaces just the first item, without an index or another sort.
func (s *State) mergeRunPage(key string, runs []orcarpc.AutomationRunItem, preview bool) []orcarpc.AutomationRunItem {
	hist := s.RunsByRowKey[key]
	if len(runs) == 0 {
		return hist
	}
	if s.RunsByRowKey == nil {
		s.RunsByRowKey = make(map[string][]orcarpc.AutomationRunItem)
	}
	var index map[string]int
	if len(runs) > 1 {
		index = make(map[string]int, max(len(hist), len(runs)))
		for i := range hist {
			index[hist[i].ID] = i
		}
	}
	reorder := false
	for j, run := range runs {
		if run.ID == "" {
			continue
		}
		i, found := index[run.ID]
		if index == nil {
			i = slices.IndexFunc(hist, func(r orcarpc.AutomationRunItem) bool { return r.ID == run.ID })
			found = i >= 0
		}
		if !found {
			if index != nil {
				index[run.ID] = len(hist)
			}
			reorder = reorder || len(hist) > 0 && compareHistoryRuns(run, hist[len(hist)-1]) < 0
			hist = append(hist, run)
			continue
		}
		prev := &hist[i]
		// A preview in flight during cancellation or completion must not
		// resurrect a live session or replace a fetched report with a stub.
		if preview && !IsActiveRunStatus(prev.Status) && IsActiveRunStatus(run.Status) {
			continue
		}
		// A full read can itself be capped at capture time. A subsequent
		// 8K preview of that same capture is not the best saved output.
		if old, incoming := prev.OutputSnapshot, run.OutputSnapshot; old != nil && (incoming == nil ||
			old.CapturedAt > incoming.CapturedAt || old.CapturedAt == incoming.CapturedAt &&
			(incoming.Truncated && (!old.Truncated || len(old.Content) > len(incoming.Content)) || incoming.Content == "")) {
			run.OutputSnapshot = old
		}
		if run.Usage == nil {
			run.Usage = prev.Usage
		}
		if run.ProviderDetail == "" && run.Status == prev.Status {
			run.ProviderDetail = prev.ProviderDetail
		}
		reorder = reorder || prev.CreatedAt != run.CreatedAt
		hist[i] = run
		if !preview {
			runs[j] = run
		}
	}
	if reorder {
		slices.SortFunc(hist, compareHistoryRuns)
	}
	s.RunsByRowKey[key] = hist
	return hist
}

func compareHistoryRuns(a, b orcarpc.AutomationRunItem) int {
	if a.CreatedAt != b.CreatedAt {
		return cmp.Compare(b.CreatedAt, a.CreatedAt)
	}
	return strings.Compare(a.ID, b.ID)
}
