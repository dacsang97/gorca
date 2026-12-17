package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotsGroupRemoteCallbacksSendRemoteRoster(t *testing.T) {
	local := startBotsFixture(t, func(method string, params map[string]any) string {
		switch method {
		case "bots.groups.create", "bots.groups.update":
			return `{"group":{"id":"g1","name":"Ops","hostId":"local","revision":2,"members":[],"remoteMembers":[{"environmentId":"studio","botId":"rb1","name":"Remote","computer":"Studio Mac"}],"replyMode":{"kind":"mentions"}}}`
		case "bots.groups.send":
			return `{"message":{"id":"m1","groupId":"g1","sequence":1,"author":{"kind":"owner"},"text":"hi","turns":[]}}`
		}
		return `{}`
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = local.client()
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "rb1", Name: "Remote", Agent: "codex", HostID: "studio", ChatSessionID: "remote-home"},
	})
	cb := app.botsCallbacks(theme.Dark, false)

	cb.OnCreateGroup(bots.GroupDraft{
		Name: "Ops", BotIDs: []string{"b1"},
		RemoteBots: []bots.BotGroupRemoteMember{{EnvironmentID: "studio", BotID: "rb1", ChatSessionID: "remote-home", Name: "Remote", Computer: "Studio Mac", Agent: "codex"}},
	})
	deadline := time.Now().Add(3 * time.Second)
	for local.count("bots.groups.create") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	params := local.lastParams("bots.groups.create")
	if params == nil {
		t.Fatalf("create not sent: %v", local.methods())
	}
	remote, _ := params["remoteBots"].([]any)
	if len(remote) != 1 {
		t.Fatalf("create remoteBots = %v", params)
	}
	rm := remote[0].(map[string]any)
	if rm["environmentId"] != "studio" || rm["botId"] != "rb1" || rm["chatSessionId"] != "remote-home" {
		t.Fatalf("create remote member = %v", rm)
	}

	// Saving members can also clear the remote roster (empty remoteBots always sent).
	cb.OnSaveGroupMembersRemote(bots.BotGroup{ID: "g1", Name: "Ops", Revision: 2}, "Ops", []string{"b1"}, nil)
	deadline = time.Now().Add(3 * time.Second)
	for local.count("bots.groups.update") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	up := local.lastParams("bots.groups.update")
	if up == nil {
		t.Fatalf("update not sent: %v", local.methods())
	}
	cleared, ok := up["remoteBots"].([]any)
	if !ok || len(cleared) != 0 {
		t.Fatalf("update remoteBots = %#v", up["remoteBots"])
	}
}

func TestBotsGroupRemoteRoomRendersAndPostsLocally(t *testing.T) {
	local := startBotsFixture(t, func(method string, _ map[string]any) string {
		switch method {
		case "bots.groups.send":
			return `{"message":{"id":"m1","groupId":"g1","sequence":2,"author":{"kind":"owner"},"text":"hi","turns":[]}}`
		case "bots.groups.list":
			return `{"groups":[{"id":"g1","name":"Ops room","hostId":"local","revision":1,"members":[{"botId":"b1","sessionId":"s1"},{"botId":"b2","sessionId":"s2"}],"remoteMembers":[{"environmentId":"studio","botId":"rb1","name":"Remote","computer":"Studio Mac"}],"replyMode":{"kind":"mentions"}}]}`
		case "bots.groups.read":
			return `{"group":{"id":"g1","name":"Ops room","hostId":"local","revision":1,"members":[{"botId":"b1","sessionId":"s1"},{"botId":"b2","sessionId":"s2"}],"remoteMembers":[{"environmentId":"studio","botId":"rb1","name":"Remote","computer":"Studio Mac"}],"replyMode":{"kind":"mentions"}},"messages":[],"hasOlder":false}`
		}
		return `{}`
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = local.client()
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "b2", Name: "Beta", Agent: "codex", HostID: "local"},
	})
	s := app.Bots
	p := s.Phase6()
	g := bots.BotGroup{
		ID: "g1", Name: "Ops room", HostID: "local", Revision: 1,
		Members:       []bots.BotGroupMember{{BotID: "b1", SessionID: "s1"}, {BotID: "b2", SessionID: "s2"}},
		RemoteMembers: []bots.BotGroupRemoteMember{{EnvironmentID: "studio", BotID: "rb1", Name: "Remote", Computer: "Studio Mac"}},
		ReplyMode:     bots.BotGroupReplyMode{Kind: "mentions"},
	}
	p.Groups = []bots.BotGroup{g}
	p.GroupsLoaded = true
	p.GroupSelectedID, p.GroupOpen, p.GroupThreadID = "g1", true, ""
	room := p.Room("g1", "")
	room.Loaded = true
	room.Group = g
	room.Messages = []bots.BotGroupMessage{{
		ID: "m1", GroupID: "g1", Sequence: 1, Author: bots.BotGroupAuthor{Kind: "owner"}, Text: "@Remote status?",
		RemoteAsks: []bots.BotGroupRemoteAsk{{
			EnvironmentID: "studio", BotID: "rb1", Name: "Remote", Computer: "Studio Mac",
			RequestID: "ask_1", State: "sent", Reply: &bots.BotGroupRemoteAnswer{Kind: "answer", Text: "All green."},
		}},
	}}
	cb := app.botsCallbacks(theme.Dark, false)
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1600, 1200)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"remote · Studio Mac", "Remote (Studio Mac)", "All green."} {
		if !strings.Contains(all, want) {
			t.Fatalf("remote group room missing %q:\n%s", want, all)
		}
	}
	room.Composer = "@Remote ping"
	tester.Frame()
	if err := tester.Click("Post"); err != nil {
		t.Fatalf("Click(Post): %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for local.count("bots.groups.send") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	params := local.lastParams("bots.groups.send")
	if params == nil || params["text"] != "@Remote ping" {
		t.Fatalf("group post params = %v", params)
	}

	// Read-only group room (paired window/phone) disables posting in the UI.
	p.GroupReadOnly = true
	room.Composer = "@Remote again"
	tester.Frame()
	all = strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "cannot post to it while it includes bots on other computers") {
		t.Fatalf("read-only notice missing:\n%s", all)
	}
	_ = tester.Click("Post")
	tester.Frame()
	if local.count("bots.groups.send") != 1 {
		t.Fatalf("read-only post reached the server: %v", local.methods())
	}
}
