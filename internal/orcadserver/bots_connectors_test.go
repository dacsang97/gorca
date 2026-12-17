package orcadserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnectorInboundGateFailsClosedAndAttributionLine(t *testing.T) {
	ctx := context.Background()
	ran := false
	allowed, _ := (&runtimeServer{}).acceptConnectorAsk(ctx, connectorAsk{BotID: "b1", Connector: "slack", PersonID: "U1", Text: "hi"}, func(context.Context, connectorAsk) error {
		ran = true
		return nil
	})
	if allowed || ran {
		t.Fatalf("fail-closed gate let an ask through: allowed=%v ran=%v", allowed, ran)
	}
	ctx = withAttribution(ctx, attributionWho{Name: "Maya", PersonID: "U1", Connector: "slack", BotName: "Scout"})
	if got := withAttributionLine(ctx, "Draft body"); !strings.Contains(got, "asked by Maya via Scout") {
		t.Fatalf("attribution line missing: %q", got)
	}
	if got := withAttributionLine(context.Background(), "plain"); got != "plain" {
		t.Fatalf("no asker added a line: %q", got)
	}
}

func TestConnectorEventEmitsIntoAutomationEngineOnce(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t.Cleanup(func() { e.settle() })
	auto := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Slack mention", "prompt": "Handle the mention.",
		"on":  []string{"slack.mentioned in=C1"},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
	})
	id := auto["automation"].(map[string]any)["id"].(string)
	ev := connectorEvent{BotID: e.alpha, Source: "slack", Event: "mentioned", Key: "slack:C1:1", Place: "C1", Person: "Maya", PersonID: "U1", Text: "hey @bot", At: time.Now().UnixMilli()}
	if n := e.srv.emitConnectorEvent(ctx, ev); n != 1 {
		t.Fatalf("emitted %d runs, want 1", n)
	}
	if n := e.srv.emitConnectorEvent(ctx, ev); n != 0 {
		t.Fatalf("same event emitted again: %d", n)
	}
	if got := len(runsOf(e, t, id)); got != 1 {
		t.Fatalf("runs = %d", got)
	}
}

func TestLinearConnectorConnectStateMembersAndPoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(body, &req)
		if r.Header.Get("Authorization") != "lin_api_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case strings.Contains(req.Query, "viewer"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"viewer":       map[string]any{"id": "u1", "name": "Owner"},
				"organization": map[string]any{"id": "ws1", "name": "Acme", "urlKey": "acme"},
			}})
		case strings.Contains(req.Query, "users("):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"users": map[string]any{"nodes": []any{
				map[string]any{"id": "u1", "name": "Owner", "displayName": "Owner", "email": "owner@acme.test"},
				map[string]any{"id": "u2", "name": "Guest", "displayName": "Guest", "email": "guest@acme.test", "guest": true},
			}}}})
		case strings.Contains(req.Query, "issues("):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"issues": map[string]any{"nodes": []any{
				map[string]any{"id": "i1", "identifier": "ENG-1", "title": "Fix @orca alpha", "description": "please", "url": "https://linear.app/acme/issue/ENG-1", "updatedAt": time.Now().UTC().Format(time.RFC3339), "state": map[string]any{"name": "Todo"}, "assignee": map[string]any{"id": "u1"}, "labels": map[string]any{"nodes": []any{}}, "project": map[string]any{"name": "Core"}, "team": map[string]any{"key": "ENG"}},
			}}}})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	oldURL := linearAPIURL
	linearAPIURL = srv.URL
	t.Cleanup(func() { linearAPIURL = oldURL })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)
	id := bot["id"].(string)
	out := e.mustCall(t, "bots.linear.connect", map[string]any{"botId": id, "apiKey": "lin_api_test"})
	if out["ok"] != true {
		t.Fatalf("connect: %v", out)
	}
	st := e.mustCall(t, "bots.linear.state", map[string]any{})
	ws := st["workspaces"].([]any)
	if len(ws) != 1 || ws[0].(map[string]any)["workspaceId"] != "ws1" {
		t.Fatalf("state: %v", st)
	}
	members := e.mustCall(t, "bots.linear.members", map[string]any{"workspaceId": "ws1", "query": "guest"})
	ms := members["members"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["name"] != "Guest (guest)" {
		t.Fatalf("members: %v", members)
	}
	e.mustCall(t, "bots.linear.setDefaultBot", map[string]any{"workspaceId": "ws1", "botId": id})
	st = e.mustCall(t, "bots.linear.state", map[string]any{})
	if st["workspaces"].([]any)[0].(map[string]any)["defaultBotId"] != id {
		t.Fatalf("default bot not saved: %v", st)
	}
	e.srv.pollLinearOnce(context.Background(), id, "ws1")
	if e.srv.linearCursor(context.Background(), id, "ws1") == 0 {
		t.Fatal("linear cursor not saved")
	}
	conn := e.mustCall(t, "bots.connectors", map[string]any{"botId": id})
	if len(conn["connectors"].([]any)) != 1 {
		t.Fatalf("connectors: %v", conn)
	}
	e.mustCall(t, "bots.linear.unlink", map[string]any{"botId": id, "workspaceId": "ws1"})
	st = e.mustCall(t, "bots.linear.state", map[string]any{})
	if st["connected"] == true {
		t.Fatalf("still connected after unlink: %v", st)
	}
}

func TestSlackConnectorGrantSetupStateMembers(t *testing.T) {
	var posted []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/")
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "tooling.tokens.rotate":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "token": "xoxe.xoxp-1", "team_id": "T1", "team_name": "Acme"})
		case "apps.manifest.create":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "app_id": "A1", "credentials": map[string]any{"signing_secret": "s"}})
		case "auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user_id": "UBOT", "team_id": "T1"})
		case "users.list":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "members": []any{
				map[string]any{"id": "U1", "name": "maya", "real_name": "Maya", "profile": map[string]any{"image_72": "https://img"}},
				map[string]any{"id": "UBOT", "name": "scout", "is_bot": true},
			}})
		case "chat.postMessage":
			posted = append(posted, r.Form.Get("text"))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unknown_method"})
		}
	}))
	defer srv.Close()
	oldBase := slackAPIBase
	slackAPIBase = srv.URL + "/"
	t.Cleanup(func() { slackAPIBase = oldBase })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)["id"].(string)
	grant := e.mustCall(t, "bots.slack.saveGrant", map[string]any{"refreshToken": "xoxe-1-abc"})
	if grant["teamId"] != "T1" {
		t.Fatalf("grant: %v", grant)
	}
	up := e.mustCall(t, "bots.slack.setUpApp", map[string]any{"botId": id, "teamId": "T1", "botToken": "xoxb-1-abc", "appToken": "xapp-1-abc"})
	if up["appId"] != "A1" {
		t.Fatalf("setUpApp: %v", up)
	}
	st := e.mustCall(t, "bots.slack.state", map[string]any{"botId": id})
	if st["state"] != "installed" || st["teamId"] != "T1" {
		t.Fatalf("state: %v", st)
	}
	members := e.mustCall(t, "bots.slack.members", map[string]any{"botId": id, "teamId": "T1", "query": "maya"})
	ms := members["members"].([]any)
	if len(ms) != 1 || ms[0].(map[string]any)["name"] != "Maya" {
		t.Fatalf("members: %v", members)
	}
	e.mustCall(t, "bots.slack.setPostAs", map[string]any{"botId": id, "teamId": "T1", "postAs": "computer"})
	if err := e.srv.slackPostMessage(context.Background(), "xoxb-1-abc", "C1", "t1", "hello"); err != nil {
		t.Fatalf("post: %v", err)
	}
	mu.Lock()
	if len(posted) != 1 || posted[0] != "hello" {
		t.Fatalf("posted: %v", posted)
	}
	mu.Unlock()
	e.mustCall(t, "bots.slack.forgetGrant", map[string]any{"teamId": "T1"})
	e.mustCall(t, "bots.slack.remove", map[string]any{"botId": id, "teamId": "T1"})
	conn := e.mustCall(t, "bots.connectors", map[string]any{"botId": id})
	if len(conn["connectors"].([]any)) != 0 {
		t.Fatalf("connectors after remove: %v", conn)
	}
}

func TestTelegramConnectorTokenStatePrivacyAndLoopStop(t *testing.T) {
	var sends int
	var lastReply string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]
		switch method {
		case "getMe":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 12345, "username": "alpha_bot", "first_name": "Alpha", "can_read_all_group_messages": false, "can_join_groups": true}})
		case "getWebhookInfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"url": ""}})
		case "sendMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sends++
			lastReply, _ = body["text"].(string)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1}})
		case "getUpdates":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{}})
		}
	}))
	defer srv.Close()
	old := telegramAPIBase
	telegramAPIBase = srv.URL + "/"
	oldTimeout := telegramPollTimeout
	telegramPollTimeout = 100 * time.Millisecond
	t.Cleanup(func() { telegramAPIBase = old; telegramPollTimeout = oldTimeout })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	tok := "12345:" + strings.Repeat("a", 35)
	out := e.mustCall(t, "bots.telegram.connectToken", map[string]any{"botId": id, "token": tok})
	if out["status"] != "connected" {
		t.Fatalf("connect: %v", out)
	}
	st := e.mustCall(t, "bots.telegram.state", map[string]any{"botId": id})
	bots := st["bots"].([]any)
	if len(bots) != 1 || bots[0].(map[string]any)["botUsername"] != "alpha_bot" {
		t.Fatalf("state: %v", st)
	}
	claim := e.mustCall(t, "bots.telegram.claimState", map[string]any{"botId": id, "telegramBotId": "12345"})
	if claim["status"] != "pending" || claim["code"] == "" {
		t.Fatalf("claim: %v", claim)
	}
	priv := e.mustCall(t, "bots.telegram.checkPrivacy", map[string]any{"botId": id, "telegramBotId": "12345"})
	if priv["status"] != "ok" || priv["canReadAllGroupMessages"] != false {
		t.Fatalf("privacy: %v", priv)
	}
	var sec telegramSecret
	if ok, _ := e.srv.loadConnectorSecret(telegramSecretName(id, "12345"), &sec); !ok {
		t.Fatal("secret not saved")
	}
	e.srv.handleTelegramMessage(context.Background(), id, &sec, map[string]any{
		"message_id": 5.0,
		"from":       map[string]any{"id": 42.0, "first_name": "Maya"},
		"chat":       map[string]any{"id": 42.0, "type": "private"},
		"text":       "hello",
	})
	// The real gate refuses an outsider: no bot turn runs, only the owner note is replied.
	mu.Lock()
	if sends != 1 || lastReply != botAccessOwnerNote {
		t.Fatalf("gate refusal replied %d times with %q, want the owner note", sends, lastReply)
	}
	mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	key := connectorLoopKey(id, connTelegram, "12345")
	e.srv.connectors().startLoop(key, ctx, func(lctx context.Context) {
		e.srv.runTelegramLoop(lctx, key, connectorDesired{BotID: id, Kind: connTelegram, Instance: "12345"})
	})
	cancel()
	e.srv.connectors().stopLoop(key)
	if e.srv.connectors().loopRunning(key) {
		t.Fatal("telegram loop still running after stop")
	}
	e.mustCall(t, "bots.telegram.disconnect", map[string]any{"botId": id, "telegramBotId": "12345"})
	st = e.mustCall(t, "bots.telegram.state", map[string]any{"botId": id})
	if len(st["bots"].([]any)) != 0 {
		t.Fatalf("still linked: %v", st)
	}
}

func TestDiscordConnectorTokenStateGuildsJoinDisconnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case r.Method == http.MethodGet && path == "users/@me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "10000000000000001", "username": "alpha"})
		case r.Method == http.MethodGet && path == "users/@me/guilds":
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "20000000000000001", "name": "Acme"}})
		case r.Method == http.MethodGet && path == "guilds/20000000000000001":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "20000000000000001", "name": "Acme"})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/roles"):
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "30000000000000001", "name": "Mods", "color": 0, "position": 1}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := discordAPIBase
	discordAPIBase = srv.URL + "/"
	t.Cleanup(func() { discordAPIBase = old })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": id, "token": "discord-token"})
	st := e.mustCall(t, "bots.discord.state", map[string]any{"botId": id})
	if len(st["guilds"].([]any)) != 1 || st["accounts"].([]any)[0].(map[string]any)["username"] != "alpha" {
		t.Fatalf("state: %v", st)
	}
	joined := e.mustCall(t, "bots.discord.join", map[string]any{"botId": id, "guildId": "20000000000000001"})
	if joined["guild"].(map[string]any)["name"] != "Acme" {
		t.Fatalf("join: %v", joined)
	}
	people := e.mustCall(t, "bots.discord.people", map[string]any{"botId": id, "guildId": "20000000000000001"})
	if len(people["roles"].([]any)) != 1 || people["roles"].([]any)[0].(map[string]any)["id"] != "&30000000000000001" {
		t.Fatalf("people: %v", people)
	}
	e.mustCall(t, "bots.discord.setDefaultBot", map[string]any{"botId": id, "guildId": "20000000000000001"})
	e.mustCall(t, "bots.discord.disconnect", map[string]any{"botId": id, "guildId": "20000000000000001"})
	conn := e.mustCall(t, "bots.connectors", map[string]any{"botId": id})
	if len(conn["connectors"].([]any)) != 0 {
		t.Fatalf("connectors: %v", conn)
	}
	e.mustCall(t, "bots.discord.unlink", map[string]any{"botId": id, "userId": "10000000000000001"})
}

func TestGoogleConnectorSetupOAuthAndTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/token"):
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at1", "refresh_token": "rt1", "expires_in": 3600})
		case strings.HasPrefix(r.URL.Path, "/userinfo"):
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "me@example.com"})
		case strings.HasPrefix(r.URL.Path, "/gmail/v1/users/me/drafts"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "d1", "body": body})
		case strings.HasPrefix(r.URL.Path, "/gmail/v1/users/me/messages"):
			_ = json.NewEncoder(w).Encode(map[string]any{"messages": []any{map[string]any{"id": "m1"}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()
	oldAPI, oldTok, oldInfo := googleAPIBase, googleTokenURL, googleUserInfoURL
	googleAPIBase = srv.URL + "/"
	googleTokenURL = srv.URL + "/token"
	googleUserInfoURL = srv.URL + "/userinfo"
	t.Cleanup(func() { googleAPIBase, googleTokenURL, googleUserInfoURL = oldAPI, oldTok, oldInfo })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	e.mustCall(t, "google.client.import", map[string]any{"file": `{"installed":{"client_id":"cid","client_secret":"csec","project_id":"proj"}}`})
	start := e.mustCall(t, "bots.googleSetup.start", map[string]any{"botId": id, "from": "add-connector"})
	run := start["run"].(map[string]any)
	if run["state"] != "running" {
		t.Fatalf("start: %v", start)
	}
	e.mustCall(t, "bots.googleSetup.answer", map[string]any{"botId": id, "card": "services", "values": []string{"gmail", "calendar"}})
	read := e.mustCall(t, "bots.googleSetup.read", map[string]any{"botId": id})
	if read["run"].(map[string]any)["answers"] == nil {
		t.Fatalf("read: %v", read)
	}
	flow := e.mustCall(t, "google.signIn.start", map[string]any{"services": []string{"gmail", "calendar"}})
	flowID := flow["flowId"].(string)
	state := e.srv.googleFlow(flowID).State
	done := e.mustCall(t, "google.finishSignIn", map[string]any{"flowId": flowID, "address": "http://127.0.0.1/callback?code=c1&state=" + state})
	if done["phase"] != "signedIn" {
		t.Fatalf("finishSignIn: %v", done)
	}
	st := e.mustCall(t, "google.status", map[string]any{})
	if len(st["accounts"].([]any)) != 1 || st["defaultAccount"] != "me@example.com" {
		t.Fatalf("status: %v", st)
	}
	e.mustCall(t, "google.bot.set", map[string]any{"botId": id, "on": true})
	ctx := withAttribution(context.Background(), attributionWho{Name: "Maya", Connector: "slack", BotName: "Alpha"})
	if _, err := e.srv.googleGmailDraft(ctx, mustJSON(map[string]any{"to": "x@y.z", "subject": "Hi", "body": "Body"})); err != nil {
		t.Fatalf("draft: %v", err)
	}
	if _, err := e.srv.googleGmailSearch(context.Background(), mustJSON(map[string]any{"query": "is:unread"})); err != nil {
		t.Fatalf("search: %v", err)
	}
	e.mustCall(t, "google.disconnect", map[string]any{"account": "me@example.com"})
	st = e.mustCall(t, "google.status", map[string]any{})
	if len(st["accounts"].([]any)) != 0 {
		t.Fatalf("disconnect: %v", st)
	}
}

func TestComposioConnectorKeyAppsConnections(t *testing.T) {
	var mu sync.Mutex
	var deleted string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if r.Header.Get("x-api-key") != "comp-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && path == "toolkits":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"slug": "notion", "name": "Notion", "meta": map[string]any{"description": "Docs"}}}, "next_cursor": ""})
		case r.Method == http.MethodGet && strings.HasPrefix(path, "toolkits/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "notion", "name": "Notion", "meta": map[string]any{"description": "Docs"}})
		case r.Method == http.MethodGet && path == "connected_accounts":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"id": "ca1", "toolkit": map[string]any{"slug": "notion", "name": "Notion"}, "status": "ACTIVE", "account": map[string]any{"display_name": "Me"}}}})
		case r.Method == http.MethodPost && path == "connected_accounts/link":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ca2", "redirect_url": "https://composio.test/auth"})
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "connected_accounts/"):
			deleted = strings.TrimPrefix(path, "connected_accounts/")
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := composioAPIBase
	composioAPIBase = srv.URL + "/"
	t.Cleanup(func() { composioAPIBase = old })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	if st := e.mustCall(t, "bots.composio.status", map[string]any{"botId": id}); st["key"] != "none" {
		t.Fatalf("status before key: %v", st)
	}
	set := e.mustCall(t, "bots.composio.setKey", map[string]any{"key": "comp-key", "botId": id})
	if set["ok"] != true || set["hint"] != "-key" {
		t.Fatalf("setKey: %v", set)
	}
	if k := e.mustCall(t, "bots.composio.key", nil); k["key"] != "ok" || k["hint"] != "-key" {
		t.Fatalf("key: %v", k)
	}
	apps := e.mustCall(t, "bots.composio.apps", map[string]any{"botId": id})
	if len(apps["apps"].([]any)) != 1 {
		t.Fatalf("apps: %v", apps)
	}
	conns := e.mustCall(t, "bots.composio.connections", map[string]any{"botId": id})
	if len(conns["connections"].([]any)) != 1 {
		t.Fatalf("connections: %v", conns)
	}
	c := e.mustCall(t, "bots.composio.connect", map[string]any{"botId": id, "app": "notion"})
	if c["url"] != "https://composio.test/auth" {
		t.Fatalf("connect: %v", c)
	}
	e.mustCall(t, "bots.composio.disconnect", map[string]any{"botId": id, "accountId": "ca1"})
	mu.Lock()
	if deleted != "ca1" {
		t.Fatalf("deleted %q", deleted)
	}
	mu.Unlock()
	e.mustCall(t, "bots.composio.add", map[string]any{"botId": id})
	if st := e.mustCall(t, "bots.composio.status", map[string]any{"botId": id}); st["added"] != true {
		t.Fatalf("add: %v", st)
	}
	e.mustCall(t, "bots.composio.remove", map[string]any{"botId": id})
	e.mustCall(t, "bots.composio.declineKey", map[string]any{"botId": id})
	e.mustCall(t, "bots.composio.removeKey", nil)
	if k := e.mustCall(t, "bots.composio.key", nil); k["key"] != "none" {
		t.Fatalf("key after remove: %v", k)
	}
}

func TestConnectTripAndConnectorOfferDoNotConnectUntilFinished(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	start := e.mustCall(t, "bots.connect.start", map[string]any{"source": "linear"})
	trip := start["tripId"].(string)
	wait := e.mustCall(t, "bots.connect.wait", map[string]any{"tripId": trip})
	if wait["state"] != "waiting" {
		t.Fatalf("wait before redeem: %v", wait)
	}
	if st := e.mustCall(t, "bots.linear.state", map[string]any{}); st["connected"] == true {
		t.Fatal("starting a trip connected Linear before it finished")
	}
	e.mustCall(t, "bots.connect.redeem", map[string]any{"source": "linear", "result": "code", "tripId": trip, "botId": id})
	wait = e.mustCall(t, "bots.connect.wait", map[string]any{"tripId": trip})
	if wait["state"] != "done" {
		t.Fatalf("wait after redeem: %v", wait)
	}
	offer := e.mustCall(t, "bots.connector.offer", map[string]any{"botId": id, "source": "slack", "workspace": "Acme"})
	if offer["offered"] != true {
		t.Fatalf("offer: %v", offer)
	}
	if st := e.mustCall(t, "bots.slack.state", map[string]any{"botId": id}); st["state"] != "not_created" {
		t.Fatalf("offer connected Slack: %v", st)
	}
	e.wantErr(t, "bots.lark.state", map[string]any{"botId": id}, "not_supported_yet")
}

func TestWebhookCallLogPrunesOlderThanSevenDays(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	if _, err := db.ExecContext(ctx, `INSERT INTO webhook_calls(call_id, hook_id, received_at, state, sample, signature_valid) VALUES('old1','wh_1234567890abcdef',?, 'started', 0, 1)`, old); err != nil {
		t.Fatal(err)
	}
	e.srv.recordWebhookCall(ctx, webhookCall{CallID: "new1", HookID: "wh_1234567890abcdef", ReceivedAt: time.Now().UnixMilli(), State: "started", SignatureValid: true})
	var n int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM webhook_calls WHERE call_id = 'old1'`).Scan(&n)
	if n != 0 {
		t.Fatal("an 8-day-old webhook call was kept")
	}
}

func TestToolsSignInStartMissingToolIsAnErrorNotAStub(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	if _, err := e.call(t, "bots.tools.signIn.start", map[string]any{"botId": id, "name": "nope", "mode": "paste"}); err == nil || err.Code == "not_supported_yet" {
		t.Fatalf("missing tool sign-in: %+v", err)
	}
	if _, err := e.call(t, "bots.tools.signIn.cancel", map[string]any{"flowId": "tsi_missing"}); err != nil {
		t.Fatalf("cancel: %+v", err)
	}
}
