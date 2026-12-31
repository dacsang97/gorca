package orcadserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	automationSchedulerTickInterval = 15 * time.Second
	automationRetentionTickInterval = 60 * time.Second
	automationWakeJumpThreshold     = 60 * time.Second
	automationWakeSettleWindow      = 120 * time.Second
	automationDueToleranceMS        = int64(120 * 1000)
	maxConcurrentAutomationRuns     = 6
)

// AutomationExecutor abstracts Phase 3's hybrid agent execution boundary (`surface: "terminal"` PTY + Hooks vs `surface: "chat"` Structured Relay)
// so Phase 2's scheduler, workspace provisioner, and precheck runner stay decoupled from agent-specific startup/observation details.
type AutomationExecutor interface {
	ExecuteRun(ctx context.Context, profileID string, auto Automation, run AutomationRun, wt orcarpc.WorktreeInfo) (AutomationRun, error)
	ReconcileStartup(ctx context.Context, profileID string)
	CancelExecution(ctx context.Context, auto Automation, run AutomationRun) error
}

// AwakeClock tracks wall-clock jumps (`> 60s` across OS sleep/hibernation) and holds scheduled catch-up
// dispatches for a `120s` settle window after startup or wake so network, Tailnet, and cutover rollback windows stabilize first.
type AwakeClock struct {
	mu          sync.Mutex
	nowFn       func() time.Time
	lastWall    time.Time
	settleUntil time.Time
}

func newAwakeClock(nowFn func() time.Time, settleWindow time.Duration) *AwakeClock {
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	return &AwakeClock{
		nowFn:       nowFn,
		lastWall:    now,
		settleUntil: now.Add(settleWindow),
	}
}

func (c *AwakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	if !c.lastWall.IsZero() && now.Sub(c.lastWall) > automationWakeJumpThreshold {
		if wakeSettle := now.Add(automationWakeSettleWindow); wakeSettle.After(c.settleUntil) {
			c.settleUntil = wakeSettle
		}
	}
	c.lastWall = now
	return now
}

func (c *AwakeClock) IsSettled(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !now.Before(c.settleUntil)
}

func (c *AwakeClock) ClearSettleGate() {
	c.mu.Lock()
	c.settleUntil = time.Time{}
	c.mu.Unlock()
}

// Start launches the 24/7 background scheduler and retention ticker bound to the active profile epoch.
func (svc *AutomationService) Start(ctx context.Context) {
	svc.StartWithClock(ctx, time.Now, automationSchedulerTickInterval, automationWakeSettleWindow)
}

// StartWithClock launches the scheduler with a configurable clock and intervals (used by deterministic fake-clock tests).
func (svc *AutomationService) StartWithClock(
	parentCtx context.Context,
	nowFn func() time.Time,
	tickInterval time.Duration,
	initialSettle time.Duration,
) {
	svc.Quiesce()

	svc.schedMu.Lock()
	if svc.isProfileRolledBack() {
		svc.rolledBackHalted = true
		svc.schedMu.Unlock()
		return
	}
	svc.rolledBackHalted = false
	loopCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	svc.schedCancel = cancel
	svc.schedDone = done
	clock := newAwakeClock(nowFn, initialSettle)
	sem := make(chan struct{}, maxConcurrentAutomationRuns)
	svc.schedMu.Unlock()

	svc.wireExecutionHooks(loopCtx, sem)

	// Reconcile any stranded `dispatched`/`dispatching` runs from a prior `orcad` incarnation only when cutover is NOT pristine!
	if store := svc.s.catalog.currentStore(); store != nil && !svc.isPristinePostCutover() {
		profID := store.ActiveProfileID()
		if exec := svc.currentExecutor(); exec != nil {
			exec.ReconcileStartup(loopCtx, profID)
		}
	}

	go func() {
		defer close(done)
		schedTicker := time.NewTicker(tickInterval)
		retTicker := time.NewTicker(automationRetentionTickInterval)
		defer schedTicker.Stop()
		defer retTicker.Stop()

		// Initial pass (observes `initialSettle` before touching SQLite on pristine cutovers).
		svc.TickOnce(loopCtx, clock, sem)

		for {
			select {
			case <-loopCtx.Done():
				svc.drainAllLanes()
				return
			case <-schedTicker.C:
				svc.TickOnce(loopCtx, clock, sem)
			case <-retTicker.C:
				if !svc.isPristinePostCutover() {
					svc.runRetentionSweep(loopCtx)
				}
			}
		}
	}()
}

// Quiesce cancels all in-flight scheduler ticks, prechecks, and automation lanes and waits for the loop to exit.
// Must be called before `profile.runImport`, `RollbackSourceCutover`, or `profile.setActive`!
func (svc *AutomationService) Quiesce() {
	svc.schedMu.Lock()
	cancel := svc.schedCancel
	done := svc.schedDone
	svc.schedCancel = nil
	svc.schedDone = nil
	svc.schedMu.Unlock()

	if cancel != nil {
		cancel()
	}
	svc.drainAllLanes()
	if done != nil {
		<-done
	}
}

// HaltAfterRollback permanently stops scheduling when the candidate profile has been rolled back to stock Orca.
func (svc *AutomationService) HaltAfterRollback() {
	svc.Quiesce()
	svc.schedMu.Lock()
	svc.rolledBackHalted = true
	svc.schedMu.Unlock()
}

// OnProfileSwitched restarts the scheduler cleanly on the newly activated profile epoch and notifies UI/Mobile clients.
func (svc *AutomationService) OnProfileSwitched(ctx context.Context) {
	svc.Quiesce()
	svc.s.emitAutomationsChanged(nil, "mutation")
	svc.Start(ctx)
}

func (svc *AutomationService) drainAllLanes() {
	svc.schedMu.Lock()
	lanes := make([]*automationLane, 0, len(svc.lanes))
	for _, l := range svc.lanes {
		lanes = append(lanes, l)
	}
	svc.lanes = make(map[string]*automationLane)
	svc.schedMu.Unlock()

	for _, l := range lanes {
		l.mu.Lock()
		c := l.activeCancel
		l.pendingSched = 0
		l.mu.Unlock()
		if c != nil {
			c()
		}
	}
}

func (svc *AutomationService) isProfileRolledBack() bool {
	if svc.s == nil || svc.s.root == "" {
		return false
	}
	j, err := profile.ReadCutoverJournal(svc.s.root)
	if err != nil || j == nil {
		return false
	}
	return j.State == "rolled_back"
}

// isPristinePostCutover reports true immediately after a cutover import from stock Orca while zero
// `workspace_mutated` entries exist in `cutover-journal.json`. While pristine and inside the settle window,
// passive bookkeeping MUST NOT mutate SQLite so instant `RollbackSourceCutover` stays 100% byte-exact!
func (svc *AutomationService) isPristinePostCutover() bool {
	if svc.s == nil || svc.s.root == "" {
		return false
	}
	j, err := profile.ReadCutoverJournal(svc.s.root)
	return err == nil && j != nil && j.State == "committed" && !slices.Contains(j.MutationKinds, "workspace_mutated")
}

// AutomaticWorkStatus reports live scheduler state for `runtime.automaticWork.status` / `resume`.
func (svc *AutomationService) AutomaticWorkStatus(resume bool) map[string]any {
	svc.schedMu.Lock()
	if resume && !svc.rolledBackHalted {
		svc.paused = false
	}
	paused := svc.paused || svc.rolledBackHalted
	active := svc.activeRunsCount
	svc.schedMu.Unlock()
	return map[string]any{
		"ok":         true,
		"paused":     paused,
		"activeRuns": active,
	}
}

// HasActiveTransition reports whether any automation run is actively running precheck, provisioning a workspace,
// or awaiting turn dispatch/completion (`runtime_update.go` `holdAgentWork`).
func (svc *AutomationService) HasActiveTransition() bool {
	if svc == nil {
		return false
	}
	svc.schedMu.Lock()
	defer svc.schedMu.Unlock()
	return svc.activeRunsCount > 0 || svc.activeTransitions > 0
}

// HasActiveRunInWorkspace reports whether any automation run is actively `dispatching` or `dispatched` in `worktreeID`.
func (svc *AutomationService) HasActiveRunInWorkspace(ctx context.Context, worktreeID string) bool {
	if svc == nil || worktreeID == "" {
		return false
	}
	store := svc.s.catalog.currentStore()
	if store == nil {
		return false
	}
	_, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return false
	}
	for _, r := range runs {
		if r.WorkspaceID != nil && *r.WorkspaceID == worktreeID && (r.Status == "pending" || r.Status == "dispatching" || r.Status == "dispatched") {
			return true
		}
	}
	return false
}

func (svc *AutomationService) currentExecutor() AutomationExecutor {
	return &defaultAutomationExecutor{svc: svc}
}

func (svc *AutomationService) wireExecutionHooks(loopCtx context.Context, sem chan struct{}) {
	svc.mu.Lock()
	svc.onRunNowFn = func(_ context.Context, profileID string, auto Automation, run AutomationRun) error {
		svc.enqueueLaneExecution(loopCtx, sem, profileID, auto, run)
		return nil
	}
	svc.onCancelFn = func(ctx context.Context, profileID string, auto Automation, run AutomationRun) (*AutomationRun, *orcarpc.RPCError) {
		return svc.cancelActiveOrStoredRun(ctx, profileID, auto, run)
	}
	svc.mu.Unlock()
}

func (svc *AutomationService) getOrCreateLane(automationID string) *automationLane {
	svc.schedMu.Lock()
	defer svc.schedMu.Unlock()
	if svc.lanes == nil {
		svc.lanes = make(map[string]*automationLane)
	}
	l := svc.lanes[automationID]
	if l == nil {
		l = &automationLane{}
		svc.lanes[automationID] = l
	}
	return l
}

type automationDispatch struct {
	auto  Automation
	run   AutomationRun
	clock *AwakeClock
	retry bool
}

// TickOnce evaluates all enabled automations on the active profile against `clock.Now()`,
// folding missed runs outside grace, deduplicating scheduled occurrences, advancing `nextRunAt`,
// and dispatching due runs on each automation's serialized lane.
func (svc *AutomationService) TickOnce(ctx context.Context, clock *AwakeClock, sem chan struct{}) {
	if ctx.Err() != nil {
		return
	}
	if svc.isProfileRolledBack() {
		svc.HaltAfterRollback()
		return
	}
	svc.schedMu.Lock()
	paused := svc.paused || svc.rolledBackHalted
	svc.schedMu.Unlock()
	if paused {
		return
	}

	store := svc.s.catalog.currentStore()
	if store == nil {
		return
	}
	now := clock.Now()
	// Hold ALL background SQLite writes while inside the post-wake / post-cutover settle gate!
	if !clock.IsSettled(now) {
		return
	}

	originProfileID := store.ActiveProfileID()
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil || store.ActiveProfileID() != originProfileID {
		return
	}

	nowMS := now.UnixMilli()
	pristineCutover := svc.isPristinePostCutover()

	var toDispatch []automationDispatch

	for _, auto := range autos {
		if !auto.Enabled {
			continue
		}
		sel := svc.projectItemSelector(ctx, auto)
		if sel.Kind != "self" {
			continue
		}
		if auto.onceWait() != nil {
			// A wait runs once, at its deadline or expiry, and goes once that run has finished.
			if !auto.isBotAutomation() || pristineCutover {
				continue
			}
			if r := svc.tickBotWait(ctx, store, originProfileID, auto, runs, nowMS); r != nil {
				svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
				toDispatch = append(toDispatch, automationDispatch{auto: auto, run: *r})
			}
			continue
		}
		if auto.DTStart > nowMS || !IsRunnableAutomationSchedule(auto.RRule, auto.DTStart) {
			continue
		}

		latestOcc, hasOcc := LatestAutomationOccurrenceAtOrBefore(auto.RRule, auto.DTStart, nowMS, auto.Timezone)
		if !hasOcc {
			continue
		}

		// Only scheduled history, including folded skips, can satisfy a scheduled slot.
		retry := hasRecordedOccurrence(runs, auto.ID, latestOcc)
		// A future cursor also fences slots removed by history retention or a
		// schedule edit. Only a retained failed attempt can reopen such a slot.
		if !retry && auto.NextRunAt > nowMS {
			continue
		}
		if retry && !scheduledStartRetryDue(&auto, runs, latestOcc, nowMS, "") {
			// Advance stale `nextRunAt` only if we are NOT on a pristine post-cutover DB without a live run to launch.
			if auto.NextRunAt <= latestOcc && !pristineCutover {
				if nextAt, nErr := NextAutomationOccurrenceAfter(auto.RRule, auto.DTStart, nowMS, auto.Timezone); nErr == nil {
					_ = svc.advanceStoredNextRunAt(ctx, store, originProfileID, &auto, nextAt)
				}
			}
			continue
		}

		nextAt := auto.NextRunAt
		if !retry || nextAt <= latestOcc {
			nextAt, err = NextAutomationOccurrenceAfter(auto.RRule, auto.DTStart, nowMS, auto.Timezone)
			if err != nil {
				continue
			}
		}

		if !withinAutomationGrace(&auto, latestOcc, nowMS) {
			// Missed outside grace window: if pristine post-cutover with zero user mutations, hold passive `skipped_missed`
			// folding without tainting `cutover-journal.json` so instant rollback remains available!
			if pristineCutover {
				continue
			}
			missedMsg := fmt.Sprintf("Skipped missed scheduled run outside %dm grace window.", automationGraceMinutes(&auto))
			skipRun := AutomationRun{
				ID:                newAutomationUUID(),
				AutomationID:      auto.ID,
				RunContext:        auto.RunContext,
				SourceContext:     auto.SourceContext,
				ScheduledFor:      latestOcc,
				ScheduledTimezone: auto.Timezone,
				Status:            "skipped_missed",
				Trigger:           "scheduled",
				WorkspaceID:       auto.WorkspaceID,
				SessionKind:       automationSessionKind(&auto),
				Error:             &missedMsg,
				CreatedAt:         nowMS,
			}
			_ = mutateAutomationsInStore(ctx, store, originProfileID, false, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
				current := automationByID(curAutos, auto.ID)
				if !sameScheduledTrigger(current, &auto) || current.NextRunAt > nowMS || hasRecordedOccurrence(curRuns, auto.ID, latestOcc) {
					return curAutos, curRuns, false, false, nil
				}
				current.NextRunAt = nextAt
				current.LastRunAt = &nowMS
				curRuns, _, _ = FoldOrAppendSkippedRun(curRuns, skipRun)
				return curAutos, curRuns, true, true, nil
			})
			svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
			continue
		}

		// Genuinely due live run within grace! Check lane bound (max 1 pending scheduled run per automation).
		lane := svc.getOrCreateLane(auto.ID)
		lane.mu.Lock()
		if lane.pendingSched != 0 || (retry && lane.activeRunID != "") {
			lane.mu.Unlock()
			continue
		}
		lane.pendingSched = latestOcc
		lane.mu.Unlock()

		var createdRun *AutomationRun
		err := mutateAutomationsInStore(ctx, store, originProfileID, false, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
			current := automationByID(curAutos, auto.ID)
			if !sameScheduledTrigger(current, &auto) {
				return curAutos, curRuns, false, false, nil
			}
			// The tick's snapshot is advisory. Claim this slot against current
			// history in the same profile transaction that inserts the attempt.
			if retry {
				if !scheduledStartRetryDue(current, curRuns, latestOcc, nowMS, "") {
					return curAutos, curRuns, false, false, nil
				}
			} else if current.NextRunAt > nowMS || hasRecordedOccurrence(curRuns, auto.ID, latestOcc) {
				return curAutos, curRuns, false, false, nil
			}
			for i := range curRuns {
				r := &curRuns[i]
				if r.AutomationID == auto.ID && r.Trigger == "scheduled" && r.Status == "pending" {
					return curAutos, curRuns, false, false, nil
				}
			}
			r := newPendingAutomationRun(current, curRuns, "scheduled", latestOcc, nowMS)
			if !retry || current.NextRunAt <= latestOcc {
				current.NextRunAt = nextAt
			}
			current.LastRunAt = &nowMS
			curRuns = append([]AutomationRun{r}, curRuns...)
			createdRun = &r
			return curAutos, curRuns, true, true, nil
		})
		if err != nil || createdRun == nil {
			lane.mu.Lock()
			if lane.pendingSched == latestOcc {
				lane.pendingSched = 0
			}
			lane.mu.Unlock()
			continue
		}
		svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
		toDispatch = append(toDispatch, automationDispatch{auto: auto, run: *createdRun, clock: clock, retry: retry})
	}

	for _, item := range toDispatch {
		svc.enqueueDispatch(ctx, sem, originProfileID, item)
	}
}

// An edit can land in the same millisecond as a tick. In particular, the
// midnight rule can stay identical while its anchor switches to events only.
func sameScheduledTrigger(current, snapshot *Automation) bool {
	return current != nil && current.Enabled && current.UpdatedAt == snapshot.UpdatedAt &&
		current.DTStart == snapshot.DTStart && current.RRule == snapshot.RRule && current.Timezone == snapshot.Timezone
}

func automationSessionKind(auto *Automation) string {
	if auto.isBotAutomation() {
		return "chat"
	}
	return firstNonempty(auto.Surface, "terminal")
}

func newPendingAutomationRun(auto *Automation, runs []AutomationRun, trigger string, scheduledFor, nowMS int64) AutomationRun {
	runNum := nextAutomationRunNumber(runs, auto.ID)
	return AutomationRun{
		ID:                newAutomationUUID(),
		AutomationID:      auto.ID,
		RunContext:        auto.RunContext,
		SourceContext:     auto.SourceContext,
		Title:             fmt.Sprintf("%s #%d", auto.Name, runNum),
		ScheduledFor:      scheduledFor,
		ScheduledTimezone: auto.Timezone,
		Status:            "pending",
		Trigger:           trigger,
		WorkspaceID:       auto.WorkspaceID,
		SessionKind:       automationSessionKind(auto),
		CreatedAt:         nowMS,
		RunNumber:         runNum,
	}
}

func hasRecordedOccurrence(runs []AutomationRun, automationID string, scheduledFor int64) bool {
	for _, r := range runs {
		if r.AutomationID != automationID || r.Trigger != "scheduled" {
			continue
		}
		if r.ScheduledFor == scheduledFor {
			return true
		}
		if r.LastOccurrenceAt != nil && *r.LastOccurrenceAt >= scheduledFor && r.ScheduledFor <= scheduledFor {
			return true
		}
	}
	return false
}

func (svc *AutomationService) advanceStoredNextRunAt(
	ctx context.Context,
	store *profile.Store,
	profileID string,
	snapshot *Automation,
	nextRunAt int64,
) error {
	return mutateAutomationsInStore(ctx, store, profileID, false, false, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		current := automationByID(autos, snapshot.ID)
		if !sameScheduledTrigger(current, snapshot) || current.NextRunAt != snapshot.NextRunAt {
			return autos, runs, false, false, nil
		}
		current.NextRunAt = nextRunAt
		return autos, runs, true, false, nil
	})
}

func (svc *AutomationService) enqueueLaneExecution(
	parentCtx context.Context,
	sem chan struct{},
	profileID string,
	auto Automation,
	run AutomationRun,
) {
	svc.enqueueDispatch(parentCtx, sem, profileID, automationDispatch{auto: auto, run: run})
}

func (svc *AutomationService) enqueueDispatch(parentCtx context.Context, sem chan struct{}, profileID string, item automationDispatch) {
	if sem == nil {
		sem = make(chan struct{}, maxConcurrentAutomationRuns)
	}
	go func() {
		lane := svc.getOrCreateLane(item.auto.ID)
		// Serialize per-automation execution!
		for {
			lane.mu.Lock()
			if lane.activeRunID == "" {
				runCtx, runCancel := context.WithCancel(parentCtx)
				lane.activeRunID = item.run.ID
				lane.activeCancel = runCancel
				if item.run.Trigger == "scheduled" && lane.pendingSched == item.run.ScheduledFor {
					lane.pendingSched = 0
				}
				lane.mu.Unlock()
				svc.executeSingleRunInLane(runCtx, runCancel, lane, sem, profileID, &item)
				return
			}
			lane.mu.Unlock()
			select {
			case <-parentCtx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
}

func (svc *AutomationService) executeSingleRunInLane(
	runCtx context.Context,
	runCancel context.CancelFunc,
	lane *automationLane,
	sem chan struct{},
	profileID string,
	item *automationDispatch,
) {
	defer func() {
		runCancel()
		lane.mu.Lock()
		if lane.activeRunID == item.run.ID {
			lane.activeRunID = ""
			lane.activeCancel = nil
		}
		lane.mu.Unlock()
	}()

	// Acquire global concurrency semaphore (`maxConcurrentAutomationRuns = 6`)
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-runCtx.Done():
		return
	}

	store := svc.s.catalog.currentStore()
	if store == nil || store.ActiveProfileID() != profileID {
		return
	}

	svc.schedMu.Lock()
	svc.activeRunsCount++
	svc.activeTransitions++
	svc.schedMu.Unlock()
	transitionCleared := false
	clearTransition := func() {
		if !transitionCleared {
			transitionCleared = true
			svc.schedMu.Lock()
			svc.activeTransitions--
			svc.schedMu.Unlock()
		}
	}
	defer func() {
		clearTransition()
		svc.schedMu.Lock()
		svc.activeRunsCount--
		svc.schedMu.Unlock()
	}()

	// Only a retained pending row can take the lane, once.
	if !svc.claimAutomationDispatch(runCtx, store, profileID, item) {
		return
	}
	auto, run := item.auto, item.run
	auto.Prompt = automationRerunPrompt(auto.Prompt, run)
	sel := svc.projectItemSelector(runCtx, auto)
	svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")

	if run.Trigger == "scheduled" && recurringAgent(&auto) {
		if reason := svc.automationHostUnavailable(&auto); reason != "" {
			run.Status, run.Error, run.ErrorCode = "dispatch_failed", &reason, automationHostUnavailableCode
			markTransientAutomationStartFailure(&run, &auto)
			if svc.saveRunMutation(runCtx, store, profileID, run) == nil {
				svc.notifyRunOutcome(auto, run)
				svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
			}
			return
		}
	}

	// Step 1: Scheduled Precheck (runs BEFORE creating any `new_per_run` worktree; bypassed on manual `runNow`)
	if run.Trigger == "scheduled" && auto.Precheck != nil && auto.Precheck.Command != "" {
		precheckCWD, availErr := svc.resolvePrecheckDirectory(runCtx, auto)
		if availErr != nil {
			errMsg := availErr.Error()
			run.Status = "skipped_unavailable"
			run.Error = &errMsg
			_ = svc.foldOrSaveCompletedSkip(runCtx, store, profileID, run)
			svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
			return
		}
		pcRes := RunAutomationPrecheck(runCtx, svc.s, *auto.Precheck, precheckCWD)
		if runCtx.Err() != nil {
			return
		}
		run.PrecheckResult = &pcRes
		passed := !pcRes.TimedOut && pcRes.Error == nil && pcRes.ExitCode != nil && *pcRes.ExitCode == 0
		if !passed {
			reason := "Precheck command exited non-zero"
			if pcRes.TimedOut {
				reason = "Precheck command timed out"
			} else if pcRes.Error != nil && *pcRes.Error != "" {
				reason = *pcRes.Error
			} else if pcRes.ExitCode != nil {
				reason = fmt.Sprintf("Precheck command exited with code %d", *pcRes.ExitCode)
			}
			run.Status = "skipped_precheck"
			run.Error = &reason
			_ = svc.foldOrSaveCompletedSkip(runCtx, store, profileID, run)
			svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
			return
		}
		_ = svc.saveRunMutation(runCtx, store, profileID, run)
	}

	if runCtx.Err() != nil {
		return
	}

	// A bot's run is a turn in one of its chats: no workspace to provision.
	if auto.isBotAutomation() {
		svc.executeBotRun(runCtx, store, profileID, auto, run, clearTransition)
		return
	}

	// Step 2: Provision `existing` or `new_per_run` workspace (+ fail-closed `orca.yaml` `setupTrustHash` check)
	prov, failStatus, provErr := svc.ProvisionAutomationWorkspace(runCtx, profileID, auto, run)
	if runCtx.Err() != nil {
		return
	}
	if provErr != nil {
		errMsg := provErr.Error()
		if failStatus == "" {
			failStatus = "dispatch_failed"
		}
		run.Status = failStatus
		run.Error = &errMsg
		if IsSkippedAutomationRunStatus(failStatus) {
			_ = svc.foldOrSaveCompletedSkip(runCtx, store, profileID, run)
		} else {
			_ = svc.saveRunMutation(runCtx, store, profileID, run)
			svc.notifyRunOutcome(auto, run)
		}
		svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
		return
	}

	wtID := prov.Worktree.ID
	wtName := prov.Worktree.Label()
	run.WorkspaceID = &wtID
	run.WorkspaceDisplayName = &wtName
	run.SetupSkippedReason = prov.SetupSkippedReason
	run.SetupSkippedContent = prov.SetupSkippedContent
	if prov.SetupError != "" {
		errMsg := prov.SetupError
		run.Status = "dispatch_failed"
		run.Error = &errMsg
		_ = svc.saveRunMutation(runCtx, store, profileID, run)
		svc.notifyRunOutcome(auto, run)
		svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
		return
	}
	if item.retry {
		// A Run now, edit or newer slot may have arrived during preparation.
		item.run = run
		if !svc.claimAutomationDispatch(runCtx, store, profileID, item) {
			return
		}
	} else if svc.saveRunMutation(runCtx, store, profileID, run) != nil {
		return
	}
	svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")

	// Transition from precheck/provisioning into agent execution
	clearTransition()

	// Step 3: Execute via Phase 3 Hybrid Agent Executor (with Phase 4 per-run watchdog timeout!)
	timeoutDur := time.Duration(auto.EffectiveRunTimeoutMinutes()) * time.Minute
	execCtx, execCancel := context.WithTimeout(runCtx, timeoutDur)
	defer execCancel()

	finalRun, execErr := svc.currentExecutor().ExecuteRun(execCtx, profileID, auto, run, prov.Worktree)
	if runCtx.Err() != nil {
		return
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		_ = svc.currentExecutor().CancelExecution(context.Background(), auto, finalRun)
		timeoutMsg := fmt.Sprintf("Automation run timed out after %dm.", auto.EffectiveRunTimeoutMinutes())
		finalRun.Status = "dispatch_failed"
		finalRun.Error = &timeoutMsg
		finalRun.ErrorCode = "runTimedOut"
		finalRun.NotStarted, finalRun.RetryableStartFailure = false, false
	} else if execErr != nil && !IsFinalAutomationRunStatus(finalRun.Status) {
		errMsg := execErr.Error()
		finalRun.Status = "dispatch_failed"
		finalRun.Error = &errMsg
	}

	if svc.saveRunMutation(runCtx, store, profileID, finalRun) != nil {
		return
	}
	if finalRun.Status == "dispatch_failed" && finalRun.ErrorCode != "runCancelled" {
		svc.notifyRunOutcome(auto, finalRun)
	}
	usageReason := "run"
	if finalRun.Usage != nil && finalRun.Usage.Status == "known" {
		usageReason = "usage"
	}
	svc.s.emitAutomationsChanged(toChangeSelector(sel), usageReason)
}

func (svc *AutomationService) resolvePrecheckDirectory(ctx context.Context, auto Automation) (string, error) {
	if t := auto.botTarget(); t != nil {
		return svc.s.botAutomationHome(ctx, t.BotID)
	}
	if auto.WorkspaceMode == "existing" && auto.WorkspaceID != nil && *auto.WorkspaceID != "" {
		wt, rpcErr := svc.s.catalog.resolveWorktree(ctx, *auto.WorkspaceID)
		if rpcErr != nil {
			return "", errors.New(rpcErr.Message)
		}
		if st, err := os.Stat(wt.Path); err != nil || !st.IsDir() {
			return "", fmt.Errorf("Workspace directory %q does not exist.", wt.Path)
		}
		return wt.Path, nil
	}
	repoID := auto.RunRepoID()
	repo, ok := svc.s.catalog.findLocalRepo("id:" + repoID)
	if !ok || !isLocalRepo(repo) {
		return "", errors.New("Target repository is unavailable on this host.")
	}
	if st, err := os.Stat(repo.Path); err != nil || !st.IsDir() {
		return "", fmt.Errorf("Repository directory %q does not exist.", repo.Path)
	}
	return repo.Path, nil
}

func (svc *AutomationService) saveRunMutation(ctx context.Context, store *profile.Store, profileID string, updated AutomationRun) error {
	return mutateAutomationsInStore(ctx, store, profileID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range runs {
			if runs[i].ID == updated.ID {
				// Late results may update metadata, but cannot change a final outcome.
				if (IsFinalAutomationRunStatus(runs[i].Status) && updated.Status != runs[i].Status) ||
					(runs[i].ErrorCode == "runCancelled" && updated.ErrorCode != "runCancelled") {
					return autos, runs, false, false, nil
				}
				runs[i] = updated
				return autos, runs, false, true, nil
			}
		}
		runs = append([]AutomationRun{updated}, runs...)
		return autos, runs, false, true, nil
	})
}

// foldOrSaveCompletedSkip replaces the provisional `dispatching` run row with a folded skip on the immediately preceding run
// (if identical) or updates the current row to the final skipped status.
func (svc *AutomationService) foldOrSaveCompletedSkip(ctx context.Context, store *profile.Store, profileID string, skipped AutomationRun) error {
	return mutateAutomationsInStore(ctx, store, profileID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		index := slices.IndexFunc(runs, func(r AutomationRun) bool { return r.ID == skipped.ID })
		if index < 0 || IsFinalAutomationRunStatus(runs[index].Status) {
			return autos, runs, false, false, nil
		}
		// Repeated refusals of one retrying slot must consume distinct
		// attempts. Folding those would reset the cap and the last attempt time.
		for i := range runs {
			r := &runs[i]
			if i != index && r.AutomationID == skipped.AutomationID && r.Trigger == "scheduled" && r.ScheduledFor == skipped.ScheduledFor {
				runs[index] = skipped
				return autos, runs, false, true, nil
			}
		}
		without := slices.Delete(runs, index, index+1)
		foldedRuns, _, _ := FoldOrAppendSkippedRun(without, skipped)
		return autos, foldedRuns, false, true, nil
	})
}
