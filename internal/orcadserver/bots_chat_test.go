package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacli"
)

type sentTurn struct {
	sid, agent, text, perm, cwd string
}

type botChatEnv struct {
	*botsTestEnv
	m     *agentSessionManager
	mu    sync.Mutex
	sends []sentTurn
}

// newBotChatEnv is a temp profile with bots on and a fake relay that records each turn exactly as
// the agent would get it. The agent's side is played by feeding its stream lines to the parser.
func newBotChatEnv(t *testing.T) *botChatEnv {
	t.Helper()
	fakeAgentBinary(t, "claude") // skips on Windows
	fakeAgentBinary(t, "codex")
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	env := &botChatEnv{botsTestEnv: e}
	e.srv.agentSessions = newAgentSessionManager(e.srv)
	env.m = e.srv.agentSessions
	env.m.relaySendForTest = func(_ context.Context, sid, agent, _, cwd, _, _, _, perm string, _ []string, _, _, text string, _ []string) error {
		env.mu.Lock()
		env.sends = append(env.sends, sentTurn{sid: sid, agent: agent, text: text, perm: perm, cwd: cwd})
		env.mu.Unlock()
		return nil
	}
	return env
}

func (e *botChatEnv) lastSend(t *testing.T) sentTurn {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.sends) == 0 {
		t.Fatal("no turn reached the agent")
	}
	return e.sends[len(e.sends)-1]
}

func (e *botChatEnv) send(t *testing.T, ctx context.Context, sid, text string) string {
	t.Helper()
	body, _ := json.Marshal(text)
	out, rpcErr := e.m.submitTurn(ctx, sid, body, "")
	if rpcErr != nil {
		t.Fatalf("submitTurn: %+v", rpcErr)
	}
	return out["submission"].(map[string]any)["turnId"].(string)
}

func (e *botChatEnv) claude(sid string, lines ...string) {
	for _, l := range lines {
		e.m.applyClaudeRelayLine(sid, []byte(l), true)
	}
}

func claudeResult(result, uuid string) string {
	b, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "session_id": "prov-1", "result": result, "uuid": uuid})
	return string(b)
}

const claudeInit = `{"type":"system","subtype":"init","session_id":"prov-1"}`

func (e *botChatEnv) session(sid string) persistedAgentSession {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	rec := *e.m.sessions[sid]
	st := *rec.Bot
	rec.Bot = &st
	return rec
}

func (e *botChatEnv) waitOutcome(t *testing.T, sid, turn string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		e.m.mu.Lock()
		out := ""
		if rec := e.m.sessions[sid]; rec != nil && rec.Bot != nil {
			out = rec.Bot.Outcomes[turn]
		}
		e.m.mu.Unlock()
		if out != "" {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("turn %s never got an outcome", turn)
	return ""
}

func TestBotHomeChatPrefaceAcrossTurns(t *testing.T) {
	e := newBotChatEnv(t)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "purpose": "Finds flaky tests."})["bot"].(map[string]any)
	id := bot["id"].(string)

	open := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})
	sid := open["sessionId"].(string)
	if open["created"] != true {
		t.Fatalf("first open: %v", open)
	}
	if again := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id}); again["sessionId"] != sid || again["created"] != false {
		t.Fatalf("second open made another chat: %v", again)
	}
	rec := e.session(sid)
	root, _ := e.srv.botsRoot()
	if !samePath(rec.WorktreePath, filepath.Join(root, "scout")) || rec.Options["permissionMode"] != "default" || !rec.Bot.Home || rec.Agent != "claude" {
		t.Fatalf("home chat session: %+v %+v", rec, rec.Bot)
	}
	if got := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any); got["chatSessionId"] != sid {
		t.Fatalf("record chatSessionId: %v", got["chatSessionId"])
	}

	// First turn: the whole preamble and first-run rules, then the owner's words. The timeline
	// shows only their words.
	turn1 := e.send(t, ctx, sid, "hello")
	first := e.lastSend(t)
	for _, want := range []string{"[Orca: you are a bot", "Finds flaky tests.", "## Tools", "## Rules", "## Memory", "## First run", "Your name is Scout."} {
		if !strings.Contains(first.text, want) {
			t.Fatalf("first turn lacks %q:\n%s", want, first.text)
		}
	}
	if !strings.HasSuffix(first.text, "\n\nhello") {
		t.Fatalf("owner's words not last: %q", first.text[len(first.text)-40:])
	}
	for _, it := range e.session(sid).Items {
		if it.Kind == "user" && it.Text != "hello" {
			t.Fatalf("timeline shows the preface: %q", it.Text)
		}
	}
	e.claude(sid, claudeInit, claudeResult("NO_REPLY", "u1"))
	if got := e.waitOutcome(t, sid, turn1); got != "quiet" {
		t.Fatalf("NO_REPLY turn: %s", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		b := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
		if b["firstRun"] == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first run did not end after the owner's first turn")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Second turn: nothing but the words.
	turn2 := e.send(t, ctx, sid, "again")
	if got := e.lastSend(t).text; got != "again" {
		t.Fatalf("second turn carried a preface: %q", got)
	}
	e.claude(sid, claudeResult("Done: two flaky tests.", "u2"))
	if got := e.waitOutcome(t, sid, turn2); got != "answered" {
		t.Fatalf("answered turn: %s", got)
	}

	// Compaction: the next turn gets the preamble again (no first-run rules any more).
	e.claude(sid, `{"type":"system","subtype":"compact_boundary","session_id":"prov-1"}`)
	turn3 := e.send(t, ctx, sid, "after compact")
	if got := e.lastSend(t).text; !strings.Contains(got, "[Orca: you are a bot") || strings.Contains(got, "## First run") {
		t.Fatalf("after compaction: %q", got)
	}
	e.claude(sid, claudeResult("ok", "u3"))
	e.waitOutcome(t, sid, turn3)

	// Changed rules reach the live chat as a rules update, not the whole preamble.
	e.m.mu.Lock()
	e.m.sessions[sid].Bot.RulesHash = "older-rules"
	e.m.mu.Unlock()
	turn4 := e.send(t, ctx, sid, "rules?")
	if got := e.lastSend(t).text; !strings.HasPrefix(got, "[Orca rules update]") || strings.Contains(got, "## Who you are") {
		t.Fatalf("rules update: %q", got)
	}
	e.claude(sid, claudeResult("ok", "u4"))
	e.waitOutcome(t, sid, turn4)

	// The provider lost the conversation (no session to resume): the preamble goes again.
	e.m.mu.Lock()
	e.m.sessions[sid].ProviderSessionID = ""
	e.m.mu.Unlock()
	e.send(t, ctx, sid, "fresh context")
	if got := e.lastSend(t).text; !strings.Contains(got, "[Orca: you are a bot") {
		t.Fatalf("lost context: %q", got)
	}
}

func TestBotCodexChatGetsTheSamePreface(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Cx", "agent": "codex"})["bot"].(map[string]any)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	e.send(t, context.Background(), sid, "hi")
	got := e.lastSend(t)
	if got.agent != "codex" || !strings.Contains(got.text, "[Orca: you are a bot") || !strings.Contains(got.text, "--agent codex") {
		t.Fatalf("codex first turn: %+v", got)
	}
	e.m.mu.Lock()
	e.m.sessions[sid].CodexThreadID = "th-1"
	e.m.sessions[sid].Bot.NeedsPreamble = false
	e.m.mu.Unlock()
	e.m.applyCodexRelayLine(sid, []byte(`{"method":"thread/compacted","params":{"threadId":"th-1"}}`), true)
	if !e.session(sid).Bot.NeedsPreamble {
		t.Fatal("codex compaction did not ask for the preamble again")
	}
}

func TestBotUnattendedApprovalTimesOutAsCouldNotFinish(t *testing.T) {
	e := newBotChatEnv(t)
	old := botApprovalTimeout
	botApprovalTimeout = 50 * time.Millisecond
	t.Cleanup(func() { botApprovalTimeout = old })
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Night"})["bot"].(map[string]any)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	approval := `{"type":"control_request","request_id":"r1","session_id":"prov-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tu1","input":{"command":"rm -rf build"}}}`

	// An owner-typed turn waits for them.
	turn := e.send(t, context.Background(), sid, "watched")
	e.claude(sid, claudeInit, approval)
	time.Sleep(200 * time.Millisecond)
	if rec := e.session(sid); !rec.AwaitingTurnEnd || rec.Bot.Outcomes[turn] != "" {
		t.Fatalf("an attended turn timed out: awaiting=%v outcome=%q", rec.AwaitingTurnEnd, rec.Bot.Outcomes[turn])
	}
	e.claude(sid, claudeResult("ok", "w1"))
	e.waitOutcome(t, sid, turn)

	// A turn nobody watches is denied and ends as could not finish.
	turn2 := e.send(t, withBotTurnUnattended(context.Background()), sid, "from mail")
	e.claude(sid, strings.Replace(approval, `"r1"`, `"r2"`, 1))
	if got := e.waitOutcome(t, sid, turn2); got != "could_not_finish:permission_timeout" {
		t.Fatalf("unattended approval: %s", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		rec := e.session(sid)
		if !rec.AwaitingTurnEnd && rec.Status == "idle" && rec.Bot.UnattendedTurn == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn still running after the timeout: %+v %+v", rec.Status, rec.Bot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.session(sid).Bot.Outcomes[turn2]; got != "could_not_finish:permission_timeout" {
		t.Fatalf("the cancel overwrote the outcome: %s", got)
	}
}

func TestBotCallerIsKnownOnlyByItsToolToken(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Teller"})["bot"].(map[string]any)
	other := e.mustCall(t, "bots.create", map[string]any{"name": "Other"})["bot"].(map[string]any)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	otherSid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": other["id"]})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[sid].ToolToken = "tt_teller"
	e.m.toolTokens["tt_teller"] = map[string]string{"ORCA_AGENT_SESSION_ID": sid}
	e.m.toolTokens["tt_stale"] = map[string]string{"ORCA_AGENT_SESSION_ID": otherSid} // not the session's current token
	e.m.mu.Unlock()

	out := e.mustCall(t, "bots.chats", map[string]any{"callerToolToken": "tt_teller"})
	if out["bot"] != "Teller" {
		t.Fatalf("caller by token: %v", out)
	}
	if chats := out["chats"].([]any); len(chats) != 1 || chats[0].(map[string]any)["asking"] != true {
		t.Fatalf("asking chat not marked: %v", chats)
	}
	// Ids a caller names prove nothing.
	e.wantErr(t, "bots.chats", map[string]any{"callerSessionId": sid}, "invalid_argument")
	e.wantErr(t, "bots.chats", map[string]any{"callerToolToken": "tt_forged"}, "invalid_argument")
	e.wantErr(t, "bots.chats", map[string]any{"callerToolToken": "tt_stale"}, "invalid_argument")
	// Naming another bot still works, without claiming to be it.
	if out := e.mustCall(t, "bots.chats", map[string]any{"bot": "Other", "callerToolToken": "tt_teller"}); out["chats"].([]any)[0].(map[string]any)["asking"] != false {
		t.Fatalf("another bot's chat marked as asking: %v", out)
	}
}

func TestBotNewChatRetiresTheHomeChat(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Fresh"})["bot"].(map[string]any)
	id := bot["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Side job"})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[side].ToolToken = "tt_side"
	e.m.toolTokens["tt_side"] = map[string]string{"ORCA_AGENT_SESSION_ID": side}
	e.m.sessions[home].ToolToken = "tt_home"
	e.m.toolTokens["tt_home"] = map[string]string{"ORCA_AGENT_SESSION_ID": home}
	e.m.mu.Unlock()
	e.wantErr(t, "bots.chat.reset", map[string]any{"callerToolToken": "tt_side"}, "bot_new_chat_not_home")

	out := e.mustCall(t, "bots.chat.reset", map[string]any{"callerToolToken": "tt_home"})
	next := out["sessionId"].(string)
	if next == home || out["previousSessionId"] != home {
		t.Fatalf("reset: %v", out)
	}
	if old := e.session(home); old.Bot.Home || !old.Bot.Retired {
		t.Fatalf("old home chat not retired: %+v", old.Bot)
	}
	if got := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"]; got != next {
		t.Fatalf("home chat after reset: %v", got)
	}
	live := e.mustCall(t, "bots.chats", map[string]any{"botId": id})["chats"].([]any)
	all := e.mustCall(t, "bots.chats", map[string]any{"botId": id, "all": true})["chats"].([]any)
	if len(live) != 2 || len(all) != 3 {
		t.Fatalf("chats: live=%d all=%d", len(live), len(all))
	}
	if out := e.mustCall(t, "bots.chats.open", map[string]any{"botId": id, "chat": side}); out["sessionId"] != side {
		t.Fatalf("chats.open: %v", out)
	}
	e.wantErr(t, "bots.chats.open", map[string]any{"botId": id, "chat": "sess_nope"}, "not_found")
}

func TestBotChatsSurviveARestartAndLaunchChecks(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Durable", "permissionMode": "plan"})["bot"].(map[string]any)
	id := bot["id"].(string)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	if e.session(sid).Options["permissionMode"] != "plan" {
		t.Fatal("permission mode not passed to the chat")
	}
	if runtime.GOOS != "windows" {
		root, _ := e.srv.botsRoot()
		for _, link := range []string{".claude/skills", ".agents/skills"} {
			target, err := os.Readlink(filepath.Join(root, "durable", filepath.FromSlash(link)))
			if err != nil || target != filepath.Join("..", "skills") {
				t.Fatalf("%s: %q %v", link, target, err)
			}
		}
	}
	// A record edited to bypass permissions launches in default mode.
	if err := e.srv.mutateBotDomains(context.Background(), func(d *botDomains) error {
		_, b := findBot(d.Bots, id)
		b["permissionMode"] = "bypassPermissions"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id})["sessionId"].(string)
	if got := e.session(side).Options["permissionMode"]; got != "default" {
		t.Fatalf("launch with an off-list mode: %q", got)
	}

	// A new session manager (orcad restart) loads the chat and keeps watching its turns.
	botTurnObservers.Delete(sid)
	e.srv.agentSessions = newAgentSessionManager(e.srv)
	e.m = e.srv.agentSessions
	if rec := e.m.sessions[sid]; rec == nil || rec.Bot == nil || !rec.Bot.Home {
		t.Fatal("bot chat not reloaded")
	}
	if _, ok := botTurnObservers.Load(sid); !ok {
		t.Fatal("reloaded bot chat is not observed")
	}
	if got := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"]; got != sid {
		t.Fatalf("home chat after restart: %v", got)
	}
}

func TestBotQuietMarker(t *testing.T) {
	for _, s := range []string{"NO_REPLY", "**NO_REPLY**", "`NO_REPLY`", "NO_REPLY.", " NO_REPLY \n", "NO_REPLYgm", "NO_REPLY\nNO_REPLY"} {
		if !isQuietBotReply(s) {
			t.Errorf("%q should be quiet", s)
		}
	}
	for _, s := range []string{"", "NO_REPLY because nothing changed", "Done. NO_REPLY", "NO_REPLY_TOKEN", "Here is the answer"} {
		if isQuietBotReply(s) {
			t.Errorf("%q should not be quiet", s)
		}
	}
}

// Every `orca …` command the preamble names must be one GOrca's CLI has, and the preamble must not
// mention features later phases bring.
func TestBotPreambleNamesOnlyRealCommands(t *testing.T) {
	specs := orcacli.CommandSpecs()
	text := strings.Join([]string{
		buildBotPreamble("Bot", "claude", "# Bot", "- a fact"),
		buildBotRulesUpdate("Bot", "codex"),
		botFirstRunRules,
	}, "\n")
	cmds := regexp.MustCompile("`orca ([^`]+)`").FindAllStringSubmatch(text, -1)
	if len(cmds) < 5 {
		t.Fatalf("found only %d commands", len(cmds))
	}
	for _, c := range cmds {
		var words []string
		for _, w := range strings.Fields(c[1]) {
			if strings.HasPrefix(w, "-") || strings.HasPrefix(w, "<") || strings.HasPrefix(w, "'") || strings.HasPrefix(w, "[") {
				break
			}
			words = append(words, w)
		}
		found := false
		for k := len(words); k >= 1 && !found; k-- {
			if spec := orcacli.FindCommandSpec(specs, words[:k]); spec != nil {
				found = true
			}
		}
		if !found {
			t.Errorf("preamble names `orca %s`, which GOrca's CLI does not have", c[1])
		}
	}
	for _, later := range []string{"automations", "watch-pr", "bot item", "bot connectors", "bot reply", "orca slack", "orca linear", "webhooks", "look-around", "memory forget", "bot tools"} {
		if strings.Contains(text, later) {
			t.Errorf("preamble mentions %q before GOrca supports it", later)
		}
	}
}
