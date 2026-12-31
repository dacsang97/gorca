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

const (
	automationPTYRecoveryPoll   = 2 * time.Second
	automationPTYRecoverySettle = 2 * time.Minute
)

// Reconcile after detached relay recovery and native PTY host connection, before
// the scheduler dispatches new runs. A retained launch is observed, never replayed.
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
	for _, auto := range autos {
		autoByID[auto.ID] = auto
	}

	for _, run := range runs {
		if ctx.Err() != nil {
			return
		}
		if run.Status != "pending" && run.Status != "dispatching" && run.Status != "dispatched" {
			continue
		}
		auto := autoByID[run.AutomationID]
		if auto.isBotAutomation() {
			svc.reconcileStrandedBotRun(ctx, store, profileID, auto, run)
			continue
		}
		if run.Status == "pending" {
			svc.finishRecoveredRun(ctx, profileID, auto, strandedAutomationRun(run))
			continue
		}
		normAgent, err := NormalizeAutomationAgentID(auto.AgentID)
		if err != nil {
			normAgent = "claude"
		}

		if run.SessionKind == "chat" || run.ChatSessionID != nil {
			sessionID := automationRecoveryString(run.ChatSessionID)
			if sessionID == "" || svc.s.agentSessions == nil {
				svc.finishRecoveredRun(ctx, profileID, auto, strandedAutomationRun(run))
				continue
			}
			settled, updated, _ := svc.inspectStructuredChatTurnState(svc.s.agentSessions, sessionID, run.ChatTurnID, normAgent, run)
			if settled {
				svc.finishRecoveredRun(ctx, profileID, auto, updated)
			} else if auto.ID != "" {
				svc.watchRecoveredRun(ctx, profileID, auto, run, func(execCtx context.Context) (AutomationRun, error) {
					return svc.awaitStructuredChatTurn(execCtx, sessionID, run.ChatTurnID, normAgent, run)
				})
			} else {
				svc.finishRecoveredRun(ctx, profileID, auto, strandedAutomationRun(run))
			}
			continue
		}

		handle := firstNonempty(automationRecoveryString(run.TerminalPtyID), automationRecoveryString(run.TerminalSessionID))
		paneKey := automationRecoveryString(run.TerminalPaneKey)
		if auto.ID == "" || run.TerminalResumed ||
			(!isSafeTerminalHandle(handle) && (paneKey == "" || automationRecoveryString(run.WorkspaceID) == "")) {
			svc.finishRecoveredRun(ctx, profileID, auto, strandedAutomationRun(run))
			continue
		}
		svc.watchRecoveredRun(ctx, profileID, auto, run, func(execCtx context.Context) (AutomationRun, error) {
			return svc.observeRecoveredPTY(execCtx, profileID, auto, run, handle, paneKey, normAgent)
		})
	}
	svc.s.reclaimAllFinishedBotAutomationChats(ctx)
}

func automationRecoveryString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func strandedAutomationRun(run AutomationRun) AutomationRun {
	var message string
	switch run.Status {
	case "pending":
		message = "Orcad stopped before this run could launch."
	case "dispatching":
		message = "Orcad stopped before this run reported that its agent started."
	default:
		if run.SessionKind == "chat" || run.ChatSessionID != nil {
			message = "Orcad restarted without a recoverable structured chat session."
		} else {
			message = "Orcad lost the terminal for this run before it reported completion."
		}
	}
	run.Status = "dispatch_failed"
	run.Error = &message
	run.ErrorCode = ""
	run.ErrorParams = nil
	return run
}

// The prompt timestamp fences off idle states and done receipts from older turns
// in a reused pane. Legacy rows may only have a launch, start, or creation time.
func recoveredRunLaunchAt(run AutomationRun) int64 {
	for _, at := range []*int64{run.DispatchedAt, run.LaunchedAt, run.StartedAt} {
		if at != nil && *at > 0 {
			return *at
		}
	}
	return run.CreatedAt
}

func (svc *AutomationService) remainingWatchdogDuration(auto Automation, run AutomationRun) time.Duration {
	budget := time.Duration(auto.EffectiveRunTimeoutMinutes()) * time.Minute
	if anchor := recoveredRunLaunchAt(run); anchor > 0 {
		// Give an already expired run a brief chance to consume a recorded result.
		return max(2*time.Second, budget-time.Since(time.UnixMilli(anchor)))
	}
	return budget
}

func (svc *AutomationService) watchRecoveredRun(
	parentCtx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	observe func(context.Context) (AutomationRun, error),
) {
	lane := svc.getOrCreateLane(auto.ID)
	lane.mu.Lock()
	if lane.activeRunID != "" || parentCtx.Err() != nil {
		lane.mu.Unlock()
		return
	}
	runCtx, runCancel := context.WithCancel(parentCtx)
	lane.activeRunID = run.ID
	lane.activeCancel = runCancel
	lane.mu.Unlock()

	svc.schedMu.Lock()
	svc.activeRunsCount++
	svc.schedMu.Unlock()
	go func() {
		defer func() {
			runCancel()
			lane.mu.Lock()
			if lane.activeRunID == run.ID {
				lane.activeRunID = ""
				lane.activeCancel = nil
			}
			lane.mu.Unlock()
			svc.schedMu.Lock()
			svc.activeRunsCount--
			svc.schedMu.Unlock()
		}()

		execCtx, execCancel := context.WithTimeout(runCtx, svc.remainingWatchdogDuration(auto, run))
		defer execCancel()
		finalRun, execErr := observe(execCtx)
		if runCtx.Err() != nil {
			// Quiescing (including runtime restart and profile switch) relinquishes
			// observation, not the detached execution or its persisted run.
			return
		}
		timedOut := !IsFinalAutomationRunStatus(finalRun.Status) && errors.Is(execCtx.Err(), context.DeadlineExceeded)
		if timedOut {
			message := fmt.Sprintf("Automation run timed out after %dm.", auto.EffectiveRunTimeoutMinutes())
			finalRun.Status = "dispatch_failed"
			finalRun.Error = &message
			finalRun.ErrorCode = "runTimedOut"
			finalRun.ErrorParams = nil
		} else if execErr != nil && !IsFinalAutomationRunStatus(finalRun.Status) {
			message := execErr.Error()
			finalRun.Status = "dispatch_failed"
			finalRun.Error = &message
			finalRun.ErrorCode = ""
			finalRun.ErrorParams = nil
		}
		if svc.finishRecoveredRun(runCtx, profileID, auto, finalRun) && timedOut && runCtx.Err() == nil {
			if store := svc.s.catalog.currentStore(); store != nil && store.ActiveProfileID() == profileID {
				_ = svc.currentExecutor().CancelExecution(runCtx, auto, finalRun)
			}
		}
	}()
}

func (svc *AutomationService) observeRecoveredPTY(
	ctx context.Context, profileID string, auto Automation, run AutomationRun, handle, paneKey, normAgent string,
) (AutomationRun, error) {
	t := svc.s.terminal
	// The native host is connected before reconciliation, but a failed census
	// or a pane that hasn't reattached yet is not evidence of an exit.
	recoveryCtx, stopRecovery := context.WithTimeout(ctx, automationPTYRecoverySettle)
	defer stopRecovery()
	ticker := time.NewTicker(automationPTYRecoveryPoll)
	defer ticker.Stop()
	workspaceID := automationRecoveryString(run.WorkspaceID)
	recoveryStartedAt := time.Now().UnixMilli()
	nativeHandle := isSafeTerminalHandle(handle)
	var incarnation string
	if nativeHandle && t != nil {
		if record, ok := t.loadDiskRecord(handle); ok {
			if workspaceID != "" && record.WorktreeID != workspaceID {
				return strandedAutomationRun(run), nil
			}
			incarnation = record.IncarnationID
		}
	}

	for recoveryCtx.Err() == nil {
		if t.hasLiveHost() {
			if sessions, err := t.listSessions(recoveryCtx); err == nil {
				if record, ok := resolveRecoveredPTY(t, sessions.Sessions, handle, paneKey, workspaceID, recoveryStartedAt); ok {
					// Publish the native PTY ID before observing so cancellation
					// and the watchdog address the execution we actually adopted.
					if run.Status != "dispatched" || automationRecoveryString(run.TerminalPtyID) != record.Handle {
						updated, retained := svc.updateRecoveredRun(ctx, profileID, run, func(current *AutomationRun) {
							current.Status = "dispatched"
							current.TerminalPtyID = &record.Handle
						})
						if !retained {
							return run, nil
						}
						run = updated
					}
					stopRecovery()
					ticker.Stop()
					wt := orcarpc.WorktreeInfo{ID: workspaceID}
					return svc.observePTYRunCompletion(ctx, auto, run, wt, record.Handle,
						record.PaneKey, normAgent, recoveredRunLaunchAt(run))
				}
			}
		}
		// Exited PTYs are normally absent from listSessions; only retained
		// exit evidence, not a dead or missing row, can prove a zero exit.
		if nativeHandle {
			if code, known := svc.readPTYExitCode(recoveryCtx, handle); known {
				reply, interrupted, endedAt := svc.s.agentHooks.automationTurnReceipt(handle, incarnation, recoveredRunLaunchAt(run))
				if code == 0 && !interrupted && strings.TrimSpace(reply) != "" {
					run.OutputSnapshot = &AutomationRunOutputSnapshot{
						Format: "plain_text", Content: reply, CapturedAt: endedAt,
					}
				} else if snap := svc.capturePTYSnapshot(recoveryCtx, handle); snap != nil {
					run.OutputSnapshot = snap
				}
				svc.attachProviderSessionID(&run, normAgent, svc.lookupPTYProviderSessionID(handle, normAgent))
				if code < 0 || interrupted {
					return svc.markPTYRunInterrupted(run, handle)
				}
				if code != 0 {
					message := fmt.Sprintf("Agent terminal exited with code %d.", code)
					run.Status, run.Error = "dispatch_failed", &message
				} else {
					run.Status, run.Error = "completed", nil
				}
				run.ErrorCode = ""
				run.ErrorParams = nil
				return run, nil
			}
		}
		if !t.hasLiveHost() {
			break
		}
		select {
		case <-recoveryCtx.Done():
		case <-ticker.C:
		}
	}
	if nativeHandle && ctx.Err() == nil {
		if snap := svc.capturePTYSnapshot(ctx, handle); snap != nil {
			run.OutputSnapshot = snap
		}
	}
	return strandedAutomationRun(run), nil
}

// A known native handle is never replaced by a different PTY in the same pane.
// Legacy rows can instead reattach by an unambiguous pane in the recorded workspace.
func resolveRecoveredPTY(t *terminals, sessions []ptyhost.Session, handle, paneKey, workspaceID string, recoveryStartedAt int64) (orcarpc.TerminalInfo, bool) {
	var match orcarpc.TerminalInfo
	exact := isSafeTerminalHandle(handle)
	if !exact && (paneKey == "" || workspaceID == "") {
		return match, false
	}
	for _, session := range sessions {
		if !session.IsAlive || (exact && session.SessionID != handle) {
			continue
		}
		record, ok := t.record(session)
		if !ok || (workspaceID != "" && record.WorktreeID != workspaceID) {
			continue
		}
		if exact {
			return record, true
		}
		// A pane restored by launching a new process is not the retained turn.
		if record.PaneKey == paneKey && int64(session.CreatedAt) <= recoveryStartedAt {
			if match.Handle != "" {
				return orcarpc.TerminalInfo{}, false
			}
			match = record
		}
	}
	return match, match.Handle != ""
}

// Observe and finish only the still-retained run. In particular, a late watcher
// must not overwrite a final result or restore a deleted row from its old copy.
func (svc *AutomationService) updateRecoveredRun(
	ctx context.Context, profileID string, run AutomationRun, update func(*AutomationRun),
) (AutomationRun, bool) {
	store := svc.s.catalog.currentStore()
	if ctx.Err() != nil || store == nil || store.ActiveProfileID() != profileID {
		return AutomationRun{}, false
	}
	var updated AutomationRun
	err := mutateAutomationsInStore(ctx, store, profileID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		if ctx.Err() != nil {
			return autos, runs, false, false, ctx.Err()
		}
		for i := range runs {
			current := &runs[i]
			if current.ID == run.ID && current.AutomationID == run.AutomationID && !IsFinalAutomationRunStatus(current.Status) {
				update(current)
				updated = *current
				return autos, runs, false, true, nil
			}
		}
		return autos, runs, false, false, nil
	})
	return updated, err == nil && updated.ID != ""
}

func (svc *AutomationService) finishRecoveredRun(ctx context.Context, profileID string, auto Automation, run AutomationRun) bool {
	if !IsFinalAutomationRunStatus(run.Status) {
		return false
	}
	updated, committed := svc.updateRecoveredRun(ctx, profileID, run, func(current *AutomationRun) {
		current.Status, current.Error = run.Status, run.Error
		// A stranded or recovered launch has no proof of a transient refusal.
		current.NotStarted, current.RetryableStartFailure = false, false
		current.ErrorCode, current.ErrorParams = run.ErrorCode, run.ErrorParams
		if run.OutputSnapshot != nil {
			current.OutputSnapshot = run.OutputSnapshot
		}
		if run.Usage != nil {
			current.Usage = run.Usage
		}
	})
	if !committed || ctx.Err() != nil {
		return false
	}
	if store := svc.s.catalog.currentStore(); store == nil || store.ActiveProfileID() != profileID {
		return false
	}
	if auto.ID == "" {
		svc.s.emitAutomationsChanged(nil, "run")
		return true
	}
	if updated.Status == "dispatch_failed" && updated.ErrorCode != "runCancelled" {
		svc.notifyRunOutcome(auto, updated)
	}
	reason := "run"
	if updated.Usage != nil && updated.Usage.Status == "known" {
		reason = "usage"
	}
	svc.s.emitAutomationsChanged(toChangeSelector(svc.projectItemSelector(ctx, auto)), reason)
	return true
}
