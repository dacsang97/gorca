package automations

import (
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestHistoryRejectsPreviousProfileWithSameAutomationID(t *testing.T) {
	s := NewState()
	catalog := orcarpc.AutomationListResponse{Automations: []orcarpc.AutomationItem{{ID: "audit"}}}
	s.UpsertMachineCatalog("", "This computer", catalog)
	scope := HistoryScope{AutomationID: "audit"}
	old := s.BeginHistory(scope, false)
	s.ResetForProfileSwitch()
	s.UpsertMachineCatalog("", "This computer", catalog)
	current := s.BeginHistory(scope, false)
	if old == nil || current == nil {
		t.Fatal("switching profiles should allow a new history request")
	}
	response := func(id string) orcarpc.AutomationRunsResponse {
		return orcarpc.AutomationRunsResponse{Runs: []orcarpc.AutomationRunItem{{ID: id, AutomationID: "audit"}}}
	}
	if s.FinishHistory(old, response("private"), nil) || s.Rows[0].LatestRun != nil {
		t.Fatal("the previous profile's history appeared on the new profile")
	}
	s.FinishHistory(current, response("current"), nil)
	if runs := s.RowRuns(s.Rows[0]); len(runs) != 1 || runs[0].ID != "current" {
		t.Fatalf("late response displaced the new profile's history: %+v", runs)
	}
}

func TestHistoryRetriesFailedHostPageWithoutSkippingOrMixingRuns(t *testing.T) {
	s := NewState()
	catalog := orcarpc.AutomationListResponse{Automations: []orcarpc.AutomationItem{{ID: "audit"}}}
	s.UpsertMachineCatalog("", "This computer", catalog)
	s.UpsertMachineCatalog("desk", "Desk", catalog)
	s.ShowRunsList("")
	scope := HistoryScope{MachineID: "desk"}
	first := orcarpc.AutomationRunItem{ID: "new", AutomationID: "audit", CreatedAt: 20}
	older := orcarpc.AutomationRunItem{ID: "old", AutomationID: "audit", CreatedAt: 10}
	cursor := "opaque:desk:20"
	head := orcarpc.AutomationRunsResponse{Runs: []orcarpc.AutomationRunItem{first}, NextCursor: &cursor}
	s.FinishHistory(s.BeginHistory(scope, false), head, nil)
	more := s.BeginHistory(scope, true)
	if more == nil || more.Cursor != cursor {
		t.Fatalf("wrong continuation: %+v", more)
	}
	s.FinishHistory(more, orcarpc.AutomationRunsResponse{}, errors.New("host disconnected"))
	if rows := s.FilteredRunEntries(); len(rows) != 1 || rows[0].Run.ID != "new" {
		t.Fatalf("page failure discarded the visible run: %+v", rows)
	}
	// A periodic head refresh must not lose the failed continuation.
	s.FinishHistory(s.BeginHistory(scope, false), head, nil)
	retry := s.BeginHistory(scope, true)
	if retry == nil || retry.Cursor != cursor {
		t.Fatalf("retry skipped the failed page: %+v", retry)
	}
	s.FinishHistory(retry, orcarpc.AutomationRunsResponse{Runs: []orcarpc.AutomationRunItem{first, older}}, nil)
	rows := s.FilteredRunEntries()
	if len(rows) != 2 || rows[0].Run.ID != "new" || rows[1].Run.ID != "old" || rows[0].Row.MachineID != "desk" || rows[1].Row.MachineID != "desk" {
		t.Fatalf("wrong merged history after retry: %+v", rows)
	}
	s.FinishHistory(s.BeginHistory(scope, false), head, nil)
	if more := s.BeginHistory(scope, true); more != nil {
		t.Fatalf("poll reopened an exhausted cursor: %+v", more)
	}
}
