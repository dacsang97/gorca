package orcadserver

// Phase 9 behaviour evals: an offline, deterministic harness mirroring Orca's two eval suites
// (src/cli/bot-automation-eval and src/cli/bot-orchestration-eval) in Go.
//
// Every eval test runs against a temp profile (setupBotsTestServer), a temp orchestration hub and
// the real orcad bot/automation/connector/group code paths. No network, home folder, real agent
// binary or real clock is touched:
//   - scriptedAgent drives the fake relay: each test waits for the exact turn the runtime sent,
//     runs the tool calls the agent would make (real RPCs with the chat's tool token), then feeds
//     the agent's stream-json result back, so the runtime's own turn/outcome/queueing logic runs;
//   - evalClock advances the scheduler deterministically through MailEnv.tickAt;
//   - evalGitHubWorld answers ghAPI with a fake pull request world (bots_github_test patterns);
//   - evalLinearWorld is an httptest GraphQL fake for pollLinearOnce (no background loop);
//   - evalSlackWorld records inbound mentions/replies and emits connector events in memory;
//   - evalWebhookWorld serves the real webhookHandler with a fake clock-free signature;
//   - evalRemoteWorld uses the Phase 8 fake paired-host peer (botsHostHooks) for remote members.
//
// Maps to Orca evals are recorded in each test's comment (Orca scenario id -> GOrca check).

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

type evalWorld struct {
	*mailEnv
	remote *remoteVenue
	now    time.Time
}

// newEvalWorld builds two bots (Alpha, Beta) with Home Chats in a temp profile, with the fake
// paired-host peer ready for remote group evals. Alpha's Home Chat holds tool token tt_alpha;
// Beta's holds tt_beta.
func newEvalWorld(t *testing.T) *evalWorld {
	t.Helper()
	v := newRemoteVenue(t)
	t.Cleanup(v.settle)
	w := &evalWorld{
		mailEnv: v.mailEnv,
		remote:  v,
		now:     time.Date(2026, time.December, 18, 9, 0, 0, 0, time.UTC),
	}
	w.withBetaToken()
	return w
}

// ---------- scripted agent executor ----------

// evalTurn is one turn the relay delivered, with the session that owns it.
type evalTurn struct {
	sid string
	sentTurn
}

// allTurns snapshots every turn the runtime has sent to the fake relay so far.
func (w *evalWorld) allTurns() []evalTurn {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]evalTurn, 0, len(w.sends))
	for _, s := range w.sends {
		out = append(out, evalTurn{sid: s.sid, sentTurn: s})
	}
	return out
}

// waitTurn waits for the next matching turn in sid.
func (w *evalWorld) waitTurn(t *testing.T, sid, contains string) sentTurn {
	t.Helper()
	return w.waitTurnIn(t, sid, contains)
}

// waitAnyTurn finds the first turn in any chat containing contains, from index after on.
func (w *evalWorld) waitAnyTurn(t *testing.T, after int, contains string) evalTurn {
	t.Helper()
	var got evalTurn
	waitFor(t, "any turn containing "+contains, func() bool {
		turns := w.allTurns()
		for i := after; i < len(turns); i++ {
			if strings.Contains(turns[i].text, contains) {
				got = turns[i]
				return true
			}
		}
		return false
	})
	return got
}

func (w *evalWorld) turnCount() int { return len(w.allTurns()) }

// askTurn sends a person's message to sid through the real relay.
func (w *evalWorld) askTurn(t *testing.T, sid, text string) string {
	t.Helper()
	return w.send(t, context.Background(), sid, text)
}

// scriptedAsk sends text to sid and scripts the bot's tool calls and final answer for that turn.
func (w *evalWorld) scriptedAsk(t *testing.T, sid, text string, tool func(sentTurn) string) sentTurn {
	t.Helper()
	w.askTurn(t, sid, text)
	return w.scriptedTurn(t, sid, text, tool)
}

// scriptedTurn waits for the turn in sid, runs tool (the scripted agent's tool calls), then ends
// the turn with reply as the agent's stream-json result.
func (w *evalWorld) scriptedTurn(t *testing.T, sid, contains string, tool func(sentTurn) string) sentTurn {
	t.Helper()
	turn := w.waitTurn(t, sid, contains)
	reply := ""
	if tool != nil {
		reply = tool(turn)
	}
	w.claude(sid, claudeInit, claudeResult(reply, "u-"+newMsgID()))
	return turn
}

// ---------- fake clock ----------

// tick advances the automation scheduler to at (deterministic; no wall clock waits).
func (w *evalWorld) tick(t *testing.T, at time.Time) {
	t.Helper()
	w.now = at
	w.tickAt(t, at)
}

// ---------- fake connectors / worlds ----------

// evalGitHubWorld is an in-memory pull request world served by the fake gh transport.
type evalGitHubWorld struct {
	e     *evalWorld
	mu    sync.Mutex
	state prState
	gh    *fakeGH
	base  time.Time
}

// newEvalGitHubWorld installs a fake gh login (owner1) and one pull request o/r#5.
func newEvalGitHubWorld(t *testing.T, e *evalWorld, st prState) *evalGitHubWorld {
	t.Helper()
	if st.head == "" {
		st.head = "aaa"
	}
	world := &evalGitHubWorld{e: e, state: st, base: time.Now()}
	world.gh = installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		if req.Path == "graphql" {
			world.mu.Lock()
			defer world.mu.Unlock()
			return prReply(world.state)
		}
		return ghStatus(404)
	})
	return world
}

// poll runs one fake gh poll at at (the poller's own idempotence is part of the scenario).
func (g *evalGitHubWorld) poll(t *testing.T, at time.Time) {
	t.Helper()
	g.e.srv.pollGithubOnce(context.Background(), at)
}

// evalLinearWorld is an httptest Linear GraphQL api. Issues are served to pollLinearOnce; the
// world links the bot's account directly (avoiding a background poller loop).
type evalLinearWorld struct {
	e      *evalWorld
	srv    *httptest.Server
	mu     sync.Mutex
	issues []map[string]any
}

func newEvalLinearWorld(t *testing.T, e *evalWorld, botID string) *evalLinearWorld {
	t.Helper()
	w := &evalLinearWorld{e: e}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(body, &req)
		if r.Header.Get("Authorization") != "lin_api_eval" {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case strings.Contains(req.Query, "viewer"):
			_ = json.NewEncoder(rw).Encode(map[string]any{"data": map[string]any{
				"viewer":       map[string]any{"id": "u1", "name": "Owner"},
				"organization": map[string]any{"id": "ws1", "name": "Acme", "urlKey": "acme"},
			}})
		case strings.Contains(req.Query, "users("):
			_ = json.NewEncoder(rw).Encode(map[string]any{"data": map[string]any{"users": map[string]any{"nodes": []any{
				map[string]any{"id": "u1", "name": "Owner", "displayName": "Owner", "email": "owner@acme.test"},
			}}}})
		case strings.Contains(req.Query, "issues("):
			w.mu.Lock()
			nodes := make([]any, len(w.issues))
			for i, iss := range w.issues {
				nodes[i] = iss
			}
			w.mu.Unlock()
			_ = json.NewEncoder(rw).Encode(map[string]any{"data": map[string]any{"issues": map[string]any{"nodes": nodes}}})
		default:
			rw.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(w.srv.Close)
	oldURL := linearAPIURL
	linearAPIURL = w.srv.URL
	t.Cleanup(func() { linearAPIURL = oldURL })
	// Link the account and bot directly, without starting a background connector loop.
	acc := linearAccount{APIKey: "lin_api_eval", Workspace: "ws1", Name: "Acme", URLKey: "acme", UserID: "u1", UserName: "Owner", DefaultBots: map[string]any{}}
	if err := e.srv.linearSaveAccount(acc); err != nil {
		t.Fatal(err)
	}
	link := map[string]any{"workspaceId": "ws1", "workspaceName": "Acme", "urlKey": "acme", "userId": "u1", "userName": "Owner"}
	if err := e.srv.mutateBot(context.Background(), botID, func(b botRecord) error {
		b["linear"] = link
		b["linearWorkspaces"] = []any{link}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *evalLinearWorld) addIssue(issue map[string]any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.issues = append(w.issues, issue)
}

func (w *evalLinearWorld) poll(botID string) {
	w.e.srv.pollLinearOnce(context.Background(), botID, "ws1")
}

// evalSlackWorld is an in-memory Slack workspace: mentions go through the real inbound gate and
// thread delivery, replies are recorded, and automations receive events via emitConnectorEvent.
type evalSlackWorld struct {
	e       *evalWorld
	mu      sync.Mutex
	replies []evalSlackReply
}

type evalSlackReply struct {
	channel string
	thread  string
	text    string
	allowed bool
}

func newEvalSlackWorld(t *testing.T, e *evalWorld, botID string) *evalSlackWorld {
	t.Helper()
	w := &evalSlackWorld{e: e}
	// A linked, installed app on the bot record so trigger-options sees Slack as connected,
	// without a Socket Mode goroutine.
	link := map[string]any{"appId": "A1", "teamId": "T1", "teamName": "Acme"}
	if err := e.srv.saveConnectorSecret(slackBotsSecretName(botID, "T1"), slackWorkspaceSecret{
		AppID: "A1", TeamID: "T1", TeamName: "Acme", BotToken: "xoxb-eval", AppToken: "xapp-eval",
		Installed: true, BotUserID: "UBOT",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.mutateBot(context.Background(), botID, func(b botRecord) error {
		b["slack"] = link
		b["slackApps"] = []any{link}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

// mention delivers a Slack app_mention/DM through the real gate and delivery path. The reply
// callback records what Slack would post; a refused asker gets the owner note without waking the
// bot.
func (w *evalSlackWorld) mention(t *testing.T, botID, channel, thread, userID, userName, text string) (allowed bool, note string) {
	t.Helper()
	key := "slack:" + channel + ":" + thread
	allowed, note = w.e.srv.acceptConnectorAsk(context.Background(), connectorAsk{
		BotID: botID, Connector: connSlack, PersonID: userID, PersonName: userName,
		BotName: "Alpha", Place: channel, ThreadKey: key, Text: text,
		Reply: func(_ context.Context, reply string) error {
			w.mu.Lock()
			w.replies = append(w.replies, evalSlackReply{channel: channel, thread: thread, text: reply, allowed: allowed})
			w.mu.Unlock()
			return nil
		},
	}, func(ctx context.Context, ask connectorAsk) error {
		return w.e.srv.deliverConnectorAsk(ctx, ask)
	})
	return allowed, note
}

// emit sends a Slack event (already normalized by the Socket Mode loop) into the automation
// engine through the same entry point the connector uses.
func (w *evalSlackWorld) emit(botID, event, key, place, person, personID, text string) int {
	return w.e.srv.emitConnectorEvent(context.Background(), connectorEvent{
		BotID: botID, Source: "slack", Event: event, Key: key, Place: place,
		Person: person, PersonID: personID, Text: text, At: time.Now().UnixMilli(),
	})
}

func (w *evalSlackWorld) repliesTo(channel string) []evalSlackReply {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []evalSlackReply
	for _, r := range w.replies {
		if r.channel == channel {
			out = append(out, r)
		}
	}
	return out
}

// evalWebhookWorld serves the real webhook handler on a loopback httptest server and records
// what the automation engine started.
type evalWebhookWorld struct {
	e      *evalWorld
	autoID string
	hookID string
	secret string
	url    string
	srv    *httptest.Server
}

func newEvalWebhookWorld(t *testing.T, e *evalWorld, on string) *evalWebhookWorld {
	t.Helper()
	autoID, hookID := e.webhookHook(t, on)
	sec, ok := e.srv.webhookSecret(hookID)
	if !ok {
		t.Fatal("webhook secret missing")
	}
	srv := httptest.NewServer(e.srv.webhookHandler(true))
	t.Cleanup(func() {
		srv.Close()
		w := e.srv.webhooks()
		w.lmu.Lock()
		if w.server != nil {
			_ = w.server.srv.Close()
			w.server = nil
		}
		w.lmu.Unlock()
	})
	return &evalWebhookWorld{e: e, autoID: autoID, hookID: hookID, secret: sec.Secret, url: srv.URL + "/hooks/" + hookID, srv: srv}
}

func (w *evalWebhookWorld) postSigning(t *testing.T, body []byte, secret string) int {
	t.Helper()
	return post(t, w.url, body, webhookSignatureHeader, webhookSign(secret, body, time.Now()))
}

func (w *evalWebhookWorld) postKey(t *testing.T, body []byte, secret string) int {
	t.Helper()
	return post(t, w.url, body, webhookKeyHeader, secret)
}

func (w *evalWebhookWorld) postUnsigned(t *testing.T, body []byte) int {
	t.Helper()
	return post(t, w.url, body)
}

// ---------- grading helpers ----------

// messagesTo returns orchestration messages addressed to a bot chat mailbox.
func (w *evalWorld) messagesTo(t *testing.T, sid string) []orchMessage {
	t.Helper()
	h := w.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	mailbox := sessionMailbox(sid)
	var out []orchMessage
	for _, m := range h.state.Messages {
		if m.To == mailbox {
			out = append(out, *m)
		}
	}
	return out
}

// automationResult returns the automation_result message body delivered to sid, or "".
func (w *evalWorld) automationResult(sid string) string {
	h := w.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	mailbox := sessionMailbox(sid)
	body := ""
	for _, m := range h.state.Messages {
		if m.Type == "automation_result" && m.To == mailbox {
			body = m.Body
		}
	}
	return body
}

// runCount returns how many runs an automation has.
func (w *evalWorld) runCount(t *testing.T, automationID string) int {
	t.Helper()
	_, runs := w.savedAutomations(t)
	n := 0
	for _, r := range runs {
		if r.AutomationID == automationID {
			n++
		}
	}
	return n
}

// waitRunWhere polls an automation's run history until any run satisfies match.
func (w *evalWorld) waitRunWhere(t *testing.T, automationID string, what string, match func(AutomationRun) bool) AutomationRun {
	t.Helper()
	var got AutomationRun
	waitFor(t, what, func() bool {
		for _, r := range runsOf(w.mailEnv, t, automationID) {
			if r.AutomationID == automationID && match(r) {
				got = r
				return true
			}
		}
		return false
	})
	return got
}
