package orcadserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	discordTestGuild  = "200000000000000001"
	discordTestSelf   = "300000000000000001"
	discordTestPerson = "400000000000000001"
	discordTestToken  = "discord-token-for-tests.abcdef"
)

// fakeDiscord answers Discord's REST API for one bot token and records what the bot posts.
type fakeDiscord struct {
	mu         sync.Mutex
	posts      []map[string]any
	paths      []string
	roles      []string
	rejectPost bool
	srv        *httptest.Server
}

func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot "+discordTestToken {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/users/@me":
			_, _ = io.WriteString(w, `{"id":"`+discordTestSelf+`","username":"scout-bot","bot":true}`)
		case r.URL.Path == "/users/@me/guilds":
			_, _ = io.WriteString(w, `[{"id":"`+discordTestGuild+`","name":"Team"},{"id":"200000000000000002","name":"Other"}]`)
		case r.URL.Path == "/guilds/"+discordTestGuild:
			_, _ = io.WriteString(w, `{"id":"`+discordTestGuild+`","name":"Team"}`)
		case r.URL.Path == "/guilds/"+discordTestGuild+"/roles":
			_, _ = io.WriteString(w, `[{"id":"`+discordTestGuild+`","name":"@everyone"},{"id":"500000000000000001","name":"Maintainers","color":1,"position":2},{"id":"500000000000000002","name":"scout-bot","managed":true}]`)
		case r.URL.Path == "/guilds/"+discordTestGuild+"/members/"+discordTestPerson && r.Method == http.MethodGet:
			f.mu.Lock()
			defer f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"roles": f.roles})
		case strings.HasPrefix(r.URL.Path, "/channels/") && strings.HasSuffix(r.URL.Path, "/messages") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.paths = append(f.paths, r.URL.Path)
			f.posts = append(f.posts, body)
			reject := f.rejectPost
			f.mu.Unlock()
			if reject {
				http.Error(w, "deleted message: "+discordTestToken, http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	old := discordAPIBase
	discordAPIBase = f.srv.URL + "/"
	t.Cleanup(func() { discordAPIBase = old; f.srv.Close() })
	return f
}

func (f *fakeDiscord) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.posts {
		text, _ := p["content"].(string)
		out = append(out, text)
	}
	return out
}

func (e *mailEnv) botRecord(t *testing.T, id string) map[string]any {
	t.Helper()
	for _, b := range e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any) {
		if m := b.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no bot %s", id)
	return nil
}

func TestDiscordTokenServersAndPeopleStayWithTheOwner(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })

	e.wantErr(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": "wrong"}, "discord_unauthorized")
	if _, ok := e.srv.discordSecretOf(e.alpha); ok {
		t.Fatal("a refused token was kept")
	}
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken})
	e.wantErr(t, "bots.discord.connectToken", map[string]any{"botId": e.beta, "token": discordTestToken}, "discord_in_use")

	state := e.mustCall(t, "bots.discord.state", map[string]any{"botId": e.alpha})
	if guilds, _ := state["guilds"].([]any); len(guilds) != 2 || guilds[0].(map[string]any)["joined"] != false {
		t.Fatalf("state: %v", state)
	}
	e.wantErr(t, "bots.discord.join", map[string]any{"botId": e.alpha, "guildId": "nope"}, "invalid_argument")
	e.mustCall(t, "bots.discord.join", map[string]any{"botId": e.alpha, "guildId": discordTestGuild})
	state = e.mustCall(t, "bots.discord.state", map[string]any{"botId": e.alpha})
	if guilds, _ := state["guilds"].([]any); guilds[0].(map[string]any)["joined"] != true {
		t.Fatalf("joined server not shown: %v", state)
	}
	install := e.mustCall(t, "bots.discord.install", map[string]any{"botId": e.alpha})["authorizeUrl"].(string)
	if !strings.Contains(install, "client_id="+discordTestSelf) || strings.Contains(install, discordTestToken) {
		t.Fatalf("install link: %s", install)
	}
	people := e.mustCall(t, "bots.discord.people", map[string]any{"botId": e.alpha, "guildId": discordTestGuild})
	if roles, _ := people["roles"].([]any); len(roles) != 1 || roles[0].(map[string]any)["id"] != "&500000000000000001" {
		t.Fatalf("only a real role can be allowed, not @everyone or the bot's own: %v", people)
	}

	// The token is nowhere a client or a bot can read it.
	list, _ := json.Marshal(e.mustCall(t, "bots.list", map[string]any{}))
	conns := e.mustCall(t, "bots.connectors", map[string]any{"botId": e.alpha})
	text, _ := json.Marshal(conns)
	if strings.Contains(string(list), discordTestToken) || strings.Contains(string(text), discordTestToken) {
		t.Fatal("the token is in a bot list or connector answer")
	}
	var discord map[string]any
	for _, sv := range conns["services"].([]any) {
		if m := sv.(map[string]any); m["source"] == "discord" {
			discord = m
		}
	}
	entries := 0
	for _, c := range conns["connectors"].([]any) {
		if c.(map[string]any)["kind"] == "discord" {
			entries++
		}
	}
	if discord == nil || discord["signedIn"] != true || entries != 1 {
		t.Fatalf("connectors: %s", text)
	}

	e.mustCall(t, "bots.discord.disconnect", map[string]any{"botId": e.alpha, "guildId": discordTestGuild})
	if servers, _ := e.botRecord(t, e.alpha)["discordServers"].([]any); len(servers) != 0 {
		t.Fatalf("still linked: %v", servers)
	}
	if _, ok := e.srv.discordSecretOf(e.alpha); !ok {
		t.Fatal("leaving a server forgot the token")
	}
	e.mustCall(t, "bots.discord.unlink", map[string]any{"botId": e.alpha})
	if _, ok := e.srv.discordSecretOf(e.alpha); ok {
		t.Fatal("unlinking kept the token")
	}
}

func TestDiscordMessagesReachTheBotOnlyFromPeopleOnItsList(t *testing.T) {
	fake := newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild, "guildName": "Team"}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{
		{"id": discordTestPerson, "name": "Dana", "source": "discord"},
		{"id": "&500000000000000001", "name": "Maintainers", "source": "discord"},
	}}})
	ask := func(author, text string, roles ...string) {
		msg := discordMessage{ID: "600000000000000001", ChannelID: "700000000000000001", GuildID: discordTestGuild, Content: text}
		msg.Author.ID, msg.Author.Username = author, "u"+author[len(author)-2:]
		msg.Member.Roles = roles
		msg.Mentions = append(msg.Mentions, struct {
			ID string `json:"id"`
		}{discordTestSelf})
		e.srv.handleDiscordMessage(context.Background(), e.alpha, discordTestToken, discordTestSelf, msg)
	}

	// A stranger gets one note, however often they ask, and the bot hears nothing.
	ask("400000000000000009", "<@"+discordTestSelf+"> hello")
	ask("400000000000000009", "<@"+discordTestSelf+"> hello again")
	if notes := fake.texts(); len(notes) != 1 || !strings.Contains(notes[0], "Who can ask") {
		t.Fatalf("notes: %q", notes)
	}
	e.mu.Lock()
	sent := len(e.sends)
	e.mu.Unlock()
	if sent != 0 {
		t.Fatalf("a stranger's message reached the agent: %d turns", sent)
	}

	// A message that does not mention the bot is not for it, from anyone.
	quiet := discordMessage{ID: "600000000000000002", ChannelID: "700000000000000001", GuildID: discordTestGuild, Content: "lunch?"}
	quiet.Author.ID = discordTestPerson
	e.srv.handleDiscordMessage(context.Background(), e.alpha, discordTestToken, discordTestSelf, quiet)

	// A listed person, and a person with a listed role, reach it in a chat of its own.
	ask(discordTestPerson, "<@"+discordTestSelf+"> what changed today?")
	sid := ""
	waitFor(t, "the person's turn", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, s := range e.sends {
			if strings.Contains(s.text, "what changed today?") {
				sid = s.sid
				return true
			}
		}
		return false
	})
	var prompt string
	for _, s := range e.sendsTo(sid) {
		prompt = s.text
	}
	for _, want := range []string{"asked by u01 via Discord", "what changed today?", "Team #700000000000000001"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "<@"+discordTestSelf+">") {
		t.Errorf("the bot's own mention is still in the text:\n%s", prompt)
	}
	if sid == e.alphaHome {
		t.Fatal("a Discord conversation used the owner's Home chat")
	}
	ask("400000000000000008", "<@"+discordTestSelf+"> and mine?", "500000000000000001")
	waitFor(t, "the role member's turn", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, s := range e.sends {
			if strings.Contains(s.text, "and mine?") {
				return true
			}
		}
		return false
	})
	if sec, _ := e.srv.discordSecretOf(e.alpha); len(sec.Threads) != 2 || len(sec.People[discordTestGuild]) != 2 {
		t.Fatalf("conversations and people not kept: %+v", sec)
	}
}

func TestDiscordReplyKeepsSettingsLabelsBeforeSplitting(t *testing.T) {
	prefix := strings.Repeat("x", 1898)
	other := " [help](https://example.com) [item](item:7) [other](bot-settings:other) [](bot-settings:questions)"
	text := prefix + "[Go](bot-settings:code-work)[Track questions](bot-settings:questions)" + other
	if got := strings.Join(splitDiscordText(text), ""); got != prefix+"GoTrack questions"+other {
		t.Fatalf("unexpected Discord reply: %q", strings.TrimPrefix(got, prefix))
	}
}

func TestDiscordAskedAndReplyLength(t *testing.T) {
	in := func(guild string, mention, reply bool) discordMessage {
		m := discordMessage{GuildID: guild}
		if mention {
			m.Mentions = append(m.Mentions, struct {
				ID string `json:"id"`
			}{discordTestSelf})
		}
		if reply {
			m.Referenced = &struct {
				Author struct {
					ID string `json:"id"`
				} `json:"author"`
			}{}
			m.Referenced.Author.ID = discordTestSelf
		}
		return m
	}
	for name, tc := range map[string]struct {
		msg  discordMessage
		want bool
	}{
		"a direct message":          {in("", false, false), true},
		"a mention in a server":     {in(discordTestGuild, true, false), true},
		"a reply to the bot":        {in(discordTestGuild, false, true), true},
		"chatter in a server":       {in(discordTestGuild, false, false), false},
		"a mention of someone else": {discordMessage{GuildID: discordTestGuild}, false},
	} {
		if got := discordAsked(tc.msg, discordTestSelf); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	long := strings.Repeat("word ", 700)
	for _, part := range splitDiscordText(long) {
		if len([]rune(part)) > 2000 {
			t.Fatalf("a part of %d characters is over Discord's limit", len([]rune(part)))
		}
	}
	if strings.Join(strings.Fields(strings.Join(splitDiscordText(long), " ")), " ") != strings.TrimSpace(long) {
		t.Fatal("splitting lost words")
	}
}

func TestDiscordGatewayIdentifiesAndStopsWhenIntentsAreOff(t *testing.T) {
	identifies := make(chan map[string]any, 8)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
		_, data, err := c.Read(ctx)
		if err == nil {
			var identify map[string]any
			_ = json.Unmarshal(data, &identify)
			identifies <- identify
		}
		_ = c.Close(4014, "disallowed intents")
	}))
	defer gw.Close()
	oldURL := discordGatewayURL
	discordGatewayURL = "ws" + strings.TrimPrefix(gw.URL, "http")
	defer func() { discordGatewayURL = oldURL }()
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.srv.discord().root = ctx
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild}}})

	waitFor(t, "the refusal", func() bool {
		d := e.srv.discord()
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.status[e.alpha].State == "refused"
	})
	identify := <-identifies
	d, _ := identify["d"].(map[string]any)
	if identify["op"] != float64(2) || d["token"] != discordTestToken || d["intents"] != float64(discordIntents) {
		t.Fatalf("identify: %v", identify)
	}
	e.srv.discord().mu.Lock()
	st := e.srv.discord().status[e.alpha]
	e.srv.discord().mu.Unlock()
	if !strings.Contains(st.Error, "Message Content Intent") {
		t.Fatalf("status: %+v", st)
	}
	// Connecting the token again, once the intent is on, tries again.
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken})
	waitFor(t, "a second try", func() bool { return len(identifies) > 0 })
}

func TestPeopleCanBeAddedOnlyFromDiscordOrGitHub(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	update := func(members ...map[string]any) map[string]any {
		out := make([]any, len(members))
		for i, m := range members {
			out[i] = m
		}
		return map[string]any{"botId": e.alpha, "updates": map[string]any{"members": out}}
	}
	e.wantErr(t, "bots.update", update(map[string]any{"id": "U1", "name": "Maya", "source": "slack"}), "invalid_argument")
	e.wantErr(t, "bots.update", update(map[string]any{"id": "not-a-snowflake", "name": "Dana", "source": "discord"}), "invalid_argument")
	e.mustCall(t, "bots.update", update(map[string]any{"id": discordTestPerson, "name": "Dana", "source": "discord"}))

	// A person already listed from a connector GOrca no longer has stays until removed.
	cur := botRecord{"members": []any{map[string]any{"id": "U1", "name": "Maya", "source": "slack"}}}
	if err := checkNewMemberSources(cur, []any{map[string]any{"id": "U1", "name": "Maya", "source": "slack"}}); err != nil {
		t.Fatalf("an existing member was refused: %v", err)
	}
	if err := checkNewMemberSources(cur, []any{map[string]any{"id": "U2", "name": "Lee", "source": "slack"}}); err == nil {
		t.Fatal("a new Slack member was accepted")
	}
}

func (e *mailEnv) discordRule(t *testing.T, name, on string) string {
	t.Helper()
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": name, "prompt": "Note it.", "on": []string{on},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"}, "callerToolToken": "tt_alpha",
	})
	return out["automation"].(map[string]any)["id"].(string)
}

func TestDiscordRulesStartRunsOnlyForPeopleOnTheList(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild, "guildName": "Team"}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{{"id": discordTestPerson, "name": "Dana", "source": "discord"}}}})
	mention := e.discordRule(t, "Deploy mentions", `discord.mentioned in=`+discordTestGuild+` contains="deploy"`)
	dm := e.discordRule(t, "Direct messages", `discord.dm`)

	say := func(author, guild, id, text string) {
		msg := discordMessage{ID: id, ChannelID: "700000000000000001", GuildID: guild, Content: text}
		msg.Author.ID, msg.Author.Username = author, "dana"
		if guild != "" {
			msg.Mentions = append(msg.Mentions, struct {
				ID string `json:"id"`
			}{discordTestSelf})
		}
		e.srv.handleDiscordMessage(context.Background(), e.alpha, discordTestToken, discordTestSelf, msg)
	}
	say("400000000000000009", discordTestGuild, "600000000000000001", "<@"+discordTestSelf+"> deploy now")
	say("400000000000000009", "", "600000000000000002", "hi")
	if n := len(runsOf(e, t, mention)) + len(runsOf(e, t, dm)); n != 0 {
		t.Fatalf("a person who is not on the list started %d runs", n)
	}
	say(discordTestPerson, discordTestGuild, "600000000000000003", "<@"+discordTestSelf+"> lunch?")
	if len(runsOf(e, t, mention)) != 0 {
		t.Fatal("a message without the rule's text started a run")
	}
	say(discordTestPerson, discordTestGuild, "600000000000000004", "<@"+discordTestSelf+"> please Deploy the api")
	say(discordTestPerson, discordTestGuild, "600000000000000004", "<@"+discordTestSelf+"> please Deploy the api") // the same message again
	waitFor(t, "the mention's run", func() bool { return len(runsOf(e, t, mention)) == 1 })
	if len(runsOf(e, t, dm)) != 0 {
		t.Fatal("a mention started the direct-message rule")
	}
	run := runsOf(e, t, mention)[0]
	text := botRunPrompt(*e.automation(t, mention), run, time.Now(), "")
	for _, want := range []string{"[Orca event: Discord · mentioned · ", "started by the event below", "please Deploy the api", "From: dana", "Team #700000000000000001"} {
		if !strings.Contains(text, want) {
			t.Errorf("the run lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "<@"+discordTestSelf+">") {
		t.Errorf("the bot's own mention is in the run's text:\n%s", text)
	}
	say(discordTestPerson, "", "600000000000000005", "got a minute?")
	waitFor(t, "the direct message's run", func() bool { return len(runsOf(e, t, dm)) == 1 })
	if len(runsOf(e, t, mention)) != 1 {
		t.Fatal("a direct message started the mention rule")
	}
}

func TestDiscordRulesAreCheckedWhenTheyAreSaved(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	create := func(on any) *orcarpc.RPCError {
		_, err := e.auto(t, "automation.create", map[string]any{
			"name": "x", "prompt": "x", "on": on,
			"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
		})
		return err
	}
	for _, bad := range []string{
		"discord.hello", "discord.dm in=" + discordTestGuild, "discord.mentioned in=not-a-server",
		"discord.mentioned from=me", "discord.mentioned contains=" + strings.Repeat("x", 201),
	} {
		if err := create([]string{bad}); err == nil || err.Code != "invalid_argument" {
			t.Errorf("%q was accepted: %v", bad, err)
		}
	}
	if err := create([]string{"discord.mentioned"}); err != nil {
		t.Fatalf("a plain mention rule: %v", err)
	}
	// Orca's own clients send trigger objects; they are checked the same way.
	if err := create([]map[string]any{{"source": "discord", "event": "dm"}}); err != nil {
		t.Fatalf("a trigger object: %v", err)
	}
	if err := create([]map[string]any{{"source": "discord", "event": "nope"}}); err == nil {
		t.Fatal("an unknown event as an object was accepted")
	}
	help := e.mustAuto(t, "automation.triggerOptions", map[string]any{"bot": "Alpha", "source": "discord"})["content"].(string)
	if !strings.Contains(help, "discord.mentioned") || !strings.Contains(help, "discord.dm") {
		t.Fatalf("trigger options: %s", help)
	}
}

func TestDiscordHasNoDefaultBotToChooseAndSaysWhy(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	_, err := e.call(t, "bots.discord.setDefaultBot", map[string]any{"botId": e.alpha, "guildId": discordTestGuild})
	if err == nil || err.Code != "not_supported_yet" || !strings.Contains(err.Message, "one GOrca bot") {
		t.Fatalf("setDefaultBot: %+v", err)
	}
}

// discordGoroutines counts the goroutines running the named function, to know when work that
// answers to nobody has ended (or arrived at a lock).
func discordGoroutines(marks ...string) int {
	buf := make([]byte, 4<<20)
	n := 0
next:
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		for _, mark := range marks {
			if !strings.Contains(g, mark) {
				continue next
			}
		}
		n++
	}
	return n
}

func (e *mailEnv) turnWith(t *testing.T, text string) string {
	t.Helper()
	sid := ""
	waitFor(t, "the turn with "+text, func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, s := range e.sends {
			if strings.Contains(s.text, text) {
				sid = s.sid
				return true
			}
		}
		return false
	})
	return sid
}

func TestDiscordPendingReplySurvivesAReconnectButNotADisconnect(t *testing.T) {
	const otherGuild = "200000000000000002"
	frames := make(chan string)
	connected := make(chan struct{}, 8)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
		if _, _, err := c.Read(r.Context()); err != nil {
			return
		}
		ctx := c.CloseRead(r.Context())
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"op":0,"t":"READY","d":{"user":{"id":"`+discordTestSelf+`"}}}`))
		connected <- struct{}{}
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-frames:
				if f == "" {
					return // drop the connection
				}
				_ = c.Write(ctx, websocket.MessageText, []byte(f))
			}
		}
	}))
	defer gw.Close()
	oldURL, oldPause := discordGatewayURL, discordReconnect
	discordGatewayURL, discordReconnect = "ws"+strings.TrimPrefix(gw.URL, "http"), time.Millisecond
	fake := newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	ctx, cancel := context.WithCancel(context.Background())
	loops := discordGoroutines("runDiscordLoop")
	t.Cleanup(func() {
		cancel()
		waitFor(t, "the connection to stop", func() bool { return discordGoroutines("runDiscordLoop") <= loops })
		discordGatewayURL, discordReconnect = oldURL, oldPause
	})
	e.srv.discord().root = ctx
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{{"id": discordTestPerson, "name": "Dana", "source": "discord"}}}})
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild}, {"guildId": otherGuild}}})
	<-connected

	waiting := discordGoroutines("deliverDiscordAsk.func")
	ask := func(guild, channel, text string) string {
		frames <- `{"op":0,"t":"MESSAGE_CREATE","d":{"id":"` + channel + `","channel_id":"` + channel + `","guild_id":"` + guild +
			`","content":"` + text + `","author":{"id":"` + discordTestPerson + `","username":"dana"},"mentions":[{"id":"` + discordTestSelf + `"}]}}`
		sid := e.turnWith(t, text)
		waitFor(t, "the reply to be awaited", func() bool { return discordGoroutines("deliverDiscordAsk.func") > waiting })
		return sid
	}
	answer := func(sid, text string) {
		e.claude(sid, claudeInit, claudeResult(text, "b1"))
		waitFor(t, "the wait to end", func() bool { return discordGoroutines("deliverDiscordAsk.func") <= waiting })
	}

	sid := ask(discordTestGuild, "700000000000000001", "over a reconnect")
	frames <- ""
	<-connected
	answer(sid, "still here\n**NO_REPLY**")
	if got := fake.texts(); len(got) != 1 || got[0] != "still here" {
		t.Fatalf("expected only the visible reply after reconnect: %q", got)
	}

	sid = ask(discordTestGuild, "700000000000000004", "quiet turn")
	answer(sid, "`NO_REPLY`")
	if got := fake.texts(); len(got) != 1 {
		t.Fatalf("posted a quiet reply: %q", got)
	}

	sid = ask(discordTestGuild, "700000000000000002", "then the server goes")
	e.mustCall(t, "bots.discord.disconnect", map[string]any{"botId": e.alpha, "guildId": discordTestGuild})
	answer(sid, "for a server left")
	if got := fake.texts(); len(got) != 1 {
		t.Fatalf("posted to a server the bot left: %q", got)
	}

	sid = ask(otherGuild, "700000000000000003", "then everything goes")
	e.mustCall(t, "bots.discord.unlink", map[string]any{"botId": e.alpha})
	waitFor(t, "unlinking to end the wait", func() bool { return discordGoroutines("deliverDiscordAsk.func") <= waiting })
	e.claude(sid, claudeInit, claudeResult("after unlink", "b1"))
	if got := fake.texts(); len(got) != 1 {
		t.Fatalf("posted after disconnecting: %q", got)
	}
}

func TestDiscordStoredSecretIsNeverChangedInPlace(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken})
	note := func() {
		e.srv.noteDiscordPerson(e.alpha, discordTestGuild, discordTestPerson, "Dana", "dana")
		_ = e.srv.editDiscordSecret(e.alpha, func(sec *discordBotSecret, _ bool) bool {
			if sec.Threads == nil {
				sec.Threads = map[string]string{}
			}
			sec.Threads["k"] += "x"
			return true
		})
	}
	note()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			note()
		}
	}()
	for range 200 {
		sec, _ := e.srv.discordSecretOf(e.alpha)
		for _, people := range sec.People {
			for _, p := range people {
				_ = p.LastSeenAt
			}
		}
		for range sec.Threads {
		}
	}
	wg.Wait()

	// A change that cannot be saved is not in memory either.
	before, _ := e.srv.discordSecretOf(e.alpha)
	path := e.srv.discordSecretsPath()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path+"/x", 0o700); err != nil {
		t.Fatal(err)
	}
	note()
	after, _ := e.srv.discordSecretOf(e.alpha)
	if after.Threads["k"] != before.Threads["k"] || after.People[discordTestGuild][0] != before.People[discordTestGuild][0] {
		t.Fatalf("an unsaved change went live: %+v", after)
	}
}

func TestDiscordFirstMessagesOfAConversationShareOneChat(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken})
	b := e.botRecord(t, e.alpha)
	open := e.srv.openBotChatCount(e.alpha)

	// Both arrive before either chat can be made.
	e.srv.botsMu.Lock()
	sids := make(chan string, 2)
	for range 2 {
		go func() {
			sid, err := e.srv.discordThreadChat(context.Background(), b, "discord:c:p", "#c")
			if err != nil {
				t.Error(err)
			}
			sids <- sid
		}()
	}
	waitFor(t, "both to wait", func() bool { return discordGoroutines("discordThreadChat(", "sync.(*Mutex).Lock") == 2 })
	e.srv.botsMu.Unlock()
	if first, second := <-sids, <-sids; first != second {
		t.Fatalf("two chats: %s, %s", first, second)
	}
	if n := e.srv.openBotChatCount(e.alpha) - open; n != 1 {
		t.Fatalf("%d chats made", n)
	}
	if n := len(e.srv.discord().threads); n != 0 {
		t.Fatalf("%d conversation locks left", n)
	}
}

func TestDiscordReplayStartsOneRunWhenTwoRulesFit(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	id := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Deploys", "prompt": "Note it.", "on": []string{"discord.mentioned", `discord.mentioned contains="deploy"`},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"}, "callerToolToken": "tt_alpha",
	})["automation"].(map[string]any)["id"].(string)
	ev := discordRunEvent{Source: connDiscord, Event: "mentioned", Key: "discord:600000000000000001", GuildID: discordTestGuild, Text: "deploy"}
	for range 3 {
		e.srv.fireDiscordEvent(context.Background(), e.alpha, ev)
	}
	if n := len(runsOf(e, t, id)); n != 1 {
		t.Fatalf("%d runs for one message", n)
	}
	if e.srv.claimDiscordEvent(context.Background(), id, "discord-editedrule", ev.Key, "") {
		t.Fatal("an edited rule took an old message again")
	}
}

func TestDiscordThreadOwnsTheReplyIncludingOnReplay(t *testing.T) {
	f := newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(e.settle)
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild, "guildName": "Team"}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{{"id": discordTestPerson, "name": "Dana", "source": "discord"}}}})
	ctx := withDesktopApp(context.Background())
	params, _ := json.Marshal(map[string]any{
		"name": "Answer status", "prompt": "Read the current status.", "on": []string{`discord.dm contains="status"`},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "new", "resultsTo": "thread"},
	})
	_, rpcErr, handled := e.srv.ensureAutomations().DispatchRPC(ctx, desktopPrincipal, localrpc.Request{ID: "1", Method: "automation.create", Params: params})
	if !handled || rpcErr != nil {
		t.Fatalf("create Discord thread rule: %v", rpcErr)
	}
	autos, _ := e.savedAutomations(t)
	if len(autos) != 1 {
		t.Fatalf("expected one rule, got %d", len(autos))
	}
	id := autos[0].ID
	msg := discordMessage{ID: "600000000000000001", ChannelID: "700000000000000001", Content: "status please"}
	msg.Author.ID, msg.Author.Username = discordTestPerson, "dana"
	say := func() {
		e.srv.handleDiscordMessage(context.Background(), e.alpha, discordTestToken, discordTestSelf, msg)
	}
	say()
	say()
	sid := e.turnWith(t, "Read the current status.")
	run := e.waitRunStatus(t, id, "dispatched")
	if ev := run.discordEvent(); ev == nil || ev.ChannelID != msg.ChannelID || ev.MessageID != msg.ID || ev.AccountID != discordTestSelf {
		t.Fatalf("missing original Discord reference: %+v", ev)
	}
	const reply = "@everyone ready <@400000000000000001>"
	e.claude(sid, claudeInit, claudeResult(reply, "discord-result"))
	e.waitRunStatus(t, id, "completed")
	waitFor(t, "one Discord reply", func() bool { return len(f.texts()) == 1 })
	say()
	if len(runsOf(e, t, id)) != 1 {
		t.Fatal("replay dispatched another run")
	}
	if sec, _ := e.srv.discordSecretOf(e.alpha); len(sec.Threads) != 0 {
		t.Fatal("thread rule also opened a conversation")
	}
	f.mu.Lock()
	body, path := f.posts[0], f.paths[0]
	f.mu.Unlock()
	ref, _ := body["message_reference"].(map[string]any)
	mentions, _ := body["allowed_mentions"].(map[string]any)
	parse, ok := mentions["parse"].([]any)
	nonce, _ := body["nonce"].(string)
	if path != "/channels/"+msg.ChannelID+"/messages" || body["content"] != reply ||
		ref["message_id"] != msg.ID || ref["channel_id"] != msg.ChannelID || ref["fail_if_not_exists"] != true ||
		!ok || len(parse) != 0 || mentions["replied_user"] != false || nonce == "" || len(nonce) > 25 || body["enforce_nonce"] != true {
		t.Fatalf("unsafe Discord reply to %s: %#v", path, body)
	}
	params, _ = json.Marshal(map[string]any{"id": id})
	_, rpcErr, handled = e.srv.ensureAutomations().DispatchRPC(ctx, desktopPrincipal, localrpc.Request{ID: "2", Method: "automation.delete", Params: params})
	if !handled || rpcErr != nil {
		t.Fatalf("delete Discord thread rule: %v", rpcErr)
	}
	say()
	if sec, _ := e.srv.discordSecretOf(e.alpha); len(sec.Threads) != 0 {
		t.Fatal("replay after rule deletion started a second answer")
	}
	msg.ID, msg.Content = "600000000000000002", "lunch?"
	say()
	e.turnWith(t, "lunch?")
	if sec, _ := e.srv.discordSecretOf(e.alpha); len(sec.Threads) != 1 {
		t.Fatal("an unmatched message lost its conversation")
	}
}

func TestDiscordAutomationRechecksAccessAndNeverFallsBack(t *testing.T) {
	f := newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(e.settle)
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild, "guildName": "Team"}}})
	const role = "500000000000000001"
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{{"id": "&" + role, "name": "Maintainers", "source": "discord"}}}})
	b := e.botRecord(t, e.alpha)
	raw, _ := json.Marshal(map[string]any{"botId": e.alpha, "runsIn": "new", "resultsTo": "thread"})
	auto := Automation{Bot: raw}
	ev := discordRunEvent{
		Source: connDiscord, Event: "mentioned", GuildID: discordTestGuild, ActorID: discordTestPerson,
		AccountID: discordTestSelf, ChannelID: "700000000000000001", MessageID: "600000000000000001", Key: "discord:600000000000000001",
	}
	post := func(event discordRunEvent, run, text string) error {
		dest, err := e.srv.postDiscordAutomationResult(context.Background(), b, auto, event, run, text)
		if dest == "" || err != nil && strings.Contains(err.Error(), discordTestToken) {
			t.Fatalf("unsafe delivery result: %q %v", dest, err)
		}
		return err
	}
	if post(ev, "revoked", "private") == nil {
		t.Fatal("sent after sender lost their Discord role")
	}
	f.mu.Lock()
	f.roles = []string{role}
	f.mu.Unlock()
	other := ev
	other.AccountID = "300000000000000002"
	if post(other, "wrong-account", "private") == nil {
		t.Fatal("replied from a different Discord account")
	}
	other = ev
	other.MessageID = ""
	if post(other, "missing", "private") == nil || len(f.texts()) != 0 {
		t.Fatal("sent despite missing source or authorization")
	}
	if err := post(ev, "allowed", strings.Repeat("x", 2100)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.rejectPost = true
	chunks := f.posts
	f.mu.Unlock()
	if len(chunks) != 2 || chunks[0]["nonce"] == chunks[1]["nonce"] {
		t.Fatalf("multipart reply lacks distinct nonces: %#v", chunks)
	}
	if post(ev, "deleted", "private") == nil || len(f.texts()) != 3 {
		t.Fatal("deleted message was silently accepted or retried")
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []map[string]any{}}})
	if post(ev, "removed", "private") == nil || len(f.texts()) != 3 {
		t.Fatal("posted with a stale Who can ask list")
	}
}

func TestDiscordConnectionsStayWhenTheBotsCannotBeRead(t *testing.T) {
	newFakeDiscord(t)
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken, "guilds": []map[string]any{{"guildId": discordTestGuild}}})
	d := e.srv.discord()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d.root = context.Background()
	d.loops[e.alpha] = &discordLoop{cancel: stop, token: discordTestToken}

	unreadable, cancel := context.WithCancel(context.Background())
	cancel()
	e.srv.discordReconcile(unreadable)
	if ctx.Err() != nil || d.loops[e.alpha] == nil {
		t.Fatal("a failed read stopped the connection")
	}
	if _, err := e.srv.catalog.currentStore().MutateDomains(context.Background(), []string{"settings"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"settings": json.RawMessage(`{"` + botsEnabledSettingKey + `":false}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	e.srv.discordReconcile(context.Background())
	if ctx.Err() == nil || d.loops[e.alpha] != nil {
		t.Fatal("turning bots off kept the connection")
	}
}
