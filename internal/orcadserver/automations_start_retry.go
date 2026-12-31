package orcadserver

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

const automationHostUnavailableCode = "agentHostUnavailable"

var automationStartRetryDelays = [...]time.Duration{2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

func automationGraceMinutes(a *Automation) int {
	if a.MissedRunGraceMinutes > 0 {
		return a.MissedRunGraceMinutes
	}
	return DefaultAutomationMissedRunGraceMins
}

func withinAutomationGrace(a *Automation, slot, now int64) bool {
	return now >= slot && now-slot <= int64(automationGraceMinutes(a))*automationMinuteMS+automationDueToleranceMS
}

// Check already-known outages before running user commands or creating a worktree.
// A missing manager, missing executable or an arbitrary launch error is not proof
// of a temporary outage. In particular, never probe by submitting a prompt.
func (svc *AutomationService) automationHostUnavailable(a *Automation) string {
	switch a.Surface {
	case "chat":
		if m := svc.s.agentSessions; m != nil {
			m.mu.Lock()
			refusal := m.refuseDuringUpdateLocked()
			m.mu.Unlock()
			if refusal == errUpdateInProgress {
				return refusal.Message
			}
		}
	case "", "terminal":
		if t := svc.s.terminal; t != nil && t.host != nil {
			err := t.host.StreamError()
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) {
				return "The terminal host disconnected before the agent could start."
			}
		}
	}
	return ""
}

func recurringAgent(a *Automation) bool {
	return a.Enabled && !a.isBotAutomation() && !rawJSONEventsSet(a.On) && !rawJSONSet(a.Once) && a.WatchPR == ""
}

// Only call at a known pre-admission refusal, never based on error text.
func markTransientAutomationStartFailure(run *AutomationRun, a *Automation) {
	run.NotStarted = true
	run.RetryableStartFailure = recurringAgent(a) && canRepeatAutomationStart(a, run)
}

func canRepeatAutomationStart(a *Automation, r *AutomationRun) bool {
	if r.Trigger != "scheduled" || r.DispatchedAt != nil || r.LaunchedAt != nil || r.ChatSessionID != nil || r.ChatTurnID != "" ||
		r.TerminalSessionID != nil || r.TerminalPtyID != nil || r.TerminalPaneKey != nil || r.TerminalResumed || r.OutputSnapshot != nil || r.Usage != nil ||
		r.SetupSkippedReason != "" || r.SetupSkippedContent != nil || rawJSONSet(r.ExtraFields["event"]) || isAutomationRerun(*r) ||
		rawJSONSet(r.ExtraFields["handledInTurn"]) || rawJSONSet(r.ExtraFields["resultsTo"]) {
		return false
	}
	// Never provision a second worktree. If trusted setup was enabled,
	// require explicit proof that failure preceded provisioning.
	return a.WorkspaceMode == "existing" || (r.WorkspaceID == nil && (a.SetupDecision != "run" || r.ErrorCode == automationHostUnavailableCode))
}

// The caller supplies the latest slot from the current schedule. Derive the
// entire budget from saved history, excluding only our own in-flight reservation
// when rechecking after a wait. A skip alone never starts a retry chain.
func scheduledStartRetryDue(a *Automation, runs []AutomationRun, slot, now int64, reservationID string) bool {
	if !recurringAgent(a) || !withinAutomationGrace(a, slot, now) {
		return false
	}
	attempts := 0
	transient := false
	first, last, manual := now, int64(0), int64(0)
	for i := range runs {
		r := &runs[i]
		if r.AutomationID != a.ID || (reservationID != "" && r.ID == reservationID) {
			continue
		}
		switch r.Trigger {
		case "manual":
			if !IsSkippedAutomationRunStatus(r.Status) && (!isAutomationRerun(*r) || r.ScheduledFor == slot) {
				if !IsFinalAutomationRunStatus(r.Status) {
					return false
				}
				manual = max(manual, r.CreatedAt)
			}
			continue
		case "scheduled":
			if r.ScheduledFor > slot || (r.LastOccurrenceAt != nil && *r.LastOccurrenceAt >= slot) {
				return false
			}
			if r.ScheduledFor != slot {
				continue
			}
		default:
			continue
		}
		if !canRepeatAutomationStart(a, r) || r.CreatedAt <= 0 || r.OccurrenceCount > 1 {
			return false
		}
		switch r.Status {
		case "dispatch_failed":
			if !r.RetryableStartFailure || (r.ErrorCode != "" && r.ErrorCode != automationHostUnavailableCode) {
				return false
			}
			transient = true
		case "skipped_unavailable":
			// A refusal during a retry consumes an attempt too.
		default:
			return false
		}
		attempts++
		if attempts > len(automationStartRetryDelays) {
			return false
		}
		first = min(first, r.CreatedAt)
		last = max(last, r.CreatedAt)
		if r.StartedAt != nil {
			last = max(last, *r.StartedAt)
		}
	}
	return transient && a.UpdatedAt < first && manual < first && now-last >= automationStartRetryDelays[attempts-1].Milliseconds()
}

// Claim pending -> dispatching once, then recheck a retry immediately before
// handing off the prepared workspace. Both gates are serialized with Run now,
// edits, cancellation and profile changes by the profile transaction.
func (svc *AutomationService) claimAutomationDispatch(ctx context.Context, store *profile.Store, profileID string, item *automationDispatch) bool {
	preparing := item.run.Status == "pending"
	if !preparing && (!item.retry || item.run.Status != "dispatching") {
		return false
	}
	var at time.Time
	if item.clock != nil {
		at = item.clock.Now()
	} else {
		at = time.Now()
	}
	// A wake hold is temporary. Keep the reservation until we can revalidate it
	// instead of persisting a cancellation that would suppress this entire slot.
	for item.retry && !item.clock.IsSettled(at) {
		item.clock.mu.Lock()
		delay := item.clock.settleUntil.Sub(at)
		item.clock.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
			at = item.clock.Now()
		}
	}
	now := at.UnixMilli()
	eligible := true
	if item.retry {
		slot, ok := LatestAutomationOccurrenceAtOrBefore(item.auto.RRule, item.auto.DTStart, now, item.auto.Timezone)
		svc.schedMu.Lock()
		paused := svc.paused || svc.rolledBackHalted
		svc.schedMu.Unlock()
		eligible = !paused && item.clock.IsSettled(at) && ok && slot == item.run.ScheduledFor && svc.projectItemSelector(ctx, item.auto).Kind == "self"
	}
	claimed, superseded := false, false
	err := mutateAutomationsInStore(ctx, store, profileID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		a := automationByID(autos, item.auto.ID)
		if a == nil || ctx.Err() != nil {
			return autos, runs, false, false, nil
		}
		for i := range runs {
			r := &runs[i]
			if r.ID != item.run.ID || r.AutomationID != a.ID || r.Status != item.run.Status {
				continue
			}
			if !preparing {
				*r = item.run // include the worktree even if it was superseded
			}
			stale := item.clock != nil && (!a.Enabled || a.UpdatedAt != item.auto.UpdatedAt)
			if stale || (item.retry && (!eligible || !scheduledStartRetryDue(a, runs, r.ScheduledFor, now, r.ID))) {
				msg := "The scheduled run was superseded before launch."
				r.Status, r.Error, r.ErrorCode = "dispatch_failed", &msg, "runCancelled"
				superseded = true
			} else {
				if preparing {
					r.Status, r.StartedAt = "dispatching", &now
					item.auto, item.run = *a, *r
				}
				claimed = true
			}
			return autos, runs, false, true, nil
		}
		return autos, runs, false, false, nil
	})
	if err == nil && superseded {
		svc.s.emitAutomationsChanged(nil, "run")
	}
	return err == nil && claimed && ctx.Err() == nil
}
