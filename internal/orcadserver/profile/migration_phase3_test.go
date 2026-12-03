package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestMaintenanceFenceBlocksWhenParticipantActiveAndAllowsAfterRelease(t *testing.T) {
	sourceRoot := t.TempDir()
	candRoot := t.TempDir()
	seedTwoProfileSQLiteSource(t, sourceRoot)

	// Simulate live stock Orca holding a `.profile-state-access/participants/<uuid>` lease.
	partLease, err := orcad.AcquireProfileStateRuntimeAdmission(sourceRoot)
	if err != nil {
		t.Fatalf("AcquireProfileStateRuntimeAdmission: %v", err)
	}

	_, impErr := ImportFromOrcaSource(context.Background(), ImportOptions{
		SourceRoot:            sourceRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
	})
	var blockerErr *BlockerError
	if !errors.As(impErr, &blockerErr) || len(blockerErr.Blockers) == 0 {
		t.Fatalf("expected BlockerError while participant lease is active, got %v", impErr)
	}
	if HasCommittedMigration(candRoot) {
		t.Fatal("partial migration committed while source was blocked")
	}

	// Release participant lease -> exclusive import succeeds!
	partLease.Release()
	commit, err := ImportFromOrcaSource(context.Background(), ImportOptions{
		SourceRoot:            sourceRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
	})
	if err != nil {
		t.Fatalf("ImportFromOrcaSource after release: %v", err)
	}
	if commit.ActiveProfileID != "local-default" || len(commit.Profiles) != 2 {
		t.Fatalf("unexpected commit: %+v", commit)
	}
}

func TestFaultBeforePublishLeavesZeroPartialStateAndRetriesIdempotently(t *testing.T) {
	sourceRoot := t.TempDir()
	candRoot := t.TempDir()
	seedTwoProfileSQLiteSource(t, sourceRoot)

	simulatedCrash := errors.New("simulated power loss before publish")
	_, err := ImportFromOrcaSource(context.Background(), ImportOptions{
		SourceRoot:            sourceRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
		FaultBeforePublish: func() error {
			return simulatedCrash
		},
	})
	if !errors.Is(err, simulatedCrash) {
		t.Fatalf("expected simulatedCrash, got %v", err)
	}
	if HasCommittedMigration(candRoot) {
		t.Fatal("commit marker must not exist after pre-publish crash")
	}
	if _, statErr := os.Stat(filepath.Join(candRoot, "profiles")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("partial profiles directory leaked into candidate root on crash")
	}

	// Retry succeeds cleanly and preserves desktop-only domains while scrubbing safeStorage blobs.
	if _, err := ImportFromOrcaSource(context.Background(), ImportOptions{
		SourceRoot:            sourceRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
	}); err != nil {
		t.Fatalf("retry ImportFromOrcaSource failed: %v", err)
	}

	store, err := OpenCandidateStore(context.Background(), candRoot)
	if err != nil {
		t.Fatalf("OpenCandidateStore: %v", err)
	}
	botsRaw, err := store.ReadRawDomain(context.Background(), "bots")
	if err != nil || !strings.Contains(string(botsRaw), "review-bot-1") {
		t.Fatalf("desktop-only domain 'bots' was dropped during migration: %s (err=%v)", string(botsRaw), err)
	}
	runsRaw, err := store.ReadRawDomain(context.Background(), "automationRuns")
	if err != nil || !strings.Contains(string(runsRaw), "run-001") {
		t.Fatalf("normalized automationRuns rows were not reassembled: %s (err=%v)", string(runsRaw), err)
	}
	settingsRaw, err := store.ReadRawDomain(context.Background(), "settings")
	if err != nil || strings.Contains(string(settingsRaw), "apiKeyEncrypted") {
		t.Fatalf("machine-bound safeStorage blob survived candidate scrub: %s", string(settingsRaw))
	}
}

func TestMoveIntentV2ReplaysOneSidedCommitAndAbortsOnConflict(t *testing.T) {
	ctx := context.Background()

	t.Run("one-sided target commit replays onto staged source without mutating Orca source", func(t *testing.T) {
		sourceRoot := t.TempDir()
		candRoot := t.TempDir()
		srcDB, dstDB := seedTwoProfileSQLiteSource(t, sourceRoot)

		// Initial state: repo-move-1 is in local-default (rev 1), work-profile is empty (rev 1).
		// Note: upstream `readProfileProjectTransferState` includes reassembled `automationRuns` (`presence='rows'`)
		// in the full `before` domain manifest!
		runPayload := `{"id":"run-001","status":"completed"}`
		assembledRunsHash := digest([]byte("[" + runPayload + "]"))

		srcBeforeHashes := mustReadDocHashes(t, srcDB)
		srcBeforeHashes["automationRuns"] = assembledRunsHash
		dstBeforeHashes := mustReadDocHashes(t, dstDB)
		dstBeforeHashes["automationRuns"] = assembledRunsHash

		// Target committed (rev 2: repo-move-1 added to work-profile), source crashed before committing (still rev 1)!
		movedReposJSON := `[{"id":"repo-move-1","path":"/tmp/moved-repo","displayName":"Moved Repo","badgeColor":"green","addedAt":10,"kind":"git"}]`
		writeFixtureDocument(t, dstDB, "repos", movedReposJSON, 2)
		if _, err := dstDB.Exec(`UPDATE profile_state_meta SET value='2' WHERE key='revision'`); err != nil {
			t.Fatal(err)
		}
		dstAfterHashes := mustReadDocHashes(t, dstDB)
		dstAfterHashes["automationRuns"] = assembledRunsHash

		// Compute expected source-after hashes (if local-default had removed repo-move-1 -> `[]`).
		simSrcAfter := make(map[string]string, len(srcBeforeHashes))
		for k, v := range srcBeforeHashes {
			simSrcAfter[k] = v
		}
		emptyRepos := "[]"
		simSrcAfter["repos"] = digest([]byte(emptyRepos))

		intentID := "11111111-2222-4333-8444-555555555555"
		intent := moveIntentV2{
			Version:         2,
			ID:              intentID,
			SourceProfileID: "local-default",
			TargetProfileID: "work-profile",
			Source: moveDomainChanges{
				ExpectedRevision: 1,
				Before:           mapToDomainHashes(srcBeforeHashes),
				AfterHash:        ComputeMoveDomainsV2Fingerprint(simSrcAfter),
				Replacements:     []moveDomainReplacement{{Domain: "repos", Payload: &emptyRepos}},
			},
			Target: moveDomainChanges{
				ExpectedRevision: 1,
				Before:           mapToDomainHashes(dstBeforeHashes),
				AfterHash:        ComputeMoveDomainsV2Fingerprint(dstAfterHashes),
				Replacements:     []moveDomainReplacement{{Domain: "repos", Payload: &movedReposJSON}},
			},
		}
		_ = srcDB.Close()
		_ = dstDB.Close()

		intentsDir := filepath.Join(sourceRoot, "profile-move-intents")
		if err := os.MkdirAll(intentsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		intentBytes, _ := json.Marshal(intent)
		intentFile := filepath.Join(intentsDir, intentID+".json")
		if err := os.WriteFile(intentFile, intentBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := ImportFromOrcaSource(ctx, ImportOptions{
			SourceRoot:            sourceRoot,
			CandidateRoot:         candRoot,
			RequireExclusiveFence: true,
		}); err != nil {
			t.Fatalf("ImportFromOrcaSource with recoverable v2 move intent failed: %v", err)
		}

		// Source Orca intent file and source DB must remain 100% untouched!
		if !fileExistsRegular(intentFile) {
			t.Fatal("source Orca move intent file was modified/deleted")
		}
		origWS, err := ReadWorkspace(ctx, sourceRoot)
		if err != nil || len(origWS.Repos) != 1 {
			t.Fatalf("source Orca local-default was mutated! repos=%+v err=%v", origWS.Repos, err)
		}

		// Candidate store must have 0 repos in local-default (no duplicate!) and 1 repo in work-profile!
		store, err := OpenCandidateStore(ctx, candRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(store.Workspace().Repos) != 0 {
			t.Fatalf("expected moved repo removed from candidate local-default, got %+v", store.Workspace().Repos)
		}
		workWS, err := store.SetActiveProfile(ctx, "work-profile")
		if err != nil {
			t.Fatal(err)
		}
		if len(workWS.Repos) != 1 || workWS.Repos[0].ID != "repo-move-1" {
			t.Fatalf("expected moved repo in candidate work-profile, got %+v", workWS.Repos)
		}
	})

	t.Run("conflicting source write after partial move aborts fail-closed", func(t *testing.T) {
		sourceRoot := t.TempDir()
		candRoot := t.TempDir()
		srcDB, dstDB := seedTwoProfileSQLiteSource(t, sourceRoot)

		runPayload := `{"id":"run-001","status":"completed"}`
		assembledRunsHash := digest([]byte("[" + runPayload + "]"))

		srcBeforeHashes := mustReadDocHashes(t, srcDB)
		srcBeforeHashes["automationRuns"] = assembledRunsHash
		dstBeforeHashes := mustReadDocHashes(t, dstDB)
		dstBeforeHashes["automationRuns"] = assembledRunsHash

		movedReposJSON := `[{"id":"repo-move-1","path":"/tmp/moved-repo","displayName":"Moved Repo","badgeColor":"green","addedAt":10,"kind":"git"}]`
		writeFixtureDocument(t, dstDB, "repos", movedReposJSON, 2)
		_, _ = dstDB.Exec(`UPDATE profile_state_meta SET value='2' WHERE key='revision'`)
		dstAfterHashes := mustReadDocHashes(t, dstDB)
		dstAfterHashes["automationRuns"] = assembledRunsHash

		simSrcAfter := make(map[string]string, len(srcBeforeHashes))
		for k, v := range srcBeforeHashes {
			simSrcAfter[k] = v
		}
		emptyRepos := "[]"
		simSrcAfter["repos"] = digest([]byte(emptyRepos))

		// Advance source revision to 5 (simulating conflicting concurrent write on source)!
		_, _ = srcDB.Exec(`UPDATE profile_state_meta SET value='5' WHERE key='revision'`)
		_ = srcDB.Close()
		_ = dstDB.Close()

		intentID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		intent := moveIntentV2{
			Version:         2,
			ID:              intentID,
			SourceProfileID: "local-default",
			TargetProfileID: "work-profile",
			Source: moveDomainChanges{
				ExpectedRevision: 1,
				Before:           mapToDomainHashes(srcBeforeHashes),
				AfterHash:        ComputeMoveDomainsV2Fingerprint(simSrcAfter),
				Replacements:     []moveDomainReplacement{{Domain: "repos", Payload: &emptyRepos}},
			},
			Target: moveDomainChanges{
				ExpectedRevision: 1,
				Before:           mapToDomainHashes(dstBeforeHashes),
				AfterHash:        ComputeMoveDomainsV2Fingerprint(dstAfterHashes),
				Replacements:     []moveDomainReplacement{{Domain: "repos", Payload: &movedReposJSON}},
			},
		}
		intentsDir := filepath.Join(sourceRoot, "profile-move-intents")
		_ = os.MkdirAll(intentsDir, 0o700)
		b, _ := json.Marshal(intent)
		_ = os.WriteFile(filepath.Join(intentsDir, intentID+".json"), b, 0o600)

		if _, err := ImportFromOrcaSource(ctx, ImportOptions{
			SourceRoot:            sourceRoot,
			CandidateRoot:         candRoot,
			RequireExclusiveFence: true,
		}); err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("expected conflicting move intent to abort, got %v", err)
		}
		if HasCommittedMigration(candRoot) {
			t.Fatal("conflicting move intent must not publish commit marker")
		}
	})
}

func TestDivergedCoexistingLegacyJSONFailsClosed(t *testing.T) {
	root, db := generatedProfileFixture(t)
	_ = db.Close()

	// Write a diverged `profiles/local-default/orca-data.json` without matching legacy_json_acceptance.
	profJSON := filepath.Join(root, "profiles", "local-default", "orca-data.json")
	if err := os.WriteFile(profJSON, []byte(`{"schemaVersion":1,"repos":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWorkspace(context.Background(), root); err == nil || !strings.Contains(err.Error(), "diverged legacy JSON") {
		t.Fatalf("expected diverged coexisting legacy JSON to fail closed, got %v", err)
	}
}

func TestRetainedCandidateAuthorityFailsClosedAndUnopenedProfileImportsCleanly(t *testing.T) {
	ctx := context.Background()
	sourceRoot := t.TempDir()
	candRoot := t.TempDir()
	srcDB, dstDB := seedTwoProfileSQLiteSource(t, sourceRoot)
	// Also test nested encrypted fields + sshPtyConsumerRecoveries scrub!
	writeFixtureDocument(t, srcDB, "settings", `{"theme":"dark","nested":{"providerTokenEncrypted":"secret-1","safeStorageKey":"secret-2"}}`, 1)
	writeFixtureDocument(t, srcDB, "sshPtyConsumerRecoveries", `[{"id":"rec-1","passwordEncrypted":"secret-3"}]`, 1)
	_ = srcDB.Close()
	_ = dstDB.Close()

	// Add a 3rd unopened secondary profile (`unopened-sandbox`) to `orca-profile-index.json` with NO `.db` and NO `orca-data.json`!
	if err := os.MkdirAll(filepath.Join(sourceRoot, "profiles", "unopened-sandbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(sourceRoot, profileIndexName)
	var idx map[string]any
	rawIdx, _ := os.ReadFile(idxPath)
	_ = json.Unmarshal(rawIdx, &idx)
	profs := idx["profiles"].([]any)
	profs = append(profs, map[string]any{
		"id": "unopened-sandbox", "name": "Sandbox", "kind": "local",
		"createdAt": 1, "updatedAt": 1, "lastOpenedAt": 0,
		"avatar": map[string]any{"kind": "initials", "initials": "SA", "color": "neutral"},
	})
	idx["profiles"] = profs
	updatedIdx, _ := json.Marshal(idx)
	_ = os.WriteFile(idxPath, updatedIdx, 0o600)

	prev, err := PreviewSourceRoot(ctx, sourceRoot)
	if err != nil {
		t.Fatalf("PreviewSourceRoot with unopened secondary profile: %v", err)
	}
	if len(prev.Profiles) != 3 || prev.Profiles[2].AuthorityKind == "invalid" {
		t.Fatalf("unopened secondary profile should be valid preview, got %+v", prev.Profiles)
	}

	if _, err := ImportFromOrcaSource(ctx, ImportOptions{
		SourceRoot:            sourceRoot,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
	}); err != nil {
		t.Fatalf("ImportFromOrcaSource with unopened profile: %v", err)
	}

	store, err := OpenCandidateStore(ctx, candRoot)
	if err != nil {
		t.Fatalf("OpenCandidateStore: %v", err)
	}
	settingsRaw, _ := store.ReadRawDomain(ctx, "settings")
	if strings.Contains(string(settingsRaw), "secret-1") || strings.Contains(string(settingsRaw), "secret-2") {
		t.Fatalf("nested safeStorage fields survived scrub: %s", string(settingsRaw))
	}
	sshRecRaw, _ := store.ReadRawDomain(ctx, "sshPtyConsumerRecoveries")
	if strings.Contains(string(sshRecRaw), "secret-3") {
		t.Fatalf("sshPtyConsumerRecoveries encrypted field survived scrub: %s", string(sshRecRaw))
	}
	if _, err := store.SetActiveProfile(ctx, "unopened-sandbox"); err != nil {
		t.Fatalf("SetActiveProfile(unopened-sandbox): %v", err)
	}

	// Delete one committed profile DB while keeping candidate authority markers -> must return CandidateStateAuthorityPresentBroken (NEVER Unmigrated)!
	_ = os.Remove(filepath.Join(candRoot, "profiles", "work-profile", profileDatabase))
	candState, candErr := InspectCandidateMigrationState(candRoot)
	if candState != CandidateStateAuthorityPresentBroken || candErr == nil {
		t.Fatalf("expected CandidateStateAuthorityPresentBroken on missing committed DB, got state=%v err=%v", candState, candErr)
	}

	// Verify UNC read-only SQLite URI formatting!
	uncURI := sqliteReadOnlyURI(`\\fileserver\share\orca\profiles\default\profile-state.db`)
	if uncURI != "file://fileserver/share/orca/profiles/default/profile-state.db?mode=ro" {
		t.Fatalf("unexpected UNC sqliteReadOnlyURI: %q", uncURI)
	}
}

func mapToDomainHashes(m map[string]string) []moveDomainHash {
	out := make([]moveDomainHash, 0, len(m))
	for k, v := range m {
		out = append(out, moveDomainHash{Domain: k, Hash: v})
	}
	return out
}

func seedTwoProfileSQLiteSource(t *testing.T, root string) (*sql.DB, *sql.DB) {
	t.Helper()
	for _, id := range []string{"local-default", "work-profile"} {
		if err := os.MkdirAll(filepath.Join(root, "profiles", id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	idx := map[string]any{
		"schemaVersion":   1,
		"activeProfileId": "local-default",
		"profiles": []map[string]any{
			{
				"id": "local-default", "name": "Personal", "kind": "local",
				"createdAt": 1, "updatedAt": 1, "lastOpenedAt": 2,
				"avatar": map[string]any{"kind": "initials", "initials": "PE", "color": "neutral"},
			},
			{
				"id": "work-profile", "name": "Work", "kind": "local",
				"createdAt": 1, "updatedAt": 1, "lastOpenedAt": 1,
				"avatar": map[string]any{"kind": "initials", "initials": "WO", "color": "neutral"},
			},
		},
	}
	idxBytes, _ := json.Marshal(idx)
	if err := os.WriteFile(filepath.Join(root, profileIndexName), idxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	initProfileDB := func(profileID, reposJSON string) *sql.DB {
		dbPath := filepath.Join(root, "profiles", profileID, profileDatabase)
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		_, err = db.Exec(`
PRAGMA journal_mode=WAL;
PRAGMA user_version=3;
CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
CREATE TABLE profile_state_documents (
  domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs_meta (
  domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs (
  run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL,
  payload TEXT NOT NULL, content_hash TEXT NOT NULL,
  revision INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
INSERT INTO profile_state_meta(key,value) VALUES ('profile_id',?),('revision','1');`, profileID)
		if err != nil {
			t.Fatal(err)
		}
		docs := map[string]string{
			"repos":                     reposJSON,
			"projects":                  `[]`,
			"projectHostSetups":         `[]`,
			"projectGroups":             `[]`,
			"folderWorkspaces":          `[]`,
			"worktreeMeta":              `{}`,
			"workspaceSession":          `{}`,
			"workspaceSessionsByHostId": `{}`,
			"remoteLayoutSnapshots":     `{}`,
			"bots":                      `[{"id":"review-bot-1","name":"Reviewer"}]`,
			"settings":                  `{"theme":"light","apiKeyEncrypted":"electron-dpapi-blob"}`,
		}
		for d, p := range docs {
			writeFixtureDocument(t, db, d, p, 1)
		}
		runPayload := `{"id":"run-001","status":"completed"}`
		_, err = db.Exec(`INSERT INTO profile_state_automation_runs_meta(domain,presence,domain_version,revision,updated_at,content_hash) VALUES('automationRuns','rows',1,1,1,?)`, fixtureHash("["+runPayload+"]"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO profile_state_automation_runs(run_id,ordinal,payload,content_hash,revision,updated_at) VALUES('run-001',0,?,?,1,1)`, runPayload, fixtureHash(runPayload))
		if err != nil {
			t.Fatal(err)
		}
		return db
	}

	db1 := initProfileDB("local-default", `[{"id":"repo-move-1","path":"/tmp/moved-repo","displayName":"Moved Repo","badgeColor":"green","addedAt":10,"kind":"git"}]`)
	db2 := initProfileDB("work-profile", `[]`)
	return db1, db2
}

func mustReadDocHashes(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(`SELECT domain, content_hash FROM profile_state_documents`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var d, h string
		if err := rows.Scan(&d, &h); err != nil {
			t.Fatal(err)
		}
		out[d] = h
	}
	return out
}
