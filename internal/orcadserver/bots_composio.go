package orcadserver

// Composio connector: the owner brings their own Composio API key (stored encrypted through
// botsecret, never returned or logged beyond its last 4 characters). Apps, sign-ins, connects and
// disconnects call Composio's API directly from this computer.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var composioAPIBase = "https://backend.composio.dev/api/v3/"

type composioKeySecret struct {
	APIKey string `json:"apiKey"`
	State  string `json:"state,omitempty"` // ok | rejected
}

const composioKeySecretName = "composio:key"

func (s *runtimeServer) composioKey() (composioKeySecret, bool) {
	var k composioKeySecret
	ok, err := s.loadConnectorSecret(composioKeySecretName, &k)
	if err != nil {
		return composioKeySecret{State: "unreadable"}, true
	}
	return k, ok && strings.TrimSpace(k.APIKey) != ""
}

func (s *runtimeServer) composioCall(ctx context.Context, method, path string, body any, out any) (int, error) {
	k, ok := s.composioKey()
	if !ok || k.APIKey == "" {
		return 0, botErr("composio_no_key", "Add a Composio API key first")
	}
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, composioAPIBase+strings.TrimPrefix(path, "/"), r)
	if err != nil {
		return 0, err
	}
	req.Header.Set("x-api-key", k.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return 0, botErr("composio_unavailable", "Composio could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		k.State = "rejected"
		_ = s.saveConnectorSecret(composioKeySecretName, k)
		return resp.StatusCode, botErr("composio_key_rejected", "Composio refused the saved API key")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, botErr("composio_refused", fmt.Sprintf("Composio answered %d", resp.StatusCode))
	}
	if out != nil && len(data) > 0 {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

func composioHint(key string) string {
	if len(key) <= 4 {
		return ""
	}
	return key[len(key)-4:]
}

func (s *runtimeServer) composioStateKey() string {
	k, ok := s.composioKey()
	if !ok {
		if k.State == "unreadable" {
			return "unreadable"
		}
		return "none"
	}
	if k.State == "rejected" {
		return "rejected"
	}
	return "ok"
}

func composioUserID(botID string) string { return "orca-bot-" + botID }

func (s *runtimeServer) composioBotMeta(b botRecord) bool {
	on, _ := b["composioAdded"].(bool)
	return on
}

func (s *runtimeServer) composioKeyRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	k, ok := s.composioKey()
	var hint any
	if ok {
		hint = composioHint(k.APIKey)
	}
	return map[string]any{"key": firstNonempty(k.State, map[bool]string{true: "ok", false: "none"}[ok]), "hint": hint, "events": nil}, nil
}

func (s *runtimeServer) composioSetKey(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Key   string `json:"key"`
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	key := strings.TrimSpace(p.Key)
	if key == "" || len(key) > 512 {
		return nil, botErr("invalid_argument", "Paste your Composio API key")
	}
	k := composioKeySecret{APIKey: key, State: "ok"}
	if err := s.saveConnectorSecret(composioKeySecretName, k); err != nil {
		return nil, err
	}
	if code, err := s.composioCall(ctx, http.MethodGet, "connected_accounts?limit=1", nil, nil); err != nil {
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			return map[string]any{"ok": false, "key": "rejected", "error": "Composio refused that key"}, nil
		}
	}
	return map[string]any{"ok": true, "key": "ok", "hint": composioHint(key)}, nil
}

func (s *runtimeServer) composioRemoveKey(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if err := s.deleteConnectorSecret(composioKeySecretName); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) composioDeclineKey(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.BotID != "" {
		_ = s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			b["composioKeyDeclined"] = true
			return nil
		})
	}
	return map[string]any{"ok": true, "declined": true}, nil
}

func (s *runtimeServer) composioStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	added := false
	if b, _ := s.byBotIDRaw(ctx, p.BotID); b != nil {
		added = s.composioBotMeta(b)
	}
	return map[string]any{"key": s.composioStateKey(), "limit": nil, "added": added}, nil
}

func (s *runtimeServer) composioApps(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID  string `json:"botId"`
		Search string `json:"search"`
		Cursor string `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &p)
	if _, ok := s.composioKey(); !ok {
		return map[string]any{"apps": []any{}, "nextCursor": nil}, nil
	}
	q := url.Values{"limit": {"50"}}
	if p.Search != "" {
		q.Set("search", p.Search)
	}
	if p.Cursor != "" {
		q.Set("cursor", p.Cursor)
	}
	var out struct {
		Items []struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
			Meta struct {
				Description string `json:"description"`
				Logo        string `json:"logo"`
			} `json:"meta"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	if _, err := s.composioCall(ctx, http.MethodGet, "toolkits?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	apps := make([]any, 0, len(out.Items))
	for _, it := range out.Items {
		desc := it.Meta.Description
		if len(desc) > 160 {
			desc = desc[:160]
		}
		entry := map[string]any{"slug": it.Slug, "name": firstNonempty(it.Name, it.Slug), "description": desc, "signIn": "composio", "logo": nil}
		if it.Meta.Logo != "" {
			entry["logo"] = it.Meta.Logo
		}
		apps = append(apps, entry)
	}
	var next any
	if out.NextCursor != "" {
		next = out.NextCursor
	}
	return map[string]any{"apps": apps, "nextCursor": next}, nil
}

func (s *runtimeServer) composioApp(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		App string `json:"app"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.App == "" {
		return nil, botErr("invalid_argument", "Name an app by its Composio slug")
	}
	var out struct {
		Name string `json:"name"`
		Meta struct {
			Description string `json:"description"`
			Logo        string `json:"logo"`
		} `json:"meta"`
	}
	if _, err := s.composioCall(ctx, http.MethodGet, "toolkits/"+url.PathEscape(p.App), nil, &out); err != nil {
		return nil, err
	}
	return map[string]any{"app": map[string]any{"slug": p.App, "name": firstNonempty(out.Name, p.App), "description": out.Meta.Description, "logo": nullableString(out.Meta.Logo), "signIn": "composio"}}, nil
}

func (s *runtimeServer) composioConnections(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if _, ok := s.composioKey(); !ok {
		return map[string]any{"connections": []any{}, "pending": []any{}}, nil
	}
	var out struct {
		Items []struct {
			ID      string `json:"id"`
			Toolkit struct {
				Slug string `json:"slug"`
				Name string `json:"name"`
			} `json:"toolkit"`
			Status  string `json:"status"`
			Account struct {
				DisplayName string `json:"display_name"`
				Email       string `json:"email"`
			} `json:"account"`
		} `json:"items"`
	}
	q := url.Values{"user_ids": {composioUserID(p.BotID)}}
	if _, err := s.composioCall(ctx, http.MethodGet, "connected_accounts?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	conns := make([]any, 0, len(out.Items))
	for _, it := range out.Items {
		label := firstNonempty(it.Account.DisplayName, it.Account.Email)
		conns = append(conns, map[string]any{
			"id": it.ID, "app": it.Toolkit.Slug, "name": firstNonempty(it.Toolkit.Name, it.Toolkit.Slug),
			"status": firstNonempty(strings.ToLower(it.Status), "active"), "label": nullableString(label),
		})
	}
	pending := []any{}
	if list, ok := s.composioPending(p.BotID); ok {
		for _, pnd := range list {
			pending = append(pending, map[string]any{"app": pnd.App, "url": pnd.URL, "startedAt": pnd.StartedAt})
		}
	}
	return map[string]any{"connections": conns, "pending": pending}, nil
}

type composioPendingConnect struct {
	App       string `json:"app"`
	URL       string `json:"url"`
	StartedAt int64  `json:"startedAt"`
	ID        string `json:"id,omitempty"`
}

func (s *runtimeServer) composioPending(botID string) ([]composioPendingConnect, bool) {
	var list []composioPendingConnect
	ok, _ := s.loadConnectorSecret("composio:pending:"+safeFileID(botID), &list)
	return list, ok
}

func (s *runtimeServer) composioConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
		App   string `json:"app"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.App == "" {
		return nil, botErr("invalid_argument", "Name an app by its Composio slug")
	}
	var out struct {
		ID          string `json:"id"`
		RedirectURL string `json:"redirect_url"`
		URL         string `json:"url"`
	}
	body := map[string]any{"toolkit_slug": p.App, "user_id": composioUserID(p.BotID), "callback_url": "http://127.0.0.1:43827/composio/callback"}
	if _, err := s.composioCall(ctx, http.MethodPost, "connected_accounts/link", body, &out); err != nil {
		return nil, err
	}
	link := firstNonempty(out.RedirectURL, out.URL)
	if link == "" {
		return nil, botErr("composio_refused", "Composio did not return a sign-in link")
	}
	list, _ := s.composioPending(p.BotID)
	list = append(list, composioPendingConnect{App: p.App, URL: link, StartedAt: time.Now().UnixMilli(), ID: out.ID})
	if len(list) > 20 {
		list = list[len(list)-20:]
	}
	_ = s.saveConnectorSecret("composio:pending:"+safeFileID(p.BotID), list)
	return map[string]any{"url": link, "connectUrl": link, "id": out.ID, "app": p.App}, nil
}

func (s *runtimeServer) composioDisconnect(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID     string `json:"botId"`
		AccountID string `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.AccountID == "" {
		return nil, botErr("invalid_argument", "Missing account id")
	}
	if _, err := s.composioCall(ctx, http.MethodDelete, "connected_accounts/"+url.PathEscape(p.AccountID), nil, nil); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) composioCancelConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
		App   string `json:"app"`
	}
	_ = json.Unmarshal(raw, &p)
	list, _ := s.composioPending(p.BotID)
	var keep []composioPendingConnect
	for _, c := range list {
		if p.App != "" && c.App != p.App {
			keep = append(keep, c)
		}
	}
	_ = s.saveConnectorSecret("composio:pending:"+safeFileID(p.BotID), keep)
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) composioAdd(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		b["composioAdded"] = true
		return nil
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "added": true}, nil
}

func (s *runtimeServer) composioRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		delete(b, "composioAdded")
		return nil
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) composioStartSetup(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
		App   string `json:"app"`
	}
	_ = json.Unmarshal(raw, &p)
	if _, ok := s.composioKey(); !ok {
		return map[string]any{"needsKey": true, "ready": false, "app": p.App}, nil
	}
	return map[string]any{"needsKey": false, "ready": true, "app": p.App}, nil
}

func (s *runtimeServer) composioCheckLimit(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, ok := s.composioKey(); !ok {
		return map[string]any{"limit": nil}, nil
	}
	code, err := s.composioCall(ctx, http.MethodGet, "connected_accounts?limit=1", nil, nil)
	if code == http.StatusTooManyRequests {
		return map[string]any{"limit": map[string]any{"retryAt": time.Now().Add(time.Minute).UnixMilli()}}, nil
	}
	if err != nil {
		return map[string]any{"limit": nil}, nil
	}
	return map[string]any{"limit": nil}, nil
}

func (s *runtimeServer) composioEventsStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID   string `json:"botId"`
		HookID  string `json:"hookId"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(raw, &p)
	var m map[string]any
	_, _ = s.loadConnectorSecret("composio:events", &m)
	if m == nil {
		m = map[string]any{}
	}
	key := p.BotID + ":" + p.HookID + ":" + p.Trigger
	entry, ok := m[key].(map[string]any)
	if !ok {
		return map[string]any{"configured": false, "status": "none"}, nil
	}
	return map[string]any{"configured": true, "status": "active", "entry": entry}, nil
}

func (s *runtimeServer) composioSetUpEvents(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID   string `json:"botId"`
		HookID  string `json:"hookId"`
		Trigger string `json:"trigger"`
		Config  string `json:"config"`
	}
	_ = json.Unmarshal(raw, &p)
	var m map[string]any
	_, _ = s.loadConnectorSecret("composio:events", &m)
	if m == nil {
		m = map[string]any{}
	}
	key := p.BotID + ":" + p.HookID + ":" + p.Trigger
	m[key] = map[string]any{"trigger": p.Trigger, "config": p.Config, "configuredAt": time.Now().UnixMilli()}
	if err := s.saveConnectorSecret("composio:events", m); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "configured": true, "status": "active"}, nil
}

func (s *runtimeServer) composioEventsByHand(ctx context.Context, raw json.RawMessage) (any, error) {
	return map[string]any{"steps": []any{}, "note": "Create the trigger in Composio's dashboard pointing at the bot's webhook URL."}, nil
}
