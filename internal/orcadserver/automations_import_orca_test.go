package orcadserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeFakeOrcaRoot creates a minimal Orca SQLite v3 userData root holding repos and automations.
func writeFakeOrcaRoot(t *testing.T, repos []map[string]any, automations []map[string]any) string {
	t.Helper()
	root := t.TempDir()
	profDir := filepath.Join(root, "profiles", "local-default")
	if err := os.MkdirAll(profDir, 0o700); err != nil {
		t.Fatal(err)
	}
	idxJSON := `{"schemaVersion":1,"activeProfileId":"local-default","profiles":[{"id":"local-default","name":"Default","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"DE","color":"neutral"}}]}`
	if err := os.WriteFile(filepath.Join(root, "orca-profile-index.json"), []byte(idxJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(profDir, "profile-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`PRAGMA user_version=3;`,
		`CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);`,
		`CREATE TABLE profile_state_documents (domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs_meta (domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs (run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL, payload TEXT NOT NULL, content_hash TEXT NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL);`,
		`INSERT INTO profile_state_meta(key, value) VALUES ('profile_id', 'local-default'), ('revision', '3');`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	reposJSON, _ := json.Marshal(repos)
	autosJSON, _ := json.Marshal(automations)
	for domain, payload := range map[string]string{
		"repos":                     string(reposJSON),
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{}`,
		"workspaceSession":          `{}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
		"automations":               string(autosJSON),
	} {
		sum := sha256.Sum256([]byte(payload))
		if _, err := db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,3,1700000000000,?)`, domain, payload, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func orcaAutomationFixture(id, name, repoID string, extra map[string]any) map[string]any {
	a := map[string]any{
		"id": id, "name": name, "prompt": "Check the build", "agentId": "claude",
		"projectId": repoID, "executionTargetType": "local", "executionTargetId": "local",
		"schedulerOwner": "remote_host_service", "workspaceMode": "new_per_run", "workspaceId": nil,
		"baseBranch": nil, "reuseSession": false, "timezone": "UTC",
		"rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0", "dtstart": 1700000000000, "enabled": true,
		"nextRunAt": 1700050000000, "missedRunPolicy": "run_once_within_grace", "missedRunGraceMinutes": 60,
		"createdAt": 1700000000000, "updatedAt": 1700000000000,
		"runContext": map[string]any{"kind": "workspace-run", "projectId": repoID, "hostId": "local", "projectHostSetupId": "setup:local:" + repoID, "repoId": repoID, "path": "/orca/side/path"},
	}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func TestImportFromOrcaRebindsByPathPausesAndSkipsUnsupported(t *testing.T) {
	srv, repoDir := setupAutomationTestServer(t, "absent")
	ctx := context.Background()

	missingDir := filepath.Join(t.TempDir(), "not-in-gorca")
	orcaRoot := writeFakeOrcaRoot(t,
		[]map[string]any{
			{"id": "orca-repo", "path": repoDir, "displayName": "Demo", "badgeColor": "#737373", "addedAt": 1, "kind": "git"},
			{"id": "orca-missing", "path": missingDir, "displayName": "Missing", "badgeColor": "#737373", "addedAt": 1, "kind": "git"},
		},
		[]map[string]any{
			orcaAutomationFixture("auto-ok", "Nightly audit", "orca-repo", map[string]any{
				"workspaceMode": "existing", "workspaceId": "orca-repo::" + repoDir,
			}),
			orcaAutomationFixture("auto-missing", "Needs project", "orca-missing", nil),
			orcaAutomationFixture("auto-bot", "Bot job", "orca-repo", map[string]any{"bot": map[string]any{"id": "b1"}}),
			orcaAutomationFixture("auto-ssh", "Remote job", "orca-repo", map[string]any{"executionTargetType": "ssh", "executionTargetId": "t1"}),
		})
	t.Setenv("ORCA_USER_DATA_PATH", orcaRoot)
	t.Setenv("ORCA_USER_DATA", "")

	out, rpcErr := srv.automations.importFromOrca(ctx)
	if rpcErr != nil {
		t.Fatalf("importFromOrca: %v", rpcErr)
	}
	res := out.(OrcaAutomationImportResult)
	if res.Found != 4 || res.Imported != 1 || res.AlreadyPresent != 0 || len(res.Skipped) != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}

	autos, _, err := loadAutomationSnapshotFromStore(ctx, srv.catalog.currentStore())
	if err != nil {
		t.Fatal(err)
	}
	if len(autos) != 1 {
		t.Fatalf("expected 1 stored automation, got %d", len(autos))
	}
	got := autos[0]
	if got.ID != "auto-ok" || got.Enabled {
		t.Fatalf("expected paused auto-ok, got id=%s enabled=%v", got.ID, got.Enabled)
	}
	// setupAutomationTestServer registers the repo under GOrca's ID "repo-1"; Orca calls it "orca-repo".
	if got.ProjectID != "repo-1" || got.RunContext == nil || got.RunContext.RepoID != "repo-1" ||
		got.RunContext.ProjectHostSetupID != "setup:local:repo-1" || got.RunContext.Path != repoDir {
		t.Fatalf("project not rebound: projectId=%s runContext=%+v", got.ProjectID, got.RunContext)
	}
	if got.WorkspaceID == nil || *got.WorkspaceID != "repo-1::"+repoDir {
		t.Fatalf("workspace not rebound: %v", got.WorkspaceID)
	}
	if sel := srv.automations.projectItemSelector(ctx, got); sel.Kind != "self" {
		t.Fatalf("imported automation should resolve to this host, got %+v", sel)
	}

	// A second import adds nothing and reports the automation as already present.
	out, rpcErr = srv.automations.importFromOrca(ctx)
	if rpcErr != nil {
		t.Fatalf("second importFromOrca: %v", rpcErr)
	}
	res = out.(OrcaAutomationImportResult)
	if res.Imported != 0 || res.AlreadyPresent != 1 {
		t.Fatalf("expected idempotent re-import, got %+v", res)
	}
}

func TestImportFromOrcaReportsMissingOrcaData(t *testing.T) {
	srv, _ := setupAutomationTestServer(t, "absent")
	empty := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", "")
	t.Setenv("ORCA_USER_DATA", "")
	t.Setenv("HOME", empty)
	t.Setenv("APPDATA", empty)
	t.Setenv("XDG_CONFIG_HOME", empty)

	_, rpcErr := srv.automations.importFromOrca(context.Background())
	if rpcErr == nil || rpcErr.Code != "not_found" {
		t.Fatalf("expected not_found, got %v", rpcErr)
	}
}
