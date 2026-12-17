package orcadserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestAutomationRecoveryReattachesDispatchingPaneAfterCensusFailure(t *testing.T) {
	s, _ := setupAutomationTestServer(t, "document")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	workspaceID, paneKey := "workspace-1", "tab-1:leaf-1"
	legacySessionID := "tab-1"
	auto := Automation{ID: "auto-recover-pane", AgentID: "omp"}
	run := AutomationRun{
		ID: "run-recover-pane", AutomationID: auto.ID, Status: "dispatching",
		SessionKind: "terminal", CreatedAt: time.Now().UnixMilli(),
		WorkspaceID: &workspaceID, TerminalSessionID: &legacySessionID, TerminalPaneKey: &paneKey,
	}
	profileID := seedAutomationRecoveryRun(t, s, ctx, auto, run)
	const handle = "term_owned"
	const otherHandle = "term_other"
	calls := 0
	s.terminal = &terminals{
		dir: t.TempDir(),
		diskCache: map[string]orcarpc.TerminalInfo{
			handle:      {Handle: handle, WorktreeID: workspaceID, PaneKey: paneKey},
			otherHandle: {Handle: otherHandle, WorktreeID: "other-workspace", PaneKey: paneKey},
		},
		listSessionsOverride: func(context.Context) ([]ptyhost.Session, error) {
			calls++
			switch calls {
			case 1:
				return nil, errors.New("session census unavailable")
			case 2:
				return []ptyhost.Session{{SessionID: otherHandle, IsAlive: true}, {SessionID: handle, IsAlive: true}}, nil
			default:
				s.automations.RecordPTYExitCode(handle, 0)
				return nil, nil
			}
		},
	}

	s.automations.reconcileStrandedRuns(ctx, profileID)
	result := waitForAutomationRecovery(t, s, ctx, run.ID)
	if result.Status != "completed" || automationRecoveryString(result.TerminalPtyID) != handle {
		t.Fatalf("expected the original workspace's retained PTY to complete the run, got %+v", result)
	}
	if automationRecoveryString(result.TerminalSessionID) != legacySessionID || automationRecoveryString(result.WorkspaceID) != workspaceID {
		t.Fatalf("recovery replaced the retained session or workspace metadata: %+v", result)
	}
}

func TestAutomationRecoveryLeavesRunRetainedWhenQuiesced(t *testing.T) {
	s, _ := setupAutomationTestServer(t, "document")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	handle := "term_quiesced"
	auto := Automation{ID: "auto-recover-quiesce", AgentID: "omp"}
	run := AutomationRun{
		ID: "run-recover-quiesce", AutomationID: auto.ID, Status: "dispatched",
		SessionKind: "terminal", CreatedAt: time.Now().UnixMilli(), TerminalPtyID: &handle,
	}
	profileID := seedAutomationRecoveryRun(t, s, ctx, auto, run)
	censusStarted := make(chan struct{})
	s.terminal = &terminals{dir: t.TempDir(), listSessionsOverride: func(ctx context.Context) ([]ptyhost.Session, error) {
		close(censusStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	watchCtx, stopWatching := context.WithCancel(ctx)
	defer stopWatching()
	s.automations.reconcileStrandedRuns(watchCtx, profileID)
	select {
	case <-censusStarted:
	case <-ctx.Done():
		t.Fatal("recovery did not attempt a terminal census")
	}
	stopWatching()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for s.automations.HasActiveTransition() {
		select {
		case <-ctx.Done():
			t.Fatal("quiescing did not release the recovery lane")
		case <-ticker.C:
		}
	}
	if retained := loadAutomationRecoveryRun(t, s, ctx, run.ID); retained.Status != "dispatched" {
		t.Fatalf("quiescing must not finalize a detached run, got %+v", retained)
	}

	s.terminal.listSessionsOverride = func(context.Context) ([]ptyhost.Session, error) { return nil, nil }
	s.automations.RecordPTYExitCode(handle, 0)
	s.automations.reconcileStrandedRuns(ctx, profileID)
	if result := waitForAutomationRecovery(t, s, ctx, run.ID); result.Status != "completed" {
		t.Fatalf("a subsequent recovery must finish from a proven exit even without a live PTY row, got %+v", result)
	}
}

func seedAutomationRecoveryRun(t *testing.T, s *runtimeServer, ctx context.Context, auto Automation, run AutomationRun) string {
	t.Helper()
	store := s.catalog.currentStore()
	profileID := store.ActiveProfileID()
	err := mutateAutomationsInStore(ctx, store, profileID, true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return append(autos, auto), append(runs, run), true, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return profileID
}

func loadAutomationRecoveryRun(t *testing.T, s *runtimeServer, ctx context.Context, id string) AutomationRun {
	t.Helper()
	_, runs, err := loadAutomationSnapshotFromStore(ctx, s.catalog.currentStore())
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.ID == id {
			return run
		}
	}
	t.Fatalf("retained run %s was removed", id)
	return AutomationRun{}
}

func waitForAutomationRecovery(t *testing.T, s *runtimeServer, ctx context.Context, id string) AutomationRun {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if run := loadAutomationRecoveryRun(t, s, ctx, id); IsFinalAutomationRunStatus(run.Status) {
			return run
		}
		select {
		case <-ctx.Done():
			t.Fatalf("retained run %s did not settle", id)
		case <-ticker.C:
		}
	}
}
