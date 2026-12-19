package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestRightTabsRenderRealBotData(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude", WorkspaceID: "folder:fw1"}})
	d := &Detail{Loaded: map[string]bool{}}
	d.Items = []Item{{Status: "needs_you"}, {Status: "needs_you"}}
	d.Tools = []Tool{{Name: "fetch", Pending: true}}
	d.UpNext = &UpNext{Items: []Suggestion{{ID: "s1", Title: "Review PR #12", Why: "waits on you"}}}
	d.Automations = []Automation{{ID: "a1", Name: "Morning digest", Enabled: true}}
	d.ChatTree = ChatTree{Chats: []ChatTreeChat{{ChatID: "c1", Title: "Release thread"}}}
	d.Connectors = []ConnectorEntry{{Kind: "discord", Title: "Discord", State: "on", On: true, HowToAsk: "Mention @Alpha in a channel"}}
	d.MarkTabLoaded(TabConnectors)
	d.MarkTabLoaded(TabChats)
	s.Details["b1"] = d
	if s.BotByWorkspace("folder:fw1") == nil || s.BotByWorkspace("folder:other") != nil || s.BotByWorkspace("") != nil {
		t.Fatal("BotByWorkspace did not match on the home workspace id")
	}
	var tabs []int
	cb := Callbacks{Palette: theme.Dark, OnTab: func(tab int) { tabs = append(tabs, tab) }}
	b := s.Bots[0]
	draw := func(tab RightTab) (*ui.Tester, string) {
		tester := ui.NewTester(func(c *ui.Context) { RenderRightTab(c, s, b, tab, theme.Dark, cb) }, 360, 700)
		tester.Frame()
		return tester, textsOf(tester)
	}
	tester, home := draw(RightHome)
	for _, want := range []string{"2 item(s) need you", "1 tool(s) await approval", "Review PR #12", "Release thread", "Morning digest"} {
		if !strings.Contains(home, want) {
			t.Fatalf("home tab lacks %q:\n%s", want, home)
		}
	}
	if len(tabs) != 0 {
		t.Fatal("rendering navigated")
	}
	if err := tester.Click("Review"); err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 1 || tabs[0] != TabApprovals {
		t.Fatalf("Review should open Approvals: %v", tabs)
	}
	if _, text := draw(RightConnectors); !strings.Contains(text, "Discord") {
		t.Fatalf("connectors tab:\n%s", text)
	}
	if _, text := draw(RightChats); !strings.Contains(text, "Release thread") {
		t.Fatalf("chats tab:\n%s", text)
	}
	if _, text := draw(RightPeople); !strings.Contains(text, "Who can ask") && !strings.Contains(text, "Only you") {
		t.Fatalf("people tab:\n%s", text)
	}
}

func TestWhoCanAskFormFitsNarrowPaneAndOffersOnlyKeptConnectors(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude"}})
	b := s.Bots[0]
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(280).FillHeight().Children(func() { RenderWhoCanAskSection(c, s, b, theme.Dark, Callbacks{Palette: theme.Dark}) })
	}, 300, 700)
	tester.Frame()
	text := textsOf(tester)
	if strings.Contains(strings.ToLower(text), "slack") || !strings.Contains(text, "Discord user id") {
		t.Fatalf("form should name only Discord and GitHub:\n%s", text)
	}
	for _, label := range []string{"Person id", "Name", "Add person"} {
		if _, ok := tester.Find(label); !ok {
			t.Fatalf("missing %q in the narrow form:\n%s", label, text)
		}
	}
}

func rightHomeTexts(t *testing.T, s *State, b Bot) string {
	t.Helper()
	tester := ui.NewTester(func(c *ui.Context) { RenderRightTab(c, s, b, RightHome, theme.Dark, Callbacks{Palette: theme.Dark}) }, 360, 700)
	tester.Frame()
	return textsOf(tester)
}

func TestRightHomeListsTheSidebarsChatsAndNeverClaimsNoneBeforeTheyLoad(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude", WorkspaceID: "folder:fw1"}})
	b := s.Bots[0]

	// Nothing read yet (the Bots page was never opened): not "No chats yet".
	if text := rightHomeTexts(t, s, b); strings.Contains(text, "No chats yet") || strings.Contains(text, "Nothing waiting") || !strings.Contains(text, "Loading…") {
		t.Fatalf("unread data must say it is loading:\n%s", text)
	}

	// The sidebar lists every chat in the tree, closed ones too; so does Home, with the same names.
	d := &Detail{Loaded: map[string]bool{}}
	d.ChatTree = ChatTree{Chats: []ChatTreeChat{
		{ChatID: "h", Title: "Alpha", Origin: "home", Closed: true},
		{ChatID: "s", Title: "Release thread", Origin: "side", Closed: true},
	}}
	d.MarkTabLoaded(TabChats)
	d.MarkTabLoaded(TabItems)
	s.Details["b1"] = d
	text := rightHomeTexts(t, s, b)
	for _, want := range []string{"Home Chat", "Release thread", "closed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Home lacks %q although the sidebar lists these chats:\n%s", want, text)
		}
	}
	if strings.Contains(text, "No chats yet") {
		t.Fatalf("Home claims no chats:\n%s", text)
	}

	// Read, and truly empty.
	e := &Detail{Loaded: map[string]bool{}}
	e.MarkTabLoaded(TabChats)
	e.MarkTabLoaded(TabItems)
	s.Details["b1"] = e
	if text := rightHomeTexts(t, s, b); !strings.Contains(text, "No chats yet") || !strings.Contains(text, "Nothing waiting") {
		t.Fatalf("a bot with no chats should say so once read:\n%s", text)
	}
}

func TestWhoCanAskParagraphsHaveRoomBetweenThem(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude"}})
	b := s.Bots[0]
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(280).FillHeight().Children(func() { RenderWhoCanAskSection(c, s, b, theme.Dark, Callbacks{Palette: theme.Dark}) })
	}, 300, 900)
	tester.Frame()
	order := []string{"Only you can ask Alpha.", "Anyone you add can use Alpha to work on this computer as you: run commands, open and change files, and use your connected accounts. They act as you on this computer.", "What Alpha can reach", "Add only people you’d trust at their keyboard."}
	prev := float32(-1)
	for _, text := range order {
		r, ok := tester.Find(text)
		if !ok {
			t.Fatalf("missing paragraph %q:\n%s", text, textsOf(tester))
		}
		if prev >= 0 && r.Y-prev < 8 {
			t.Fatalf("%q starts only %.1fpx under the previous block; paragraphs need at least 8px between them", text, r.Y-prev)
		}
		prev = r.Y + r.H
	}
}
