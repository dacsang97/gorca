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

	"github.com/coder/websocket"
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
	mu    sync.Mutex
	posts []map[string]any
	srv   *httptest.Server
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
		case strings.HasPrefix(r.URL.Path, "/channels/") && strings.HasSuffix(r.URL.Path, "/messages") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.posts = append(f.posts, body)
			f.mu.Unlock()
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
	var identify map[string]any
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
		_, data, err := c.Read(ctx)
		if err == nil {
			_ = json.Unmarshal(data, &identify)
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
	d, _ := identify["d"].(map[string]any)
	if identify["op"] != float64(2) || d["token"] != discordTestToken || d["intents"] != float64(discordIntents) {
		t.Fatalf("identify: %v", identify)
	}
	if st := e.srv.discord().status[e.alpha]; !strings.Contains(st.Error, "Message Content Intent") {
		t.Fatalf("status: %+v", st)
	}
	// Connecting the token again, once the intent is on, tries again.
	identify = nil
	e.mustCall(t, "bots.discord.connectToken", map[string]any{"botId": e.alpha, "token": discordTestToken})
	waitFor(t, "a second try", func() bool { return identify != nil })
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
