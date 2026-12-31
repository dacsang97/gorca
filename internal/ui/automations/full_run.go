package automations

import "github.com/dacsang97/gorca/internal/orcarpc"

type fullRunPhase uint8

const (
	fullRunIdle fullRunPhase = iota
	fullRunLoading
	fullRunFailed
	fullRunLoaded
)

// A new capture or a status change may make more output available. An
// incidental refresh of the same preview must not restart a failed read.
type fullRunVersion struct {
	RunKey
	owner      orcarpc.AutomationSelectorWire
	status     string
	preview    bool
	capturedAt int64
}

// FullRunRequest identifies an attempt, including a retry of the same version.
type FullRunRequest struct {
	version       fullRunVersion
	phase         fullRunPhase
	ExpectedOwner any
}

func fullRunTarget(row HostAutomationRow, id string, run *orcarpc.AutomationRunItem) fullRunVersion {
	if id == "" || row.Automation.ID == "" {
		return fullRunVersion{}
	}
	v := fullRunVersion{RunKey: RunKey{row.MachineID, row.Automation.ID, id}, owner: row.Selector}
	if run == nil { // Deep link outside the listed history.
		return v
	}
	v.status = run.Status
	if out := run.OutputSnapshot; out != nil && out.Truncated {
		v.preview, v.capturedAt = true, out.CapturedAt
		return v
	}
	if run.OutputSnapshot == nil && run.Trigger == "" { // Catalog usage summary only.
		return v
	}
	return fullRunVersion{}
}

func (s *State) fullRunPhase(v fullRunVersion) fullRunPhase {
	if req := s.fullRuns[v.RunKey]; req != nil && req.version == v {
		return req.phase
	}
	return fullRunIdle
}

func (s *State) selectedFullRun() (fullRunVersion, *orcarpc.AutomationRunItem) {
	row := s.FindRow(s.SelectedRowKey)
	if row == nil || s.EffectivePageView() != "run" {
		return fullRunVersion{}, nil
	}
	run := resolveCurrentRun(s, *row)
	return fullRunTarget(*row, s.SelectedRunID, run), run
}

func (s *State) BeginFullRun(key RunKey) *FullRunRequest {
	v, _ := s.selectedFullRun()
	if v.RunID == "" || v.RunKey != key {
		return nil
	}
	if phase := s.fullRunPhase(v); phase == fullRunLoading || phase == fullRunLoaded {
		return nil
	}
	req := &FullRunRequest{version: v, phase: fullRunLoading}
	if v.owner.Kind != "" {
		// History is readable even for an orphan, but still belongs to that selector.
		req.ExpectedOwner = map[string]any{"selector": v.owner}
	}
	s.fullRuns[key] = req
	return req
}

func (s *State) FinishFullRun(req *FullRunRequest, page orcarpc.AutomationRunsResponse, err error) bool {
	key := req.version.RunKey
	if s.fullRuns[key] != req || req.phase != fullRunLoading {
		return false
	}
	v, listed := s.selectedFullRun()
	if v != req.version {
		delete(s.fullRuns, key)
		return false
	}
	req.phase = fullRunFailed
	if err != nil || len(page.Runs) != 1 {
		return true
	}
	run := page.Runs[0]
	if run.ID != key.RunID || run.AutomationID != key.AutomationID || run.Status == "" {
		return true
	}
	if v.preview {
		out := run.OutputSnapshot
		if run.Status != v.status || out == nil || out.CapturedAt < v.capturedAt ||
			out.CapturedAt == v.capturedAt && len(out.Content) < len(listed.OutputSnapshot.Content) {
			return true
		}
		// The history may have refreshed error, delivery or usage in flight.
		// Restore the report without rolling the rest of the row back.
		listed.OutputSnapshot = out
		if listed.Usage == nil {
			listed.Usage = run.Usage
		}
		if listed.ProviderDetail == "" {
			listed.ProviderDetail = run.ProviderDetail
		}
		run = *listed
	} else if v.status != "" && !IsActiveRunStatus(v.status) && IsActiveRunStatus(run.Status) {
		return true
	}
	s.UpsertSingleRun(key.MachineID, run)
	// Even a single-run read may be truncated by the recorder. Remember that
	// we have all the host saved, not just the shorter history preview.
	if next, _ := s.selectedFullRun(); next.RunKey == key {
		req.version, req.phase = next, fullRunLoaded
		s.fullRuns[key] = req
	}
	return true
}
