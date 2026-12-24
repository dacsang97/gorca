package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func groupState() *State {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Ada", Agent: "claude"}, {ID: "z", Name: "Zed", Agent: "claude"}})
	g := Group{ID: "g", Name: "Platform"}
	g.Members = []GroupMember{{BotID: "a", SessionID: "sa"}, {BotID: "z", SessionID: "sz"}}
	g.ReplyMode.Kind = "mentions"
	author := "Ada"
	g.Latest = &struct {
		AuthorName *string
		Text       string
		At         int64
	}{&author, "shipped\nit", 1}
	s.Groups = []Group{g}
	return s
}

// A group opens in the chat's place with its own panel, not on the Bots page with its top bar.
func TestAGroupOpensAsATabBesideItsPanel(t *testing.T) {
	s := groupState()
	s.EnterRoom("g", "")
	s.Room.Group = s.Groups[0]
	if !s.HasDetail() {
		t.Fatal("a group has no detail pane")
	}
	drawn := ""
	cb := Callbacks{Palette: theme.Dark, Embedded: uikit.Yes, RenderRoom: func(g Group) { drawn = g.ID }}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 700)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	tt.Frame()
	if drawn != "g" {
		t.Fatalf("the room was not drawn: %q", tt.Texts())
	}
	for _, want := range []string{"Platform", "Main chat", "Members", "Ada"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Import") || tt.HasText("New group") {
		t.Errorf("the Bots page's top bar shows: %q", tt.Texts())
	}
}

func TestSidebarShowsAGroupsNewestPostAmongTheBots(t *testing.T) {
	s := groupState()
	cb := Callbacks{Palette: theme.Dark}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 320, 600)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	tt.Frame()
	preview, ok := tt.Find("Ada: shipped it")
	name, _ := tt.Find("Platform")
	zed, ok2 := tt.Find("Zed")
	if !ok || !ok2 {
		t.Fatalf("rows missing: %q", tt.Texts())
	}
	// Sorted by name with the bots: Ada, Platform, Zed.
	if !(name.Y < preview.Y && preview.Y < zed.Y) {
		t.Errorf("group at %v (preview %v) is not before Zed at %v", name.Y, preview.Y, zed.Y)
	}
}

// A group's members work in their own chats, so the group's panel and the sidebar tell what each
// is at, and follow it.
func TestAGroupShowsWhatItsMembersAreAt(t *testing.T) {
	s := groupState()
	s.EnterRoom("g", "")
	s.Room.Group = s.Groups[0]
	cb := Callbacks{Palette: theme.Dark, Embedded: uikit.Yes}
	panel := ui.NewTester(func() { Render(s, cb) }, 1200, 700)
	side := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 320, 600)
	t.Cleanup(func() { checkReactive(t, panel); checkReactive(t, side) })
	for _, tc := range []struct {
		name        string
		ada, zed    Chat
		header      string
		rows, never []string
	}{
		{"idle", Chat{ID: "1"}, Chat{ID: "2"}, "Idle · 2 bots", nil, []string{"Needs you", "Working…"}},
		{"both", Chat{ID: "1", Status: "running", NeedsReply: true}, Chat{ID: "2", Status: "running"}, "1 needs you · 1 working · 2 bots", []string{"Needs you", "Working…"}, nil},
		{"working", Chat{ID: "1", Status: "running"}, Chat{ID: "2", Status: "running"}, "2 working · 2 bots", []string{"Working…"}, []string{"Needs you"}},
		{"closed chats do not count", Chat{ID: "1", Status: "running", Closed: true}, Chat{ID: "2", NeedsReply: true, Closed: true}, "Idle · 2 bots", nil, []string{"Needs you", "Working…"}},
	} {
		s.Details = map[string]*Detail{"a": {Chats: []Chat{tc.ada}}, "z": {Chats: []Chat{tc.zed}}}
		s.Rev.Touch()
		for _, tt := range []*ui.Tester{panel, side} {
			tt.Frame()
			tt.Frame()
			for _, want := range tc.rows {
				if !tt.HasText(want) {
					t.Errorf("%s: %q missing: %q", tc.name, want, tt.Texts())
				}
			}
			for _, no := range tc.never {
				if tt.HasText(no) {
					t.Errorf("%s: %q shows: %q", tc.name, no, tt.Texts())
				}
			}
		}
		if !panel.HasText(tc.header) {
			t.Errorf("%s: header is not %q: %q", tc.name, tc.header, panel.Texts())
		}
	}
}

func TestReplyPickerSetsWhoAnswers(t *testing.T) {
	s := groupState()
	g := s.Groups[0]
	g.ReplyMode.Kind, g.ReplyMode.BotID = "bot", "a"
	var kind, bot string
	tt := ui.NewTester(func() {
		s.RenderReplyPicker(func() Group { s.Rev.Track(); return g }, theme.Dark, rx.Const(false), func(k, b string) { kind, bot = k, b })
	}, 500, 500)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	if err := tt.Click("Replies: Ada"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Zed"); err != nil {
		if err := tt.Click("Zed"); err != nil {
			t.Fatal(err, tt.Texts(), tt.Menu())
		}
	}
	tt.Frame()
	if kind != "bot" || bot != "z" {
		t.Fatalf("picked %q %q", kind, bot)
	}
	for row, want := range map[string]string{"All bots": "all", "Mentions, else first bot": "mentions"} {
		if err := tt.Click("Replies: Ada"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(row); err != nil {
			if err := tt.Click(row); err != nil {
				t.Fatal(err, tt.Texts())
			}
		}
		tt.Frame()
		if kind != want || bot != "" {
			t.Errorf("%s picked %q %q", row, kind, bot)
		}
	}
}

// The mentions mode still asks the first member when a post names no one, and says so both in the
// menu and on the trigger, whole.
func TestReplyMentionsModeNamesItsFallback(t *testing.T) {
	const label = "Mentions, else first bot"
	s := groupState()
	g := s.Groups[0]
	tt := ui.NewTester(func() {
		s.RenderReplyPicker(func() Group { s.Rev.Track(); return g }, theme.Dark, rx.Const(false), func(string, string) {})
	}, 500, 500)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	if err := tt.Click("Replies: " + label); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	n := 0
	for _, text := range tt.Texts() {
		if text == label {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("want the trigger and the menu row to read %q: %q", label, tt.Texts())
	}
}

// A member's details open in the group's own panel, follow another member, and give way to the
// group again; a bot that is gone opens nothing.
func TestAGroupPanelShowsAMembersDetails(t *testing.T) {
	s := groupState()
	s.EnterRoom("g", "")
	s.Room.Group = s.Groups[0]
	cb := Callbacks{Palette: theme.Dark, Embedded: uikit.Yes}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 700)
	t.Cleanup(func() { checkReactive(t, tt) })
	frames := func() { tt.Frame(); tt.Frame() }
	frames()
	s.Panel.Hidden = true
	s.ShowMember("a")
	frames()
	if s.Panel.Hidden || !tt.HasText("Platform / Ada") || tt.HasText("Members") {
		t.Fatalf("Ada's details are not shown: %q", tt.Texts())
	}
	if s.GroupID != "g" || s.PanelBotID() != "a" {
		t.Fatalf("group %q, panel %q", s.GroupID, s.PanelBotID())
	}
	s.ShowMember("z")
	frames()
	if !tt.HasText("Platform / Zed") || tt.HasText("Platform / Ada") {
		t.Fatalf("did not switch bots: %q", tt.Texts())
	}
	s.ShowMember("gone")
	if s.PanelBotID() != "z" {
		t.Fatalf("a missing bot changed the panel to %q", s.PanelBotID())
	}
	if err := tt.Click("Back to group"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	frames()
	if !tt.HasText("Members") || tt.HasText("Platform / Zed") {
		t.Fatalf("not back at the group: %q", tt.Texts())
	}
	if err := tt.Click("Details of Zed"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	s.Bots = s.Bots[:1] // Zed is deleted while shown.
	s.Rev.Touch()
	frames()
	if !tt.HasText("This bot is no longer here.") {
		t.Fatalf("a deleted bot: %q", tt.Texts())
	}
	s.EnterRoom("g", "other")
	s.Rev.Touch()
	if s.PanelBotID() != "" {
		t.Fatalf("another chat still shows %q", s.PanelBotID())
	}
}

// The composer's model belongs to the one member a post would ask; several members have none.
func TestGroupResponderFollowsMentionsAndReplyMode(t *testing.T) {
	s := groupState()
	g := s.Groups[0]
	for _, tc := range []struct{ mode, bot, draft, want string }{
		{"bot", "z", "hi", "sz"},
		{"bot", "z", "@Ada look", "sa"},
		{"bot", "z", "@Ada @Zed look", ""},
		{"all", "", "hi", ""},
		{"all", "", "@Zed hi", "sz"},
		{"mentions", "", "hi", "sa"},
	} {
		g.ReplyMode.Kind, g.ReplyMode.BotID = tc.mode, tc.bot
		m, _, ok := s.Responder(g, "", tc.draft)
		if m.SessionID != tc.want || ok != (tc.want != "") {
			t.Errorf("%s/%s %q: %q %v, want %q", tc.mode, tc.bot, tc.draft, m.SessionID, ok, tc.want)
		}
	}
}
