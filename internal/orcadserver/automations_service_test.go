package orcadserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestAutomationServiceKeepsScheduledAndManualRunsSeparate(t *testing.T) {
	srv, _ := setupAutomationTestServer(t, "absent")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	now := time.Date(2026, time.November, 30, 9, 30, 0, 0, time.UTC)
	slot := now.UnixMilli()
	auto := Automation{
		ID:        "auto-1",
		Name:      "Every half hour",
		ProjectID: "repo-1",
		RRule:     "*/30 * * * *",
		DTStart:   slot,
		Timezone:  "UTC",
		Enabled:   true,
		NextRunAt: slot,
	}
	manual := AutomationRun{
		ID:           "manual-1",
		AutomationID: auto.ID,
		ScheduledFor: slot,
		CreatedAt:    slot,
		Trigger:      "manual",
		Status:       "completed",
	}
	store := srv.catalog.currentStore()
	profileID := store.ActiveProfileID()
	if err := mutateAutomationsInStore(ctx, store, profileID, true, true, func(_ []Automation, _ []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{auto}, []AutomationRun{manual}, true, true, nil
	}); err != nil {
		t.Fatal(err)
	}

	clock := newAwakeClock(func() time.Time { return now }, 0)
	// Keep execution blocked so the test controls when the scheduled row leaves "pending".
	sem := make(chan struct{}, 1)
	sem <- struct{}{}
	srv.automations.TickOnce(ctx, clock, sem)
	_, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected separate manual and scheduled history at %d, got %+v", slot, runs)
	}
	var scheduled AutomationRun
	for _, run := range runs {
		if run.Trigger == "scheduled" {
			scheduled = run
		}
	}
	if scheduled.ID == "" || scheduled.ID == manual.ID || scheduled.ScheduledFor != slot {
		t.Fatalf("expected a distinct scheduled run at %d, got %+v", slot, scheduled)
	}

	// A completed run must dedupe too, not just get rejected by the pending-run guard.
	scheduled.Status = "completed"
	if err := srv.automations.saveRunMutation(ctx, store, profileID, scheduled); err != nil {
		t.Fatal(err)
	}
	srv.automations.TickOnce(ctx, clock, sem)
	_, runs, err = loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || !slices.ContainsFunc(runs, func(run AutomationRun) bool { return run.ID == scheduled.ID }) ||
		!slices.ContainsFunc(runs, func(run AutomationRun) bool {
			return run.ID == manual.ID && run.Trigger == "manual" && run.ScheduledFor == slot
		}) {
		t.Fatalf("second tick must preserve both run rows without duplication, got %+v", runs)
	}
}

func TestAutomationServicePreservesFinalRunOutcome(t *testing.T) {
	srv, _ := setupAutomationTestServer(t, "absent")
	ctx := context.Background()
	store := srv.catalog.currentStore()
	profileID := store.ActiveProfileID()

	for _, status := range []string{"completed", "dispatch_failed", "skipped_precheck"} {
		t.Run(status, func(t *testing.T) {
			run := AutomationRun{ID: status, AutomationID: "auto-1", Status: "running"}
			save := func(run AutomationRun) {
				t.Helper()
				if err := srv.automations.saveRunMutation(ctx, store, profileID, run); err != nil {
					t.Fatal(err)
				}
			}
			assertSaved := func(want AutomationRun) {
				t.Helper()
				_, runs, err := loadAutomationSnapshotFromStore(ctx, store)
				if err != nil {
					t.Fatal(err)
				}
				for _, got := range runs {
					if got.ID == want.ID {
						if got.Status != want.Status || got.ErrorCode != want.ErrorCode {
							t.Fatalf("saved outcome = (%q, %q), want (%q, %q)", got.Status, got.ErrorCode, want.Status, want.ErrorCode)
						}
						return
					}
				}
				t.Fatalf("run %q not found", want.ID)
			}
			save(run)
			run.Status = status
			save(run)
			run.ErrorCode = "metadata"
			save(run)
			assertSaved(run)

			for _, lateStatus := range []string{"running", "completed", "dispatch_failed", "skipped_precheck"} {
				if lateStatus != status {
					late := run
					late.Status, late.ErrorCode = lateStatus, ""
					save(late)
					assertSaved(run)
				}
			}
		})
	}
}

func TestAutomationServiceDedupesFoldedScheduledSkips(t *testing.T) {
	const first int64 = 1000
	last := int64(3000)
	run := AutomationRun{
		AutomationID:     "auto-1",
		ScheduledFor:     first,
		LastOccurrenceAt: &last,
		OccurrenceCount:  3,
		Trigger:          "scheduled",
		Status:           "skipped_missed",
	}
	for _, slot := range []int64{first, 2000, last} {
		if !hasRecordedOccurrence([]AutomationRun{run}, run.AutomationID, slot) {
			t.Errorf("folded scheduled skip did not cover slot %d", slot)
		}
	}
	if hasRecordedOccurrence([]AutomationRun{run}, run.AutomationID, last+1) {
		t.Fatal("folded scheduled skip covered a slot outside its range")
	}
}

func TestAutomationServiceCutoverZeroTaintRollbackAndPostRollbackHalt(t *testing.T) {
	srcRoot := t.TempDir()
	candRoot := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "cutover-repo")
	initTestGitRepo(t, repoDir)
	if real, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = real
	}

	// Build an Orca v3 source profile containing an ALREADY-ENABLED due automation + host identity so `ConfirmCutover: true` writes `cutover-journal.json`.
	tmpIdRoot := t.TempDir()
	srcIdent, err := paired.LoadOrCreateHostIdentity(tmpIdRoot)
	if err != nil {
		t.Fatal(err)
	}
	createMinimalOrcaSource(t, srcRoot, srcIdent, strings.Repeat("a", 64), "")

	// Inject enabled overdue automation + valid repo into source SQLite DB before cutover import.
	srcDBPath := filepath.Join(srcRoot, "profiles", "local-default", "profile-state.db")
	db, err := sql.Open("sqlite", srcDBPath)
	if err != nil {
		t.Fatal(err)
	}
	reposRaw, _ := json.Marshal([]map[string]any{
		{"id": "repo-1", "path": repoDir, "displayName": "Cutover Repo", "badgeColor": "blue", "addedAt": 1, "kind": "git"},
	})
	autoRaw, _ := json.Marshal([]map[string]any{
		{
			"id":                    "auto-cutover-1",
			"name":                  "Cutover Schedule",
			"prompt":                "Check status",
			"precheck":              nil,
			"agentId":               "claude",
			"projectId":             "repo-1",
			"executionTargetType":   "local",
			"executionTargetId":     "local",
			"schedulerOwner":        "remote_host_service",
			"workspaceMode":         "existing",
			"workspaceId":           "repo-1::" + repoDir,
			"baseBranch":            nil,
			"reuseSession":          false,
			"timezone":              "UTC",
			"rrule":                 "*/5 * * * *",
			"dtstart":               1700000000000,
			"enabled":               true,
			"nextRunAt":             1700000300000,
			"missedRunPolicy":       "run_once_within_grace",
			"missedRunGraceMinutes": 720,
			"createdAt":             1700000000000,
			"updatedAt":             1700000000000,
		},
	})
	for dom, payload := range map[string][]byte{"repos": reposRaw, "automations": autoRaw} {
		sum := sha256.Sum256(payload)
		if _, err := db.Exec(`INSERT OR REPLACE INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,3,1700000000000,?)`,
			dom, string(payload), hex.EncodeToString(sum[:])); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	_ = db.Close()
	srcHashBefore := sha256FileHex(t, srcDBPath)

	// Run cutover import (`ConfirmCutover: true`)
	if _, err := profile.ImportFromOrcaSource(context.Background(), profile.ImportOptions{
		SourceRoot:            srcRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatalf("ImportFromOrcaSource(ConfirmCutover): %v", err)
	}

	cat, err := openCandidateCatalog(context.Background(), candRoot, "", RunOptions{})
	if err != nil {
		t.Fatalf("openCandidateCatalog: %v", err)
	}
	srv := &runtimeServer{id: "rt-cutover", root: candRoot, catalog: cat}
	srv.catalog.server = srv
	srv.automations = newAutomationService(srv)

	var fired atomic.Int32
	srv.automations.execOverrideFn = func(_ context.Context, _ string, _ Automation, run AutomationRun, _ orcarpc.WorktreeInfo) (AutomationRun, error) {
		fired.Add(1)
		run.Status = "completed"
		return run, nil
	}

	// Start scheduler right after cutover import (inside 120s initial settle window) and let several ticks run.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.automations.StartWithClock(ctx, time.Now, 25*time.Millisecond, 120*time.Second)
	time.Sleep(120 * time.Millisecond)

	// Immediate rollback MUST succeed with zero post-cutover workspace_mutated taint!
	srv.automations.Quiesce()
	_ = cat.Close()
	if err := profile.RollbackSourceCutover(context.Background(), candRoot, srcRoot); err != nil {
		t.Fatalf("RollbackSourceCutover failed due to scheduler taint: %v", err)
	}
	if sha256FileHex(t, srcDBPath) != srcHashBefore {
		t.Fatalf("source Orca DB was modified across cutover + rollback")
	}

	// Reopen server on rolled-back candidate root -> scheduler MUST remain halted (`paused: true`, 0 runs fired even with 0s settle)!
	reopenedCat, err := openCandidateCatalog(context.Background(), candRoot, "", RunOptions{})
	if err != nil {
		t.Fatalf("reopen catalog after rollback: %v", err)
	}
	defer reopenedCat.Close()
	srv.catalog = reopenedCat
	srv.automations.StartWithClock(ctx, time.Now, 20*time.Millisecond, 0)
	time.Sleep(100 * time.Millisecond)
	srv.automations.Quiesce()

	if fired.Load() != 0 {
		t.Fatalf("expected 0 background runs after cutover rollback, got %d", fired.Load())
	}
	st := srv.automations.AutomaticWorkStatus(false)
	if st["paused"] != true {
		t.Fatalf("expected paused=true after rollback, got %+v", st)
	}
}

func TestAutomationServiceMultiProfileSwitchIsolation(t *testing.T) {
	srcRoot := t.TempDir()
	candRoot := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "multi-prof-repo")
	initTestGitRepo(t, repoDir)
	if real, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = real
	}

	// Create 2 profiles in source Orca: `prof-a` and `prof-b`
	for _, pid := range []string{"prof-a", "prof-b"} {
		if err := os.MkdirAll(filepath.Join(srcRoot, "profiles", pid), 0o700); err != nil {
			t.Fatal(err)
		}
		dbPath := filepath.Join(srcRoot, "profiles", pid, "profile-state.db")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`PRAGMA journal_mode=WAL;`,
			`PRAGMA user_version=3;`,
			`CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);`,
			`CREATE TABLE profile_state_documents (domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
			`CREATE TABLE profile_state_automation_runs_meta (domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
			`CREATE TABLE profile_state_automation_runs (run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL, payload TEXT NOT NULL, content_hash TEXT NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL);`,
		} {
			if _, err := db.Exec(q); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
		}
		_, _ = db.Exec(`INSERT INTO profile_state_meta(key, value) VALUES ('profile_id', ?), ('revision', '1');`, pid)
		reposRaw, _ := json.Marshal([]map[string]any{
			{"id": "repo-1", "path": repoDir, "displayName": "Shared Repo", "badgeColor": "blue", "addedAt": 1, "kind": "git"},
		})
		for k, v := range map[string]string{
			"repos":                     string(reposRaw),
			"projects":                  `[]`,
			"projectHostSetups":         `[]`,
			"projectGroups":             `[]`,
			"folderWorkspaces":          `[]`,
			"worktreeMeta":              `{}`,
			"workspaceSession":          `{}`,
			"workspaceSessionsByHostId": `{}`,
			"remoteLayoutSnapshots":     `{}`,
		} {
			sum := sha256.Sum256([]byte(v))
			_, _ = db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,1,1700000000000,?)`, k, v, hex.EncodeToString(sum[:]))
		}
		emptySum := sha256.Sum256([]byte("[]"))
		_, _ = db.Exec(`INSERT INTO profile_state_automation_runs_meta(domain,presence,domain_version,revision,updated_at,content_hash) VALUES('automationRuns','absent',1,1,1700000000000,?)`, hex.EncodeToString(emptySum[:]))
		_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = db.Close()
	}
	idxJSON := `{"schemaVersion":1,"activeProfileId":"prof-a","profiles":[` +
		`{"id":"prof-a","name":"Profile A","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"PA","color":"neutral"}},` +
		`{"id":"prof-b","name":"Profile B","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"PB","color":"neutral"}}` +
		`]}`
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-profile-index.json"), []byte(idxJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := profile.ImportFromOrcaSource(context.Background(), profile.ImportOptions{
		SourceRoot:            srcRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: false,
	}); err != nil {
		t.Fatal(err)
	}

	cat, err := openCandidateCatalog(context.Background(), candRoot, "", RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := &runtimeServer{id: "rt-prof", root: candRoot, catalog: cat, runCtx: ctx}
	srv.catalog.server = srv
	srv.automations = newAutomationService(srv)

	startedCh := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	srv.automations.execOverrideFn = func(rCtx context.Context, _ string, _ Automation, run AutomationRun, _ orcarpc.WorktreeInfo) (AutomationRun, error) {
		select {
		case startedCh <- struct{}{}:
		default:
		}
		select {
		case <-rCtx.Done():
			return run, rCtx.Err()
		case <-releaseCh:
			run.Status = "completed"
			return run, nil
		}
	}
	srv.automations.StartWithClock(ctx, time.Now, time.Hour, 0)
	defer srv.automations.Quiesce()

	// Create automation & trigger runNow in Profile A
	cRaw, _ := json.Marshal(map[string]any{
		"name":          "Prof A Task",
		"prompt":        "Work in A",
		"agentId":       "claude",
		"workspace":     "id:repo-1::" + repoDir,
		"workspaceMode": "existing",
		"rrule":         "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"dtstart":       1700000000000,
	})
	cOut, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "1", Method: "automation.create", Params: cRaw})
	if rpcErr != nil {
		t.Fatalf("create in prof-a: %+v", rpcErr)
	}
	autoA := cOut.(map[string]any)["automation"].(Automation)

	rRaw, _ := json.Marshal(map[string]any{"id": autoA.ID})
	if _, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "2", Method: "automation.runNow", Params: rRaw}); rpcErr != nil {
		t.Fatalf("runNow in prof-a: %+v", rpcErr)
	}
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Profile A run to start")
	}

	// Switch active profile to Profile B mid-run via `profile.setActive`!
	swRaw, _ := json.Marshal(map[string]string{"profileId": "prof-b"})
	if _, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "3", Method: "profile.setActive", Params: swRaw}); rpcErr != nil {
		t.Fatalf("profile.setActive(prof-b): %+v", rpcErr)
	}
	close(releaseCh)
	time.Sleep(50 * time.Millisecond)

	// Also attempt an explicit fenced store write targeting old `prof-a` -> MUST fail with ErrProfileChanged!
	if err := mutateAutomationsInStore(ctx, srv.catalog.currentStore(), "prof-a", false, true, func(a []Automation, r []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return a, append(r, AutomationRun{ID: "leaked", AutomationID: autoA.ID, Status: "completed", CreatedAt: 1}), false, true, nil
	}); err == nil {
		t.Fatal("expected MutateDomainsForProfile(prof-a) to fail after switching to prof-b")
	}

	// Verify ZERO Profile A automations or runs exist in Profile B!
	autosB, runsB, err := loadAutomationSnapshotFromStore(ctx, srv.catalog.currentStore())
	if err != nil {
		t.Fatal(err)
	}
	if len(autosB) != 0 || len(runsB) != 0 {
		t.Fatalf("Profile A state leaked into Profile B: autos=%d runs=%d", len(autosB), len(runsB))
	}
}

func TestAutomationPrecheckProcessTreeKillAndNonInteractiveEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group grandchild PID test")
	}
	srv, repoDir := setupAutomationTestServer(t, "rows")
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")

	// Verify GIT_TERMINAL_PROMPT=0 is present AND grandchild process is killed on timeout!
	cmd := `test "$GIT_TERMINAL_PROMPT" = "0" && (sleep 60 & echo $! > "` + pidFile + `" && wait)`
	res := RunAutomationPrecheck(context.Background(), srv, AutomationPrecheck{
		Command:        cmd,
		TimeoutSeconds: 1,
	}, repoDir)

	if !res.TimedOut {
		t.Fatalf("expected precheck to time out, got %+v", res)
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("expected grandchild pid file (proving GIT_TERMINAL_PROMPT=0 passed): %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || gcPID <= 0 {
		t.Fatalf("invalid grandchild pid %q", string(rawPID))
	}
	// Wait briefly for SIGTERM/SIGKILL reaper to reap grandchild
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if alive, _ := orcad.ProbeProcessAlive(gcPID); !alive {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if alive, _ := orcad.ProbeProcessAlive(gcPID); alive {
		t.Fatalf("grandchild PID %d survived precheck process-group kill!", gcPID)
	}
}

func TestAutomationWorkspaceNewPerRunCollisionAndFailClosedOrcaYAMLTrust(t *testing.T) {
	srv, repoDir := setupAutomationTestServer(t, "rows")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Write an `orca.yaml` with `scripts.setup` + `defaultTabs` into `repoDir` and commit it!
	markerPath := filepath.Join(t.TempDir(), "setup-ran.txt")
	orcaYAML := "scripts:\n  setup: |\n    echo ran >> \"" + markerPath + "\"\ndefaultTabs:\n  - title: Dev\n    command: npm run dev\n"
	if err := os.WriteFile(filepath.Join(repoDir, "orca.yaml"), []byte(orcaYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := runGitCommand(ctx, repoDir, 10*time.Second, "add", "orca.yaml"); err != nil {
		t.Fatalf("git add orca.yaml: %v %s", err, string(stderr))
	}
	if _, stderr, err := runGitCommand(ctx, repoDir, 10*time.Second, "commit", "-m", "add orca.yaml"); err != nil {
		t.Fatalf("git commit orca.yaml: %v %s", err, string(stderr))
	}

	// Verify `repo.hooks` RPC exposes the exact `setupTrust.contentHash` matching `GetOrcaSetupTrustContent`!
	hooksParams, _ := json.Marshal(map[string]any{"repo": "id:repo-1"})
	hooksOut, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "h1", Method: "repo.hooks", Params: hooksParams})
	if rpcErr != nil {
		t.Fatalf("repo.hooks: %+v", rpcErr)
	}
	hooksMap := hooksOut.(map[string]any)
	setupTrust := hooksMap["setupTrust"].(map[string]any)
	approvedHash := setupTrust["contentHash"].(string)
	if len(approvedHash) != 64 {
		t.Fatalf("expected 64-hex setupTrust.contentHash, got %q", approvedHash)
	}

	srv.automations.execOverrideFn = func(_ context.Context, _ string, _ Automation, run AutomationRun, _ orcarpc.WorktreeInfo) (AutomationRun, error) {
		run.Status = "completed"
		return run, nil
	}
	// Subscribe before dispatch so even a fast completion wakes the reader.
	// Keep the scheduler settled out of this manual-run test.
	events := make(chan json.RawMessage, clientEventQueueSize)
	srv.clientEvents = map[string]*clientEventSubscriber{"setup": {events: events}}
	srv.automations.StartWithClock(ctx, time.Now, time.Hour, time.Hour)
	defer srv.automations.Quiesce()

	runAndWait := func(auto Automation) AutomationRun {
		t.Helper()
		out, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{
			ID: "run", Method: "automation.runNow", Params: mustJSON(map[string]string{"id": auto.ID}),
		})
		if rpcErr != nil {
			t.Fatalf("runNow %s: %+v", auto.Name, rpcErr)
		}
		run := out.(map[string]any)["run"].(AutomationRun)
		// Git checkout and a cold PowerShell launch can outlast a short
		// polling window. Never inspect the marker or queue another run early.
		timeout := time.NewTimer(time.Minute)
		defer timeout.Stop()
		for !IsFinalAutomationRunStatus(run.Status) {
			select {
			case _, ok := <-events:
				if !ok {
					t.Fatal("setup event stream closed")
				}
			case <-timeout.C:
				t.Fatalf("timed out waiting for %s (%s): %s", auto.Name, run.ID, run.Status)
			}
			_, runs, err := loadAutomationSnapshotFromStore(ctx, srv.catalog.currentStore())
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range runs {
				if r.ID == run.ID {
					run = r
					break
				}
			}
		}
		if run.Status != "completed" {
			t.Fatalf("%s did not complete: %s", auto.Name, mustJSON(run))
		}
		return run
	}

	// 1. Fail-closed test: `setupDecision: "run"` with EMPTY `setupTrustHash` MUST NOT execute `orca.yaml`!
	untrustedParams, _ := json.Marshal(map[string]any{
		"name":          "Untrusted Setup",
		"prompt":        "Audit",
		"agentId":       "claude",
		"repo":          "id:repo-1",
		"workspaceMode": "new_per_run",
		"setupDecision": "run",
		"rrule":         "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"dtstart":       1700000000000,
	})
	uOut, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "c1", Method: "automation.create", Params: untrustedParams})
	if rpcErr != nil {
		t.Fatalf("create untrusted: %+v", rpcErr)
	}
	uAuto := uOut.(map[string]any)["automation"].(Automation)

	finishedUntrusted := runAndWait(uAuto)
	if finishedUntrusted.SetupSkippedReason != "setup-changed" || finishedUntrusted.SetupSkippedContent == nil || finishedUntrusted.SetupSkippedContent.TrustHash != approvedHash {
		t.Fatalf("expected fail-closed setupSkippedReason=\"setup-changed\" with hash %s, got %+v", approvedHash, finishedUntrusted)
	}
	if _, err := os.Stat(markerPath); err == nil {
		t.Fatal("FAIL-CLOSED VIOLATION: orca.yaml setup script executed without approved setupTrustHash!")
	}

	// 2. Each approved run must execute setup in a distinct worktree.
	trustedParams, _ := json.Marshal(map[string]any{
		"name":           "Trusted Setup",
		"prompt":         "Audit",
		"agentId":        "claude",
		"repo":           "id:repo-1",
		"workspaceMode":  "new_per_run",
		"setupDecision":  "run",
		"setupTrustHash": approvedHash,
		"rrule":          "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"dtstart":        1700000000000,
	})
	tOut, rpcErr := srv.dispatch(ctx, nil, localrpc.Request{ID: "c2", Method: "automation.create", Params: trustedParams})
	if rpcErr != nil {
		t.Fatalf("create trusted: %+v", rpcErr)
	}
	tAuto := tOut.(map[string]any)["automation"].(Automation)

	for runIdx := 1; runIdx <= 2; runIdx++ {
		run := runAndWait(tAuto)
		if run.RunNumber != runIdx || run.SetupSkippedReason != "" {
			t.Fatalf("expected trusted setup #%d, got %s", runIdx, mustJSON(run))
		}
	}

	markerBytes, err := os.ReadFile(markerPath)
	markerText := strings.ReplaceAll(string(markerBytes), "\x00", "")
	if err != nil || strings.Count(markerText, "ran") != 2 {
		t.Fatalf("expected setup script to run twice with matching setupTrustHash, got err=%v content=%q", err, string(markerBytes))
	}

	// Confirm both created worktrees exist with unique `-r1` / `-r2` branches and `createdBaseOid` in `worktreeMeta`!
	ws := srv.catalog.currentStore().Workspace()
	foundProv := 0
	for _, meta := range ws.WorktreeMeta {
		if meta.AutomationProvenance != nil && meta.AutomationProvenance.AutomationID == tAuto.ID {
			if !isHexGitOID(meta.AutomationProvenance.CreatedBaseOID) {
				t.Fatalf("missing valid createdBaseOid in automationProvenance: %+v", meta.AutomationProvenance)
			}
			foundProv++
		}
	}
	if foundProv != 2 {
		t.Fatalf("expected 2 distinct new_per_run worktrees with automationProvenance, got %d", foundProv)
	}
}
