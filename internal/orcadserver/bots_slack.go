package orcadserver

// Slack connector (local-first). There is no Orca-hosted Slack app and no relay: the owner gives
// a Slack App Configuration Token (xoxe-), stored encrypted in botsecret; Orca creates one app
// per bot through Slack's API, and the bot's computer keeps a Socket Mode connection open with
// the app's app-level token. Mentions and DMs reach the bot through the frozen inbound gate and
// replies go back in the same thread with chat.postMessage.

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

	"github.com/coder/websocket"
)

var slackAPIBase = "https://slack.com/api/"

var slackSocketBackoff = 2 * time.Second
var slackMaxBackoff = time.Minute

const slackSocketMaxBackoff = 2 * time.Minute

type slackGrant struct {
	RefreshToken string `json:"refreshToken"`
	AccessToken  string `json:"accessToken,omitempty"`
	TeamID       string `json:"teamId,omitempty"`
	TeamName     string `json:"teamName,omitempty"`
}

type slackWorkspaceSecret struct {
	AppID         string `json:"appId,omitempty"`
	TeamID        string `json:"teamId,omitempty"`
	TeamName      string `json:"teamName,omitempty"`
	InstallURL    string `json:"installUrl,omitempty"`
	Installed     bool   `json:"installed,omitempty"`
	BotToken      string `json:"botToken,omitempty"`
	AppToken      string `json:"appToken,omitempty"`
	SigningSecret string `json:"signingSecret,omitempty"`
	BotUserID     string `json:"botUserId,omitempty"`
	InstallerID   string `json:"installerUserId,omitempty"`
	PostAs        string `json:"postAs,omitempty"`
}

const slackGrantSecret = "slack:grant"

func slackBotsSecretName(botID, teamID string) string {
	return connectorSecretName(botID, connSlack, teamID)
}

func (s *runtimeServer) slackCallAPI(ctx context.Context, token, method string, form url.Values) (map[string]any, error) {
	if form == nil {
		form = url.Values{}
	}
	var body io.Reader
	jsonBody := strings.HasPrefix(method, "apps.manifest.")
	if jsonBody {
		b, _ := json.Marshal(formToMap(form))
		body = bytes.NewReader(b)
	} else {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, slackAPIBase+method, body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if jsonBody {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	} else {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Slack could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("Slack answered with something unreadable")
	}
	if ok, _ := out["ok"].(bool); !ok {
		code, _ := out["error"].(string)
		if code == "" {
			code = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		return out, botErr("slack_refused", firstNonempty(code, "slack_refused"))
	}
	return out, nil
}

func formToMap(v url.Values) map[string]any {
	out := map[string]any{}
	for k, vals := range v {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}

// slackGrantRefresh exchanges the saved configuration refresh token when Slack returns a new one.
func (s *runtimeServer) slackConfigToken(ctx context.Context) (slackGrant, error) {
	var g slackGrant
	ok, _ := s.loadConnectorSecret(slackGrantSecret, &g)
	if !ok || g.RefreshToken == "" {
		return g, botErr("signed_out", "No Slack App Configuration Token is saved; add one with bots.slack.saveGrant")
	}
	if g.AccessToken != "" {
		return g, nil
	}
	// Slack's tooling.tokens.rotate turns an xoxe-1 refresh token into a short-lived access token.
	form := url.Values{"refresh_token": {g.RefreshToken}}
	out, err := s.slackCallAPI(ctx, "", "tooling.tokens.rotate", form)
	if err != nil {
		// A plain xoxe- token can be used as-is by some workspaces; try it for the app call.
		g.AccessToken = g.RefreshToken
		return g, nil
	}
	if tok, _ := out["token"].(string); tok != "" {
		g.AccessToken = tok
	}
	if team, _ := out["team_id"].(string); team != "" {
		g.TeamID = team
	}
	if name, _ := out["team_name"].(string); name != "" {
		g.TeamName = name
	}
	_ = s.saveConnectorSecret(slackGrantSecret, g)
	return g, nil
}

func (s *runtimeServer) slackSaveGrant(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		RefreshToken string `json:"refreshToken"`
	}
	_ = json.Unmarshal(raw, &p)
	tok := strings.TrimSpace(p.RefreshToken)
	if !strings.HasPrefix(tok, "xoxe-") || len(tok) > 2048 {
		return nil, botErr("invalid_argument", "Paste Slack's configuration refresh token (it starts with xoxe-)")
	}
	g := slackGrant{RefreshToken: tok}
	form := url.Values{"refresh_token": {tok}}
	out, err := s.slackCallAPI(ctx, "", "tooling.tokens.rotate", form)
	if err != nil {
		return nil, botErr("slack_grant_refused", "Slack refused that configuration token")
	}
	g.AccessToken, _ = out["token"].(string)
	g.TeamID, _ = out["team_id"].(string)
	g.TeamName, _ = out["team_name"].(string)
	if g.TeamID == "" {
		g.TeamID = "team"
	}
	if err := s.saveConnectorSecret(slackGrantSecret, g); err != nil {
		return nil, err
	}
	return map[string]any{"teamId": g.TeamID, "value": map[string]any{"teamId": g.TeamID}}, nil
}

func (s *runtimeServer) slackForgetGrant(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if err := s.deleteConnectorSecret(slackGrantSecret); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) slackSetUpApp(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID         string `json:"botId"`
		TeamID        string `json:"teamId"`
		AppToken      string `json:"appToken"`
		BotToken      string `json:"botToken"`
		SigningSecret string `json:"signingSecret"`
		AppID         string `json:"appId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	team := firstNonempty(p.TeamID, "team")
	g, err := s.slackConfigToken(ctx)
	if err != nil && p.AppToken == "" {
		return nil, err
	}
	sec := slackWorkspaceSecret{TeamID: team}
	if p.AppID != "" && (p.AppToken != "" || p.BotToken != "") {
		// Adopting an app the owner already made: only secrets the owner gives are used.
		sec.AppID, sec.AppToken, sec.BotToken, sec.SigningSecret = p.AppID, strings.TrimSpace(p.AppToken), strings.TrimSpace(p.BotToken), strings.TrimSpace(p.SigningSecret)
		sec.Installed = sec.BotToken != ""
	} else {
		token := firstNonempty(g.AccessToken, g.RefreshToken)
		name := botString(b, "name")
		manifest := map[string]any{
			"display_information": map[string]any{"name": "Orca " + name},
			"features": map[string]any{
				"bot_user": map[string]any{"display_name": name, "always_online": true},
				"app_home": map[string]any{"messages_tab_enabled": true, "messages_tab_read_only_enabled": false},
			},
			"oauth_config": map[string]any{
				"scopes": map[string]any{"bot": []string{"app_mentions:read", "chat:write", "channels:history", "groups:history", "im:history", "im:read", "users:read", "reactions:write", "files:write"}},
			},
			"settings": map[string]any{
				"event_subscriptions": map[string]any{"bot_events": []string{"app_mention", "message.im", "message.channels", "message.groups"}},
				"org_deploy_enabled":  false, "socket_mode_enabled": true, "token_rotation_enabled": false,
			},
		}
		mb, _ := json.Marshal(manifest)
		form := url.Values{"manifest": {string(mb)}}
		out, e := s.slackCallAPI(ctx, token, "apps.manifest.create", form)
		if e != nil {
			return nil, botErr("slack_refused", "Slack could not create the bot's app: "+e.Error())
		}
		sec.AppID, _ = out["app_id"].(string)
		if creds, ok := out["credentials"].(map[string]any); ok {
			sec.BotToken, _ = creds["bot_token"].(string)
			sec.SigningSecret, _ = creds["signing_secret"].(string)
		}
		if sec.AppID == "" {
			return nil, botErr("slack_refused", "Slack did not return an app id")
		}
	}
	if p.AppToken != "" {
		sec.AppToken = strings.TrimSpace(p.AppToken)
	}
	if p.BotToken != "" {
		sec.BotToken = strings.TrimSpace(p.BotToken)
	}
	if p.SigningSecret != "" {
		sec.SigningSecret = strings.TrimSpace(p.SigningSecret)
	}
	sec.TeamName = g.TeamName
	if sec.TeamName == "" {
		sec.TeamName = team
	}
	sec.InstallURL = "https://api.slack.com/apps/" + sec.AppID + "/install-on-team"
	sec.Installed = sec.BotToken != ""
	if sec.Installed {
		if out, e := s.slackCallAPI(ctx, sec.BotToken, "auth.test", nil); e == nil {
			sec.BotUserID, _ = out["user_id"].(string)
			sec.InstallerID, _ = out["user_id"].(string)
			if tm, _ := out["team_id"].(string); tm != "" {
				team = tm
				sec.TeamID = tm
			}
		}
	}
	if err := s.saveConnectorSecret(slackBotsSecretName(p.BotID, team), sec); err != nil {
		return nil, err
	}
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		link := map[string]any{"appId": sec.AppID, "teamId": team, "teamName": sec.TeamName}
		apps := botSlackLinks(b)
		found := false
		for i, a := range apps {
			if mapString(a, "teamId") == team {
				apps[i], found = link, true
			}
		}
		if !found {
			apps = append(apps, link)
		}
		b["slack"] = apps[0]
		b["slackApps"] = toAnySlice(apps)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	resp := map[string]any{"appId": sec.AppID, "authorizeUrl": sec.InstallURL, "expiresAt": time.Now().Add(24 * time.Hour).UnixMilli()}
	return map[string]any{"appId": sec.AppID, "authorizeUrl": sec.InstallURL, "expiresAt": resp["expiresAt"], "value": resp}, nil
}

func (s *runtimeServer) slackAdoptApp(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.slackSetUpApp(ctx, raw)
}

func (s *runtimeServer) slackHandOff(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	code := "sh_" + randomAlnum(24)
	exp := time.Now().Add(10 * time.Minute).UnixMilli()
	if err := s.saveConnectorSecret("slack:handoff:"+code, map[string]any{"expiresAt": exp}); err != nil {
		return nil, err
	}
	return map[string]any{"code": code, "expiresAt": exp}, nil
}

func (s *runtimeServer) slackState(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID  string `json:"botId"`
		TeamID string `json:"teamId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	apps := botSlackLinks(b)
	if len(apps) == 0 {
		return map[string]any{"state": "not_created", "connected": false, "teams": []any{}}, nil
	}
	teams := make([]any, 0, len(apps))
	var first map[string]any
	for _, app := range apps {
		team := mapString(app, "teamId")
		var sec slackWorkspaceSecret
		_, _ = s.loadConnectorSecret(slackBotsSecretName(p.BotID, team), &sec)
		state := map[string]any{"state": "created", "teamId": team, "appId": firstNonempty(mapString(app, "appId"), sec.AppID)}
		if sec.Installed && sec.BotToken != "" {
			state = map[string]any{
				"state": "installed", "teamId": team, "appId": firstNonempty(mapString(app, "appId"), sec.AppID),
				"botUserId": sec.BotUserID, "installerUserId": sec.InstallerID,
				"teamName": firstNonempty(mapString(app, "teamName"), sec.TeamName),
				"postAs":   firstNonempty(sec.PostAs, "person"),
			}
		}
		teams = append(teams, state)
		if first == nil || (p.TeamID != "" && team == p.TeamID) {
			first = state
		}
	}
	if first == nil {
		first = teams[0].(map[string]any)
	}
	out := map[string]any{"state": first["state"], "connected": first["state"] == "installed", "teams": teams}
	for k, v := range first {
		if k != "state" {
			out[k] = v
		}
	}
	// Carry the state discriminator mobile expects under both keys.
	if st, _ := first["state"].(string); st != "" {
		out["state"] = st
	}
	return out, nil
}

func (s *runtimeServer) slackMembers(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID  string `json:"botId"`
		TeamID string `json:"teamId"`
		Query  string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	apps := botSlackLinks(b)
	if len(apps) == 0 {
		return map[string]any{"members": []any{}, "complete": true}, nil
	}
	team := firstNonempty(p.TeamID, mapString(apps[0], "teamId"))
	var sec slackWorkspaceSecret
	_, _ = s.loadConnectorSecret(slackBotsSecretName(p.BotID, team), &sec)
	if sec.BotToken == "" {
		return map[string]any{"members": []any{}, "complete": false}, nil
	}
	out, e := s.slackCallAPI(ctx, sec.BotToken, "users.list", nil)
	if e != nil {
		return nil, botErr("slack_unavailable", "Slack could not be read for its members")
	}
	members := []any{}
	needle := strings.ToLower(strings.TrimSpace(p.Query))
	rawMembers, _ := out["members"].([]any)
	for _, rm := range rawMembers {
		m, _ := rm.(map[string]any)
		if m == nil {
			continue
		}
		if deleted, _ := m["deleted"].(bool); deleted {
			continue
		}
		if id, _ := m["id"].(string); id == sec.BotUserID {
			continue
		}
		name, _ := m["name"].(string)
		real, _ := m["real_name"].(string)
		display := firstNonempty(real, name)
		isBot, _ := m["is_bot"].(bool)
		if isBot {
			display += " (app)"
		}
		if needle != "" && !strings.Contains(strings.ToLower(display+" "+name), needle) {
			continue
		}
		entry := map[string]any{"id": m["id"], "name": display}
		if prof, ok := m["profile"].(map[string]any); ok {
			if img, _ := prof["image_72"].(string); img != "" && strings.HasPrefix(img, "https://") {
				entry["avatarUrl"] = img
			}
		}
		if isBot {
			entry["app"] = true
		}
		members = append(members, entry)
	}
	return map[string]any{"members": members, "complete": true}, nil
}

func (s *runtimeServer) slackSetPostAs(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		TeamID string `json:"teamId"`
		PostAs string `json:"postAs"`
		Cancel bool   `json:"cancel"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Cancel {
		return map[string]any{"ok": true}, nil
	}
	if p.PostAs != "person" && p.PostAs != "computer" {
		return nil, botErr("invalid_argument", "postAs is person or computer")
	}
	name := slackBotsSecretName(p.BotID, p.TeamID)
	var sec slackWorkspaceSecret
	ok, _ := s.loadConnectorSecret(name, &sec)
	if !ok {
		return nil, botErr("not_installed", "Set up the Slack app first")
	}
	sec.PostAs = p.PostAs
	if err := s.saveConnectorSecret(name, sec); err != nil {
		return nil, err
	}
	return map[string]any{"applied": true, "value": map[string]any{"applied": true}}, nil
}

func (s *runtimeServer) slackRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		TeamID string `json:"teamId"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	apps := botSlackLinks(b)
	var keep []map[string]any
	for _, a := range apps {
		team := mapString(a, "teamId")
		if p.TeamID == "" || team == p.TeamID {
			_ = s.deleteConnectorSecret(slackBotsSecretName(p.BotID, team))
			continue
		}
		keep = append(keep, a)
	}
	if err := s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
		if len(keep) == 0 {
			rec["slack"] = nil
			rec["slackApps"] = []any{}
		} else {
			rec["slack"] = keep[0]
			rec["slackApps"] = toAnySlice(keep)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) slackPostMessage(ctx context.Context, token, channel, threadTS, text string) error {
	form := url.Values{"channel": {channel}, "text": {text}}
	if threadTS != "" {
		form.Set("thread_ts", threadTS)
	}
	_, err := s.slackCallAPI(ctx, token, "chat.postMessage", form)
	return err
}

type slackEventEnvelope struct {
	Type       string `json:"type"`
	EnvelopeID string `json:"envelope_id"`
	Payload    struct {
		TeamID string          `json:"team_id"`
		Type   string          `json:"type"`
		Event  json.RawMessage `json:"event"`
	} `json:"payload"`
}

type slackMessageEvent struct {
	Type        string `json:"type"`
	Channel     string `json:"channel"`
	ChannelType string `json:"channel_type"`
	User        string `json:"user"`
	Text        string `json:"text"`
	TS          string `json:"ts"`
	ThreadTS    string `json:"thread_ts"`
	BotID       string `json:"bot_id"`
	SubType     string `json:"subtype"`
}

func (s *runtimeServer) runSlackLoop(ctx context.Context, key string, d connectorDesired) {
	m := s.connectors()
	sec := slackWorkspaceSecret{}
	if ok, _ := s.loadConnectorSecret(slackBotsSecretName(d.BotID, d.Instance), &sec); !ok || sec.AppToken == "" || sec.BotToken == "" {
		m.setStatus(key, connectorStatus{Kind: connSlack, Instance: d.Instance, State: "error", LastError: "Slack app is not installed (missing app or bot token)", UpdatedAt: time.Now().UnixMilli()})
		return
	}
	backoff := slackSocketBackoff
	for ctx.Err() == nil {
		m.setStatus(key, connectorStatus{Kind: connSlack, Instance: d.Instance, State: "on", PollState: "connecting", UpdatedAt: time.Now().UnixMilli()})
		out, err := s.slackCallAPI(ctx, sec.AppToken, "apps.connections.open", nil)
		var wsURL string
		if err == nil {
			wsURL, _ = out["url"].(string)
		}
		if wsURL == "" {
			m.setStatus(key, connectorStatus{Kind: connSlack, Instance: d.Instance, State: "on", PollState: "reconnecting", LastError: "Slack Socket Mode could not be opened", UpdatedAt: time.Now().UnixMilli()})
			if !sleepCtx(ctx, backoff) {
				break
			}
			backoff = min(backoff*2, slackMaxBackoff)
			continue
		}
		backoff = slackSocketBackoff
		conn, _, derr := websocket.Dial(ctx, wsURL, nil)
		if derr != nil {
			if !sleepCtx(ctx, backoff) {
				break
			}
			continue
		}
		m.setStatus(key, connectorStatus{Kind: connSlack, Instance: d.Instance, State: "on", PollState: "connected", LastPollAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli()})
		for {
			_, data, rerr := conn.Read(ctx)
			if rerr != nil {
				break
			}
			var env slackEventEnvelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			if env.EnvelopeID != "" {
				ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
				_ = conn.Write(ctx, websocket.MessageText, ack)
			}
			if env.Type != "events_api" || env.Payload.Type != "event_callback" {
				continue
			}
			var ev slackMessageEvent
			if json.Unmarshal(env.Payload.Event, &ev) != nil {
				continue
			}
			if ev.BotID != "" || ev.User == "" || ev.User == sec.BotUserID {
				continue
			}
			if ev.Type != "app_mention" && ev.Type != "message" {
				continue
			}
			if ev.SubType != "" && ev.SubType != "thread_broadcast" {
				continue
			}
			b, berr := s.byBotIDRaw(ctx, d.BotID)
			if berr != nil || b == nil {
				continue
			}
			botName := botString(b, "name")
			handle := botHandle(b)
			text := ev.Text
			isDM := ev.ChannelType == "im" || strings.HasPrefix(ev.Channel, "D")
			mentioned := strings.Contains(strings.ToLower(text), "<@"+sec.BotUserID+">") || strings.Contains(strings.ToLower(text), "@"+handle)
			clean := strings.ReplaceAll(text, "<@"+sec.BotUserID+">", "")
			clean = strings.TrimSpace(clean)
			event := "message"
			if isDM {
				event = "dm"
			} else if ev.Type == "app_mention" || mentioned {
				event = "mentioned"
			}
			s.emitConnectorEvent(ctx, connectorEvent{
				BotID: d.BotID, Source: connSlack, Event: event,
				Key:   "slack:" + ev.Channel + ":" + firstNonempty(ev.TS, ev.ThreadTS) + ":" + event,
				Place: ev.Channel, Person: ev.User, PersonID: ev.User, Text: clean, At: time.Now().UnixMilli(),
			})
			if !isDM && !mentioned && ev.Type != "app_mention" {
				continue
			}
			thread := firstNonempty(ev.ThreadTS, ev.TS)
			secLocal := sec
			channel, threadTS := ev.Channel, thread
			s.acceptConnectorAsk(ctx, connectorAsk{
				BotID: d.BotID, Connector: connSlack, PersonID: ev.User, PersonName: ev.User,
				BotName: botName, Place: ev.Channel, ThreadKey: "slack:" + channel + ":" + thread,
				Text: clean, Reply: func(rctx context.Context, reply string) error {
					return s.slackPostMessage(rctx, secLocal.BotToken, channel, threadTS, reply)
				},
			}, func(rctx context.Context, ask connectorAsk) error {
				return s.deliverConnectorAsk(rctx, ask)
			})
			_ = handle
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if !sleepCtx(ctx, backoff) {
			break
		}
		backoff = min(backoff*2, slackMaxBackoff)
	}
	m.setStatus(key, connectorStatus{Kind: connSlack, Instance: d.Instance, State: "off", UpdatedAt: time.Now().UnixMilli()})
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
