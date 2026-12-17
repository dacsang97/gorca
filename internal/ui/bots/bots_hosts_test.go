package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestNewBotComputerPickerSelectsRemoteHost(t *testing.T) {
	s := phase2State()
	s.Hosts = []HostOption{{ID: "studio", Label: "Studio Mac"}}
	s.HostStatus = map[string]HostStatus{"studio": {State: "ready"}}
	s.OpenNewBot()
	var created []NewBotDraft
	cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}, OnCreateBot: func(d NewBotDraft) { created = append(created, d) }}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Computer", "This computer", "Studio Mac", "Runs on this computer · claude · Ask for approval"} {
		if !strings.Contains(all, want) {
			t.Fatalf("new bot dialog missing %q:\n%s", want, all)
		}
	}
	if err := tester.Click("Studio Mac"); err != nil {
		t.Fatalf("Click(Studio Mac): %v", err)
	}
	tester.Frame()
	if s.NewBot.HostID != "studio" {
		t.Fatalf("draft host = %q", s.NewBot.HostID)
	}
	all = strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "Runs on Studio Mac · claude · Ask for approval") {
		t.Fatalf("runs-on line did not show the host:\n%s", all)
	}
	s.NewBot.Name = "Scout"
	tester.Frame()
	if err := tester.Click("Create"); err != nil {
		t.Fatalf("Click(Create): %v", err)
	}
	tester.Frame()
	if len(created) != 1 || created[0].HostID != "studio" {
		t.Fatalf("created = %+v", created)
	}
}

func TestHostLineOutageHeldAsksAndComputersSection(t *testing.T) {
	s := NewState()
	s.Hosts = []HostOption{{ID: "studio", Label: "Studio Mac"}}
	s.HostStatus = map[string]HostStatus{
		"studio": {State: "offline", Message: "Couldn't reach Studio Mac.", Held: []HeldAsk{
			{RequestID: "ask_1", HostID: "studio", BotID: "rb1", Kind: "group_ask", State: "held"},
		}},
	}
	s.SetBots([]Bot{{ID: "b1", Name: "Remote", Agent: "claude", HostID: "studio"}})
	s.SelectedID = "b1"
	var reconnected []string
	cb := Callbacks{Palette: theme.Dark, OnReconnectHost: func(id string) { reconnected = append(reconnected, id) }}
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, cb)
	}, 1100, 900)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"Runs on Studio Mac · Offline", "Can't reach Studio Mac", "1 request(s) held for Studio Mac",
		"· rb1 · held", "Reconnect",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("host outage view missing %q:\n%s", want, all)
		}
	}
	if err := tester.Click("Reconnect"); err != nil {
		t.Fatalf("Click(Reconnect): %v", err)
	}
	tester.Frame()
	if len(reconnected) != 1 || reconnected[0] != "studio" {
		t.Fatalf("reconnected = %v", reconnected)
	}

	// Settings Computers section lists hosts and their status.
	tester2 := ui.NewTester(func(c *ui.Context) { RenderComputersSection(c, s, theme.Dark, cb) }, 900, 700)
	tester2.Frame()
	all = strings.Join(tester2.Texts(), "\n")
	for _, want := range []string{"Computers", "This computer", "Studio Mac", "Studio Mac" /* label */, "Offline", "Ready"} {
		if !strings.Contains(all, want) {
			t.Fatalf("Computers section missing %q:\n%s", want, all)
		}
	}
	if err := tester2.Click("Reconnect"); err != nil {
		t.Fatalf("Click(Computers Reconnect): %v", err)
	}
	tester2.Frame()
	if len(reconnected) != 2 {
		t.Fatalf("computers reconnect calls = %v", reconnected)
	}
}

func remoteGroupFixture() *State {
	s := NewState()
	s.Hosts = []HostOption{{ID: "studio", Label: "Studio Mac"}}
	s.SetBots([]Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "b2", Name: "Beta", Agent: "codex", HostID: "local"},
	})
	s.SelectedID = "b1"
	p := s.Phase6()
	g := BotGroup{
		ID: "g1", Name: "Ops room", HostID: "local", Revision: 2,
		Members:       []BotGroupMember{{BotID: "b1", SessionID: "s1"}, {BotID: "b2", SessionID: "s2"}},
		RemoteMembers: []BotGroupRemoteMember{{EnvironmentID: "studio", BotID: "rb1", Name: "Remote", Computer: "Studio Mac", Agent: "claude"}},
		ReplyMode:     BotGroupReplyMode{Kind: "mentions"},
	}
	p.Groups = []BotGroup{g}
	p.GroupsLoaded = true
	p.GroupSelectedID, p.GroupThreadID, p.GroupOpen = "g1", "", true
	room := p.Room("g1", "")
	room.Loaded = true
	room.Group = g
	room.Messages = []BotGroupMessage{
		{ID: "m1", GroupID: "g1", Sequence: 1, Author: BotGroupAuthor{Kind: "owner"}, Text: "@Remote status?",
			Turns: []BotGroupTurn{},
			RemoteAsks: []BotGroupRemoteAsk{{
				EnvironmentID: "studio", BotID: "rb1", Name: "Remote", Computer: "Studio Mac",
				RequestID: "ask_1", State: "sent", Reply: &BotGroupRemoteAnswer{Kind: "answer", Text: "All green."},
			}},
		},
		{ID: "m2", GroupID: "g1", Sequence: 2, Author: BotGroupAuthor{Kind: "owner"}, Text: "@Remote slow",
			Turns: []BotGroupTurn{},
			RemoteAsks: []BotGroupRemoteAsk{{
				EnvironmentID: "studio", BotID: "rb1", Name: "Remote", Computer: "Studio Mac",
				RequestID: "ask_2", State: "sending", Held: true,
			}},
		},
	}
	return s
}

func TestGroupRemoteRowsAsksAndReadOnlyPosting(t *testing.T) {
	s := remoteGroupFixture()
	var sent []string
	cb := Callbacks{Palette: theme.Dark, OnSendGroupPost: func(gid, thread, text string) { sent = append(sent, gid+"|"+text) }}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1600, 1200)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"remote · Studio Mac", "Remote (Studio Mac)", "All green.", "Waiting for Studio Mac",
		"Members: Alpha, Beta, Remote (Studio Mac)",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("remote group view missing %q:\n%s", want, all)
		}
	}
	// Hosting window posts.
	s.Phase6().Room("g1", "").Composer = "@Remote ping"
	tester.Frame()
	if err := tester.Click("Post"); err != nil {
		t.Fatalf("Click(Post): %v", err)
	}
	tester.Frame()
	if len(sent) != 1 || sent[0] != "g1|@Remote ping" {
		t.Fatalf("sent = %v", sent)
	}

	// A phone/paired window reading the group cannot post.
	s.Phase6().GroupReadOnly = true
	s.Phase6().Room("g1", "").Composer = "@Remote again"
	tester.Frame()
	all = strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "cannot post to it while it includes bots on other computers") {
		t.Fatalf("read-only note missing:\n%s", all)
	}
	if !s.GroupPostingDisabled(*s.GroupByID("g1")) {
		t.Fatal("GroupPostingDisabled = false")
	}
	_ = tester.Click("Post") // disabled button never fires
	tester.Frame()
	if len(sent) != 1 {
		t.Fatalf("read-only post fired callback: %v", sent)
	}
}

func TestGroupCreateDialogSelectsRemoteMembers(t *testing.T) {
	s := NewState()
	s.Hosts = []HostOption{{ID: "studio", Label: "Studio Mac"}}
	s.SetBots([]Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "rb1", Name: "Remote", Agent: "codex", HostID: "studio", ChatSessionID: "remote-home"},
	})
	var created []GroupDraft
	cb := Callbacks{Palette: theme.Dark, OnCreateGroup: func(d GroupDraft) { created = append(created, d) }}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 1100)
	tester.Frame()
	if err := tester.Click("New group"); err != nil {
		t.Fatalf("Click(New group): %v", err)
	}
	tester.Frame()
	if err := tester.Click("Select Alpha"); err != nil {
		t.Fatalf("Click(Select Alpha): %v", err)
	}
	tester.Frame()
	if err := tester.Click("Select Remote"); err != nil {
		t.Fatalf("Click(Select Remote): %v", err)
	}
	tester.Frame()
	d := s.Phase6().GroupCreate
	if len(d.BotIDs) != 1 || len(d.RemoteBots) != 1 || d.RemoteBots[0].EnvironmentID != "studio" || d.RemoteBots[0].ChatSessionID != "remote-home" {
		t.Fatalf("draft = %+v", d)
	}
	d.Name = "Remote room"
	if err := s.GroupCreateError(d); err != "" {
		t.Fatalf("valid remote draft rejected: %q", err)
	}
	// Remote-only is refused: at least one bot must live on this computer.
	if err := s.GroupCreateError(GroupDraft{Name: "Room", RemoteBots: d.RemoteBots}); !strings.Contains(err, "at least one bot on this computer") {
		t.Fatalf("remote-only error: %q", err)
	}
	s.Phase6().GroupCreate = d
	tester.Frame()
	if err := tester.Click("Create"); err != nil {
		t.Fatalf("Click(Create): %v", err)
	}
	tester.Frame()
	if len(created) != 1 || len(created[0].RemoteBots) != 1 || created[0].RemoteBots[0].Name != "Remote" {
		t.Fatalf("created = %+v", created)
	}
}
