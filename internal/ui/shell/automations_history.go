package shell

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/automations"
)

// Each machine owns its cursor. Scope changes and catalog refreshes read the
// newest page; explicit load-more and retry actions use the saved boundary.
func (a *App) loadAutomationRuns() {
	if a.Automations == nil {
		return
	}
	for _, scope := range a.Automations.HistoryScopes() {
		a.requestAutomationHistory(scope, false)
	}
}

func (a *App) refreshAutomationHistory(machineID string) {
	if a.Automations == nil {
		return
	}
	for _, scope := range a.Automations.HistoryScopes() {
		if scope.MachineID == machineID {
			a.requestAutomationHistory(scope, false)
			return
		}
	}
}

func (a *App) loadMoreAutomationRuns(row automations.HostAutomationRow) {
	a.requestAutomationHistory(automations.HistoryScope{MachineID: row.MachineID, AutomationID: row.Automation.ID}, true)
}

func (a *App) requestAutomationHistory(scope automations.HistoryScope, more bool) {
	s := a.Automations
	if s == nil {
		return
	}
	req := s.BeginHistory(scope, more)
	if req == nil {
		return
	}
	a.InvalidateViews()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var page orcarpc.AutomationRunsResponse
		err := a.withMachineClient(ctx, scope.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
			var err error
			page, err = cl.AutomationRunsPage(callCtx, scope.AutomationID, req.Cursor, 100, req.ExpectedOwner)
			return err
		})
		a.postUI(func() {
			if a.Automations == s && s.FinishHistory(req, page, err) {
				a.syncRemoteAutoRunFlagUI()
				a.InvalidateViews()
			}
		})
	}()
}
