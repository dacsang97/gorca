package profile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacyFixture = `{"schemaVersion":1,"repos":[{"id":"legacy-repo","path":"/example","kind":"folder","displayName":"Legacy workspace"}],"settings":{"token":"must-not-import"}}`

func TestLegacyWorkspaceSourceIsReadOnly(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, legacyStateFile)
	if err := os.WriteFile(path, []byte(legacyFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace, err := ReadWorkspace(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if workspace.ProfileID != defaultProfileID || len(workspace.Repos) != 1 || workspace.Repos[0].ID != "legacy-repo" {
		t.Fatalf("legacy workspace was not preserved: %+v", workspace.Repos)
	}
	projected, err := json.Marshal(workspace.Payloads)
	if err != nil || bytes.Contains(projected, []byte("must-not-import")) {
		t.Fatal("non-workspace source state leaked")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != legacyFixture {
		t.Fatal("source was modified")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatal("legacy import wrote a source artifact")
	}
}

func TestIndexedLegacyWorkspaceUsesProfileBeforeRootCopy(t *testing.T) {
	root, db := generatedProfileFixture(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "profiles", defaultProfileID)
	if err := os.Remove(filepath.Join(dir, profileDatabase)); err != nil {
		t.Fatal(err)
	}
	active := strings.Replace(legacyFixture, "legacy-repo", "indexed-repo", 1)
	if err := os.WriteFile(filepath.Join(root, legacyStateFile), []byte(legacyFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, legacyStateFile), []byte(active), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := ReadWorkspace(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.Repos) != 1 || ws.Repos[0].ID != "indexed-repo" {
		t.Fatalf("root legacy copy overrode the indexed profile: %+v", ws.Repos)
	}
}

func TestLegacyWorkspaceNeverOverridesRetainedSQLiteAuthority(t *testing.T) {
	for _, member := range []string{"profile-state.db.authority", "profile-state.db-wal", "profile-state.db.backup.1.db", "orca-data.json.sqlite-export.9.json"} {
		t.Run(member, func(t *testing.T) {
			root, db := generatedProfileFixture(t)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, "profiles", defaultProfileID)
			if err := os.Remove(filepath.Join(dir, profileDatabase)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, legacyStateFile), []byte(legacyFixture), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, member), []byte("retained"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadWorkspace(t.Context(), root); err == nil || !strings.Contains(err.Error(), "SQLite authority") {
				t.Fatalf("lost SQLite authority reopened legacy JSON: %v", err)
			}
		})
	}
}
