package orcadserver

// Telegram connector (local-first): the owner connects a bot with a @BotFather token (or the QR
// deep link that opens BotFather), stored encrypted through botsecret. Updates arrive by Bot API
// long polling from this computer; DMs, group mentions and forum topics reach the bot through the
// frozen inbound gate and replies go back with sendMessage.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var telegramAPIBase = "https://api.telegram.org/"

var telegramPollTimeout = 25 * time.Second

var telegramTokenPattern = regexp.MustCompile(`^(\d{5,15}):([A-Za-z0-9_-]{30,80})$`)
var telegramNumericID = regexp.MustCompile(`^\d{1,20}$`)

type telegramSecret struct {
	Token                   string `json:"token"`
	BotID                   string `json:"telegramBotId"`
	BotUsername             string `json:"botUsername"`
	BotName                 string `json:"botName,omitempty"`
	OwnerTelegramUserID     string `json:"ownerTelegramUserId,omitempty"`
	OwnerName               string `json:"ownerName,omitempty"`
	OwnerUsername           string `json:"ownerUsername,omitempty"`
	ClaimCode               string `json:"claimCode,omitempty"`
	Offset                  int64  `json:"offset,omitempty"`
	CanReadAllGroupMessages bool   `json:"canReadAllGroupMessages,omitempty"`
	CanJoinGroups           bool   `json:"canJoinGroups,omitempty"`
	HasTopicsEnabled        bool   `json:"hasTopicsEnabled,omitempty"`
	WebhookConflictURL      string `json:"webhookConflictUrl,omitempty"`
}

func telegramSecretName(botID, tgID string) string {
	return connectorSecretName(botID, connTelegram, tgID)
}

func (s *runtimeServer) telegramCall(ctx context.Context, token, method string, params map[string]any) (map[string]any, error) {
	var body io.Reader
	if params != nil {
		b, _ := json.Marshal(params)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, telegramAPIBase+"bot"+token+"/"+method, body)
	if err != nil {
		return nil, err
	}
	if params != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Telegram could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("Telegram answered with something unreadable")
	}
	if ok, _ := out["ok"].(bool); !ok {
		desc, _ := out["description"].(string)
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		// Never echo a token-bearing URL; descriptions are safe (Telegram redacts them too).
		return out, botErr("telegram_refused", redactConnectorText(desc))
	}
	return out, nil
}

func telegramResultMap(out map[string]any) map[string]any {
	if r, ok := out["result"].(map[string]any); ok {
		return r
	}
	return map[string]any{}
}

// telegramConnectToken links a pasted BotFather token to a bot.
func (s *runtimeServer) telegramConnectToken(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID                string `json:"botId"`
		Token                string `json:"token"`
		ReplaceTelegramBotID string `json:"replaceTelegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	token := strings.TrimSpace(p.Token)
	if !telegramTokenPattern.MatchString(token) {
		return nil, botErr("invalid_argument", "Paste the token @BotFather gave you (<numbers>:<secret>)")
	}
	tgID := strings.SplitN(token, ":", 2)[0]
	me, err := s.telegramCall(ctx, token, "getMe", nil)
	if err != nil {
		return nil, botErr("unauthorized", "Telegram refused that bot token")
	}
	meRes := telegramResultMap(me)
	username, _ := meRes["username"].(string)
	botName, _ := meRes["first_name"].(string)
	sec := telegramSecret{Token: token, BotID: tgID, BotUsername: username, BotName: botName, ClaimCode: randomAlnum(6)}
	if v, ok := meRes["can_read_all_group_messages"].(bool); ok {
		sec.CanReadAllGroupMessages = v
	}
	if v, ok := meRes["can_join_groups"].(bool); ok {
		sec.CanJoinGroups = v
	}
	if v, ok := meRes["has_topics_enabled"].(bool); ok {
		sec.HasTopicsEnabled = v
	}
	// A webhook already delivering this bot's updates is reported before Orca takes over.
	if wh, whErr := s.telegramCall(ctx, token, "getWebhookInfo", nil); whErr == nil {
		res := telegramResultMap(wh)
		if u, _ := res["url"].(string); u != "" {
			sec.WebhookConflictURL = u
			_ = s.saveConnectorSecret(telegramSecretName(p.BotID, tgID), sec)
			return map[string]any{"status": "webhook_conflict", "webhookUrl": u, "value": map[string]any{"status": "webhook_conflict", "webhookUrl": u}}, nil
		}
	}
	// Reconnect: carry the old link's people and owner across.
	if p.ReplaceTelegramBotID != "" && p.ReplaceTelegramBotID != tgID {
		var old telegramSecret
		if ok, _ := s.loadConnectorSecret(telegramSecretName(p.BotID, p.ReplaceTelegramBotID), &old); ok {
			sec.OwnerTelegramUserID, sec.OwnerName, sec.OwnerUsername = old.OwnerTelegramUserID, old.OwnerName, old.OwnerUsername
			_ = s.deleteConnectorSecret(telegramSecretName(p.BotID, p.ReplaceTelegramBotID))
			_ = s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
				var keep []map[string]any
				for _, m := range botListOf(rec, "telegramBots") {
					if mapString(m, "telegramBotId") != p.ReplaceTelegramBotID {
						keep = append(keep, m)
					}
				}
				rec["telegramBots"] = toAnySlice(keep)
				return nil
			})
		}
	}
	if err := s.saveConnectorSecret(telegramSecretName(p.BotID, tgID), sec); err != nil {
		return nil, err
	}
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		link := map[string]any{"telegramBotId": tgID, "botUsername": username, "botName": botName}
		if sec.OwnerTelegramUserID != "" {
			link["ownerTelegramUserId"] = sec.OwnerTelegramUserID
			link["ownerName"] = sec.OwnerName
			link["ownerUsername"] = sec.OwnerUsername
		}
		list := botListOf(b, "telegramBots")
		found := false
		for i, m := range list {
			if mapString(m, "telegramBotId") == tgID {
				list[i], found = link, true
			}
		}
		if !found {
			list = append(list, link)
		}
		b["telegramBots"] = toAnySlice(list)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	status := s.telegramStatus(p.BotID, sec)
	return map[string]any{"status": "connected", "bot": status, "value": map[string]any{"status": "connected", "bot": status}}, nil
}

func (s *runtimeServer) telegramStatus(botID string, sec telegramSecret) map[string]any {
	st := map[string]any{
		"telegramBotId": sec.BotID, "botId": botID, "botUsername": sec.BotUsername,
		"canReadAllGroupMessages": sec.CanReadAllGroupMessages, "canJoinGroups": sec.CanJoinGroups,
		"hasTopicsEnabled": sec.HasTopicsEnabled,
	}
	if sec.BotName != "" {
		st["botName"] = sec.BotName
	}
	if sec.OwnerTelegramUserID != "" {
		st["ownerTelegramUserId"] = sec.OwnerTelegramUserID
		st["ownerName"] = sec.OwnerName
		if sec.OwnerUsername != "" {
			st["ownerUsername"] = sec.OwnerUsername
		}
	}
	if sec.WebhookConflictURL != "" {
		st["webhookConflictUrl"] = sec.WebhookConflictURL
	}
	loopKey := connectorLoopKey(botID, connTelegram, sec.BotID)
	stt := s.connectors().statusOf(loopKey)
	poll := firstNonempty(stt.PollState, "disconnected")
	if s.connectors().loopRunning(loopKey) && poll == "disconnected" {
		poll = "connected"
	}
	st["pollState"] = poll
	if stt.LastError != "" {
		st["lastError"] = stt.LastError
	}
	return st
}

func (s *runtimeServer) telegramState(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	bots := []any{}
	for _, link := range botListOf(b, "telegramBots") {
		tgID := mapString(link, "telegramBotId")
		var sec telegramSecret
		_, _ = s.loadConnectorSecret(telegramSecretName(p.BotID, tgID), &sec)
		if sec.Token == "" {
			sec.BotID, sec.BotUsername = tgID, mapString(link, "botUsername")
		}
		bots = append(bots, s.telegramStatus(p.BotID, sec))
	}
	return map[string]any{"bots": bots}, nil
}

func (s *runtimeServer) telegramStartPairing(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID                string `json:"botId"`
		ReplaceTelegramBotID string `json:"replaceTelegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	if b != nil {
		if n := len(botListOf(b, "telegramBots")); n >= 8 {
			return nil, botErr("telegram_link_limit", "A bot has at most 8 Telegram bots")
		}
	}
	pairingID := "tgp_" + randomAlnum(20)
	suggested := "orca_" + botHandle(b) + "_bot"
	exp := time.Now().Add(10 * time.Minute).UnixMilli()
	if err := s.saveConnectorSecret("telegram:pairing:"+pairingID, map[string]any{"botId": p.BotID, "expiresAt": exp, "replace": p.ReplaceTelegramBotID, "suggested": suggested}); err != nil {
		return nil, err
	}
	res := map[string]any{"pairingId": pairingID, "suggestedUsername": suggested, "deepLink": "https://t.me/BotFather?start=newbot", "expiresAt": exp}
	return map[string]any{"pairingId": pairingID, "suggestedUsername": suggested, "deepLink": res["deepLink"], "expiresAt": exp, "value": res}, nil
}

func (s *runtimeServer) telegramPollPairing(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		PairingID string `json:"pairingId"`
	}
	_ = json.Unmarshal(raw, &p)
	var rec struct {
		BotID     string `json:"botId"`
		ExpiresAt int64  `json:"expiresAt"`
		Token     string `json:"token,omitempty"`
	}
	ok, _ := s.loadConnectorSecret("telegram:pairing:"+p.PairingID, &rec)
	if !ok || rec.ExpiresAt < time.Now().UnixMilli() {
		return map[string]any{"status": "expired", "value": map[string]any{"status": "expired"}}, nil
	}
	return map[string]any{"status": "pending", "expiresAt": rec.ExpiresAt, "value": map[string]any{"status": "pending", "expiresAt": rec.ExpiresAt}}, nil
}

func (s *runtimeServer) telegramCancelPairing(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		PairingID string `json:"pairingId"`
	}
	_ = json.Unmarshal(raw, &p)
	_ = s.deleteConnectorSecret("telegram:pairing:" + p.PairingID)
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) telegramClaimState(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TelegramBotID string `json:"telegramBotId"`
		BotID         string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	sec, botID, ok := s.telegramSecretOf(ctx, p.BotID, p.TelegramBotID)
	if !ok {
		return nil, botErr("not_connected", "That Telegram bot is not connected")
	}
	st := s.telegramStatus(botID, sec)
	if sec.OwnerTelegramUserID != "" {
		return map[string]any{"status": "claimed", "bot": st, "value": map[string]any{"status": "claimed", "bot": st}}, nil
	}
	return map[string]any{"status": "pending", "bot": st, "code": sec.ClaimCode, "value": map[string]any{"status": "pending", "bot": st, "code": sec.ClaimCode}}, nil
}

func (s *runtimeServer) telegramSecretOf(ctx context.Context, botID, tgID string) (telegramSecret, string, bool) {
	var out telegramSecret
	if botID == "" {
		bots, _ := s.readBots(ctx)
		for _, b := range bots {
			for _, link := range botListOf(b, "telegramBots") {
				if mapString(link, "telegramBotId") == tgID {
					botID = botString(b, "id")
				}
			}
		}
	}
	if botID != "" {
		if ok, _ := s.loadConnectorSecret(telegramSecretName(botID, tgID), &out); ok && out.Token != "" {
			return out, botID, true
		}
	}
	return out, botID, false
}

func (s *runtimeServer) telegramCheckPrivacy(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TelegramBotID string `json:"telegramBotId"`
		BotID         string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	sec, botID, ok := s.telegramSecretOf(ctx, p.BotID, p.TelegramBotID)
	if !ok {
		return nil, botErr("not_connected", "That Telegram bot is not connected")
	}
	me, err := s.telegramCall(ctx, sec.Token, "getMe", nil)
	if err != nil {
		return map[string]any{"status": "auth_error", "error": err.Error()}, nil
	}
	res := telegramResultMap(me)
	if v, ok := res["can_read_all_group_messages"].(bool); ok {
		sec.CanReadAllGroupMessages = v
	}
	if v, ok := res["can_join_groups"].(bool); ok {
		sec.CanJoinGroups = v
	}
	if v, ok := res["has_topics_enabled"].(bool); ok {
		sec.HasTopicsEnabled = v
	}
	_ = s.saveConnectorSecret(telegramSecretName(botID, sec.BotID), sec)
	if wh, whErr := s.telegramCall(ctx, sec.Token, "getWebhookInfo", nil); whErr == nil {
		resW := telegramResultMap(wh)
		sec.WebhookConflictURL, _ = resW["url"].(string)
		_ = s.saveConnectorSecret(telegramSecretName(botID, sec.BotID), sec)
	}
	return map[string]any{
		"status": "ok", "canReadAllGroupMessages": sec.CanReadAllGroupMessages,
		"canJoinGroups": sec.CanJoinGroups, "hasTopicsEnabled": sec.HasTopicsEnabled,
		"value": map[string]any{"status": "ok", "canReadAllGroupMessages": sec.CanReadAllGroupMessages, "canJoinGroups": sec.CanJoinGroups, "hasTopicsEnabled": sec.HasTopicsEnabled},
	}, nil
}

func (s *runtimeServer) telegramPeople(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		TelegramBotID string `json:"telegramBotId"`
		Query         string `json:"query"`
		BotID         string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	people := []any{}
	seen := map[string]bool{}
	needle := strings.ToLower(strings.TrimSpace(p.Query))
	add := func(id, name, username string) {
		if id == "" || seen[id] {
			return
		}
		if needle != "" && !strings.Contains(strings.ToLower(name+" "+username), needle) {
			return
		}
		seen[id] = true
		entry := map[string]any{"userId": id, "name": name}
		if username != "" {
			entry["username"] = username
		}
		people = append(people, entry)
	}
	b, _ := s.botByID(ctx, p.BotID)
	if b != nil {
		if members, ok := b["members"].([]any); ok {
			for _, rm := range members {
				m, _ := rm.(map[string]any)
				if mapString(m, "source") != connTelegram {
					continue
				}
				add(mapString(m, "id"), mapString(m, "name"), "")
			}
		}
	}
	if raddr, ok := s.secretSeenTelegramPeople(p.BotID, p.TelegramBotID); ok {
		for _, e := range raddr {
			add(e.userID, e.name, e.username)
		}
	}
	return map[string]any{"people": people}, nil
}

type telegramSeenPerson struct {
	userID   string
	name     string
	username string
}

func (s *runtimeServer) secretSeenTelegramPeople(botID, tgID string) ([]telegramSeenPerson, bool) {
	var list []telegramSeenPerson
	if ok, _ := s.loadConnectorSecret("telegram:people:"+safeFileID(botID)+":"+safeFileID(tgID), &list); !ok {
		return nil, false
	}
	return list, true
}

func (s *runtimeServer) recordTelegramPerson(botID, tgID string, p telegramSeenPerson) {
	key := "telegram:people:" + safeFileID(botID) + ":" + safeFileID(tgID)
	list, _ := s.secretSeenTelegramPeople(botID, tgID)
	for i := range list {
		if list[i].userID == p.userID {
			list[i] = p
			_ = s.saveConnectorSecret(key, list)
			return
		}
	}
	if len(list) > 200 {
		list = list[len(list)-200:]
	}
	list = append(list, p)
	_ = s.saveConnectorSecret(key, list)
}

func (s *runtimeServer) telegramExportDiagnostics(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID         string `json:"botId"`
		TelegramBotID string `json:"telegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	sec, botID, ok := s.telegramSecretOf(ctx, p.BotID, p.TelegramBotID)
	if !ok {
		return nil, botErr("not_connected", "That Telegram bot is not connected")
	}
	diag := map[string]any{
		"botId": botID, "telegramBotId": sec.BotID, "botUsername": sec.BotUsername,
		"hasOwner": sec.OwnerTelegramUserID != "", "canReadAllGroupMessages": sec.CanReadAllGroupMessages,
		"canJoinGroups": sec.CanJoinGroups, "hasTopicsEnabled": sec.HasTopicsEnabled,
		"webhookConflictUrl": sec.WebhookConflictURL, "pollState": s.telegramStatus(botID, sec)["pollState"],
	}
	b, _ := json.MarshalIndent(diag, "", "  ")
	return map[string]any{"json": string(b), "value": map[string]any{"json": string(b)}}, nil
}

func (s *runtimeServer) telegramDisconnect(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID         string `json:"botId"`
		TelegramBotID string `json:"telegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	s.connectors().stopLoop(connectorLoopKey(p.BotID, connTelegram, p.TelegramBotID))
	_ = s.deleteConnectorSecret(telegramSecretName(p.BotID, p.TelegramBotID))
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		var keep []map[string]any
		for _, m := range botListOf(b, "telegramBots") {
			if mapString(m, "telegramBotId") != p.TelegramBotID {
				keep = append(keep, m)
			}
		}
		b["telegramBots"] = toAnySlice(keep)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) telegramClearWebhookAndConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		PairingID     string `json:"pairingId"`
		BotID         string `json:"botId"`
		TelegramBotID string `json:"telegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.TelegramBotID == "" && p.PairingID != "" {
		var rec struct {
			BotID string `json:"botId"`
			Token string `json:"token"`
		}
		if ok, _ := s.loadConnectorSecret("telegram:pairing:"+p.PairingID, &rec); ok && rec.Token != "" {
			return s.telegramConnectToken(ctx, mustJSON(map[string]any{"botId": rec.BotID, "token": rec.Token}))
		}
	}
	sec, botID, ok := s.telegramSecretOf(ctx, p.BotID, p.TelegramBotID)
	if !ok {
		return nil, botErr("not_connected", "That Telegram bot is not connected")
	}
	if _, err := s.telegramCall(ctx, sec.Token, "deleteWebhook", map[string]any{"drop_pending_updates": false}); err != nil {
		return nil, err
	}
	sec.WebhookConflictURL = ""
	_ = s.saveConnectorSecret(telegramSecretName(botID, sec.BotID), sec)
	s.reconcileConnectors(ctx)
	return map[string]any{"status": "connected", "bot": s.telegramStatus(botID, sec)}, nil
}

func (s *runtimeServer) telegramRetry(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID         string `json:"botId"`
		TelegramBotID string `json:"telegramBotId"`
	}
	_ = json.Unmarshal(raw, &p)
	sec, botID, ok := s.telegramSecretOf(ctx, p.BotID, p.TelegramBotID)
	if !ok {
		return nil, botErr("not_connected", "That Telegram bot is not connected")
	}
	key := connectorLoopKey(botID, connTelegram, sec.BotID)
	s.connectors().stopLoop(key)
	s.connectors().setStatus(key, connectorStatus{Kind: connTelegram, Instance: sec.BotID, State: "on", PollState: "connecting", UpdatedAt: time.Now().UnixMilli()})
	s.reconcileConnectors(ctx)
	return map[string]any{"status": "connecting", "pollState": "connecting"}, nil
}

// runTelegramLoop long-polls getUpdates until the context ends.
func (s *runtimeServer) runTelegramLoop(ctx context.Context, key string, d connectorDesired) {
	m := s.connectors()
	var sec telegramSecret
	if ok, _ := s.loadConnectorSecret(telegramSecretName(d.BotID, d.Instance), &sec); !ok || sec.Token == "" {
		m.setStatus(key, connectorStatus{Kind: connTelegram, Instance: d.Instance, State: "error", PollState: "disconnected", LastError: "Telegram bot token missing", UpdatedAt: time.Now().UnixMilli()})
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		ctxCall, cancel := context.WithTimeout(ctx, telegramPollTimeout+10*time.Second)
		params := map[string]any{"timeout": int(telegramPollTimeout.Seconds()), "allowed_updates": []string{"message", "callback_query"}}
		if sec.Offset > 0 {
			params["offset"] = sec.Offset
		}
		m.setStatus(key, connectorStatus{Kind: connTelegram, Instance: d.Instance, State: "on", PollState: "connected", UpdatedAt: time.Now().UnixMilli()})
		out, err := s.telegramCall(ctxCall, sec.Token, "getUpdates", params)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			state := "reconnecting"
			if strings.Contains(strings.ToLower(err.Error()), "unauthorized") || strings.Contains(strings.ToLower(err.Error()), "401") {
				state = "auth_error"
			}
			m.setStatus(key, connectorStatus{Kind: connTelegram, Instance: d.Instance, State: "on", PollState: state, LastError: err.Error(), UpdatedAt: time.Now().UnixMilli()})
			if !sleepCtx(ctx, backoff) {
				break
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = time.Second
		updates, _ := out["result"].([]any)
		for _, ru := range updates {
			u, _ := ru.(map[string]any)
			if u == nil {
				continue
			}
			if id, ok := u["update_id"].(float64); ok && int64(id) >= sec.Offset {
				sec.Offset = int64(id) + 1
			}
			msg, _ := u["message"].(map[string]any)
			if msg == nil {
				continue
			}
			s.handleTelegramMessage(ctx, d.BotID, &sec, msg)
		}
		if len(updates) > 0 {
			_ = s.saveConnectorSecret(telegramSecretName(d.BotID, d.Instance), sec)
		}
		m.setStatus(key, connectorStatus{Kind: connTelegram, Instance: d.Instance, State: "on", PollState: "connected", LastPollAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli()})
		if len(updates) == 0 {
			if !sleepCtx(ctx, 200*time.Millisecond) {
				break
			}
		}
	}
	m.setStatus(key, connectorStatus{Kind: connTelegram, Instance: d.Instance, State: "off", UpdatedAt: time.Now().UnixMilli()})
}

func (s *runtimeServer) handleTelegramMessage(ctx context.Context, botID string, sec *telegramSecret, msg map[string]any) {
	from, _ := msg["from"].(map[string]any)
	chat, _ := msg["chat"].(map[string]any)
	if from == nil || chat == nil {
		return
	}
	if isBot, _ := from["is_bot"].(bool); isBot {
		return
	}
	userID := telegramIDString(from["id"])
	if userID == "" {
		return
	}
	firstName, _ := from["first_name"].(string)
	lastName, _ := from["last_name"].(string)
	name := strings.TrimSpace(firstName + " " + lastName)
	username, _ := from["username"].(string)
	text, _ := msg["text"].(string)
	chatID := telegramIDString(chat["id"])
	chatType, _ := chat["type"].(string)
	rec := telegramSeenPerson{userID: userID, name: firstNonempty(name, username, userID), username: username}
	s.recordTelegramPerson(botID, sec.BotID, rec)
	// Owner claim: a pasted token's owner sends the claim code in a DM.
	if sec.OwnerTelegramUserID == "" && sec.ClaimCode != "" && strings.Contains(text, sec.ClaimCode) {
		sec.OwnerTelegramUserID, sec.OwnerName, sec.OwnerUsername = userID, rec.name, username
		_ = s.saveConnectorSecret(telegramSecretName(botID, sec.BotID), *sec)
		_ = s.mutateBot(ctx, botID, func(b botRecord) error {
			for _, m := range botListOf(b, "telegramBots") {
				if mapString(m, "telegramBotId") == sec.BotID {
					m["ownerTelegramUserId"], m["ownerName"], m["ownerUsername"] = userID, rec.name, username
				}
			}
			return nil
		})
		return
	}
	botUsername := sec.BotUsername
	textNoMention := text
	for _, mention := range []string{"@" + botUsername, "@" + strings.ToLower(botUsername)} {
		textNoMention = strings.ReplaceAll(strings.ReplaceAll(textNoMention, mention, ""), strings.ToLower(mention), "")
	}
	mentioned := strings.Contains(strings.ToLower(text), "@"+strings.ToLower(botUsername))
	// A reply to one of the bot's own messages also continues a conversation.
	replyTo, _ := msg["reply_to_message"].(map[string]any)
	if replyTo != nil {
		if rf, _ := replyTo["from"].(map[string]any); rf != nil {
			if ru, _ := rf["username"].(string); strings.EqualFold(ru, botUsername) {
				mentioned = true
			}
		}
	}
	isGroup := chatType == "group" || chatType == "supergroup"
	if isGroup && !mentioned && !strings.Contains(rec.name, sec.ClaimCode) {
		// With group privacy on, Telegram does not deliver ordinary group messages anyway.
		if sec.CanReadAllGroupMessages {
			return
		}
		return
	}
	if !isGroup && strings.TrimSpace(textNoMention) == "" {
		return
	}
	threadID := ""
	if msgID := msg["message_thread_id"]; msgID != nil {
		threadID = telegramIDString(msgID)
	}
	// A forum topic starts/continues its own conversation.
	threadKey := "tg:" + chatID
	if threadID != "" {
		threadKey += ":" + threadID
	} else if isGroup {
		root := telegramIDString(msg["message_id"])
		threadKey += ":" + root
	}
	token := sec.Token
	event := "mentioned"
	if !isGroup {
		event = "dm"
	}
	s.emitConnectorEvent(ctx, connectorEvent{
		BotID: botID, Source: connTelegram, Event: event,
		Key:   "tg:" + chatID + ":" + firstNonempty(telegramIDString(msg["message_id"]), threadID) + ":" + event,
		Place: firstNonempty(chatType, "telegram") + ":" + chatID, Person: rec.name, PersonID: userID,
		Text: strings.TrimSpace(textNoMention), At: time.Now().UnixMilli(),
	})
	s.acceptConnectorAsk(ctx, connectorAsk{
		BotID: botID, Connector: connTelegram, PersonID: userID, PersonName: rec.name,
		BotName: "", Place: firstNonempty(chatType, "telegram") + ":" + chatID, ThreadKey: threadKey,
		Text: strings.TrimSpace(textNoMention), Reply: func(rctx context.Context, reply string) error {
			params := map[string]any{"chat_id": chatID, "text": reply}
			if threadID != "" {
				params["message_thread_id"] = telegramNumber(threadID)
			} else if !isGroup {
				params["reply_to_message_id"] = msg["message_id"]
			}
			_, err := s.telegramCall(rctx, token, "sendMessage", params)
			return err
		},
	}, func(rctx context.Context, ask connectorAsk) error {
		return s.deliverConnectorAsk(rctx, ask)
	})
}

func telegramIDString(v any) string {
	switch t := v.(type) {
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	}
	return ""
}

func telegramNumber(s string) any {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return s
	}
	return n
}

var _ = url.Values{}
