package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// bots.access.* and the phone access RPCs.
//
// Shapes (Orca src/shared/connector-bot-access-contract.ts + mobile
// mobile/src/bots/bot-access-request-operations.ts):
//   - bots.access.list: {ok: true, value: []ConnectorAccessRequest}, or {ok:false,error} refusal.
//     ConnectorAccessRequest = {requestId, botId, source, workspaceId, workspaceName,
//     requester:{id,name,handle,detail,avatarUrl?}, createdAt, expiresAt}.
//   - bots.access.decide: params {requestId, decision:"granted"|"declined"}; answers {ok:true}
//     or {ok:false,error:"expired"|"full"}.
//   - bots.access.redeem: params {token, botId?}; answers one BotAccessRedeemOutcome:
//     {kind:"redeemed", botId, request} / {kind:"not-here"} / {kind:"not-owner"} /
//     {kind:"expired"} / {kind:"unsupported"} / {kind:"failed"}.
//   - bots.shared.phoneList: {shares:[SharedBotPhoneShare], requests:[]}
//   - bots.shared.phoneProvision: params SharedBotsPhoneProvisionParams -> SharedBotPhoneGrant
//   - bots.shared.phoneAccept/phoneDecline: params {shareId?|requestId?} -> {answered:bool}.
//     An access requestId changes the same access grant/request state as bots.access.decide.
//
// All changes are stored in bots.db (bots_state_db.go) and mirrored to the bot record's `members`
// list so the existing who-can-ask UI and GitHub event checks see the same grant.

func (s *runtimeServer) botsAccessList(ctx context.Context) (any, error) {
	if !s.botsEnabled(ctx) {
		return map[string]any{"ok": true, "value": []any{}}, nil
	}
	db, err := s.botItemsDB()
	if err != nil {
		return map[string]any{"ok": false, "error": "failed"}, nil
	}
	now := nowMillis()
	rows, err := db.QueryContext(ctx, `SELECT request_id, bot_id, source, workspace_id, workspace_name,
		requester_id, requester_name, requester_handle, requester_detail, requester_avatar_url,
		status, created_at, expires_at, token, redeemed_at
		FROM bot_access_requests WHERE status = 'waiting' AND expires_at > ? ORDER BY created_at ASC LIMIT 200`, now)
	if err != nil {
		return map[string]any{"ok": false, "error": "failed"}, nil
	}
	defer rows.Close()
	out := make([]any, 0)
	for rows.Next() {
		row, scanErr := scanBotAccessRequest(rows)
		if scanErr != nil {
			continue
		}
		out = append(out, botAccessRequestMap(row, true))
	}
	return map[string]any{"ok": true, "value": out}, nil
}

func (s *runtimeServer) botsAccessDecide(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		RequestID string `json:"requestId"`
		Decision  string `json:"decision"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.RequestID) == "" {
		return nil, botErr("invalid_argument", "Missing requestId")
	}
	if p.Decision != "granted" && p.Decision != "declined" {
		return nil, botErr("invalid_argument", "decision is granted or declined")
	}
	return s.decideBotAccessRequest(ctx, p.RequestID, p.Decision)
}

// decideBotAccessRequest records the owner's answer and, on granted, adds the grant + bot member.
// Callers have already checked that the caller is the owner (itemOwnerCall or phone owner path).
func (s *runtimeServer) decideBotAccessRequest(ctx context.Context, requestID, decision string) (any, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var row botAccessRequestRow
	err = db.QueryRowContext(ctx, `SELECT request_id, bot_id, source, workspace_id, workspace_name,
		requester_id, requester_name, requester_handle, requester_detail, requester_avatar_url,
		status, created_at, expires_at, token, redeemed_at
		FROM bot_access_requests WHERE request_id = ?`, requestID).Scan(
		&row.RequestID, &row.BotID, &row.Source, &row.WorkspaceID, &row.WorkspaceName,
		&row.RequesterID, &row.RequesterName, &row.RequesterHandle, &row.RequesterDetail, &row.RequesterAvatarURL,
		&row.Status, &row.CreatedAt, &row.ExpiresAt, &row.Token, &row.RedeemedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, botErr("not_found", "Access request not found")
	}
	if err != nil {
		return nil, err
	}
	now := nowMillis()
	if row.Status != "waiting" || row.ExpiresAt <= now {
		return map[string]any{"ok": false, "error": "expired"}, nil
	}
	// Update conditionally first so two windows cannot both answer the same request.
	res, err := db.ExecContext(ctx, `UPDATE bot_access_requests SET status = ?, decided_at = ?, decided_by = 'owner' WHERE request_id = ? AND status = 'waiting'`, decision, now, requestID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return map[string]any{"ok": false, "error": "expired"}, nil
	}
	if decision == "declined" {
		return map[string]any{"ok": true, "requestId": requestID}, nil
	}
	if err := s.grantBotAccess(ctx, row); err != nil {
		// Put the request back so the owner can retry (for example after freeing a member slot).
		_, _ = db.ExecContext(ctx, `UPDATE bot_access_requests SET status = 'waiting', decided_at = NULL, decided_by = NULL WHERE request_id = ?`, requestID)
		if be := (*botRPCErr)(nil); errors.As(err, &be) {
			return map[string]any{"ok": false, "error": be.code}, nil
		}
		return nil, err
	}
	return map[string]any{"ok": true, "requestId": requestID}, nil
}

func (s *runtimeServer) grantBotAccess(ctx context.Context, row botAccessRequestRow) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO bot_access_grants(bot_id, connector, person_id, name, workspace_id, created_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(bot_id, connector, person_id) DO UPDATE SET name = excluded.name, workspace_id = excluded.workspace_id`,
		row.BotID, row.Source, row.RequesterID, firstNonempty(row.RequesterName, row.RequesterID), row.WorkspaceID, nowMillis())
	if err != nil {
		return err
	}
	member := map[string]any{
		"id": row.RequesterID, "name": firstNonempty(row.RequesterName, row.RequesterID), "source": row.Source,
	}
	if row.WorkspaceID != "" {
		member["workspaceId"] = row.WorkspaceID
	}
	return s.addBotMember(ctx, row.BotID, member)
}

// addBotMember mirrors a granted person onto the bot record's owner-only `members` list.
func (s *runtimeServer) addBotMember(ctx context.Context, botID string, member map[string]any) error {
	return s.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, botID)
		if i < 0 || cur == nil {
			return botErr("not_found", "Bot not found")
		}
		members, _ := cur["members"].([]any)
		id, _ := member["id"].(string)
		source, _ := member["source"].(string)
		ws, _ := member["workspaceId"].(string)
		for _, raw := range members {
			m, _ := raw.(map[string]any)
			if m == nil {
				continue
			}
			mid, _ := m["id"].(string)
			msrc, _ := m["source"].(string)
			mws, _ := m["workspaceId"].(string)
			if strings.EqualFold(mid, id) && strings.EqualFold(msrc, source) && mws == ws {
				return nil
			}
		}
		if len(members) >= 100 {
			return botErr("full", "Who can ask already lists 100 people; remove someone first")
		}
		next := cloneBot(cur)
		next["members"] = append(append([]any{}, members...), member)
		next["updatedAt"] = nowMillis()
		d.Bots[i] = next
		return nil
	})
}

func (s *runtimeServer) botsAccessRedeem(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Token string `json:"token"`
		BotID string `json:"botId"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Token) == "" {
		return map[string]any{"kind": "failed"}, nil
	}
	db, err := s.botItemsDB()
	if err != nil {
		return map[string]any{"kind": "failed"}, nil
	}
	var row botAccessRequestRow
	err = db.QueryRowContext(ctx, `SELECT request_id, bot_id, source, workspace_id, workspace_name,
		requester_id, requester_name, requester_handle, requester_detail, requester_avatar_url,
		status, created_at, expires_at, token, redeemed_at
		FROM bot_access_requests WHERE token = ?`, p.Token).Scan(
		&row.RequestID, &row.BotID, &row.Source, &row.WorkspaceID, &row.WorkspaceName,
		&row.RequesterID, &row.RequesterName, &row.RequesterHandle, &row.RequesterDetail, &row.RequesterAvatarURL,
		&row.Status, &row.CreatedAt, &row.ExpiresAt, &row.Token, &row.RedeemedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"kind": "expired"}, nil
	}
	if err != nil {
		return map[string]any{"kind": "failed"}, nil
	}
	if p.BotID != "" && p.BotID != row.BotID {
		return map[string]any{"kind": "not-here"}, nil
	}
	if !s.botRecordExists(ctx, row.BotID) {
		// Leave the token unspent for the host that has the bot.
		return map[string]any{"kind": "not-here"}, nil
	}
	now := nowMillis()
	if row.RedeemedAt != nil || row.Status != "waiting" || row.ExpiresAt <= now {
		return map[string]any{"kind": "expired"}, nil
	}
	res, err := db.ExecContext(ctx, `UPDATE bot_access_requests SET redeemed_at = ? WHERE request_id = ? AND redeemed_at IS NULL`, now, row.RequestID)
	if err != nil {
		return map[string]any{"kind": "failed"}, nil
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return map[string]any{"kind": "expired"}, nil
	}
	return map[string]any{"kind": "redeemed", "botId": row.BotID, "request": botAccessRequestMap(row, false)}, nil
}

// ---------- access request rows ----------

type botAccessRequestRow struct {
	RequestID, BotID, Source, WorkspaceID, WorkspaceName string
	RequesterID, RequesterName, RequesterHandle          string
	RequesterDetail, RequesterAvatarURL                  string
	Status                                               string
	CreatedAt, ExpiresAt                                 int64
	Token                                                string
	RedeemedAt                                           *int64
}

type botAccessRowScanner interface {
	Scan(dest ...any) error
}

func scanBotAccessRequest(rs botAccessRowScanner) (botAccessRequestRow, error) {
	var r botAccessRequestRow
	err := rs.Scan(&r.RequestID, &r.BotID, &r.Source, &r.WorkspaceID, &r.WorkspaceName,
		&r.RequesterID, &r.RequesterName, &r.RequesterHandle, &r.RequesterDetail, &r.RequesterAvatarURL,
		&r.Status, &r.CreatedAt, &r.ExpiresAt, &r.Token, &r.RedeemedAt)
	return r, err
}

func botAccessRequestMap(r botAccessRequestRow, includeToken bool) map[string]any {
	requester := map[string]any{
		"id": r.RequesterID, "name": r.RequesterName, "handle": r.RequesterHandle, "detail": r.RequesterDetail,
	}
	if r.RequesterAvatarURL != "" {
		requester["avatarUrl"] = r.RequesterAvatarURL
	}
	m := map[string]any{
		"requestId": r.RequestID, "botId": r.BotID, "source": r.Source,
		"workspaceId": r.WorkspaceID, "workspaceName": r.WorkspaceName,
		"requester": requester, "createdAt": r.CreatedAt, "expiresAt": r.ExpiresAt,
	}
	if includeToken {
		m["reviewToken"] = r.Token
	}
	return m
}

// ---------- phone RPCs (bots.shared.phone* / Orca sharedBots.phone.*) ----------

func (s *runtimeServer) botsSharedPhoneList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if !s.botsEnabled(ctx) {
		return nil, botErr("bots_disabled", "Bots are off in GOrca.")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return map[string]any{"shares": []any{}, "requests": []any{}}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT share_id, bot_id, name, display_name FROM bot_shares WHERE stopped_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return map[string]any{"shares": []any{}, "requests": []any{}}, nil
	}
	defer rows.Close()
	shares := make([]any, 0)
	envID := s.id
	if envID == "" {
		envID = "local"
	}
	for rows.Next() {
		var shareID, botID, name, displayName sql.NullString
		if rows.Scan(&shareID, &botID, &name, &displayName) != nil {
			continue
		}
		botName := displayName.String
		if botName == "" {
			botName = name.String
		}
		shares = append(shares, map[string]any{
			"shareId": shareID.String, "botId": botID.String, "botName": botName,
			"ownerName": "Owner", "environmentId": envID,
		})
	}
	return map[string]any{"shares": shares, "requests": []any{}}, nil
}

func (s *runtimeServer) botsSharedPhoneProvision(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if !s.botsEnabled(ctx) {
		return nil, botErr("bots_disabled", "Bots are off in GOrca.")
	}
	var p struct {
		ShareID         string `json:"shareId"`
		DevicePublicKey string `json:"devicePublicKey"`
		SealKey         string `json:"sealKey"`
		CredentialHash  string `json:"credentialHash"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.ShareID) == "" {
		return nil, botErr("invalid_argument", "Missing shareId")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var botID, name, displayName sql.NullString
	err = db.QueryRowContext(ctx, `SELECT bot_id, name, display_name FROM bot_shares WHERE share_id = ? AND stopped_at IS NULL`, p.ShareID).Scan(&botID, &name, &displayName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, botErr("shared_bot_unknown", "shared_bot_unknown")
	}
	if err != nil {
		return nil, err
	}
	now := nowMillis()
	phoneID := newBotStateID("phone_")
	_, _ = db.ExecContext(ctx, `INSERT INTO bot_share_phone(phone_id, share_id, device_public_key, seal_key, credential_hash, created_at, renewed_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)`, phoneID, p.ShareID, p.DevicePublicKey, p.SealKey, p.CredentialHash, now, now)
	envID := s.id
	if envID == "" {
		envID = "local"
	}
	botName := displayName.String
	if botName == "" {
		botName = name.String
	}
	// Local-first transport: the phone reaches this paired computer directly over its existing
	// pairing; there is no Orca Cloud relay to seal an offer to. The grant still carries the
	// Orca fields so the mobile client's schema validates; sealedOffer is an explicit local marker.
	return map[string]any{
		"v": 1, "shareId": p.ShareID, "botId": botID.String, "botName": botName, "ownerName": "Owner",
		"environmentId": envID, "connectorOrigin": "http://127.0.0.1", "hostKey": p.SealKey,
		"sealedOffer": "gorca-local-direct",
	}, nil
}

func (s *runtimeServer) botsSharedPhoneAnswer(ctx context.Context, raw json.RawMessage, accept bool) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		ShareID   string `json:"shareId"`
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.RequestID != "" {
		decision := "declined"
		if accept {
			decision = "granted"
		}
		out, err := s.decideBotAccessRequest(ctx, p.RequestID, decision)
		if err != nil {
			return nil, err
		}
		if m, ok := out.(map[string]any); ok {
			okVal, _ := m["ok"].(bool)
			return map[string]any{"answered": okVal, "result": m}, nil
		}
		return map[string]any{"answered": true}, nil
	}
	if strings.TrimSpace(p.ShareID) == "" {
		return nil, botErr("invalid_argument", "Missing shareId or requestId")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var one int
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM bot_shares WHERE share_id = ? AND stopped_at IS NULL LIMIT 1`, p.ShareID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"answered": false}, nil
	} else if err != nil {
		return nil, err
	}
	response := "declined"
	if accept {
		response = "accepted"
	}
	_, err = db.ExecContext(ctx, `INSERT INTO bot_share_responses(share_id, response, answered_at) VALUES(?, ?, ?)
		ON CONFLICT(share_id) DO UPDATE SET response = excluded.response, answered_at = excluded.answered_at`, p.ShareID, response, nowMillis())
	if err != nil {
		return nil, err
	}
	return map[string]any{"answered": true}, nil
}
