package orcadserver

// bots.db: a bot's Items (what it does for its owner and what it needs from them), their links
// (workers, pull requests, URLs, files, automations) and their events. Item mail owed to a bot is
// an event row marked mail='owed', written in the same transaction as the change that owes it;
// delivery turns it into one orchestration message with a fixed id, so a restart never sends it
// twice (bots_items_mail.go).

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

var botItemsMigrations = []string{
	// 1: items, links, events.
	`CREATE TABLE items (
		uid TEXT PRIMARY KEY,
		number INTEGER NOT NULL UNIQUE,
		owner_bot_id TEXT NOT NULL,
		chat_id TEXT NOT NULL,
		source TEXT NOT NULL,
		made_by TEXT,
		title TEXT NOT NULL,
		description TEXT,
		done_means TEXT,
		status TEXT NOT NULL CHECK(status IN ('planned','working','waiting','needs_you','done','canceled')),
		question_event INTEGER,
		close_note TEXT,
		version INTEGER NOT NULL,
		last_event_id INTEGER NOT NULL,
		last_activity_at INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		closed_at INTEGER,
		snoozed_until INTEGER,
		wait_event INTEGER,
		opened_at INTEGER
	);
	CREATE INDEX idx_items_owner_open ON items(owner_bot_id, status, last_activity_at DESC);
	CREATE INDEX idx_items_waiting ON items(wait_event, uid) WHERE status = 'waiting';
	CREATE TABLE item_links (
		item_uid TEXT NOT NULL,
		kind TEXT NOT NULL CHECK(kind IN ('dispatch','pr','url','file','automation')),
		ref TEXT NOT NULL,
		added_event INTEGER NOT NULL,
		PRIMARY KEY (item_uid, kind, ref)
	);
	CREATE INDEX idx_item_links_ref ON item_links(kind, ref);
	CREATE TABLE item_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		item_uid TEXT NOT NULL,
		kind TEXT NOT NULL,
		actor TEXT NOT NULL,
		body TEXT NOT NULL DEFAULT '{}',
		at INTEGER NOT NULL,
		mail TEXT NOT NULL DEFAULT 'none' CHECK(mail IN ('none','owed','sent'))
	);
	CREATE INDEX idx_item_events_item ON item_events(item_uid, id);
	CREATE INDEX idx_item_events_mail_owed ON item_events(id) WHERE mail = 'owed';`,
	// 2: db_uid, and the owner's list index by number. Safe to run again over a file that has
	// some of it already.
	`-- db_uid names this file, so ids made from its row ids never collide with another bots.db's.
	CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	INSERT OR IGNORE INTO meta(key, value) VALUES ('db_uid', lower(hex(randomblob(8))));
	DROP INDEX IF EXISTS idx_items_owner_open;
	CREATE INDEX IF NOT EXISTS idx_items_owner_number ON items(owner_bot_id, number DESC);`,
	// 3: bot_work, which worker serves which chat (bots_work.go). Safe to run again.
	`CREATE TABLE IF NOT EXISTS bot_work (
		dispatch_id TEXT PRIMARY KEY,
		bot_id TEXT NOT NULL,
		chat_id TEXT NOT NULL,
		task_id TEXT,
		item_uid TEXT,
		status TEXT NOT NULL CHECK(status IN ('starting','running','closed')),
		pr_url TEXT,
		pr_checked_at INTEGER,
		created_at INTEGER NOT NULL,
		closed_at INTEGER,
		close_reason TEXT
	);
	CREATE INDEX IF NOT EXISTS idx_bot_work_open_bot ON bot_work(bot_id, created_at DESC) WHERE closed_at IS NULL;
	CREATE INDEX IF NOT EXISTS idx_bot_work_open_chat ON bot_work(chat_id) WHERE closed_at IS NULL;
	CREATE INDEX IF NOT EXISTS idx_bot_work_starting ON bot_work(created_at) WHERE status = 'starting';
	CREATE INDEX IF NOT EXISTS idx_bot_work_closed ON bot_work(bot_id, closed_at DESC) WHERE closed_at IS NOT NULL;`,
	// 4: a bots.db made by the first P5 build (migration 3 without pr_checked_at and its last two
	// indexes) catches up; botItemsGoSteps adds the column.
	`CREATE INDEX IF NOT EXISTS idx_bot_work_starting ON bot_work(created_at) WHERE status = 'starting';
	CREATE INDEX IF NOT EXISTS idx_bot_work_closed ON bot_work(bot_id, closed_at DESC) WHERE closed_at IS NOT NULL;`,
	// 5: GitHub events through gh (P7): each poll's cursor and ETag, the events a rule already
	// took (once per event, or per commit), and the pull request watches' limits.
	`CREATE TABLE IF NOT EXISTS gh_poll_state (
		key TEXT PRIMARY KEY,
		etag TEXT,
		last_modified TEXT,
		since INTEGER NOT NULL,
		state TEXT,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS bot_event_seen (
		automation_id TEXT NOT NULL,
		rule_id TEXT NOT NULL,
		event_key TEXT NOT NULL,
		seen_at INTEGER NOT NULL,
		PRIMARY KEY (automation_id, rule_id, event_key)
	);
	CREATE INDEX IF NOT EXISTS idx_bot_event_seen_at ON bot_event_seen(seen_at);
	CREATE TABLE IF NOT EXISTS bot_pr_watch (
		bot_id TEXT NOT NULL,
		pr TEXT NOT NULL,
		ci_cycles INTEGER NOT NULL DEFAULT 0,
		comment_wakes INTEGER NOT NULL DEFAULT 0,
		head_sha TEXT,
		human_at INTEGER NOT NULL,
		paused_reason TEXT,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (bot_id, pr)
	);`,
	// 6: local webhooks (P8): hooks (their secrets live in a private file, not here), their recent
	// calls, and refused, over-budget and replayed requests counted per minute.
	`CREATE TABLE IF NOT EXISTS webhooks (
		hook_id TEXT PRIMARY KEY,
		bot_id TEXT NOT NULL,
		automation_id TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_webhooks_bot ON webhooks(bot_id);
	CREATE TABLE IF NOT EXISTS webhook_calls (
		call_id TEXT PRIMARY KEY,
		hook_id TEXT NOT NULL,
		received_at INTEGER NOT NULL,
		state TEXT NOT NULL,
		sample INTEGER NOT NULL DEFAULT 0,
		run_id TEXT,
		reason TEXT,
		body BLOB,
		signature_valid INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_webhook_calls_hook ON webhook_calls(hook_id, received_at DESC);
	CREATE TABLE IF NOT EXISTS webhook_refusals (
		hook_id TEXT NOT NULL,
		minute INTEGER NOT NULL,
		kind TEXT NOT NULL,
		count INTEGER NOT NULL,
		PRIMARY KEY (hook_id, minute, kind)
	);`,
	// 7: bot group chat (P10): groups (Orca's BotGroup record) and their rooms' messages.
	`CREATE TABLE IF NOT EXISTS bot_groups (
		id TEXT PRIMARY KEY,
		record TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		sidebar_order INTEGER
	);
	CREATE TABLE IF NOT EXISTS bot_group_messages (
		id TEXT PRIMARY KEY,
		group_id TEXT NOT NULL,
		thread_id TEXT NOT NULL DEFAULT '',
		sequence INTEGER NOT NULL,
		record TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_bot_group_messages_room ON bot_group_messages(group_id, thread_id, sequence);`,
	// 8: look around (P12): suggestions for Up next, and each bot's look state.
	`CREATE TABLE IF NOT EXISTS bot_suggestions (
		id TEXT PRIMARY KEY,
		bot_id TEXT NOT NULL,
		title TEXT NOT NULL,
		why TEXT NOT NULL,
		ask TEXT NOT NULL,
		link TEXT,
		source TEXT,
		created_at INTEGER NOT NULL,
		state TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','started','dismissed')),
		run_session TEXT,
		acted_at INTEGER
	);
	CREATE INDEX IF NOT EXISTS idx_bot_suggestions_bot ON bot_suggestions(bot_id, state, created_at DESC);
	CREATE TABLE IF NOT EXISTS bot_look_state (
		bot_id TEXT PRIMARY KEY,
		last_looked_at INTEGER,
		took_ms INTEGER,
		running_session TEXT,
		last_session TEXT,
		seen_at INTEGER NOT NULL DEFAULT 0,
		last_slot INTEGER NOT NULL DEFAULT 0,
		error TEXT
	);`,
	// 9: bot tools (P13): a bot's own MCP servers. Their credentials are never here (a private file).
	`CREATE TABLE IF NOT EXISTS bot_tools (
		bot_id TEXT NOT NULL,
		name TEXT NOT NULL,
		kind TEXT NOT NULL CHECK(kind IN ('http','stdio')),
		url TEXT,
		command TEXT,
		needs_sign_in INTEGER NOT NULL DEFAULT 0,
		pending INTEGER NOT NULL DEFAULT 0,
		version INTEGER NOT NULL DEFAULT 1,
		added_at INTEGER NOT NULL,
		PRIMARY KEY (bot_id, name)
	);`,
	// 10: each look around that started (when, scheduled or asked for, and whether it failed): the
	// daily limits and the run of failures that turns a bot's Look around off count these.
	`CREATE TABLE IF NOT EXISTS bot_look_runs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bot_id TEXT NOT NULL,
		started_at INTEGER NOT NULL,
		kind TEXT NOT NULL CHECK(kind IN ('slot','now')),
		failed INTEGER
	);
	CREATE INDEX IF NOT EXISTS idx_bot_look_runs_bot ON bot_look_runs(bot_id, started_at DESC);`,
	// 11: why a look was skipped, apart from the error of a look that ran (its column is added by
	// the Go step of the same index, only when missing).
	`CREATE TABLE IF NOT EXISTS bot_look_state (bot_id TEXT PRIMARY KEY);`,
	// 12: the owner's Activity cursors and bounded, oldest-first item marks, in this file's event space.
	`CREATE TABLE IF NOT EXISTS bot_item_activity (
		bot_id TEXT PRIMARY KEY,
		seen INTEGER NOT NULL,
		cleared INTEGER NOT NULL,
		marks TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_items_needs_you ON items(owner_bot_id) WHERE status = 'needs_you';`,
	// 13: claim each run resend once, including across restarts.
	`CREATE TABLE IF NOT EXISTS bot_run_resends (
		run_id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		claimed_at INTEGER NOT NULL
	);`,
}

// botItemsGoSteps run with the migration of the same index, in its transaction, for what SQLite
// can't say conditionally (ADD COLUMN only when missing).
var botItemsGoSteps = map[int]func(ctx context.Context, tx *sql.Tx) error{
	10: func(ctx context.Context, tx *sql.Tx) error {
		has, err := sqliteHasColumn(ctx, tx, "bot_look_state", "notice")
		if err != nil || has {
			return err
		}
		_, err = tx.ExecContext(ctx, `ALTER TABLE bot_look_state ADD COLUMN notice TEXT`)
		return err
	},
	3: func(ctx context.Context, tx *sql.Tx) error {
		has, err := sqliteHasColumn(ctx, tx, "bot_work", "pr_checked_at")
		if err != nil || has {
			return err
		}
		_, err = tx.ExecContext(ctx, `ALTER TABLE bot_work ADD COLUMN pr_checked_at INTEGER`)
		return err
	},
}

func sqliteHasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

type botItemsPool struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
}

func (p *botItemsPool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closeLocked()
}

func (p *botItemsPool) closeLocked() error {
	if p.db == nil {
		return nil
	}
	db := p.db
	p.db, p.path = nil, ""
	return db.Close()
}

// botItemsDB is the active profile's bots.db, opened (and migrated) on first use. One writer
// connection: every write is a short transaction, so serializing them costs nothing.
func (s *runtimeServer) botItemsDB() (*sql.DB, error) {
	if s.catalog.state == nil {
		return nil, errBotsStoreUnavailable
	}
	p := &s.catalog.state.botItems
	p.mu.Lock()
	defer p.mu.Unlock()
	// Resolve the store under the pool lock. Once the catalog detaches its
	// store, a concurrent opener cannot recreate a handle after Close.
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(root), "bots.db")
	if p.db != nil && p.path == path {
		return p.db, nil
	}
	if err := p.closeLocked(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// BEGIN IMMEDIATE: a write transaction takes the write lock at its start.
	db, err := sql.Open("sqlite", profile.SQLiteWriterURI(path)+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrateBotItems(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, err
	}
	p.db, p.path = db, path
	return db, nil
}

func migrateBotItems(ctx context.Context, db *sql.DB) error {
	for {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var version int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			_ = tx.Rollback()
			return err
		}
		if version > len(botItemsMigrations) {
			_ = tx.Rollback()
			return fmt.Errorf("bots.db is from a newer GOrca (version %d)", version)
		}
		if version == len(botItemsMigrations) {
			return tx.Rollback()
		}
		if step := botItemsGoSteps[version]; step != nil {
			if err := step(ctx, tx); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("bots.db migration %d: %w", version+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx, botItemsMigrations[version]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("bots.db migration %d: %w", version+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
}

// botItemsDBUID names a bots.db (meta.db_uid). Callers pass the handle they read from, so the
// name always belongs to that file; "" means it could not be read.
func botItemsDBUID(ctx context.Context, db *sql.DB) string {
	var uid string
	if err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'db_uid'`).Scan(&uid); err != nil {
		return ""
	}
	return uid
}
