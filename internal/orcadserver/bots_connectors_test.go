package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
		"name": "Discord mention", "prompt": "Handle the mention.",
		"on":  []string{"discord.mentioned in=C1"},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
	})
	id := auto["automation"].(map[string]any)["id"].(string)
	ev := connectorEvent{BotID: e.alpha, Source: "discord", Event: "mentioned", Key: "discord:C1:1", Place: "C1", Person: "Maya", PersonID: "U1", Text: "hey @bot", At: time.Now().UnixMilli()}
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

func TestConnectTripAndConnectorOfferDoNotConnectUntilFinished(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	start := e.mustCall(t, "bots.connect.start", map[string]any{"source": "github"})
	trip := start["tripId"].(string)
	wait := e.mustCall(t, "bots.connect.wait", map[string]any{"tripId": trip})
	if wait["state"] != "waiting" {
		t.Fatalf("wait before redeem: %v", wait)
	}
	if linked := rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{"withoutChats": true}))[0]["linked"].([]any); len(linked) != 0 {
		t.Fatal("starting a trip linked GitHub before it finished")
	}
	e.wantErr(t, "bots.connect.start", map[string]any{"source": "linear"}, "invalid_argument")
	e.mustCall(t, "bots.connect.redeem", map[string]any{"source": "github", "result": "code", "tripId": trip, "botId": id})
	wait = e.mustCall(t, "bots.connect.wait", map[string]any{"tripId": trip})
	if wait["state"] != "done" {
		t.Fatalf("wait after redeem: %v", wait)
	}
	offer := e.mustCall(t, "bots.connector.offer", map[string]any{"botId": id, "source": "discord", "workspace": "Acme"})
	if offer["offered"] != true {
		t.Fatalf("offer: %v", offer)
	}
	e.wantErr(t, "bots.connector.offer", map[string]any{"botId": id, "source": "slack"}, "invalid_argument")
	e.wantErr(t, "bots.lark.state", map[string]any{"botId": id}, "method_not_found")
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
