package orcadserver

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type defaultAutomationExecutor struct {
	svc *AutomationService
}

func (e *defaultAutomationExecutor) ExecuteRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	wt orcarpc.WorktreeInfo,
) (AutomationRun, error) {
	if e.svc.execOverrideFn != nil {
		return e.svc.execOverrideFn(ctx, profileID, auto, run, wt)
	}
	return e.svc.dispatchHybridRun(ctx, profileID, auto, run, wt)
}

func (e *defaultAutomationExecutor) ReconcileStartup(ctx context.Context, profileID string) {
	e.svc.reconcileStrandedRuns(ctx, profileID)
}

func (e *defaultAutomationExecutor) CancelExecution(ctx context.Context, auto Automation, run AutomationRun) error {
	return e.svc.stopRunExecutionHandles(ctx, auto, run)
}

func (svc *AutomationService) cancelActiveOrStoredRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
) (*AutomationRun, *orcarpc.RPCError) {
	return svc.performCancelRun(ctx, profileID, auto, run)
}

func (svc *AutomationService) notifyRunOutcome(auto Automation, run AutomationRun) {
	svc.emitAutomationRunOutcomeAlert(auto, run)
}

func (svc *AutomationService) runRetentionSweep(ctx context.Context) {
	svc.sweepFinishedTerminalsAndWorktrees(ctx, false, "")
}
