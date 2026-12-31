package orcadserver

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Run now can arrive after a retry is reserved, even during its precheck. The
// queued row must not authorize a second agent after the manual run claimed it.
func TestAutomationStartRetryManualClaimDuringPreparation(t *testing.T) {
	srv, _ := setupAutomationTestServer(t, "absent")
	svc := srv.automations
	store := srv.catalog.currentStore()
	profileID := store.ActiveProfileID()
	ctx := context.Background()
	at := time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC)
	slot := at.UnixMilli()
	a := Automation{
		ID: "daily", Name: "Review", AgentID: "claude", Surface: "chat", ProjectID: "repo-1", WorkspaceMode: "existing",
		Enabled: true, RRule: "0 9 * * *", Timezone: "UTC", DTStart: slot, NextRunAt: at.Add(24 * time.Hour).UnixMilli(),
	}
	initial := newPendingAutomationRun(&a, nil, "scheduled", slot, slot)
	if err := mutateAutomationsInStore(ctx, store, profileID, true, true, func(_ []Automation, _ []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{a}, []AutomationRun{initial}, true, true, nil
	}); err != nil {
		t.Fatal(err)
	}
	// A real pre-admission hold, rather than a text match on a launch error.
	srv.agentSessions = &agentSessionManager{updating: true}
	first := automationDispatch{auto: a, run: initial, clock: newAwakeClock(func() time.Time { return at }, 0)}
	runCtx, cancel := context.WithCancel(ctx)
	svc.executeSingleRunInLane(runCtx, cancel, &automationLane{}, make(chan struct{}, 1), profileID, &first)

	// Hold the worker at the semaphore and drive the two admission transactions
	// synchronously. No sleep or reliance on the goroutine winning the lane.
	clock := newAwakeClock(func() time.Time { return at.Add(2 * time.Minute) }, 0)
	queueCtx, stop := context.WithCancel(ctx)
	defer stop()
	sem := make(chan struct{})
	svc.TickOnce(queueCtx, clock, sem)
	svc.TickOnce(queueCtx, clock, sem)
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].Status != "pending" || runs[0].ScheduledFor != slot || runs[0].ID == initial.ID ||
		runs[1].Status != "dispatch_failed" || !runs[1].RetryableStartFailure || !runs[1].NotStarted || autos[0].NextRunAt != a.NextRunAt {
		t.Fatalf("expected one same-slot retry with the next daily occurrence intact: %+v, %+v", autos, runs)
	}
	item := automationDispatch{auto: autos[0], run: runs[0], clock: clock, retry: true}
	duplicate := item
	if !svc.claimAutomationDispatch(ctx, store, profileID, &item) || svc.claimAutomationDispatch(ctx, store, profileID, &duplicate) {
		t.Fatal("two workers must not be able to prepare the same pending attempt")
	}
	manualAt := at.Add(2 * time.Minute).UnixMilli()
	manual := newPendingAutomationRun(&a, runs, "manual", manualAt, manualAt)
	if err := svc.saveRunMutation(ctx, store, profileID, manual); err != nil {
		t.Fatal(err)
	}
	if svc.claimAutomationDispatch(ctx, store, profileID, &item) {
		t.Fatal("retry admitted after Run now was queued")
	}
	_, runs, err = loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.ID == item.run.ID && r.Status == "dispatch_failed" && r.ErrorCode == "runCancelled" && !r.RetryableStartFailure {
			return
		}
	}
	t.Fatalf("superseded retry was not retired: %+v", runs)
}

func TestAutomationStartRetryBudgetIncludesRefusals(t *testing.T) {
	const slot int64 = 1_750_000_000_000
	a := Automation{ID: "daily", Enabled: true, WorkspaceMode: "existing"}
	started := slot + 10_000
	runs := []AutomationRun{{AutomationID: a.ID, Trigger: "scheduled", ScheduledFor: slot, CreatedAt: slot, StartedAt: &started, Status: "dispatch_failed", RetryableStartFailure: true}}
	due := started
	for _, minutes := range []int64{2, 5, 15, 30} {
		due += minutes * 60_000
		if scheduledStartRetryDue(&a, runs, slot, due-1, "") || !scheduledStartRetryDue(&a, runs, slot, due, "") {
			t.Fatalf("wrong backoff after attempt %d", len(runs))
		}
		runs = append(runs, AutomationRun{AutomationID: a.ID, Trigger: "scheduled", ScheduledFor: slot, CreatedAt: due, Status: "skipped_unavailable"})
	}
	if scheduledStartRetryDue(&a, runs, slot, due+60*60_000, "") {
		t.Fatal("retry budget exceeded after five attempts")
	}
}

func TestAutomationStartRetryHonorsClaimsAndSetup(t *testing.T) {
	const slot int64 = 1_750_000_000_000
	const now = slot + 120_000
	a := Automation{ID: "daily", Enabled: true, WorkspaceMode: "existing"}
	failure := AutomationRun{AutomationID: a.ID, Trigger: "scheduled", ScheduledFor: slot, CreatedAt: slot, Status: "dispatch_failed", RetryableStartFailure: true}
	rerun := AutomationRun{
		AutomationID: a.ID, Trigger: "manual", ScheduledFor: slot, CreatedAt: now, Status: "completed",
		ExtraFields: map[string]json.RawMessage{"rerun": json.RawMessage(`{"sourceRunId":"source","originalRunId":"source"}`)},
	}
	if scheduledStartRetryDue(&a, []AutomationRun{rerun, failure}, slot, now, "") {
		t.Fatal("manual rerun claimed this occurrence")
	}
	rerun.ScheduledFor -= 24 * 60 * 60_000
	if !scheduledStartRetryDue(&a, []AutomationRun{rerun, failure}, slot, now, "") {
		t.Fatal("rerunning yesterday must not cancel today's retry")
	}
	launched := slot + 1
	failure.LaunchedAt = &launched
	if scheduledStartRetryDue(&a, []AutomationRun{failure}, slot, now, "") {
		t.Fatal("launch evidence must override a retry flag")
	}
	failure.LaunchedAt = nil
	a.UpdatedAt = slot + 1
	if scheduledStartRetryDue(&a, []AutomationRun{failure}, slot, now, "") {
		t.Fatal("the definition changed after the first attempt")
	}
	a.UpdatedAt, a.WorkspaceMode, a.SetupDecision = 0, "new_per_run", "run"
	if scheduledStartRetryDue(&a, []AutomationRun{failure}, slot, now, "") {
		t.Fatal("no proof that trusted setup was avoided")
	}
}
