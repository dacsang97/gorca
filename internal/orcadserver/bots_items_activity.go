package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Activity belongs to the owner of this profile, not the paired device. A bot's
// bounded list is stored oldest-first so eviction is stable across restarts.
type itemActivityMark struct {
	Seen    int64 `json:"seen,omitempty"`
	Cleared int64 `json:"cleared,omitempty"`
	Unread  int64 `json:"unread,omitempty"`
}

type savedItemMark struct {
	UID string `json:"uid"`
	itemActivityMark
}

type itemActivityState struct {
	seen, cleared int64
	marks         []savedItemMark
}

func (a itemActivityState) byUID() map[string]itemActivityMark {
	out := make(map[string]itemActivityMark, len(a.marks))
	for _, entry := range a.marks {
		out[entry.UID] = entry.itemActivityMark
	}
	return out
}

func activityEvent(id int64) string { return "e" + strconv.FormatInt(id, 10) }

func activityCursor(raw json.RawMessage, field string) (int64, error) {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(value), "e"), 10, 63)
		if err == nil {
			return int64(v), nil
		}
	}
	return 0, botErr("invalid_argument", field+" takes an event id such as e41.")
}

// Older GOrca kept the owner's seen cursor in the bot record. Its value is
// adopted on the first activity write; no lock on the bots store inside itemTx.
func legacyItemSeen(b botRecord) int64 {
	seen, _ := strconv.ParseInt(botString(b, "itemsSeenEventId"), 10, 64)
	return seen
}

func readItemActivity(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, botID string, legacy int64,
) (itemActivityState, error) {
	var a itemActivityState
	var marks []byte
	err := q.QueryRowContext(ctx, `SELECT seen, cleared, marks FROM bot_item_activity WHERE bot_id = ?`, botID).Scan(&a.seen, &a.cleared, &marks)
	if errors.Is(err, sql.ErrNoRows) {
		return itemActivityState{seen: legacy}, nil
	}
	if err == nil {
		err = json.Unmarshal(marks, &a.marks)
	}
	return a, err
}

func (s *runtimeServer) withOwnerItemActivity(ctx context.Context, db *sql.DB, botID string, out map[string]any) (any, error) {
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, botID)
	a, err := readItemActivity(ctx, db, botID, legacyItemSeen(b))
	if err != nil {
		return nil, err
	}
	out["seenEventId"] = activityEvent(a.seen)
	out["clearedThrough"] = activityEvent(a.cleared)
	out["marks"] = a.byUID()
	return out, nil
}

func (s *runtimeServer) updateItemActivity(ctx context.Context, botID string, edit func(*sql.Tx, *itemActivityState) (bool, error)) (itemActivityState, error) {
	var a itemActivityState
	if strings.TrimSpace(botID) == "" {
		return a, botErr("invalid_argument", "Missing bot id")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return a, err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return a, botErr("not_found", "No such bot")
	}
	changed := false
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = readItemActivity(ctx, tx, botID, legacyItemSeen(b))
		if err != nil {
			return err
		}
		changed, err = edit(tx, &a)
		if err != nil || !changed {
			return err
		}
		marks, err := json.Marshal(a.marks)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bot_item_activity(bot_id, seen, cleared, marks) VALUES(?,?,?,?)
			ON CONFLICT(bot_id) DO UPDATE SET seen=excluded.seen, cleared=excluded.cleared, marks=excluded.marks`, botID, a.seen, a.cleared, string(marks))
		return err
	})
	if err == nil && changed {
		s.emitClientEvent(map[string]string{"type": "botsChanged"})
	}
	return a, err
}

func advanceItemCursor(ctx context.Context, tx *sql.Tx, botID string, current *int64, requested int64) (bool, error) {
	if requested <= *current {
		return false, nil
	}
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(last_event_id), 0) FROM items WHERE owner_bot_id = ?`, botID).Scan(&latest); err != nil {
		return false, err
	}
	if next := min(requested, latest); next > *current {
		*current = next
		return true, nil
	}
	return false, nil
}

func (s *runtimeServer) openBotItemActivity(ctx context.Context, botID string, raw json.RawMessage) (any, error) {
	var p struct {
		Seen json.RawMessage `json:"seenEventId"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid seen cursor")
	}
	limit := int64(1<<63 - 1)
	if p.Seen != nil {
		var err error
		limit, err = activityCursor(p.Seen, "seenEventId")
		if err != nil {
			return nil, err
		}
	}
	a, err := s.updateItemActivity(ctx, botID, func(tx *sql.Tx, a *itemActivityState) (bool, error) {
		return advanceItemCursor(ctx, tx, botID, &a.seen, limit)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"opened": true, "seenEventId": activityEvent(a.seen)}, nil
}

// The desktop asks for lightweight Needs you rows alongside its normal sidebar
// refresh. No full item bodies, links, or one-RPC-per-bot fan-out. Only an owner
// can request them. Even an empty mark map tells a client this host syncs marks.
func (s *runtimeServer) projectBotItemActivity(ctx context.Context, out []any, raw json.RawMessage) error {
	if len(out) == 0 {
		return nil
	}
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil
	}
	var p struct {
		Include bool `json:"includeItemActivity"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return botErr("invalid_argument", "Invalid activity request")
	}
	include := p.Include && !isMobileCaller(rpcPrincipalOf(ctx), "")
	byID := make(map[string]botRecord, len(out))
	for _, entry := range out {
		b := entry.(botRecord)
		byID[botString(b, "id")] = b
		b["itemActivityMarks"] = map[string]itemActivityMark{}
		b["itemsSeen"] = legacyItemSeen(b)
		if include {
			b["itemActivity"] = []any{}
		}
		delete(b, "itemsSeenEventId")
	}
	db, present, err := s.botItemsDBIfPresent()
	if err != nil || !present {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT bot_id, seen, cleared, marks FROM bot_item_activity`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a itemActivityState
		var marks []byte
		if err := rows.Scan(&id, &a.seen, &a.cleared, &marks); err != nil {
			return err
		}
		if b := byID[id]; b != nil {
			if err := json.Unmarshal(marks, &a.marks); err != nil {
				return err
			}
			b["itemsSeen"], b["itemsCleared"], b["itemActivityMarks"] = a.seen, a.cleared, a.byUID()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !include {
		return nil
	}
	return projectNeedsYouItems(ctx, db, byID)
}

const othersLastItemEventSQL = `COALESCE((SELECT MAX(id) FROM item_events WHERE item_uid = items.uid AND actor NOT LIKE '%"kind":"owner"%'), 0)`

func projectNeedsYouItems(ctx context.Context, db *sql.DB, bots map[string]botRecord) error {
	rows, err := db.QueryContext(ctx, `SELECT owner_bot_id, uid, number, title, last_activity_at, last_event_id, snoozed_until, `+othersLastItemEventSQL+` FROM items WHERE status = 'needs_you'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var botID, uid, title string
		var number, at, last, others int64
		var snoozed sql.NullInt64
		if err := rows.Scan(&botID, &uid, &number, &title, &at, &last, &snoozed, &others); err != nil {
			return err
		}
		if b := bots[botID]; b != nil {
			items, _ := b["itemActivity"].([]any)
			b["itemActivity"] = append(items, map[string]any{
				"uid": uid, "number": number, "title": title, "lastActivityAt": at, "lastEventId": last,
				"othersLastEventId": others, "snoozedUntil": snoozed.Int64,
			})
		}
	}
	return rows.Err()
}
