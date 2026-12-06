package profile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestReadWorkspaceReadsCommittedWALAndProjectsKnownFields(t *testing.T) {
	root, db := generatedProfileFixture(t)
	defer db.Close()

	repos := `[{
		"id":"repo-1","path":"/tmp/project","displayName":"Project","badgeColor":"blue",
		"addedAt":9,"kind":"git","executionHostId":"local","ghAccount":{"accountId":"not-exposed"}
	}]`
	writeFixtureDocument(t, db, "repos", repos, 2)
	if _, err := db.Exec(`UPDATE profile_state_meta SET value='2' WHERE key='revision'`); err != nil {
		t.Fatal(err)
	}

	workspace, err := ReadWorkspace(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Revision != 2 || len(workspace.Repos) != 1 || workspace.Repos[0].ID != "repo-1" {
		t.Fatalf("unexpected workspace projection: %#v", workspace)
	}
	if workspace.WorkspaceSession.ActiveWorktreeID == nil || *workspace.WorkspaceSession.ActiveWorktreeID != "wt-1" {
		t.Fatalf("active worktree was not decoded: %#v", workspace.WorkspaceSession)
	}
	if strings.Contains(string(workspace.Repos[0].Payload), "ghAccount") || strings.Contains(string(workspace.Payloads["repos"]), "ghAccount") {
		t.Fatal("projected payload exposed an unapproved repo field")
	}
	if strings.Contains(string(workspace.WorkspaceSession.Payload), "outgoingCredential") {
		t.Fatal("projected session payload exposed an unapproved field")
	}
}

func TestReadWorkspaceUsesAuthoritativeSplitDocumentParts(t *testing.T) {
	root, db := generatedProfileFixture(t)
	defer db.Close()
	if _, err := db.Exec(`
CREATE TABLE profile_state_document_parts_meta (
  domain TEXT PRIMARY KEY NOT NULL, domain_version INTEGER NOT NULL,
  revision INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  content_hash TEXT NOT NULL, legacy_revision INTEGER
);
CREATE TABLE profile_state_document_parts (
  domain TEXT NOT NULL, part_key TEXT NOT NULL, ordinal INTEGER NOT NULL,
  payload TEXT NOT NULL, content_hash TEXT NOT NULL,
  PRIMARY KEY (domain, part_key)
);`); err != nil {
		t.Fatal(err)
	}
	part := `{"displayName":"Split","comment":"","isArchived":false,"isUnread":false,"isPinned":false,"sortOrder":0}`
	payload := `{"wt-split":` + part + `}`
	if _, err := db.Exec(`INSERT INTO profile_state_document_parts_meta(domain,domain_version,revision,updated_at,content_hash,legacy_revision) VALUES('worktreeMeta',1,1,1,?,1)`, fixtureHash(payload)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO profile_state_document_parts(domain,part_key,ordinal,payload,content_hash) VALUES('worktreeMeta','["wt-split"]',1024,?,?)`, part, fixtureHash(part)); err != nil {
		t.Fatal(err)
	}
	workspace, err := ReadWorkspace(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.WorktreeMeta["wt-split"].DisplayName != "Split" {
		t.Fatalf("split authority was not projected: %#v", workspace.WorktreeMeta)
	}
}

func TestReadWorkspaceRejectsUnresolvedDocumentAuthority(t *testing.T) {
	root, db := generatedProfileFixture(t)
	defer db.Close()
	if _, err := db.Exec(`UPDATE profile_state_documents SET content_hash='0000000000000000000000000000000000000000000000000000000000000000' WHERE domain='repos'`); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWorkspace(context.Background(), root); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("expected hash authority failure, got %v", err)
	}
}

func generatedProfileFixture(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := t.TempDir()
	profileDir := filepath.Join(root, "profiles", "local-default")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatal(err)
	}
	index := map[string]any{
		"schemaVersion":   1,
		"activeProfileId": "local-default",
		"profiles": []map[string]any{{
			"id": "local-default", "name": "Personal", "kind": "local",
			"createdAt": 1, "updatedAt": 1, "lastOpenedAt": 1,
			"avatar": map[string]any{"kind": "initials", "initials": "P", "color": "neutral"},
		}},
	}
	indexJSON, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, profileIndexName), indexJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", filepath.Join(profileDir, profileDatabase))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`
PRAGMA journal_mode=WAL;
PRAGMA wal_autocheckpoint=0;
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
INSERT INTO profile_state_meta(key,value) VALUES ('profile_id','local-default'),('revision','1');`)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{
		"repos":                     `[]`,
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{"wt-1":{"displayName":"Main","comment":"","isArchived":false,"isUnread":false,"isPinned":false,"sortOrder":0}}`,
		"workspaceSession":          `{"activeRepoId":"repo-1","activeWorktreeId":"wt-1","activeTabId":"tab-1","tabsByWorktree":{},"terminalLayoutsByTabId":{},"outgoingCredential":"must-not-project"}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
	}
	for domain, payload := range fixtures {
		writeFixtureDocument(t, db, domain, payload, 1)
	}
	return root, db
}

func writeFixtureDocument(t *testing.T, db *sql.DB, domain, payload string, revision int64) {
	t.Helper()
	hash := fixtureHash(payload)
	_, err := db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash)
VALUES(?,?,1,?,1,?) ON CONFLICT(domain) DO UPDATE SET payload=excluded.payload,revision=excluded.revision,content_hash=excluded.content_hash`, domain, payload, revision, hash)
	if err != nil {
		t.Fatal(err)
	}
}

func fixtureHash(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
