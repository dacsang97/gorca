package orcadserver

// Items: what a bot is doing for its owner and what it needs from them. A bot keeps its own items
// from its chats (bots.items.*, proven by the chat's tool token); its owner reads and answers them
// (bots.items.owner.*, refused from a bot's chat). Each change is an event; an owner's change also
// owes the bot item mail, recorded in the same transaction (bots_items_mail.go).
//
// Lock order: itemsMu is taken alone. Never hold it while taking botsMu, a turn mutex or the
// orchestration hub's lock; mail is sent after the transaction commits and the lock is released.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Caps; variables so tests can lower them.
var (
	itemOpenMax      = 500  // open items per bot
	itemEventsMax    = 1000 // events per item
	itemLinksPerCall = 20
	itemLinksMax     = 100 // links per item
	itemEventsPage   = 100
)

const (
	itemTitleMax     = 200
	itemTextMax      = 64 << 10
	itemAsksMax      = 5
	itemOptionsMax   = 6
	itemListDefault  = 50
	itemListMax      = 200
	itemCheckBackAge = 3 * 24 * time.Hour
)

var itemStatuses = map[string]string{
	"planned": "planned", "working": "working", "in-progress": "working", "waiting": "waiting",
	"needs-you": "needs_you", "needs_you": "needs_you", "done": "done", "canceled": "canceled", "cancelled": "canceled",
}

type botItem struct {
	UID, OwnerBotID, ChatID, Source, Title, Status string
	MadeBy, Description, DoneMeans, CloseNote      sql.NullString
	Number, Version, LastEventID                   int64
	LastActivityAt, CreatedAt, UpdatedAt           int64
	QuestionEvent, ClosedAt, SnoozedUntil          sql.NullInt64
	WaitEvent, OpenedAt                            sql.NullInt64
}

const itemColumns = `uid, number, owner_bot_id, chat_id, source, made_by, title, description, done_means, status,
	question_event, close_note, version, last_event_id, last_activity_at, created_at, updated_at, closed_at,
	snoozed_until, wait_event, opened_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanItem(r rowScanner) (botItem, error) {
	var it botItem
	err := r.Scan(&it.UID, &it.Number, &it.OwnerBotID, &it.ChatID, &it.Source, &it.MadeBy, &it.Title,
		&it.Description, &it.DoneMeans, &it.Status, &it.QuestionEvent, &it.CloseNote, &it.Version,
		&it.LastEventID, &it.LastActivityAt, &it.CreatedAt, &it.UpdatedAt, &it.ClosedAt,
		&it.SnoozedUntil, &it.WaitEvent, &it.OpenedAt)
	return it, err
}

type itemActor struct {
	Kind      string `json:"kind"` // bot | owner | orca | agent
	BotID     string `json:"botId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	From      string `json:"from,omitempty"`
	Why       string `json:"why,omitempty"`
	// Via: how the owner reached Orca ("app" for a paired device, "local" for this computer).
	Via string `json:"via,omitempty"`
}

type itemAsk struct {
	Text        string   `json:"text"`
	Options     []string `json:"options,omitempty"`
	Recommended int      `json:"recommended,omitempty"` // 1-based option, 0 for none
}

type itemEventRow struct {
	ID    int64           `json:"id"`
	Kind  string          `json:"kind"`
	Actor itemActor       `json:"actor"`
	Body  json.RawMessage `json:"body"`
	At    int64           `json:"at"`
}

// ---------- transactions ----------

// itemTx runs fn in one write transaction under itemsMu. bots.db has a single connection, so fn
// must use tx only: a db.* call inside it would wait for the connection the transaction holds.
func (s *runtimeServer) itemTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	s.itemsMu.Lock()
	defer s.itemsMu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func loadItemTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, ref string,
) (botItem, error) {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "item:")
	ref = strings.TrimPrefix(ref, "#")
	var row *sql.Row
	if n, err := strconv.ParseInt(ref, 10, 64); err == nil {
		row = q.QueryRowContext(ctx, `SELECT `+itemColumns+` FROM items WHERE number = ?`, n)
	} else {
		row = q.QueryRowContext(ctx, `SELECT `+itemColumns+` FROM items WHERE uid = ?`, ref)
	}
	it, err := scanItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return it, botErr("not_found", "No item "+ref)
	}
	return it, err
}

// addItemEventTx records an event and bumps the item's version and activity. owed marks it as
// item mail the item's bot has not had yet.
func addItemEventTx(ctx context.Context, tx *sql.Tx, it *botItem, kind string, actor itemActor, body any, owed bool) (int64, error) {
	// The cap only stops a bot (or an agent writing to it) piling more onto a full item. Closing it,
	// the owner's events and Orca's own check-backs always go through, so a full item can still end.
	if itemEventCapped(kind, actor) {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_events WHERE item_uid = ?`, it.UID).Scan(&n); err != nil {
			return 0, err
		}
		if n >= itemEventsMax {
			return 0, botErr("item_full", fmt.Sprintf("Item %d has %d events; close it and start a new one", it.Number, itemEventsMax))
		}
	}
	a, _ := json.Marshal(actor)
	b, _ := json.Marshal(body)
	mail := "none"
	if owed {
		mail = "owed"
	}
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `INSERT INTO item_events(item_uid, kind, actor, body, at, mail) VALUES(?,?,?,?,?,?)`,
		it.UID, kind, string(a), string(b), now, mail)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	it.Version++
	it.LastEventID = id
	it.LastActivityAt, it.UpdatedAt = now, now
	_, err = tx.ExecContext(ctx, `UPDATE items SET version = ?, last_event_id = ?, last_activity_at = ?, updated_at = ? WHERE uid = ?`,
		it.Version, id, now, now, it.UID)
	return id, err
}

// itemEventCapped reports whether itemEventsMax applies to this event.
func itemEventCapped(kind string, actor itemActor) bool {
	if kind == "closed" {
		return false
	}
	switch actor.Kind {
	case "owner", "orca":
		return false
	}
	return true
}

func setItemStatusTx(ctx context.Context, tx *sql.Tx, it *botItem, status string) error {
	it.Status = status
	_, err := tx.ExecContext(ctx, `UPDATE items SET status = ? WHERE uid = ?`, status, it.UID)
	return err
}

// ---------- views ----------

func (s *runtimeServer) itemView(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, it botItem, withEvents bool, after int64,
) map[string]any {
	v := map[string]any{
		"uid": it.UID, "number": it.Number, "botId": it.OwnerBotID, "chatId": it.ChatID, "source": it.Source,
		"title": it.Title, "description": it.Description.String, "doneMeans": it.DoneMeans.String,
		"status": it.Status, "version": it.Version, "lastActivityAt": it.LastActivityAt,
		"createdAt": it.CreatedAt, "updatedAt": it.UpdatedAt, "linkAs": fmt.Sprintf("item:%d", it.Number),
		"links": []any{}, "questions": []any{},
	}
	for k, n := range map[string]sql.NullInt64{"closedAt": it.ClosedAt, "snoozedUntil": it.SnoozedUntil, "openedAt": it.OpenedAt} {
		if n.Valid {
			v[k] = n.Int64
		} else {
			v[k] = nil
		}
	}
	if it.CloseNote.Valid {
		v["closeNote"] = it.CloseNote.String
	}
	if rows, err := q.QueryContext(ctx, `SELECT kind, ref FROM item_links WHERE item_uid = ? ORDER BY added_event`, it.UID); err == nil {
		var links []any
		for rows.Next() {
			var kind, ref string
			if rows.Scan(&kind, &ref) == nil {
				links = append(links, map[string]any{"kind": kind, "ref": ref})
			}
		}
		_ = rows.Close()
		if links != nil {
			v["links"] = links
		}
	}
	if it.Status == "needs_you" && it.QuestionEvent.Valid {
		var body string
		if q.QueryRowContext(ctx, `SELECT body FROM item_events WHERE id = ?`, it.QuestionEvent.Int64).Scan(&body) == nil {
			var b struct {
				Asks []itemAsk `json:"asks"`
			}
			if json.Unmarshal([]byte(body), &b) == nil && len(b.Asks) > 0 {
				v["questions"] = b.Asks
				v["questionEvent"] = it.QuestionEvent.Int64
			}
		}
	}
	if it.Status == "waiting" && it.WaitEvent.Valid {
		var body string
		if q.QueryRowContext(ctx, `SELECT body FROM item_events WHERE id = ?`, it.WaitEvent.Int64).Scan(&body) == nil {
			var b struct {
				Note string `json:"note"`
			}
			_ = json.Unmarshal([]byte(body), &b)
			v["waitingOn"] = b.Note
		}
	}
	if withEvents {
		v["stale"] = itemIsStale(it, s.itemStaleDays(ctx))
	}
	if withEvents {
		events := []itemEventRow{}
		if rows, err := q.QueryContext(ctx, `SELECT id, kind, actor, body, at FROM item_events WHERE item_uid = ? AND id > ? ORDER BY id LIMIT ?`, it.UID, after, itemEventsPage+1); err == nil {
			for rows.Next() {
				var e itemEventRow
				var actor, body string
				if rows.Scan(&e.ID, &e.Kind, &actor, &body, &e.At) == nil {
					_ = json.Unmarshal([]byte(actor), &e.Actor)
					e.Body = json.RawMessage(body)
					events = append(events, e)
				}
			}
			_ = rows.Close()
		}
		v["nextEventsAfter"] = nil
		if len(events) > itemEventsPage {
			events = events[:itemEventsPage]
			v["nextEventsAfter"] = events[len(events)-1].ID
		}
		v["events"] = events
	}
	return v
}

// itemStaleDays reads each bot's itemsStale once (default 7, "never" = -1).
func (s *runtimeServer) itemStaleDays(ctx context.Context) map[string]int {
	out := map[string]int{}
	bots, err := s.readBots(ctx)
	if err != nil {
		return out
	}
	for _, b := range bots {
		days := 7
		switch v := b["itemsStale"].(type) {
		case float64:
			days = int(v)
		case string:
			if v == "never" {
				days = -1
			}
		}
		out[botString(b, "id")] = days
	}
	return out
}

// itemIsStale: a planned item untouched for its bot's itemsStale days.
func itemIsStale(it botItem, days map[string]int) bool {
	d, ok := days[it.OwnerBotID]
	if !ok {
		d = 7
	}
	if it.Status != "planned" || d < 0 {
		return false
	}
	return time.Since(time.UnixMilli(it.LastActivityAt)) > time.Duration(d)*24*time.Hour
}

// itemLinksFor reads the links of a page of items in one query.
func itemLinksFor(ctx context.Context, db *sql.DB, items []botItem) map[string][]any {
	out := map[string][]any{}
	if len(items) == 0 {
		return out
	}
	args := make([]any, 0, len(items))
	marks := make([]string, 0, len(items))
	for _, it := range items {
		args = append(args, it.UID)
		marks = append(marks, "?")
		out[it.UID] = []any{}
	}
	rows, err := db.QueryContext(ctx, `SELECT item_uid, kind, ref FROM item_links WHERE item_uid IN (`+strings.Join(marks, ",")+`) ORDER BY added_event`, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var uid, kind, ref string
		if rows.Scan(&uid, &kind, &ref) == nil {
			out[uid] = append(out[uid], map[string]any{"kind": kind, "ref": ref})
		}
	}
	return out
}

// ---------- who is calling ----------

// itemCallerBot is the bot (and chat) a bots.items.* call comes from, by its tool token only.
func (s *runtimeServer) itemCallerBot(raw json.RawMessage) (string, string, error) {
	var p struct {
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	botID, sid := s.botOfCallerToken(p.CallerToolToken)
	if botID == "" {
		return "", "", botErr("forbidden", "Bot items are kept from a bot's own chat; owners use the owner methods")
	}
	return botID, sid, nil
}

// itemOwnerCall refuses owner methods from a bot's chat, from any agent session, and from a
// worker's terminal: a bot never answers its own questions. It returns how the owner reached
// Orca: "app" for a paired device (Orca knows who that is), "local" for this computer's socket,
// where the owner is only "not a bot or worker Orca can see" (a sure owner identity comes with
// the bots UI phase).
func (s *runtimeServer) itemOwnerCall(ctx context.Context, raw json.RawMessage) (string, error) {
	var p struct {
		CallerToolToken      string `json:"callerToolToken"`
		CallerInAgentSession bool   `json:"callerInAgentSession"`
		CallerTerminal       string `json:"callerTerminal"`
		CallerTerminalToken  string `json:"callerTerminalToken"`
	}
	_ = json.Unmarshal(raw, &p)
	if strings.TrimSpace(p.CallerToolToken) != "" || p.CallerInAgentSession {
		return "", botErr("forbidden", "Only the owner may do this, not an agent")
	}
	if term := s.verifiedTerminal(ctx, p.CallerTerminal, p.CallerTerminalToken); term != "" && s.orchestration != nil {
		h := s.orchestration
		h.mu.Lock()
		w := h.workerLocked(term)
		isWorker := w != nil && w.TerminalHandle == term
		h.mu.Unlock()
		if isWorker {
			return "", botErr("forbidden", "Only the owner may do this, not a worker")
		}
	}
	if rpcPrincipalOf(ctx) != nil {
		return "app", nil
	}
	return "local", nil
}

// ---------- parsing ----------

type itemParams struct {
	ID              string `json:"id"`
	Item            any    `json:"item"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	DoneMeans       string `json:"doneMeans"`
	Status          string `json:"status"`
	Comment         string `json:"comment"`
	Text            string `json:"text"`
	Note            string `json:"note"`
	Reason          string `json:"reason"`
	Chat            string `json:"chat"`
	ExpectedVersion any    `json:"expectedVersion"`
	Ask             any    `json:"ask"`
	Option          any    `json:"option"`
	Recommended     any    `json:"recommended"`
	File            any    `json:"file"`
	Link            any    `json:"link"`
	Ref             any    `json:"ref"`
	All             bool   `json:"all"`
	Here            bool   `json:"here"`
	Limit           int    `json:"limit"`
	Cursor          any    `json:"cursor"`
	After           any    `json:"after"`
}

func (p itemParams) ref() string {
	if p.ID != "" {
		return p.ID
	}
	switch v := p.Item.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatInt(int64(v), 10)
	}
	return ""
}

func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func intValue64(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n, err == nil
	}
	return 0, false
}

func checkItemText(field, s string, max int) error {
	if len(s) > max {
		return botErr("invalid_argument", fmt.Sprintf("--%s is too long", field))
	}
	return nil
}

var prURLText = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+/?$`)

// parseItemLink turns a --ref into a link: dispatch:<id>, automation:<id>, a pull request URL,
// another http(s) URL, or an absolute path to an existing file.
func parseItemLink(ref string) (string, string, error) {
	ref = strings.TrimSpace(ref)
	switch {
	case strings.HasPrefix(ref, "dispatch:"):
		return "dispatch", strings.TrimPrefix(ref, "dispatch:"), nil
	case strings.HasPrefix(ref, "automation:"):
		return "automation", strings.TrimPrefix(ref, "automation:"), nil
	case strings.HasPrefix(ref, "chat:"):
		return "chat", strings.TrimPrefix(ref, "chat:"), nil
	case strings.HasPrefix(ref, "worktree:"):
		return "worktree", strings.TrimPrefix(ref, "worktree:"), nil
	case prURLText.MatchString(ref):
		return "pr", strings.TrimSuffix(ref, "/"), nil
	case strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://"):
		if u, err := url.Parse(ref); err == nil && u.Host != "" {
			return "url", ref, nil
		}
	case filepath.IsAbs(ref):
		if st, err := os.Stat(ref); err == nil && st.Mode().IsRegular() {
			return "file", filepath.Clean(ref), nil
		}
		return "", "", botErr("invalid_argument", "No such file: "+ref)
	}
	return "", "", botErr("invalid_argument", "A link is dispatch:<id>, automation:<id>, a URL, or an absolute file path: "+ref)
}

func addItemLinkTx(ctx context.Context, tx *sql.Tx, it *botItem, kind, ref string, actor itemActor) error {
	var n int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_links WHERE item_uid = ? AND kind = ? AND ref = ?`, it.UID, kind, ref).Scan(&n)
	if n > 0 {
		return nil
	}
	var total int
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_links WHERE item_uid = ?`, it.UID).Scan(&total)
	if total >= itemLinksMax {
		return botErr("item_full", fmt.Sprintf("Item %d already has %d links", it.Number, itemLinksMax))
	}
	id, err := addItemEventTx(ctx, tx, it, "linked", actor, map[string]any{"kind": kind, "ref": ref}, false)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO item_links(item_uid, kind, ref, added_event) VALUES(?,?,?,?)`, it.UID, kind, ref, id)
	return err
}

// ---------- the bot's own methods ----------

func (s *runtimeServer) itemsAdd(ctx context.Context, raw json.RawMessage) (any, error) {
	botID, sid, err := s.itemCallerBot(raw)
	if err != nil {
		return nil, err
	}
	var p itemParams
	_ = json.Unmarshal(raw, &p)
	title := strings.TrimSpace(p.Title)
	if title == "" || strings.ContainsAny(title, "\r\n") || len([]rune(title)) > itemTitleMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("--title is one line of at most %d characters", itemTitleMax))
	}
	for f, v := range map[string]string{"description": p.Description, "done-means": p.DoneMeans} {
		if err := checkItemText(f, v, itemTextMax); err != nil {
			return nil, err
		}
	}
	status := "planned"
	if p.Status != "" {
		status = itemStatuses[p.Status]
		if status != "planned" && status != "working" {
			return nil, botErr("invalid_argument", "A new item starts planned or working")
		}
	}
	chat := sid
	if c := strings.TrimSpace(p.Chat); c != "" && c != "here" {
		if s.botOfChat(c) != botID {
			return nil, botErr("invalid_argument", "--chat must be one of this bot's chats")
		}
		chat = c
	}
	if len(stringList(p.Link)) > itemLinksPerCall {
		return nil, botErr("invalid_argument", fmt.Sprintf("At most %d links at once", itemLinksPerCall))
	}
	var links [][2]string
	for _, ref := range stringList(p.Link) {
		kind, r, err := parseItemLink(ref)
		if err != nil {
			return nil, err
		}
		links = append(links, [2]string{kind, r})
	}
	actor := itemActor{Kind: "bot", BotID: botID, SessionID: sid}
	var it botItem
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		var open int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE owner_bot_id = ? AND status NOT IN ('done','canceled')`, botID).Scan(&open)
		if open >= itemOpenMax {
			return botErr("items_limit", fmt.Sprintf("This bot has %d open items; close some first", itemOpenMax))
		}
		var next int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM items`).Scan(&next); err != nil {
			return err
		}
		u, _ := orcad.NewUUIDv4()
		now := time.Now().UnixMilli()
		it = botItem{
			UID: u, Number: next, OwnerBotID: botID, ChatID: chat, Source: "chat", Title: title, Status: status,
			Description: sql.NullString{String: p.Description, Valid: p.Description != ""},
			DoneMeans:   sql.NullString{String: p.DoneMeans, Valid: p.DoneMeans != ""},
			MadeBy:      sql.NullString{String: sid, Valid: true}, CreatedAt: now, UpdatedAt: now, LastActivityAt: now,
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO items(uid, number, owner_bot_id, chat_id, source, made_by, title, description, done_means, status, version, last_event_id, last_activity_at, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,0,0,?,?,?)`, it.UID, it.Number, botID, chat, it.Source, it.MadeBy, title, it.Description, it.DoneMeans, status, now, now, now); err != nil {
			return err
		}
		if _, err := addItemEventTx(ctx, tx, &it, "created", actor, map[string]any{"status": status}, false); err != nil {
			return err
		}
		for _, l := range links {
			if err := addItemLinkTx(ctx, tx, &it, l[0], l[1], actor); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.itemShowView(ctx, it.UID, false, 0)
}

func (s *runtimeServer) itemShowView(ctx context.Context, ref string, events bool, after int64) (any, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	it, err := loadItemTx(ctx, db, ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"item": s.itemView(ctx, db, it, events, after)}, nil
}

func (s *runtimeServer) itemsList(ctx context.Context, botID, chat string, p itemParams) (any, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + itemColumns + ` FROM items WHERE owner_bot_id = ?`
	args := []any{botID}
	if !p.All {
		query += ` AND status NOT IN ('done','canceled')`
	}
	if st := itemStatuses[p.Status]; st != "" {
		query += ` AND status = ?`
		args = append(args, st)
	}
	if chat != "" {
		query += ` AND chat_id = ?`
		args = append(args, chat)
	}
	if c, ok := intValue64(p.Cursor); ok && c > 0 {
		query += ` AND number < ?`
		args = append(args, c)
	}
	limit := p.Limit
	if limit <= 0 || limit > itemListMax {
		limit = itemListDefault
	}
	query += ` ORDER BY number DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var items []botItem
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	_ = rows.Close()
	out := map[string]any{"items": []any{}, "nextCursor": nil}
	if len(items) > limit {
		items = items[:limit]
		out["nextCursor"] = items[len(items)-1].Number
	}
	views := make([]any, 0, len(items))
	staleDays := s.itemStaleDays(ctx)
	links := itemLinksFor(ctx, db, items)
	for _, it := range items {
		v := s.itemView(ctx, db, it, false, 0)
		v["links"] = links[it.UID]
		v["stale"] = itemIsStale(it, staleDays)
		views = append(views, v)
	}
	out["items"] = views
	return out, nil
}

// itemsSet changes an item of the calling bot: status (with asks or a wait note), a comment,
// title, description or done-means. The bot's own changes owe it no mail.
func (s *runtimeServer) itemsSet(ctx context.Context, raw json.RawMessage) (any, error) {
	botID, sid, err := s.itemCallerBot(raw)
	if err != nil {
		return nil, err
	}
	var p itemParams
	_ = json.Unmarshal(raw, &p)
	status := ""
	if p.Status != "" {
		status = itemStatuses[p.Status]
		if status == "" || status == "done" || status == "canceled" {
			return nil, botErr("invalid_argument", "--status is planned, working, waiting or needs-you; close with bot item done or cancel")
		}
	}
	asks, err := parseItemAsks(stringList(p.Ask), stringList(p.Option), stringList(p.Recommended))
	if err != nil {
		return nil, err
	}
	if len(asks) > 0 && status == "" {
		status = "needs_you"
	}
	if len(asks) > 0 && status != "needs_you" {
		return nil, botErr("invalid_argument", "--ask goes with --status needs-you")
	}
	if status == "waiting" && strings.TrimSpace(p.Note) == "" {
		return nil, botErr("invalid_argument", "--status waiting needs --note saying what it waits on")
	}
	if p.Title != "" && (strings.ContainsAny(p.Title, "\r\n") || len([]rune(p.Title)) > itemTitleMax) {
		return nil, botErr("invalid_argument", fmt.Sprintf("--title is one line of at most %d characters", itemTitleMax))
	}
	for f, v := range map[string]string{"comment": p.Comment, "note": p.Note, "description": p.Description, "done-means": p.DoneMeans} {
		if err := checkItemText(f, v, itemTextMax); err != nil {
			return nil, err
		}
	}
	files, err := itemFiles(p.File)
	if err != nil {
		return nil, err
	}
	actor := itemActor{Kind: "bot", BotID: botID, SessionID: sid}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		if it.OwnerBotID != botID {
			return botErr("forbidden", "Only the bot that owns an item changes it; comment on another bot's item through a handoff")
		}
		if it.Status == "done" || it.Status == "canceled" {
			return botErr("item_closed", "This item is closed")
		}
		if want, ok := intValue64(p.ExpectedVersion); ok && want != it.Version {
			return botErr("item_version_changed", fmt.Sprintf("Item %d changed (now version %d); read it again with bot item show", it.Number, it.Version))
		}
		uid = it.UID
		for _, f := range [][2]string{{"title", p.Title}, {"description", p.Description}, {"done_means", p.DoneMeans}} {
			col, v := f[0], f[1]
			if v == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE items SET `+col+` = ? WHERE uid = ?`, v, it.UID); err != nil {
				return err
			}
			if _, err := addItemEventTx(ctx, tx, &it, "edited", actor, map[string]any{"field": col}, false); err != nil {
				return err
			}
		}
		if strings.TrimSpace(p.Comment) != "" || len(files) > 0 {
			if _, err := addItemEventTx(ctx, tx, &it, "commented", actor, map[string]any{"text": p.Comment, "files": files}, false); err != nil {
				return err
			}
		}
		if status != "" {
			body := map[string]any{"from": it.Status, "to": status}
			if p.Note != "" {
				body["note"] = p.Note
			}
			if len(asks) > 0 {
				body["asks"] = asks
			}
			ev, err := addItemEventTx(ctx, tx, &it, "status", actor, body, false)
			if err != nil {
				return err
			}
			if err := setItemStatusTx(ctx, tx, &it, status); err != nil {
				return err
			}
			waitEvent := sql.NullInt64{}
			if status == "waiting" {
				waitEvent = sql.NullInt64{Int64: ev, Valid: true}
			}
			questionEvent := it.QuestionEvent
			if status != "needs_you" {
				questionEvent = sql.NullInt64{}
			} else if len(asks) > 0 {
				questionEvent = sql.NullInt64{Int64: ev, Valid: true} // a new set replaces earlier ones
			}
			if _, err := tx.ExecContext(ctx, `UPDATE items SET wait_event = ?, question_event = ? WHERE uid = ?`, waitEvent, questionEvent, it.UID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.itemShowView(ctx, uid, false, 0)
}

// parseItemAsks: one --ask with its --option choices (and --recommended n), or several --ask
// with no options. Mixed several asks and options cannot be told apart from flags, so it is refused.
func parseItemAsks(asks, options, recommended []string) ([]itemAsk, error) {
	if len(asks) == 0 {
		if len(options) > 0 || len(recommended) > 0 {
			return nil, botErr("invalid_argument", "--option and --recommended go with an --ask")
		}
		return nil, nil
	}
	if len(asks) > itemAsksMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("At most %d --ask at once", itemAsksMax))
	}
	if len(asks) > 1 && (len(options) > 0 || len(recommended) > 0) {
		return nil, botErr("invalid_argument", "Give --option choices with a single --ask; ask the others in their own set")
	}
	if len(options) > itemOptionsMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("At most %d --option", itemOptionsMax))
	}
	out := make([]itemAsk, 0, len(asks))
	for _, a := range asks {
		a = strings.TrimSpace(a)
		if strings.ContainsAny(a, "\r\n") || len([]rune(a)) > 140 {
			return nil, botErr("invalid_argument", "--ask is one line under 140 characters")
		}
		out = append(out, itemAsk{Text: a})
	}
	for _, o := range options {
		if strings.ContainsAny(o, "\r\n") || len([]rune(o)) > 120 {
			return nil, botErr("invalid_argument", "--option is one line under 120 characters")
		}
	}
	out[0].Options = options
	if len(recommended) > 0 {
		n, err := strconv.Atoi(recommended[0])
		if err != nil || n < 1 || n > len(options) {
			return nil, botErr("invalid_argument", "--recommended is the number of one of the --option choices")
		}
		out[0].Recommended = n
	}
	return out, nil
}

func itemFiles(v any) ([]string, error) {
	var out []string
	for _, f := range stringList(v) {
		if !filepath.IsAbs(f) {
			return nil, botErr("invalid_argument", "--file takes an absolute path: "+f)
		}
		if st, err := os.Stat(f); err != nil || !st.Mode().IsRegular() {
			return nil, botErr("invalid_argument", "No such file: "+f)
		}
		out = append(out, filepath.Clean(f))
	}
	return out, nil
}

func (s *runtimeServer) itemsComment(ctx context.Context, raw json.RawMessage) (any, error) {
	botID, sid, err := s.itemCallerBot(raw)
	if err != nil {
		return nil, err
	}
	var p itemParams
	_ = json.Unmarshal(raw, &p)
	files, err := itemFiles(p.File)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Text) == "" && len(files) == 0 {
		return nil, botErr("invalid_argument", "--text (or --file) is required")
	}
	if err := checkItemText("text", p.Text, itemTextMax); err != nil {
		return nil, err
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		if it.OwnerBotID != botID {
			return botErr("forbidden", "Comment on your own items; ask another bot with a handoff")
		}
		uid = it.UID
		_, err = addItemEventTx(ctx, tx, &it, "commented", itemActor{Kind: "bot", BotID: botID, SessionID: sid}, map[string]any{"text": p.Text, "files": files}, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.itemShowView(ctx, uid, false, 0)
}

// itemPROpen reports a linked pull request's state; tests replace it. "" means unknown.
var itemPROpen = func(ctx context.Context, prURL string) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := runGH(ctx, "pr", "view", prURL, "--json", "state", "--jq", ".state")
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(out))
}

// closeGuard refuses to close an item with live work linked: a running worker or an open pull
// request (a state it cannot read does not block). It reads the links in a short query and
// checks workers and pull requests with no lock held.
func (s *runtimeServer) closeGuard(ctx context.Context, it botItem) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT kind, ref FROM item_links WHERE item_uid = ? AND kind IN ('dispatch','pr')`, it.UID)
	if err != nil {
		return err
	}
	var links [][2]string
	for rows.Next() {
		var k, r string
		if rows.Scan(&k, &r) == nil {
			links = append(links, [2]string{k, r})
		}
	}
	_ = rows.Close()
	for _, l := range links {
		switch l[0] {
		case "dispatch":
			if h := s.orchestration; h != nil {
				h.mu.Lock()
				w := h.workerLocked(l[1])
				running := w != nil && workerStillLive(w.Status)
				h.mu.Unlock()
				if running {
					return botErr("item_has_live_work", fmt.Sprintf("Worker dispatch:%s is still running on item %d; wait for its report", l[1], it.Number))
				}
			}
		case "pr":
			if itemPROpen(ctx, l[1]) == "open" {
				return botErr("item_has_live_work", fmt.Sprintf("Pull request %s on item %d is still open", l[1], it.Number))
			}
		}
	}
	return nil
}

func (s *runtimeServer) itemsClose(ctx context.Context, raw json.RawMessage, status string) (any, error) {
	botID, sid, err := s.itemCallerBot(raw)
	if err != nil {
		return nil, err
	}
	var p itemParams
	_ = json.Unmarshal(raw, &p)
	note := firstNonempty(p.Note, p.Reason)
	if status == "canceled" && strings.TrimSpace(note) == "" {
		return nil, botErr("invalid_argument", "bot item cancel needs --reason")
	}
	if err := checkItemText("note", note, itemTextMax); err != nil {
		return nil, err
	}
	// Read, check the linked work with no lock held, then close only if the item did not change.
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	seen, err := loadItemTx(ctx, db, p.ref())
	if err != nil {
		return nil, err
	}
	if seen.OwnerBotID != botID {
		return nil, botErr("forbidden", "You close your own items")
	}
	if seen.Status == "done" || seen.Status == "canceled" {
		return nil, botErr("item_closed", "This item is already closed")
	}
	if err := s.closeGuard(ctx, seen); err != nil {
		return nil, err
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, seen.UID)
		if err != nil {
			return err
		}
		if it.Version != seen.Version {
			return botErr("item_version_changed", fmt.Sprintf("Item %d changed while it was being closed; read it again", it.Number))
		}
		uid = it.UID
		if _, err := addItemEventTx(ctx, tx, &it, "closed", itemActor{Kind: "bot", BotID: botID, SessionID: sid}, map[string]any{"status": status, "note": note}, false); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = ?, closed_at = ?, close_note = ?, question_event = NULL, wait_event = NULL WHERE uid = ?`, status, now, note, it.UID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.journalItemClosed(ctx, uid)
	return s.itemShowView(ctx, uid, false, 0)
}

func (s *runtimeServer) itemsLink(ctx context.Context, raw json.RawMessage) (any, error) {
	var p itemParams
	_ = json.Unmarshal(raw, &p)
	var tok struct {
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &tok)
	// A bot links through its chat's tool token; the owner may link any item without one.
	botID, sid, ownerVia := "", "", ""
	var err error
	if strings.TrimSpace(tok.CallerToolToken) != "" {
		botID, sid, err = s.itemCallerBot(raw)
		if err != nil {
			return nil, err
		}
	} else {
		ownerVia, err = s.itemOwnerCall(ctx, raw)
		if err != nil {
			return nil, err
		}
	}
	refs := stringList(p.Ref)
	if len(refs) == 0 {
		return nil, botErr("invalid_argument", "Name at least one link")
	}
	if len(refs) > itemLinksPerCall {
		return nil, botErr("invalid_argument", fmt.Sprintf("At most %d links at once", itemLinksPerCall))
	}
	var links [][2]string
	for _, r := range refs {
		kind, ref, err := parseItemLink(r)
		if err != nil {
			return nil, err
		}
		links = append(links, [2]string{kind, ref})
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		actor := itemActor{Kind: "owner", Via: ownerVia}
		if botID != "" {
			if it.OwnerBotID != botID {
				return botErr("forbidden", "Link your own items")
			}
			actor = itemActor{Kind: "bot", BotID: botID, SessionID: sid}
		}
		uid = it.UID
		for _, l := range links {
			if err := addItemLinkTx(ctx, tx, &it, l[0], l[1], actor); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.itemShowView(ctx, uid, false, 0)
}

// ---------- the owner's methods ----------

type ownerItemParams struct {
	BotID   string   `json:"botId"`
	Item    any      `json:"item"`
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	All     bool     `json:"all"`
	ChatID  string   `json:"chatId"`
	ChatIDs []string `json:"chatIds"`
	Text    string   `json:"text"`
	Answer  *struct {
		Ask    int    `json:"ask"`
		Option string `json:"option"`
	} `json:"answer"`
	RequestID       string `json:"requestId"`
	Until           any    `json:"until"`
	To              string `json:"to"`
	Limit           int    `json:"limit"`
	ExpectedVersion any    `json:"expectedVersion"`
	QuestionEvent   any    `json:"questionEvent"`
}

func (p ownerItemParams) ref() string {
	return itemParams{ID: p.ID, Item: p.Item}.ref()
}

func (s *runtimeServer) ownerItemsList(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	if p.BotID == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	chat := p.ChatID
	if chat == "" && len(p.ChatIDs) == 1 {
		chat = p.ChatIDs[0]
	}
	return s.itemsList(ctx, p.BotID, chat, itemParams{Status: p.Status, All: p.All, Limit: p.Limit})
}

func (s *runtimeServer) ownerItemsShow(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	return s.itemShowView(ctx, p.ref(), true, 0)
}

// ownerItemsComment: the owner's comment or answer. It owes the bot item mail, and an item that
// asked or waited moves back to working.
func (s *runtimeServer) ownerItemsComment(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	if strings.TrimSpace(p.Text) == "" && p.Answer == nil {
		return nil, botErr("invalid_argument", "A comment or an answer is required")
	}
	if err := checkItemText("text", p.Text, itemTextMax); err != nil {
		return nil, err
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		uid = it.UID
		// The sender's id for this comment: a repeat returns the comment already made.
		if p.RequestID != "" {
			var posted int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_events WHERE item_uid = ? AND kind = 'commented' AND json_extract(actor, '$.kind') = 'owner' AND json_extract(body, '$.requestId') = ?`, it.UID, p.RequestID).Scan(&posted); err != nil {
				return err
			}
			if posted > 0 {
				return nil
			}
		}
		if want, ok := intValue64(p.ExpectedVersion); ok && want != it.Version {
			return botErr("item_version_changed", fmt.Sprintf("Item %d changed; read it again", it.Number))
		}
		if p.Answer != nil {
			// An answer is to the questions on the item now: a newer set replaces what was answered.
			if q, ok := intValue64(p.QuestionEvent); ok && (!it.QuestionEvent.Valid || it.QuestionEvent.Int64 != q) {
				return botErr("item_questions_changed", "The bot asked something new; read the item again")
			}
			if it.Status != "needs_you" || !it.QuestionEvent.Valid {
				return botErr("item_questions_changed", "This item has no open question")
			}
		}
		body := map[string]any{"text": p.Text}
		if p.RequestID != "" {
			body["requestId"] = p.RequestID
		}
		if p.Answer != nil {
			body["answer"] = map[string]any{"ask": p.Answer.Ask, "option": p.Answer.Option}
		}
		if it.Status == "needs_you" || it.Status == "waiting" {
			body["statusTo"] = "working"
			if err := setItemStatusTx(ctx, tx, &it, "working"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE items SET question_event = NULL, wait_event = NULL WHERE uid = ?`, it.UID); err != nil {
				return err
			}
		}
		_, err = addItemEventTx(ctx, tx, &it, "commented", itemActor{Kind: "owner", Via: via}, body, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverOwedItemMail(ctx)
	return s.itemShowView(ctx, uid, false, 0)
}

func (s *runtimeServer) ownerItemsStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	status := itemStatuses[p.Status]
	if status == "" {
		return nil, botErr("invalid_argument", "Unknown status "+p.Status)
	}
	var uid string
	changed := false
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		uid = it.UID
		if it.Status == status {
			return nil
		}
		changed = true
		if _, err := addItemEventTx(ctx, tx, &it, "status", itemActor{Kind: "owner", Via: via}, map[string]any{"from": it.Status, "to": status}, true); err != nil {
			return err
		}
		ev := it.LastEventID
		closed := sql.NullInt64{}
		if status == "done" || status == "canceled" {
			closed = sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}
		}
		waitEvent := sql.NullInt64{}
		if status == "waiting" {
			waitEvent = sql.NullInt64{Int64: ev, Valid: true} // so the check-back can find it
		}
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = ?, closed_at = ?, question_event = NULL, wait_event = ? WHERE uid = ?`, status, closed, waitEvent, it.UID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverOwedItemMail(ctx)
	if changed && (status == "done" || status == "canceled") {
		s.journalItemClosed(ctx, uid)
	}
	return s.itemShowView(ctx, uid, false, 0)
}

func (s *runtimeServer) ownerItemsSnooze(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	until := sql.NullInt64{}
	if n, ok := intValue64(p.Until); ok && n > 0 {
		until = sql.NullInt64{Int64: n, Valid: true}
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		uid = it.UID
		_, err = tx.ExecContext(ctx, `UPDATE items SET snoozed_until = ? WHERE uid = ?`, until, it.UID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.itemShowView(ctx, uid, false, 0)
}

func (s *runtimeServer) ownerItemsOpened(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		uid = it.UID
		_, err = tx.ExecContext(ctx, `UPDATE items SET opened_at = ? WHERE uid = ?`, time.Now().UnixMilli(), it.UID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"opened": true, "uid": uid}, nil
}

// ownerItemsReassign hands an item to another bot: its Home Chat owns it from now, and is told.
func (s *runtimeServer) ownerItemsReassign(ctx context.Context, raw json.RawMessage) (any, error) {
	via, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	_ = via
	var p ownerItemParams
	_ = json.Unmarshal(raw, &p)
	to := s.botIDByName(ctx, firstNonempty(p.To, p.BotID))
	if to == "" {
		return nil, botErr("not_found", "Name an existing bot to hand it to")
	}
	home, _, err := s.ensureBotHomeChat(ctx, to)
	if err != nil {
		return nil, err
	}
	var uid string
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, p.ref())
		if err != nil {
			return err
		}
		uid = it.UID
		from := it.OwnerBotID
		if _, err := tx.ExecContext(ctx, `UPDATE items SET owner_bot_id = ?, chat_id = ? WHERE uid = ?`, to, home, it.UID); err != nil {
			return err
		}
		it.OwnerBotID, it.ChatID = to, home
		_, err = addItemEventTx(ctx, tx, &it, "reassigned", itemActor{Kind: "owner", Via: via}, map[string]any{"from": from, "to": to}, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverOwedItemMail(ctx)
	return s.itemShowView(ctx, uid, false, 0)
}

// ---------- dispatch ----------

func (s *runtimeServer) dispatchBotItems(ctx context.Context, method string, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var out any
	var err error
	switch method {
	case "bots.items.add":
		out, err = s.itemsAdd(ctx, raw)
	case "bots.items.list":
		var botID, sid string
		if botID, sid, err = s.itemCallerBot(raw); err == nil {
			var p itemParams
			_ = json.Unmarshal(raw, &p)
			chat := ""
			if p.Here || p.Chat == "here" {
				chat = sid
			} else if p.Chat != "" {
				chat = p.Chat
			}
			out, err = s.itemsList(ctx, botID, chat, p)
		}
	case "bots.items.show":
		if _, _, err = s.itemCallerBot(raw); err == nil {
			var p itemParams
			_ = json.Unmarshal(raw, &p)
			after, _ := intValue64(p.After)
			out, err = s.itemShowView(ctx, p.ref(), true, after)
		}
	case "bots.items.set":
		out, err = s.itemsSet(ctx, raw)
	case "bots.items.comment":
		out, err = s.itemsComment(ctx, raw)
	case "bots.items.done":
		out, err = s.itemsClose(ctx, raw, "done")
	case "bots.items.cancel":
		out, err = s.itemsClose(ctx, raw, "canceled")
	case "bots.items.link":
		out, err = s.itemsLink(ctx, raw)
	case "bots.items.reassign":
		out, err = s.itemsReassign(ctx, raw)
	case "bots.items.owner.list":
		out, err = s.ownerItemsList(ctx, raw)
	case "bots.items.owner.show":
		out, err = s.ownerItemsShow(ctx, raw)
	case "bots.items.owner.comment":
		out, err = s.ownerItemsComment(ctx, raw)
	case "bots.items.owner.status":
		out, err = s.ownerItemsStatus(ctx, raw)
	case "bots.items.owner.snooze":
		out, err = s.ownerItemsSnooze(ctx, raw)
	case "bots.items.owner.opened":
		out, err = s.ownerItemsOpened(ctx, raw)
	case "bots.items.owner.reassign":
		out, err = s.ownerItemsReassign(ctx, raw)
	case "bots.items.owner.mark":
		out, err = s.ownerItemsMark(ctx, raw)
	default:
		return nil, nil, false
	}
	if err != nil {
		return nil, botsRPCError(err), true
	}
	return out, nil, true
}

// botItemMethods are the item methods built here; they need bots on like any other bot write.
var botItemMethods = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range []string{
		"add", "list", "show", "set", "comment", "done", "cancel", "link", "reassign",
		"owner.list", "owner.show", "owner.comment", "owner.status", "owner.snooze", "owner.opened", "owner.reassign", "owner.mark",
	} {
		m["bots.items."+k] = true
	}
	return m
}()

// workerStillLive: any worker state but a finished one (starting, running, blocked...) holds an item open.
func workerStillLive(status string) bool {
	switch status {
	case "done", "exited", "closed", "abandoned", "failed", "stopped", "released":
		return false
	}
	return true
}
