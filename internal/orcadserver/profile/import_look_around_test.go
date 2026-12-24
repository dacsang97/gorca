package profile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A bot that comes in from another profile (Orca's, or a GOrca one) has no Look around setting: it
// is off until its owner turns it on here. Every source shape.
func TestImportDropsEveryBotsLookAround(t *testing.T) {
	list := `[{"id":"a","name":"A","homeOrigin":"gorca","lookAround":{"on":true,"every":"every-2h"}},{"id":"b","name":"B","lookAround":{"on":true}},{"id":"c","name":"C"}]`
	wrapped := `{"bots":` + list + `}`
	read := func(t *testing.T, candRoot string) string {
		t.Helper()
		store, err := OpenCandidateStore(context.Background(), candRoot)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := store.ReadRawDomain(context.Background(), "bots")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	check := func(t *testing.T, got string) {
		t.Helper()
		if strings.Contains(got, "lookAround") {
			t.Fatalf("a bot arrived with Look around: %s", got)
		}
		for _, id := range []string{`"a"`, `"b"`, `"c"`} {
			if !strings.Contains(got, id) {
				t.Fatalf("a bot was lost (%s): %s", id, got)
			}
		}
	}
	t.Run("SQLite source", func(t *testing.T) {
		for name, payload := range map[string]string{"list": list, "wrapped": wrapped} {
			root, db := generatedProfileFixture(t)
			writeFixtureDocument(t, db, "bots", payload, 1)
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			cand := t.TempDir()
			if _, err := ImportFromOrcaSource(context.Background(), ImportOptions{SourceRoot: root, CandidateRoot: cand}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			check(t, read(t, cand))
		}
	})
	t.Run("legacy JSON source", func(t *testing.T) {
		for name, payload := range map[string]string{"list": list, "wrapped": wrapped} {
			root := t.TempDir()
			doc := `{"schemaVersion":1,"repos":[],"bots":` + payload + `}`
			if err := os.WriteFile(filepath.Join(root, legacyStateFile), []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			cand := t.TempDir()
			if _, err := ImportFromOrcaSource(context.Background(), ImportOptions{SourceRoot: root, CandidateRoot: cand}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			check(t, read(t, cand))
		}
	})
}
