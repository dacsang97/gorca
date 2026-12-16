package orcadserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// dispatchHybridRun routes each automation run to GOrca's hybrid execution surfaces:
//   - Default (`surface == "" || surface == "terminal"`): Detached PTY + Managed Agent Hooks for ALL agents
//     so `terminalPaneKey` and `terminalPtyId` are populated for Orca Mobile's Run Details "Open agent" button.
//   - Explicit opt-in (`surface == "chat"`): Zero-PTY Detached Structured Relay (`claude` / `codex`) with
//     exact exit-code, reply, and token usage capture.
func (svc *AutomationService) dispatchHybridRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	wt orcarpc.WorktreeInfo,
) (AutomationRun, error) {
	normAgent, err := NormalizeAutomationAgentID(auto.AgentID)
	if err != nil {
		return run, err
	}
	surface := strings.ToLower(strings.TrimSpace(auto.Surface))
	switch surface {
	case "", "terminal":
		return svc.executeDetachedPTYRun(ctx, profileID, auto, run, wt)
	case "chat":
		if !SupportsStructuredAutomationSurface(normAgent) {
			return run, fmt.Errorf("Agent %q does not support surface \"chat\" (supported: claude, codex).", normAgent)
		}
		return svc.executeStructuredChatRun(ctx, profileID, auto, run, wt)
	default:
		return run, fmt.Errorf("Unsupported automation surface %q.", auto.Surface)
	}
}

// reconcileStrandedRuns runs on `orcad` startup AFTER `agentSessions.startRecovery(ctx)` has rehydrated
// or finalized detached relays and `ptyhost` has reconnected surviving PTY sessions.
// Any run persisted in `dispatching` or `dispatched` is either settled from durable turn receipts / PTY exit codes
// or re-attached to a background lane observer with its remaining `runTimeoutMinutes` budget.
func (svc *AutomationService) reconcileStrandedRuns(ctx context.Context, profileID string) {
	store := svc.s.catalog.currentStore()
	if store == nil || store.ActiveProfileID() != profileID {
		return
	}
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return
	}
	autoByID := make(map[string]Automation, len(autos))
	for _, a := range autos {
		autoByID[a.ID] = a
	}

	var ptySessions []ptyhost.Session
	hasPTYList := false
	if svc.s.terminal != nil && svc.s.terminal.hasLiveHost() {
		if res, lErr := svc.s.terminal.listSessions(ctx); lErr == nil {
			ptySessions = res.Sessions
			hasPTYList = true
		}
	}

	for _, r := range runs {
		if r.Status != "dispatching" && r.Status != "dispatched" {
			continue
		}
		auto, hasAuto := autoByID[r.AutomationID]
		if hasAuto && auto.isBotAutomation() {
			svc.reconcileStrandedBotRun(ctx, store, profileID, auto, r)
			continue
		}
		normAgent := "claude"
		if hasAuto {
			if na, nErr := NormalizeAutomationAgentID(auto.AgentID); nErr == nil {
				normAgent = na
			}
		}

		if r.Status == "dispatching" {
			errMsg := "Orcad restarted while the automation run was dispatching."
			r.Status = "dispatch_failed"
			r.Error = &errMsg
			_ = svc.saveRunMutation(ctx, store, profileID, r)
			if hasAuto {
				svc.notifyRunOutcome(auto, r)
				sel := svc.projectItemSelector(ctx, auto)
				svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
			} else {
				svc.s.emitAutomationsChanged(nil, "run")
			}
			continue
		}

		// Reconcile `status == "dispatched"`
		if r.SessionKind == "chat" || r.ChatSessionID != nil {
			if r.ChatSessionID == nil || *r.ChatSessionID == "" || svc.s.agentSessions == nil {
				errMsg := "Orcad restarted without a recoverable structured chat session handle."
				r.Status = "dispatch_failed"
				r.Error = &errMsg
				_ = svc.saveRunMutation(ctx, store, profileID, r)
				if hasAuto {
					svc.notifyRunOutcome(auto, r)
					sel := svc.projectItemSelector(ctx, auto)
					svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
				}
				continue
			}

			settled, updatedRun, _ := svc.inspectStructuredChatTurnState(svc.s.agentSessions, *r.ChatSessionID, r.ChatTurnID, normAgent, r)
			if settled {
				_ = svc.saveRunMutation(ctx, store, profileID, updatedRun)
				if hasAuto {
					if updatedRun.Status == "dispatch_failed" && updatedRun.ErrorCode != "runCancelled" {
						svc.notifyRunOutcome(auto, updatedRun)
					}
					sel := svc.projectItemSelector(ctx, auto)
					reason := "run"
					if updatedRun.Usage != nil && updatedRun.Usage.Status == "known" {
						reason = "usage"
					}
					svc.s.emitAutomationsChanged(toChangeSelector(sel), reason)
				} else {
					svc.s.emitAutomationsChanged(nil, "run")
				}
				continue
			}

			// Detached relay is still running across restart — re-attach background observer on the automation's lane!
			if hasAuto {
				svc.resumeRecoveredChatObserver(ctx, profileID, auto, r, *r.ChatSessionID, r.ChatTurnID, normAgent)
			}
			continue
		}

		// Reconcile `sessionKind == "terminal"` (or legacy terminal run)
		handle := ""
		if r.TerminalPtyID != nil && *r.TerminalPtyID != "" {
			handle = *r.TerminalPtyID
		} else if r.TerminalSessionID != nil && *r.TerminalSessionID != "" {
			handle = *r.TerminalSessionID
		}
		var foundSess *ptyhost.Session
		if handle != "" && hasPTYList {
			for i := range ptySessions {
				if ptySessions[i].SessionID == handle {
					foundSess = &ptySessions[i]
					break
				}
			}
		}

		if foundSess != nil && foundSess.IsAlive && hasAuto {
			svc.resumeRecoveredPTYObserver(ctx, profileID, auto, r, handle, normAgent)
			continue
		}

		if handle != "" {
			if snap := svc.capturePTYSnapshot(ctx, handle); snap != nil {
				r.OutputSnapshot = snap
			}
		}
		if foundSess != nil && !foundSess.IsAlive {
			if exitCode, hasExit := svc.lookupPTYExitCode(handle); hasExit && exitCode != 0 {
				errMsg := fmt.Sprintf("Agent terminal exited with code %d.", exitCode)
				r.Status = "dispatch_failed"
				r.Error = &errMsg
			} else {
				r.Status = "completed"
				r.Error = nil
			}
		} else {
			errMsg := "Agent terminal session did not survive daemon restart."
			r.Status = "dispatch_failed"
			r.Error = &errMsg
		}
		_ = svc.saveRunMutation(ctx, store, profileID, r)
		if hasAuto {
			if r.Status == "dispatch_failed" && r.ErrorCode != "runCancelled" {
				svc.notifyRunOutcome(auto, r)
			}
			sel := svc.projectItemSelector(ctx, auto)
			svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
		} else {
			svc.s.emitAutomationsChanged(nil, "run")
		}
	}
}

func (svc *AutomationService) remainingWatchdogDuration(auto Automation, run AutomationRun) time.Duration {
	budget := time.Duration(auto.EffectiveRunTimeoutMinutes()) * time.Minute
	anchorMS := run.CreatedAt
	if run.DispatchedAt != nil && *run.DispatchedAt > 0 {
		anchorMS = *run.DispatchedAt
	} else if run.StartedAt != nil && *run.StartedAt > 0 {
		anchorMS = *run.StartedAt
	}
	if anchorMS <= 0 {
		return budget
	}
	elapsed := time.Since(time.UnixMilli(anchorMS))
	rem := budget - elapsed
	if rem < 2*time.Second {
		return 2 * time.Second
	}
	return rem
}

func (svc *AutomationService) resumeRecoveredChatObserver(
	parentCtx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	sessionID string,
	turnID string,
	normAgent string,
) {
	lane := svc.getOrCreateLane(auto.ID)
	runCtx, runCancel := context.WithCancel(parentCtx)
	lane.mu.Lock()
	if lane.activeRunID != "" {
		lane.mu.Unlock()
		runCancel()
		return
	}
	lane.activeRunID = run.ID
	lane.activeCancel = runCancel
	lane.mu.Unlock()

	go func() {
		defer func() {
			runCancel()
			lane.mu.Lock()
			if lane.activeRunID == run.ID {
				lane.activeRunID = ""
				lane.activeCancel = nil
			}
			lane.mu.Unlock()
		}()

		svc.schedMu.Lock()
		svc.activeRunsCount++
		svc.schedMu.Unlock()
		defer func() {
			svc.schedMu.Lock()
			svc.activeRunsCount--
			svc.schedMu.Unlock()
		}()

		execCtx, execCancel := context.WithTimeout(runCtx, svc.remainingWatchdogDuration(auto, run))
		defer execCancel()

		finalRun, execErr := svc.awaitStructuredChatTurn(execCtx, sessionID, turnID, normAgent, run)
		svc.finalizeRecoveredRun(runCtx, execCtx, profileID, auto, finalRun, execErr)
	}()
}

func (svc *AutomationService) resumeRecoveredPTYObserver(
	parentCtx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	handle string,
	normAgent string,
) {
	lane := svc.getOrCreateLane(auto.ID)
	runCtx, runCancel := context.WithCancel(parentCtx)
	lane.mu.Lock()
	if lane.activeRunID != "" {
		lane.mu.Unlock()
		runCancel()
		return
	}
	lane.activeRunID = run.ID
	lane.activeCancel = runCancel
	lane.mu.Unlock()

	go func() {
		defer func() {
			runCancel()
			lane.mu.Lock()
			if lane.activeRunID == run.ID {
				lane.activeRunID = ""
				lane.activeCancel = nil
			}
			lane.mu.Unlock()
		}()

		svc.schedMu.Lock()
		svc.activeRunsCount++
		svc.schedMu.Unlock()
		defer func() {
			svc.schedMu.Lock()
			svc.activeRunsCount--
			svc.schedMu.Unlock()
		}()

		var wt orcarpc.WorktreeInfo
		if run.WorkspaceID != nil && *run.WorkspaceID != "" {
			if resolved, rErr := svc.s.catalog.resolveWorktree(runCtx, *run.WorkspaceID); rErr == nil {
				wt = resolved
			} else {
				wt.ID = *run.WorkspaceID
			}
		}
		paneKey := handle + ":" + handle
		if run.TerminalPaneKey != nil && *run.TerminalPaneKey != "" {
			paneKey = *run.TerminalPaneKey
		}
		dispatchedAt := run.CreatedAt
		if run.DispatchedAt != nil && *run.DispatchedAt > 0 {
			dispatchedAt = *run.DispatchedAt
		}

		execCtx, execCancel := context.WithTimeout(runCtx, svc.remainingWatchdogDuration(auto, run))
		defer execCancel()

		finalRun, execErr := svc.observePTYRunCompletion(execCtx, auto, run, wt, handle, paneKey, normAgent, dispatchedAt)
		svc.finalizeRecoveredRun(runCtx, execCtx, profileID, auto, finalRun, execErr)
	}()
}

func (svc *AutomationService) finalizeRecoveredRun(
	runCtx context.Context,
	execCtx context.Context,
	profileID string,
	auto Automation,
	finalRun AutomationRun,
	execErr error,
) {
	store := svc.s.catalog.currentStore()
	if store == nil || store.ActiveProfileID() != profileID {
		return
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) && runCtx.Err() == nil {
		_ = svc.currentExecutor().CancelExecution(context.Background(), auto, finalRun)
		timeoutMsg := fmt.Sprintf("Automation run timed out after %dm.", auto.EffectiveRunTimeoutMinutes())
		finalRun.Status = "dispatch_failed"
		finalRun.Error = &timeoutMsg
		finalRun.ErrorCode = "runTimedOut"
	} else if execErr != nil && !IsFinalAutomationRunStatus(finalRun.Status) {
		if runCtx.Err() != nil {
			return
		}
		errMsg := execErr.Error()
		finalRun.Status = "dispatch_failed"
		finalRun.Error = &errMsg
	}

	_ = svc.saveRunMutation(context.Background(), store, profileID, finalRun)
	if finalRun.Status == "dispatch_failed" && finalRun.ErrorCode != "runCancelled" {
		svc.notifyRunOutcome(auto, finalRun)
	}
	sel := svc.projectItemSelector(context.Background(), auto)
	reason := "run"
	if finalRun.Usage != nil && finalRun.Usage.Status == "known" {
		reason = "usage"
	}
	svc.s.emitAutomationsChanged(toChangeSelector(sel), reason)
}
