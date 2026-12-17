package orcadserver

// Discord connector (local-first, decision D3): the owner supplies their own Discord bot token
// (kept encrypted in botsecret), and the bot's computer keeps a gateway websocket open. Mentions
// `@<bot name>` or `@<bot name> <handle>`, thread follow-ups and DMs reach the bot through the
// frozen inbound gate; replies go back with the Discord REST API. Role-based who-can-ask uses
// bot members with kind "role" (id "&<roleId>").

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

var discordAPIBase = "https://discord.com/api/v10/"

var discordGatewayURL = "wss://gateway.discord.gg/?v=10&encoding=json"

var discordReconnect = 2 * time.Second

type discordSecret struct {
	Token     string `json:"token"`
	UserID    string `json:"userId,omitempty"`
	Username  string `json:"username,omitempty"`
	BotName   string `json:"botName,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

type discordDefaults struct {
	Global map[string]any `json:"global,omitempty"` // userId -> botId
	Guilds map[string]any `json:"guilds,omitempty"` // guildId -> botId
}

func discordBotSecretName(botID string) string {
	return connectorSecretName(botID, connDiscord, "token")
}
func discordDefaultsSecretName() string { return "discord:defaults" }

func (s *runtimeServer) discordCall(ctx context.Context, token, method, path string, body any, out any) (int, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, discordAPIBase+strings.TrimPrefix(path, "/"), r)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bot "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Discord could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, botErr("discord_refused", fmt.Sprintf("Discord answered %d", resp.StatusCode))
	}
	if out != nil && len(data) > 0 {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

func (s *runtimeServer) discordSaveToken(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		Token  string `json:"token"`
		Guilds []struct {
			GuildID   string `json:"guildId"`
			GuildName string `json:"guildName"`
		} `json:"guilds"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	tok := strings.TrimSpace(p.Token)
	if tok == "" {
		return nil, botErr("invalid_argument", "Paste the bot token from the Discord Developer Portal")
	}
	var me struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Avatar   string `json:"avatar"`
	}
	if _, err := s.discordCall(ctx, tok, http.MethodGet, "users/@me", nil, &me); err != nil {
		return nil, botErr("discord_unauthorized", "Discord refused that bot token")
	}
	sec := discordSecret{Token: tok, UserID: me.ID, Username: me.Username, BotName: botString(b, "name")}
	if me.Avatar != "" {
		sec.AvatarURL = "https://cdn.discordapp.com/avatars/" + me.ID + "/" + me.Avatar + ".png"
	}
	if err := s.saveConnectorSecret(discordBotSecretName(p.BotID), sec); err != nil {
		return nil, err
	}
	if err := s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
		links := botListOf(rec, "discordServers")
		for _, g := range p.Guilds {
			if g.GuildID == "" {
				continue
			}
			found := false
			for i, m := range links {
				if mapString(m, "guildId") == g.GuildID {
					links[i] = map[string]any{"guildId": g.GuildID, "guildName": firstNonempty(g.GuildName, g.GuildID)}
					found = true
				}
			}
			if !found {
				links = append(links, map[string]any{"guildId": g.GuildID, "guildName": firstNonempty(g.GuildName, g.GuildID)})
			}
		}
		rec["discordServers"] = toAnySlice(links)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true, "userId": me.ID, "value": map[string]any{"userId": me.ID, "username": me.Username}}, nil
}

func (s *runtimeServer) discordState(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	var sec discordSecret
	ok, _ := s.loadConnectorSecret(discordBotSecretName(p.BotID), &sec)
	if !ok || sec.Token == "" {
		return map[string]any{"allowed": true, "canInstall": true, "accounts": []any{}, "defaultBotId": nil, "guilds": []any{}}, nil
	}
	var defs discordDefaults
	_, _ = s.loadConnectorSecret(discordDefaultsSecretName(), &defs)
	var guildsResp []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_, _ = s.discordCall(ctx, sec.Token, http.MethodGet, "users/@me/guilds", nil, &guildsResp)
	b, _ := s.byBotIDRaw(ctx, p.BotID)
	linked := map[string]bool{}
	if b != nil {
		for _, m := range botListOf(b, "discordServers") {
			linked[mapString(m, "guildId")] = true
		}
	}
	guilds := make([]any, 0, len(guildsResp))
	for _, g := range guildsResp {
		def, _ := defs.Guilds[g.ID].(string)
		entry := map[string]any{
			"guildId": g.ID, "name": g.Name, "installed": true, "joined": linked[g.ID],
			"defaultBotId": nullableString(def), "connectedAt": nil,
		}
		if linked[g.ID] {
			entry["connectedAt"] = time.Now().UnixMilli()
		}
		guilds = append(guilds, entry)
	}
	userDefault, _ := defs.Global[sec.UserID].(string)
	accounts := []any{map[string]any{
		"userId": sec.UserID, "username": sec.Username, "displayName": firstNonempty(sec.BotName, sec.Username),
		"defaultBotId": nullableString(userDefault),
	}}
	return map[string]any{
		"allowed": true, "canInstall": true, "accounts": accounts,
		"defaultBotId": nullableString(userDefault), "guilds": guilds,
	}, nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *runtimeServer) discordGuilds(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	var sec discordSecret
	if ok, _ := s.loadConnectorSecret(discordBotSecretName(p.BotID), &sec); !ok || sec.Token == "" {
		return map[string]any{"guilds": []any{}}, nil
	}
	var resp []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if _, err := s.discordCall(ctx, sec.Token, http.MethodGet, "users/@me/guilds", nil, &resp); err != nil {
		return nil, botErr("discord_unavailable", "Discord could not list its servers")
	}
	b, _ := s.byBotIDRaw(ctx, p.BotID)
	linked := map[string]bool{}
	if b != nil {
		for _, m := range botListOf(b, "discordServers") {
			linked[mapString(m, "guildId")] = true
		}
	}
	out := make([]any, 0, len(resp))
	for _, g := range resp {
		out = append(out, map[string]any{"guildId": g.ID, "name": g.Name, "joined": linked[g.ID]})
	}
	return map[string]any{"guilds": out}, nil
}

func (s *runtimeServer) discordInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	u := "https://discord.com/oauth2/authorize?" + url.Values{
		"client_id": {"local"}, "scope": {"bot applications.commands"}, "permissions": {"2147483648"},
	}.Encode()
	return map[string]any{"authorizeUrl": u, "expiresAt": time.Now().Add(24 * time.Hour).UnixMilli()}, nil
}

func (s *runtimeServer) discordJoin(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID   string `json:"botId"`
		GuildID string `json:"guildId"`
	}
	_ = json.Unmarshal(raw, &p)
	if !discordSnowflake(p.GuildID) {
		return nil, botErr("invalid_argument", "guildId is a Discord snowflake")
	}
	var sec discordSecret
	if ok, _ := s.loadConnectorSecret(discordBotSecretName(p.BotID), &sec); !ok || sec.Token == "" {
		return nil, botErr("not_connected", "Connect a Discord bot token first")
	}
	var g struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if _, err := s.discordCall(ctx, sec.Token, http.MethodGet, "guilds/"+p.GuildID, nil, &g); err != nil {
		return nil, botErr("not_installed", "The bot is not in that Discord server")
	}
	if err := s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
		links := botListOf(rec, "discordServers")
		found := false
		for i, m := range links {
			if mapString(m, "guildId") == p.GuildID {
				links[i], found = map[string]any{"guildId": p.GuildID, "guildName": g.Name}, true
			}
		}
		if !found {
			links = append(links, map[string]any{"guildId": p.GuildID, "guildName": g.Name})
		}
		rec["discordServers"] = toAnySlice(links)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	guild := map[string]any{"guildId": p.GuildID, "name": g.Name, "installed": true, "joined": true, "defaultBotId": nil, "connectedAt": time.Now().UnixMilli()}
	return map[string]any{"guild": guild}, nil
}

func (s *runtimeServer) discordDisconnect(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID   string `json:"botId"`
		GuildID string `json:"guildId"`
	}
	_ = json.Unmarshal(raw, &p)
	if err := s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
		var keep []map[string]any
		for _, m := range botListOf(rec, "discordServers") {
			if mapString(m, "guildId") != p.GuildID {
				keep = append(keep, m)
			}
		}
		rec["discordServers"] = toAnySlice(keep)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"leftGuild": true}, nil
}

func (s *runtimeServer) discordPeople(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID   string `json:"botId"`
		GuildID string `json:"guildId"`
		Query   string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	roles := []any{}
	people := []any{}
	var sec discordSecret
	if ok, _ := s.loadConnectorSecret(discordBotSecretName(p.BotID), &sec); !ok || sec.Token == "" {
		return map[string]any{"roles": roles, "people": people, "complete": false}, nil
	}
	var rawRoles []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Color    int    `json:"color"`
		Position int    `json:"position"`
	}
	if _, err := s.discordCall(ctx, sec.Token, http.MethodGet, "guilds/"+p.GuildID+"/roles", nil, &rawRoles); err == nil {
		needle := strings.ToLower(strings.TrimSpace(p.Query))
		for _, r := range rawRoles {
			if r.Name == "@everyone" || (needle != "" && !strings.Contains(strings.ToLower(r.Name), needle)) {
				continue
			}
			roles = append(roles, map[string]any{"id": "&" + r.ID, "name": r.Name, "color": r.Color, "position": r.Position})
		}
	}
	if list, ok := s.secretSeenDiscordPeople(p.BotID, p.GuildID); ok {
		needle := strings.ToLower(strings.TrimSpace(p.Query))
		for _, person := range list {
			if needle != "" && !strings.Contains(strings.ToLower(person["name"].(string)+" "+person["handle"].(string)), needle) {
				continue
			}
			people = append(people, person)
		}
	}
	return map[string]any{"roles": roles, "people": people, "complete": true}, nil
}

func (s *runtimeServer) discordSeenPeople(botID, guildID string) []map[string]any {
	var list []map[string]any
	_, _ = s.loadConnectorSecret("discord:people:"+safeFileID(botID)+":"+safeFileID(guildID), &list)
	return list
}

func (s *runtimeServer) secretSeenDiscordPeople(botID, guildID string) ([]map[string]any, bool) {
	list := s.discordSeenPeople(botID, guildID)
	return list, len(list) > 0
}

func (s *runtimeServer) recordDiscordPerson(botID, guildID, id, name, handle string) {
	key := "discord:people:" + safeFileID(botID) + ":" + safeFileID(guildID)
	list := s.discordSeenPeople(botID, guildID)
	for i := range list {
		if mapString(list[i], "id") == id {
			list[i]["name"], list[i]["handle"], list[i]["lastSeenAt"] = name, handle, time.Now().UnixMilli()
			_ = s.saveConnectorSecret(key, list)
			return
		}
	}
	list = append(list, map[string]any{"id": id, "name": name, "handle": handle, "lastSeenAt": time.Now().UnixMilli()})
	if len(list) > 200 {
		list = list[len(list)-200:]
	}
	_ = s.saveConnectorSecret(key, list)
}

func (s *runtimeServer) discordSetDefaultBot(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID   *string `json:"botId"`
		GuildID string  `json:"guildId"`
		UserID  string  `json:"userId"`
	}
	_ = json.Unmarshal(raw, &p)
	var defs discordDefaults
	_, _ = s.loadConnectorSecret(discordDefaultsSecretName(), &defs)
	if defs.Global == nil {
		defs.Global = map[string]any{}
	}
	if defs.Guilds == nil {
		defs.Guilds = map[string]any{}
	}
	val := any(nil)
	if p.BotID != nil && *p.BotID != "" {
		val = *p.BotID
	}
	if p.GuildID != "" {
		defs.Guilds[p.GuildID] = val
	} else {
		key := firstNonempty(p.UserID, "default")
		defs.Global[key] = val
		if p.UserID != "" {
			defs.Global["default"] = val
		}
	}
	if err := s.saveConnectorSecret(discordDefaultsSecretName(), defs); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) discordUnlink(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		UserID string `json:"userId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.BotID != "" {
		_ = s.deleteConnectorSecret(discordBotSecretName(p.BotID))
		_ = s.mutateBot(ctx, p.BotID, func(rec botRecord) error {
			rec["discordServers"] = []any{}
			return nil
		})
	} else {
		bots, _ := s.readBots(ctx)
		for _, b := range bots {
			if len(botListOf(b, "discordServers")) == 0 {
				continue
			}
			id := botString(b, "id")
			_ = s.deleteConnectorSecret(discordBotSecretName(id))
			_ = s.mutateBot(ctx, id, func(rec botRecord) error {
				rec["discordServers"] = []any{}
				return nil
			})
		}
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

func discordSnowflake(s string) bool {
	if len(s) < 17 || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type discordGatewayPayload struct {
	Op json.RawMessage `json:"op"`
	D  json.RawMessage `json:"d"`
	S  json.RawMessage `json:"s"`
	T  string          `json:"t"`
}

type discordMessageCreate struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
	Content   string `json:"content"`
	Author    struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	} `json:"author"`
	Member struct {
		Nick  string   `json:"nick"`
		Roles []string `json:"roles"`
	} `json:"member"`
	ChannelType int `json:"channel_type"`
}

func (s *runtimeServer) runDiscordLoop(ctx context.Context, key string, d connectorDesired) {
	m := s.connectors()
	var sec discordSecret
	if ok, _ := s.loadConnectorSecret(discordBotSecretName(d.BotID), &sec); !ok || sec.Token == "" {
		m.setStatus(key, connectorStatus{Kind: connDiscord, Instance: d.Instance, State: "error", PollState: "disconnected", LastError: "Discord bot token missing", UpdatedAt: time.Now().UnixMilli()})
		return
	}
	backoff := discordReconnect
	for ctx.Err() == nil {
		m.setStatus(key, connectorStatus{Kind: connDiscord, Instance: d.Instance, State: "on", PollState: "connecting", UpdatedAt: time.Now().UnixMilli()})
		conn, _, err := websocket.Dial(ctx, discordGatewayURL, nil)
		if err != nil {
			m.setStatus(key, connectorStatus{Kind: connDiscord, Instance: d.Instance, State: "on", PollState: "reconnecting", LastError: "Discord gateway could not be reached", UpdatedAt: time.Now().UnixMilli()})
			if !sleepCtx(ctx, backoff) {
				break
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = discordReconnect
		m.setStatus(key, connectorStatus{Kind: connDiscord, Instance: d.Instance, State: "on", PollState: "connected", LastPollAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli()})
		heartbeatCtx, stopHB := context.WithCancel(ctx)
		go func() {
			// Heartbeats keep the gateway session alive while the loop reads.
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-heartbeatCtx.Done():
					return
				case <-t.C:
					hb, _ := json.Marshal(map[string]any{"op": 1, "d": nil})
					_ = conn.Write(heartbeatCtx, websocket.MessageText, hb)
				}
			}
		}()
		for {
			_, data, rerr := conn.Read(ctx)
			if rerr != nil {
				break
			}
			var pl discordGatewayPayload
			if json.Unmarshal(data, &pl) != nil {
				continue
			}
			var op int
			_ = json.Unmarshal(pl.Op, &op)
			switch op {
			case 10: // hello: identify
				identify, _ := json.Marshal(map[string]any{
					"op": 2,
					"d": map[string]any{
						"token":      sec.Token,
						"intents":    1<<0 | 1<<9 | 1<<12 | 1<<15,
						"properties": map[string]any{"os": "linux", "browser": "gorca", "device": "gorca"},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, identify)
			case 1: // heartbeat request
				hb, _ := json.Marshal(map[string]any{"op": 1, "d": nil})
				_ = conn.Write(ctx, websocket.MessageText, hb)
			case 0:
				if pl.T == "READY" {
					var ready struct {
						User struct {
							ID       string `json:"id"`
							Username string `json:"username"`
						} `json:"user"`
					}
					if json.Unmarshal(pl.D, &ready) == nil && ready.User.ID != "" {
						sec.UserID, sec.Username = ready.User.ID, ready.User.Username
						_ = s.saveConnectorSecret(discordBotSecretName(d.BotID), sec)
					}
				}
				if pl.T == "MESSAGE_CREATE" {
					var msg discordMessageCreate
					if json.Unmarshal(pl.D, &msg) == nil {
						s.handleDiscordMessage(ctx, d.BotID, &sec, msg)
					}
				}
			}
		}
		stopHB()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if !sleepCtx(ctx, backoff) {
			break
		}
	}
	m.setStatus(key, connectorStatus{Kind: connDiscord, Instance: d.Instance, State: "off", UpdatedAt: time.Now().UnixMilli()})
}

func (s *runtimeServer) handleDiscordMessage(ctx context.Context, botID string, sec *discordSecret, msg discordMessageCreate) {
	if msg.Author.Bot || msg.Author.ID == sec.UserID {
		return
	}
	b, err := s.byBotIDRaw(ctx, botID)
	if err != nil || b == nil {
		return
	}
	botName := botString(b, "name")
	handle := botHandle(b)
	text := msg.Content
	mentionTag := "<@" + sec.UserID + ">"
	mentioned := strings.Contains(text, mentionTag) || strings.Contains(strings.ToLower(text), "@"+strings.ToLower(botName))
	if msg.ChannelType != 1 && msg.GuildID != "" && !mentioned {
		// In a guild, an explicit "@<bot name> <handle>" picks this bot; otherwise the bot answers
		// only mentions of itself (or a reply/thread on a bot message).
		return
	}
	clean := strings.ReplaceAll(text, mentionTag, "")
	clean = strings.TrimSpace(clean)
	name := firstNonempty(msg.Member.Nick, msg.Author.Username)
	place := firstNonempty(msg.GuildID, "dm") + ":" + msg.ChannelID
	if msg.GuildID != "" {
		s.recordDiscordPerson(botID, msg.GuildID, msg.Author.ID, name, msg.Author.Username)
	}
	threadKey := "dc:" + place + ":" + firstNonempty(msg.ID, msg.ChannelID)
	channelID := msg.ChannelID
	token := sec.Token
	event := "dm"
	if msg.GuildID != "" && msg.ChannelType != 1 {
		event = "mentioned"
	}
	s.emitConnectorEvent(ctx, connectorEvent{
		BotID: botID, Source: connDiscord, Event: event,
		Key:   "dc:" + place + ":" + firstNonempty(msg.ID, msg.ChannelID) + ":" + event,
		Place: place, Person: name, PersonID: msg.Author.ID, Text: clean, At: time.Now().UnixMilli(),
	})
	s.acceptConnectorAsk(ctx, connectorAsk{
		BotID: botID, Connector: connDiscord, PersonID: msg.Author.ID, PersonName: name,
		BotName: botName, Place: place, ThreadKey: threadKey, Text: clean,
		Reply: func(rctx context.Context, reply string) error {
			body := map[string]any{
				"content":           reply,
				"message_reference": map[string]any{"message_id": msg.ID, "channel_id": channelID, "guild_id": msg.GuildID},
			}
			if msg.GuildID != "" {
				body["allowed_mentions"] = map[string]any{"replied_user": false}
			}
			_, err := s.discordCall(rctx, token, http.MethodPost, "channels/"+channelID+"/messages", body, nil)
			return err
		},
	}, func(rctx context.Context, ask connectorAsk) error {
		return s.deliverConnectorAsk(rctx, ask)
	})
	_ = handle
}
