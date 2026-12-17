package orcadserver

// Held asks (phase 8): a request for a bot whose paired host is offline is held on this computer
// for up to one day (Orca's cloud relay holds requests for up to a day while the computer sleeps).
// The queue is bounded: payloads are at most 64 KiB, TTL is clamped to 24h, expired rows are never
// delivered, and delivery happens when the host returns (a peer ask succeeds or the owner/the
// desktop reconnects). The state is visible through the owners-only `bots.heldAsks` RPC.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	botHeldAskTTL          = 24 * time.Hour
	botHeldAskMaxPayload   = 64 << 10
	botHeldAskKindGroupAsk = "group_ask"
)

type botHeldAsk struct {
	RequestID   string `json:"requestId"`
	HostID      string `json:"hostId"`
	BotID       string `json:"botId"`
	Kind        string `json:"kind"`
	Payload     string `json:"payload,omitempty"`
	State       string `json:"state"` // held | delivered | failed | expired
	Attempts    int    `json:"attempts"`
	Error       string `json:"error,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	ExpiresAt   int64  `json:"expiresAt"`
	DeliveredAt int64  `json:"deliveredAt,omitempty"`
}

// botHeldAskView is what the UI sees: bounded metadata, never the whole payload.
type botHeldAskView struct {
	RequestID   string `json:"requestId"`
	HostID      string `json:"hostId"`
	BotID       string `json:"botId"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Attempts    int    `json:"attempts"`
	Error       string `json:"error,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	ExpiresAt   int64  `json:"expiresAt"`
	DeliveredAt int64  `json:"deliveredAt,omitempty"`
}

// botHeldAskPermanent marks an error that should not keep the ask waiting for retry.
type botHeldAskPermanent struct{ err error }

func (e *botHeldAskPermanent) Error() string { return e.err.Error() }
func (e *botHeldAskPermanent) Unwrap() error { return e.err }

func permanentHeldAsk(err error) error {
	if err == nil {
		return nil
	}
	return &botHeldAskPermanent{err: err}
}

// enqueueBotHeldAsk saves one ask for hostID. ttl <= 0 means the default day; anything longer is
// clamped to one day. The payload size and identifiers are bounded before any write.
func (s *runtimeServer) enqueueBotHeldAsk(ctx context.Context, hostID, botID, kind string, payload []byte, ttl time.Duration, now time.Time) (botHeldAsk, error) {
	hostID = normalizeBotHostID(hostID)
	if !validBotHostID(hostID) || hostID == botLocalHostID {
		return botHeldAsk{}, botErr("invalid_argument", "A held ask needs a paired computer id")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" || len(botID) > 256 {
		return botHeldAsk{}, botErr("bots_held_ask_invalid", "A held ask needs a bot id")
	}
	kind = strings.TrimSpace(kind)
	if kind == "" || len(kind) > 64 {
		return botHeldAsk{}, botErr("bots_held_ask_invalid", "A held ask needs a kind")
	}
	if len(payload) > botHeldAskMaxPayload {
		return botHeldAsk{}, botErr("bots_held_ask_too_large", fmt.Sprintf("A held ask is at most %d bytes", botHeldAskMaxPayload))
	}
	if ttl <= 0 || ttl > botHeldAskTTL {
		ttl = botHeldAskTTL
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowMS := now.UnixMilli()
	u, _ := orcad.NewUUIDv4()
	ask := botHeldAsk{
		RequestID: "ask_" + strings.ReplaceAll(u, "-", "")[:20],
		HostID:    hostID, BotID: botID, Kind: kind, Payload: string(payload), State: "held",
		CreatedAt: nowMS, ExpiresAt: nowMS + ttl.Milliseconds(),
	}
	db, err := s.botItemsDB()
	if err != nil {
		return botHeldAsk{}, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_held_asks(request_id, host_id, bot_id, kind, payload, state, attempts, created_at, expires_at) VALUES(?, ?, ?, ?, ?, 'held', 0, ?, ?)`,
		ask.RequestID, ask.HostID, ask.BotID, ask.Kind, ask.Payload, ask.CreatedAt, ask.ExpiresAt); err != nil {
		return botHeldAsk{}, err
	}
	return ask, nil
}

// expireBotHeldAsks flips held asks whose TTL passed to expired.
func (s *runtimeServer) expireBotHeldAsks(ctx context.Context, nowMS int64) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE bot_held_asks SET state = 'expired' WHERE state = 'held' AND expires_at <= ?`, nowMS)
	return err
}

func scanBotHeldAsk(rows *sql.Rows) (botHeldAsk, error) {
	var a botHeldAsk
	var errStr sql.NullString
	var deliveredAt sql.NullInt64
	err := rows.Scan(&a.RequestID, &a.HostID, &a.BotID, &a.Kind, &a.Payload, &a.State, &a.Attempts, &errStr, &a.CreatedAt, &a.ExpiresAt, &deliveredAt)
	if errStr.Valid {
		a.Error = errStr.String
	}
	if deliveredAt.Valid {
		a.DeliveredAt = deliveredAt.Int64
	}
	return a, err
}

// heldBotAsks returns the host's asks in creation order, expiring stale rows first.
func (s *runtimeServer) heldBotAsks(ctx context.Context, hostID string, includeTerminal bool) ([]botHeldAsk, error) {
	if err := s.expireBotHeldAsks(ctx, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	query := `SELECT request_id, host_id, bot_id, kind, payload, state, attempts, error, created_at, expires_at, delivered_at FROM bot_held_asks`
	var args []any
	var where []string
	if hostID = strings.TrimSpace(hostID); hostID != "" {
		where = append(where, `host_id = ?`)
		args = append(args, normalizeBotHostID(hostID))
	}
	if !includeTerminal {
		where = append(where, `state IN ('held','delivered','failed') AND expires_at > ?`)
		args = append(args, time.Now().UnixMilli())
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY created_at ASC, request_id ASC"
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []botHeldAsk
	for rows.Next() {
		a, err := scanBotHeldAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// deliverBotHeldAsk attempts one held ask; test seams can override the transport.
func (s *runtimeServer) deliverBotHeldAsk(ctx context.Context, ask botHeldAsk) error {
	if s.botsHostHooks != nil && s.botsHostHooks.deliverHeld != nil {
		return s.botsHostHooks.deliverHeld(ctx, ask)
	}
	switch ask.Kind {
	case botHeldAskKindGroupAsk:
		var p heldGroupAskPayload
		if json.Unmarshal([]byte(ask.Payload), &p) != nil {
			return permanentHeldAsk(botErr("bots_held_ask_invalid", "The held ask payload is unreadable"))
		}
		resp, err := s.sendBotPeerAsk(ctx, ask.HostID, p.peerRequest())
		if err != nil {
			return err
		}
		return s.applyBotGroupRemoteAnswer(ctx, p.GroupID, p.MessageID, p.RequestID, resp)
	default:
		return permanentHeldAsk(botErr("bots_held_ask_invalid", "Unknown held ask kind "+ask.Kind))
	}
}

// deliverBotHeldAsksForHost retries every held ask for hostID, marking delivered ones. An error
// that is not permanent leaves the ask held with its attempt count and error for the next return.
func (s *runtimeServer) deliverBotHeldAsksForHost(ctx context.Context, hostID string) (int, error) {
	asks, err := s.heldBotAsks(ctx, hostID, false)
	if err != nil {
		return 0, err
	}
	db, dbErr := s.botItemsDB()
	if dbErr != nil {
		return 0, dbErr
	}
	delivered := 0
	for _, ask := range asks {
		if ask.State != "held" {
			continue
		}
		nowMS := time.Now().UnixMilli()
		if ask.ExpiresAt <= nowMS {
			_, _ = db.ExecContext(ctx, `UPDATE bot_held_asks SET state = 'expired' WHERE request_id = ?`, ask.RequestID)
			continue
		}
		err := s.deliverBotHeldAsk(ctx, ask)
		if err == nil {
			if _, uErr := db.ExecContext(ctx, `UPDATE bot_held_asks SET state = 'delivered', attempts = attempts + 1, error = NULL, delivered_at = ? WHERE request_id = ?`, nowMS, ask.RequestID); uErr != nil {
				return delivered, uErr
			}
			delivered++
			continue
		}
		var perm *botHeldAskPermanent
		if errors.As(err, &perm) {
			_, _ = db.ExecContext(ctx, `UPDATE bot_held_asks SET state = 'failed', attempts = attempts + 1, error = ? WHERE request_id = ?`, truncateUTF8(err.Error(), 500), ask.RequestID)
		} else {
			_, _ = db.ExecContext(ctx, `UPDATE bot_held_asks SET attempts = attempts + 1, error = ? WHERE request_id = ?`, truncateUTF8(err.Error(), 500), ask.RequestID)
		}
	}
	return delivered, nil
}

// botsHeldAsksRPC is `bots.heldAsks`: the visible state of asks held for paired computers.
func (s *runtimeServer) botsHeldAsksRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		HostID string `json:"hostId"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		_ = json.Unmarshal(raw, &p)
	}
	asks, err := s.heldBotAsks(ctx, p.HostID, true)
	if err != nil {
		return nil, err
	}
	views := make([]botHeldAskView, 0, len(asks))
	for _, a := range asks {
		// Expired asks are visible only while they are recent failures; held/delivered asks show.
		if a.State == "expired" {
			continue
		}
		views = append(views, botHeldAskView{
			RequestID: a.RequestID, HostID: a.HostID, BotID: a.BotID, Kind: a.Kind, State: a.State,
			Attempts: a.Attempts, Error: a.Error, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, DeliveredAt: a.DeliveredAt,
		})
	}
	return map[string]any{"asks": views}, nil
}
