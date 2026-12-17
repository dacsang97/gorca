package orcadserver

// Bot offers: a bot proposes creating another bot, or a Connect card; nothing is created until the
// owner explicitly confirms. Local-first adaptation of Orca's create/remote offer flow:
//
//   - bots.createOffer (params: callerSessionId or callerToolToken, name, purpose, watches?,
//     does?, reports?, automations?, templateId?, agent?, worktrees?, on?) records an offer row and
//     returns {offered, message}. It never creates a bot.
//   - bots.connector.offer (params: callerSessionId/callerToolToken, source, workspace?) records a
//     connector card offer and returns {offered, message}. Webhooks are sign-in only and refused.
//   - bots.offer.reserve/offer.reservation/offer.create/offer.lookup/offer.settle/offer.abandon
//     implement Orca's BotRemoteOfferReservation state machine locally (one runtime acts as both
//     source and destination; installation ids are checked only where a caller supplies the
//     host's own id). Shapes:
//       BotOfferReservation = {offer:{botId,offerId}, destinationInstallationId,
//         sourceInstallationId, attemptId, digest}
//       BotOfferReceipt = {reservation, result:{state:"abandoned"|"created"|"deleted", botId?}}
//     A bot is created only by an explicit owner `offer.create` (or `bots.create` with `fromOffer`).
//   - bots.offer.answer (params: botId, sessionId?, text) is owner-only; "Dismiss" closes the open
//     cards for the bot. Returns {sent:true}.
//   - bots.offer.list (GOrca UI extension, not in Orca catalog) lists open cards for a bot.
//
// The GOrca UI also calls `bots.create` with `fromOffer:{botId, offerId}`; that path is owner-only
// (itemOwnerCall refuses bot tool tokens and agent sessions) and creates the bot from the
// proposal, then marks the offer created.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

type botOfferRow struct {
	OfferID         string
	BotID           string
	Kind            string
	Status          string
	ProposalJSON    string
	ReservationJSON sql.NullString
	ResultJSON      sql.NullString
	CreatedBotID    sql.NullString
	AnswerText      sql.NullString
	CreatedAt       int64
	UpdatedAt       int64
}

func (s *runtimeServer) loadBotOffer(ctx context.Context, botID, offerID string) (*botOfferRow, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var r botOfferRow
	err = db.QueryRowContext(ctx, `SELECT offer_id, bot_id, kind, status, proposal_json, reservation_json, result_json, created_bot_id, answer_text, created_at, updated_at
		FROM bot_offers WHERE offer_id = ? AND bot_id = ?`, offerID, botID).Scan(
		&r.OfferID, &r.BotID, &r.Kind, &r.Status, &r.ProposalJSON, &r.ReservationJSON, &r.ResultJSON, &r.CreatedBotID, &r.AnswerText, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, botErr("not_found", "Offer not found")
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *runtimeServer) hostInstallationID() string {
	if s != nil && strings.TrimSpace(s.id) != "" {
		return s.id
	}
	return "local"
}

func unmarshalMap(raw string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func botOfferDigest(create map[string]any) string {
	b, _ := json.Marshal(create)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// botOfferHasCaller reports whether raw carries a bot chat identity (Phase 4's bot-initiated
// offer shape), as opposed to Phase 3's owner/CLI Connector offer which names botId directly.
func botOfferHasCaller(raw json.RawMessage) bool {
	var p struct {
		CallerSessionID string `json:"callerSessionId"`
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	return strings.TrimSpace(p.CallerSessionID) != "" || strings.TrimSpace(p.CallerToolToken) != ""
}

// botOfferCaller resolves the bot and chat a bot-initiated offer call comes from. The only proof is
// callerToolToken; callerSessionId is accepted for direct clients/tests where no tool token is
// present (and is still checked against a known bot chat).
func (s *runtimeServer) botOfferCaller(raw map[string]any) (botID, sessionID string, err error) {
	token, _ := raw["callerToolToken"].(string)
	session, _ := raw["callerSessionId"].(string)
	token = strings.TrimSpace(token)
	session = strings.TrimSpace(session)
	if token != "" {
		botID, sessionID = s.botOfCallerToken(token)
	} else if session != "" {
		sessionID = session
		botID = s.botOfChat(session)
	}
	if botID == "" {
		return "", "", botErr("invalid_argument", "Run this from a bot's chat.")
	}
	if m := s.agentSessions; m != nil && sessionID != "" {
		m.mu.Lock()
		rec := m.sessions[sessionID]
		look, group := false, ""
		if rec != nil && rec.Bot != nil {
			look = rec.Bot.LookAround
			group = rec.Bot.GroupID
		}
		m.mu.Unlock()
		if look {
			return "", "", botErr("read_only_run", "Looks around can only read; suggest this as a next step instead.")
		}
		if group != "" {
			return "", "", botErr("invalid_argument", "Post Connect and Create bot cards from a bot's own chat, not a group room.")
		}
	}
	return botID, sessionID, nil
}

// ---------- bot-initiated offers ----------

func (s *runtimeServer) botsCreateOffer(ctx context.Context, raw json.RawMessage) (any, error) {
	var params map[string]any
	if json.Unmarshal(raw, &params) != nil {
		return nil, botErr("invalid_argument", "Invalid offer payload")
	}
	botID, _, err := s.botOfferCaller(params)
	if err != nil {
		return nil, err
	}
	name, _ := params["name"].(string)
	name, vErr := validateBotName(name)
	if vErr != nil || name == "" {
		return nil, botErr("invalid_argument", "A new bot offer needs a name")
	}
	// Orca's `--on <saved server>`: the offered bot would live on that paired computer.
	if rawOn, ok := params["on"]; ok {
		delete(params, "on")
		on, _ := rawOn.(string)
		if strings.TrimSpace(on) == "" {
			return nil, botErr("invalid_argument", "--on must name a paired computer")
		}
		hostID, hErr := s.resolveBotCreateHost(ctx, on)
		if hErr != nil {
			return nil, hErr
		}
		params["hostId"] = hostID
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	if botNameTaken(bots, name, "") {
		return map[string]any{"offered": false, "message": "Your owner already has a bot named " + name + "; no card was shown. Pick another name."}, nil
	}
	params["name"] = name
	for _, k := range []string{"callerSessionId", "callerToolToken", "callerInAgentSession"} {
		delete(params, k)
	}
	proposalJSON, _ := json.Marshal(params)
	offerID := newBotStateID("offer_")
	now := nowMillis()
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_offers(offer_id, bot_id, kind, status, proposal_json, created_at, updated_at) VALUES(?, ?, 'create', 'offered', ?, ?, ?)`,
		offerID, botID, string(proposalJSON), now, now); err != nil {
		return nil, err
	}
	return map[string]any{
		"offered": true,
		"message": "Your owner now sees a Create bot card for " + name + " in this chat; nothing is created until they press Create bot.",
		"offerId": offerID,
	}, nil
}

func (s *runtimeServer) botsConnectorOffer(ctx context.Context, raw json.RawMessage) (any, error) {
	var params map[string]any
	if json.Unmarshal(raw, &params) != nil {
		return nil, botErr("invalid_argument", "Invalid connector offer payload")
	}
	botID, _, err := s.botOfferCaller(params)
	if err != nil {
		return nil, err
	}
	source, _ := params["source"].(string)
	source = strings.ToLower(strings.TrimSpace(source))
	workspace, _ := params["workspace"].(string)
	workspace = strings.TrimSpace(workspace)
	switch source {
	case "webhook":
		return nil, botErr("invalid_argument", "Webhooks are offered only as Sign in.")
	case "slack", "linear", "github", "google", "":
	default:
		return nil, botErr("invalid_argument", "Offer one of: slack, linear, github, google, webhook")
	}
	if source == "" {
		return nil, botErr("invalid_argument", "Name a connector to offer")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	connected := false
	if source == "google" {
		_, connected = b["google"].(map[string]any)
	} else {
		connected = b[source] != nil
	}
	addAccess := connected && source != "google"
	var message string
	display := map[string]string{"slack": "Slack", "linear": "Linear", "github": "GitHub", "google": "Google"}[source]
	if addAccess {
		message = display + " is already connected. Your owner now sees a card in this chat to add more " + source + " access."
	} else if workspace != "" {
		message = "Your owner now sees a Connect card for " + display + " (" + workspace + ") in this chat."
	} else {
		message = "Your owner now sees a Connect card for " + display + " in this chat."
	}
	proposal := map[string]any{"source": source, "addAccess": addAccess}
	if workspace != "" {
		proposal["workspace"] = workspace
	}
	proposalJSON, _ := json.Marshal(proposal)
	offerID := newBotStateID("offer_")
	now := nowMillis()
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_offers(offer_id, bot_id, kind, status, proposal_json, created_at, updated_at) VALUES(?, ?, 'connector', 'offered', ?, ?, ?)`,
		offerID, botID, string(proposalJSON), now, now); err != nil {
		return nil, err
	}
	return map[string]any{"offered": true, "message": message, "offerId": offerID}, nil
}

// ---------- owner offer cards ----------

func (s *runtimeServer) botsOfferAnswer(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID     string `json:"botId"`
		SessionID string `json:"sessionId"`
		Text      string `json:"text"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.BotID) == "" {
		return nil, botErr("invalid_argument", "Missing botId")
	}
	if strings.TrimSpace(p.Text) == "" {
		return nil, botErr("invalid_argument", "Missing card answer")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	if _, b := findBot(bots, p.BotID); b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	if p.SessionID != "" && s.botOfChat(p.SessionID) != p.BotID {
		return nil, botErr("invalid_argument", "That chat isn't one of this bot's.")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	now := nowMillis()
	dismissed := 0
	if strings.TrimSpace(p.Text) == "Dismiss" {
		dismissed = 1
	}
	_, _ = db.ExecContext(ctx, `INSERT INTO bot_offer_answers(bot_id, card_id, dismissed, sent_json, at) VALUES(?, ?, ?, ?, ?)`,
		p.BotID, firstNonempty(p.SessionID, "card"), dismissed, string(raw), now)
	if dismissed == 1 {
		_, _ = db.ExecContext(ctx, `UPDATE bot_offers SET status = 'dismissed', answer_text = ?, updated_at = ? WHERE bot_id = ? AND status = 'offered'`, p.Text, now, p.BotID)
	} else {
		_, _ = db.ExecContext(ctx, `UPDATE bot_offers SET answer_text = ?, updated_at = ? WHERE bot_id = ? AND status = 'offered'`, p.Text, now, p.BotID)
	}
	return map[string]any{"sent": true}, nil
}

func (s *runtimeServer) botsOfferList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	query := `SELECT offer_id, bot_id, kind, status, proposal_json, reservation_json, result_json, created_bot_id, answer_text, created_at, updated_at FROM bot_offers WHERE status IN ('offered','reserved')`
	args := []any{}
	if strings.TrimSpace(p.BotID) != "" {
		query += ` AND bot_id = ?`
		args = append(args, p.BotID)
	}
	query += ` ORDER BY created_at DESC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]any, 0)
	for rows.Next() {
		var r botOfferRow
		if rows.Scan(&r.OfferID, &r.BotID, &r.Kind, &r.Status, &r.ProposalJSON, &r.ReservationJSON, &r.ResultJSON, &r.CreatedBotID, &r.AnswerText, &r.CreatedAt, &r.UpdatedAt) != nil {
			continue
		}
		var proposal any
		_ = json.Unmarshal([]byte(r.ProposalJSON), &proposal)
		list = append(list, map[string]any{
			"offerId": r.OfferID, "botId": r.BotID, "kind": r.Kind, "status": r.Status,
			"proposal": proposal, "offeredAt": r.CreatedAt,
		})
	}
	return map[string]any{"offers": list}, nil
}

// ---------- remote/local offer state machine ----------

func offerReservationMap(offer map[string]any, destInstall, sourceInstall, attemptID, digest string) map[string]any {
	return map[string]any{
		"offer":                     map[string]any{"botId": offer["botId"], "offerId": offer["offerId"]},
		"destinationInstallationId": destInstall,
		"sourceInstallationId":      sourceInstall,
		"attemptId":                 attemptID,
		"digest":                    digest,
	}
}

func spreadMap(dst, src map[string]any) {
	for k, v := range src {
		dst[k] = v
	}
}

func (s *runtimeServer) botsOfferReserve(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Offer                     map[string]any  `json:"offer"`
		DestinationInstallationID string          `json:"destinationInstallationId"`
		Create                    json.RawMessage `json:"create"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Offer == nil {
		return nil, botErr("invalid_argument", "Missing offer")
	}
	botID, _ := p.Offer["botId"].(string)
	offerID, _ := p.Offer["offerId"].(string)
	if botID == "" || offerID == "" {
		return nil, botErr("invalid_argument", "Offer needs botId and offerId")
	}
	row, err := s.loadBotOffer(ctx, botID, offerID)
	if err != nil {
		return nil, err
	}
	if row.Kind != "create" {
		return nil, botErr("invalid_argument", "Only a Create bot offer can be reserved")
	}
	var create map[string]any
	if len(p.Create) > 0 {
		_ = json.Unmarshal(p.Create, &create)
	}
	if create == nil {
		create = map[string]any{}
	}
	digest := botOfferDigest(create)
	sourceInstall := s.hostInstallationID()
	attemptID := newBotID()
	reservation := offerReservationMap(p.Offer, p.DestinationInstallationID, sourceInstall, attemptID, digest)
	resJSON, _ := json.Marshal(reservation)
	now := nowMillis()
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_offers SET status = 'reserved', reservation_json = ?, updated_at = ? WHERE offer_id = ? AND bot_id = ?`,
		string(resJSON), now, offerID, botID); err != nil {
		return nil, err
	}
	out := map[string]any{}
	spreadMap(out, reservation)
	out["reservation"] = reservation
	if row.ResultJSON.Valid && row.ResultJSON.String != "" {
		out["result"] = unmarshalMap(row.ResultJSON.String)
	}
	return out, nil
}

func (s *runtimeServer) botsOfferReservation(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var key struct {
		BotID   string `json:"botId"`
		OfferID string `json:"offerId"`
	}
	if json.Unmarshal(raw, &key) != nil || key.BotID == "" || key.OfferID == "" {
		return nil, botErr("invalid_argument", "Offer needs botId and offerId")
	}
	row, err := s.loadBotOffer(ctx, key.BotID, key.OfferID)
	if err != nil {
		return map[string]any{"reservation": nil, "offer": nil, "result": nil}, nil
	}
	if !row.ReservationJSON.Valid || row.ReservationJSON.String == "" {
		return map[string]any{"reservation": nil, "offer": nil, "result": nil}, nil
	}
	res := unmarshalMap(row.ReservationJSON.String)
	out := map[string]any{}
	spreadMap(out, res)
	out["reservation"] = res
	out["offer"] = res
	if row.ResultJSON.Valid && row.ResultJSON.String != "" {
		result := unmarshalMap(row.ResultJSON.String)
		out["result"] = result
	}
	return out, nil
}

func (s *runtimeServer) botsOfferLookup(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var reservation map[string]any
	_ = json.Unmarshal(raw, &reservation)
	offer, _ := reservation["offer"].(map[string]any)
	botID, _ := offer["botId"].(string)
	offerID, _ := offer["offerId"].(string)
	if botID == "" || offerID == "" {
		return nil, botErr("invalid_argument", "Missing reservation offer")
	}
	row, err := s.loadBotOffer(ctx, botID, offerID)
	if err != nil {
		return map[string]any{"offer": nil, "receipt": nil, "reservation": nil, "result": nil}, nil
	}
	if !row.ResultJSON.Valid || row.ResultJSON.String == "" {
		return map[string]any{"offer": nil, "receipt": nil, "reservation": nil, "result": nil}, nil
	}
	res := unmarshalMap(row.ReservationJSON.String)
	if len(res) == 0 {
		res = reservation
	}
	receipt := map[string]any{"reservation": res, "result": unmarshalMap(row.ResultJSON.String)}
	out := map[string]any{}
	spreadMap(out, receipt)
	out["offer"] = receipt
	out["receipt"] = receipt
	return out, nil
}

func (s *runtimeServer) botsOfferCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Reservation map[string]any  `json:"reservation"`
		Create      json.RawMessage `json:"create"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Reservation == nil {
		return nil, botErr("invalid_argument", "Missing reservation")
	}
	offer, _ := p.Reservation["offer"].(map[string]any)
	botID, _ := offer["botId"].(string)
	offerID, _ := offer["offerId"].(string)
	if botID == "" || offerID == "" {
		return nil, botErr("invalid_argument", "Missing reservation offer")
	}
	row, err := s.loadBotOffer(ctx, botID, offerID)
	if err != nil {
		return nil, err
	}
	if row.Status == "abandoned" {
		res := reservationFromRow(row, p.Reservation)
		receipt := map[string]any{"reservation": res, "result": map[string]any{"state": "abandoned"}}
		out := map[string]any{}
		spreadMap(out, receipt)
		out["offer"] = receipt
		return out, nil
	}
	if row.ResultJSON.Valid && row.ResultJSON.String != "" {
		res := reservationFromRow(row, p.Reservation)
		receipt := map[string]any{"reservation": res, "result": unmarshalMap(row.ResultJSON.String)}
		out := map[string]any{}
		spreadMap(out, receipt)
		out["offer"] = receipt
		return out, nil
	}
	var create map[string]any
	if len(p.Create) > 0 {
		_ = json.Unmarshal(p.Create, &create)
	}
	if create == nil {
		return nil, botErr("invalid_argument", "Missing bot details for this offer")
	}
	if want, _ := p.Reservation["digest"].(string); want != "" && botOfferDigest(create) != want {
		return nil, botErr("invalid_argument", "The bot details do not match the remote offer reservation.")
	}
	if stored, ok := row.ReservationJSON.String, row.ReservationJSON.Valid && row.ReservationJSON.String != ""; ok {
		var storedRes map[string]any
		_ = json.Unmarshal([]byte(stored), &storedRes)
		if storedAttempt, _ := storedRes["attemptId"].(string); storedAttempt != "" {
			if got, _ := p.Reservation["attemptId"].(string); got != "" && got != storedAttempt {
				return nil, botErr("invalid_argument", "This reservation is not the current reservation for the offer")
			}
		}
	}
	createJSON, _ := json.Marshal(create)
	outBot, err := s.botsCreate(ctx, createJSON)
	if err != nil {
		return nil, err
	}
	createdBotID := ""
	if m, ok := outBot.(map[string]any); ok {
		if bot, ok := m["bot"].(map[string]any); ok {
			createdBotID, _ = bot["id"].(string)
		}
	}
	res := reservationFromRow(row, p.Reservation)
	result := map[string]any{"state": "created", "botId": createdBotID}
	resultJSON, _ := json.Marshal(result)
	now := nowMillis()
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_offers SET status = 'created', result_json = ?, created_bot_id = ?, updated_at = ? WHERE offer_id = ? AND bot_id = ?`,
		string(resultJSON), createdBotID, now, offerID, botID); err != nil {
		return nil, err
	}
	receipt := map[string]any{"reservation": res, "result": result}
	out := map[string]any{}
	spreadMap(out, receipt)
	out["offer"] = receipt
	return out, nil
}

func reservationFromRow(row *botOfferRow, fallback map[string]any) map[string]any {
	if row != nil && row.ReservationJSON.Valid && row.ReservationJSON.String != "" {
		if res := unmarshalMap(row.ReservationJSON.String); len(res) > 0 {
			return res
		}
	}
	return fallback
}

func (s *runtimeServer) botsOfferSettle(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Reservation map[string]any `json:"reservation"`
		Result      map[string]any `json:"result"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Reservation == nil || p.Result == nil {
		return nil, botErr("invalid_argument", "Missing reservation or result")
	}
	offer, _ := p.Reservation["offer"].(map[string]any)
	botID, _ := offer["botId"].(string)
	offerID, _ := offer["offerId"].(string)
	if botID == "" || offerID == "" {
		return nil, botErr("invalid_argument", "Missing reservation offer")
	}
	row, err := s.loadBotOffer(ctx, botID, offerID)
	if err != nil {
		return nil, err
	}
	state, _ := p.Result["state"].(string)
	if state != "created" && state != "deleted" && state != "abandoned" {
		return nil, botErr("invalid_argument", "Unknown offer result state")
	}
	if stored, ok := row.ReservationJSON.String, row.ReservationJSON.Valid && row.ReservationJSON.String != ""; ok {
		var storedRes map[string]any
		_ = json.Unmarshal([]byte(stored), &storedRes)
		if cur, _ := storedRes["attemptId"].(string); cur != "" {
			if got, _ := p.Reservation["attemptId"].(string); got != "" && got != cur {
				return nil, botErr("invalid_argument", "This receipt names an old reservation, not the current reservation for the offer")
			}
		}
	}
	if state == "abandoned" {
		// Settling an abandoned reservation leaves the source offer without a result (Orca answers null).
		resJSON, _ := json.Marshal(p.Result)
		db, dbErr := s.botItemsDB()
		if dbErr != nil {
			return nil, dbErr
		}
		if row.Status == "offered" || row.Status == "reserved" {
			_, _ = db.ExecContext(ctx, `UPDATE bot_offers SET status = 'abandoned', result_json = ?, updated_at = ? WHERE offer_id = ? AND bot_id = ?`, string(resJSON), nowMillis(), offerID, botID)
		}
		return map[string]any{"reservation": p.Reservation, "result": p.Result, "abandoned": true}, nil
	}
	resJSON, _ := json.Marshal(p.Result)
	createdBotID := ""
	if state == "created" {
		createdBotID, _ = p.Result["botId"].(string)
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_offers SET status = 'settled', result_json = ?, created_bot_id = COALESCE(NULLIF(?, ''), created_bot_id), updated_at = ? WHERE offer_id = ? AND bot_id = ?`,
		string(resJSON), createdBotID, nowMillis(), offerID, botID); err != nil {
		return nil, err
	}
	receipt := map[string]any{"reservation": reservationFromRow(row, p.Reservation), "result": p.Result}
	out := map[string]any{}
	spreadMap(out, receipt)
	out["offer"] = receipt
	return out, nil
}

func (s *runtimeServer) botsOfferAbandon(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var reservation map[string]any
	if json.Unmarshal(raw, &reservation) != nil || reservation == nil {
		return nil, botErr("invalid_argument", "Missing reservation")
	}
	offer, _ := reservation["offer"].(map[string]any)
	botID, _ := offer["botId"].(string)
	offerID, _ := offer["offerId"].(string)
	if botID == "" || offerID == "" {
		return nil, botErr("invalid_argument", "Missing reservation offer")
	}
	row, err := s.loadBotOffer(ctx, botID, offerID)
	if err != nil {
		return nil, err
	}
	if row.ResultJSON.Valid && row.ResultJSON.String != "" {
		result := unmarshalMap(row.ResultJSON.String)
		if st, _ := result["state"].(string); st == "created" || st == "deleted" {
			res := reservationFromRow(row, reservation)
			receipt := map[string]any{"reservation": res, "result": result}
			out := map[string]any{}
			spreadMap(out, receipt)
			out["offer"] = receipt
			return out, nil
		}
	}
	res := reservationFromRow(row, reservation)
	result := map[string]any{"state": "abandoned"}
	resultJSON, _ := json.Marshal(result)
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_offers SET status = 'abandoned', result_json = ?, updated_at = ? WHERE offer_id = ? AND bot_id = ?`,
		string(resultJSON), nowMillis(), offerID, botID); err != nil {
		return nil, err
	}
	receipt := map[string]any{"reservation": res, "result": result}
	out := map[string]any{}
	spreadMap(out, receipt)
	out["offer"] = receipt
	return out, nil
}
