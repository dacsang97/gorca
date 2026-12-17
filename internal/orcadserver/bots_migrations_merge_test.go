package orcadserver

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Both the Phase 3 connector tables (migration 10) and the Phase 4 access/share/offer tables
// (migration 11) must exist after a fresh migration and when upgrading a version 9 bots.db.
func TestBotsDBHasConnectorAndPhase4TablesOnFreshAndUpgrade(t *testing.T) {
	wantTables := []string{
		"connector_threads", "connector_state",
		"bot_access_grants", "bot_access_requests",
		"bot_shares", "bot_share_versions", "bot_offers",
	}
	hasTable := func(db *sql.DB, table string) bool {
		var name string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		return err == nil && name == table
	}
	check := func(t *testing.T, db *sql.DB) {
		t.Helper()
		var version int
		if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != len(botItemsMigrations) {
			t.Fatalf("user_version = %d, want %d", version, len(botItemsMigrations))
		}
		for _, table := range wantTables {
			if !hasTable(db, table) {
				t.Errorf("missing table %s after migration", table)
			}
		}
	}

	ctx := context.Background()
	t.Run("fresh", func(t *testing.T) {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "bots.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if err := migrateBotItems(ctx, db); err != nil {
			t.Fatal(err)
		}
		check(t, db)
	})

	t.Run("upgrade from version 9", func(t *testing.T) {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "bots.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		// Simulate a bots.db written before Phase 3 and Phase 4: migrations 1..9 only.
		for version := range 9 {
			if step := botItemsGoSteps[version]; step != nil {
				tx, err := db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				if err := step(ctx, tx); err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				if _, err := tx.Exec(botItemsMigrations[version]); err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			} else if _, err := db.Exec(botItemsMigrations[version]); err != nil {
				t.Fatalf("migration %d: %v", version+1, err)
			}
		}
		if _, err := db.Exec(`PRAGMA user_version = 9`); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"connector_threads", "connector_state", "bot_access_grants"} {
			if hasTable(db, table) {
				t.Fatalf("%s existed at version 9; upgrade setup is wrong", table)
			}
		}
		if err := migrateBotItems(ctx, db); err != nil {
			t.Fatal(err)
		}
		check(t, db)
	})
}
