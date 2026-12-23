package shell

import (
	"context"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// The group's list never writes a message the daemon would refuse, and says why a row is off.
func TestRoomMentionsOfferOnlyWhatTheRoomCanAsk(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Bots = []bots.Bot{{ID: "a", Name: "Ada"}, {ID: "a2", Name: "ada"}, {ID: "p", Name: "Pam", Paused: true}, {ID: "e", Name: "Everyone"}}
	rows := func(ids ...string) (out []string) {
		var members []bots.GroupMember
		for _, id := range ids {
			members = append(members, bots.GroupMember{BotID: id})
		}
		for _, c := range app.roomMentions(members, theme.Dark) {
			off := ""
			if c.Disabled {
				off = " (off)"
			}
			out = append(out, c.Name+": "+c.Detail+off)
		}
		return out
	}
	want := "Ada: Same name: @Ada asks each of them|ada: Same name: @ada asks each of them|Pam: Paused (off)|everyone: Every member"
	if got := strings.Join(rows("a", "a2", "p"), "|"); got != want {
		t.Errorf("rows %q", got)
	}
	if got := strings.Join(rows("a", "e"), "|"); got != "Ada: |Everyone: Rename this bot: @everyone means the room (off)" {
		t.Errorf("with a member named everyone: %q", got)
	}
	app.botsMeta.enabled.Store(false)
	if got := app.roomMentions([]bots.GroupMember{{BotID: "a"}}, theme.Dark); got != nil {
		t.Errorf("bots off: %v", got)
	}
}

// In the pane, the open thread's members are offered and the post carries the plain name.
func TestGroupComposerMentionsTheThreadsMembers(t *testing.T) {
	app := sampleBotsApp(t)
	g := bots.Group{ID: "g1", Name: "Platform", Members: []bots.GroupMember{{BotID: "b2"}}}
	g.Threads = append(g.Threads, struct {
		ID, Title string
		Members   []bots.GroupMember
	}{ID: "t1", Members: []bots.GroupMember{{BotID: "b1"}}})
	app.Bots.Groups = []bots.Group{g}
	app.Bots.EnterRoom("g1", "t1")
	app.Bots.Room = bots.Room{Group: g}
	app.client = newTestLocalClient(t, func(context.Context, localrpc.Request) (any, *orcarpc.RPCError) { return nil, nil })
	app.PostUI = func(func()) {}
	tt := newAppTester(app, app.View, 1500, 900)
	tt.changed()
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("@")
	tt.changed()
	alpha := app.botByID("b1").Name
	if _, ok := tt.Find(app.botByID("b2").Name + ", Paused"); ok {
		t.Fatalf("offered a member of the other room: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.changed()
	if _, ok := tt.Find("Mention suggestions"); ok {
		t.Fatalf("list still open: %q", tt.Texts())
	}
	if draft := app.botsMeta.rooms["group:g1/t1"].Draft(); draft != "@"+alpha+" " {
		t.Fatalf("draft %q", draft)
	}
}

// A chat offers every bot but its own folder's; bots sharing a name say which is which.
func TestChatMentionsLeaveOutTheChatsOwnBot(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Bots = []bots.Bot{
		{ID: "bot-111111", Name: "Ada", Specialty: "Reviews", WorkspaceID: "folder:a"},
		{ID: "bot-222222", Name: "ada", Agent: "codex", Paused: true, WorkspaceID: "folder:b"},
		{ID: "o", Name: "Own", WorkspaceID: "folder:own"},
	}
	var got []string
	for _, c := range app.chatMentions("folder:own", theme.Dark) {
		got = append(got, c.ID+": "+c.Detail)
	}
	if want := "bot-111111: Reviews · 111111|bot-222222: Paused · codex · 222222"; strings.Join(got, "|") != want {
		t.Errorf("rows %q", got)
	}
	app.botsMeta.enabled.Store(false)
	if got := app.chatMentions("folder:own", theme.Dark); got != nil {
		t.Errorf("bots off: %v", got)
	}
}

// An item's comment box offers every bot but the item's own.
func TestItemMentionsLeaveOutTheItemsBot(t *testing.T) {
	app := sampleBotsApp(t)
	got := app.itemMentions(theme.Dark)("b1")
	if len(got) != 1 || got[0].ID != "b2" {
		t.Fatalf("rows %+v", got)
	}
}
