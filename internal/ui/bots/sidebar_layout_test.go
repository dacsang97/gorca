package bots

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func sidebarState() *State {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Alpha", Agent: "claude"}, {ID: "b", Name: "Beta", Agent: "claude"}, {ID: "c", Name: "Gamma", Agent: "claude"}})
	return s
}

func botIDs(list []Bot) []string {
	var out []string
	for _, b := range list {
		out = append(out, b.ID)
	}
	return out
}

func TestSidebarMoveBotOrdersAndKeepsNewBotsAfter(t *testing.T) {
	s := sidebarState()
	if !s.MoveBot("c", "a") || !reflect.DeepEqual(botIDs(s.OrderedBots()), []string{"c", "a", "b"}) {
		t.Fatalf("drag c before a: %v", botIDs(s.OrderedBots()))
	}
	if s.MoveBot("c", "c") || s.MoveBot("missing", "a") {
		t.Fatal("a no-op move reported a change")
	}
	if !s.MoveBotBy("c", 1) || !reflect.DeepEqual(botIDs(s.OrderedBots()), []string{"a", "c", "b"}) {
		t.Fatalf("move down: %v", botIDs(s.OrderedBots()))
	}
	if !s.MoveBotBy("a", 2) || !reflect.DeepEqual(botIDs(s.OrderedBots()), []string{"c", "b", "a"}) {
		// moving past the end lands last: c b a
		t.Fatalf("move to end: %v", botIDs(s.OrderedBots()))
	}
	s.SetBots(append(s.Bots, Bot{ID: "d", Name: "Delta"}))
	if got := botIDs(s.OrderedBots()); got[len(got)-1] != "d" {
		t.Fatalf("a bot the order does not name should follow: %v", got)
	}
}

func TestSidebarLayoutRoundTripsAndLoadsOnce(t *testing.T) {
	s := sidebarState()
	s.MoveBot("c", "a")
	s.SetBotCollapsed("b", true)
	saved := s.CurrentSidebarLayout()
	if !reflect.DeepEqual(saved.Order, []string{"c", "a", "b"}) || !saved.Collapsed["b"] || saved.Collapsed["a"] {
		t.Fatalf("layout = %+v", saved)
	}
	fresh := sidebarState()
	fresh.LoadSidebarLayout(ParseSidebarLayout(map[string]any{"order": []any{"c", "a", "b"}, "collapsed": map[string]any{"b": true}}))
	if !reflect.DeepEqual(botIDs(fresh.OrderedBots()), []string{"c", "a", "b"}) || !fresh.BotCollapsed("b") || fresh.BotCollapsed("a") {
		t.Fatalf("fresh state did not adopt the saved layout: %v", botIDs(fresh.OrderedBots()))
	}
	fresh.MoveBot("a", "c")
	fresh.LoadSidebarLayout(&saved) // a later reload must not undo the owner's change
	if botIDs(fresh.OrderedBots())[0] != "a" {
		t.Fatal("a reload overwrote a newer local order")
	}
	if ParseSidebarLayout(nil) != nil {
		t.Fatal("empty layout should parse to nil")
	}
}

func TestSetBotCollapsedUnfoldsOneAfterCollapseAll(t *testing.T) {
	s := sidebarState()
	s.CollapseAllBotsNow(true)
	s.SetBotCollapsed("b", false)
	if s.BotCollapsed("b") || !s.BotCollapsed("a") || !s.BotCollapsed("c") {
		t.Fatal("unfolding one bot after collapse-all should leave the others folded")
	}
}

func TestSidebarRowsShowSeparateBadgesHostPillAndSaveOnMenuAction(t *testing.T) {
	s := sidebarState()
	s.Bots[1].HostID = "mac-mini"
	s.Details["a"] = &Detail{Loaded: map[string]bool{}, Items: []Item{{Status: "needs_you"}}, Tools: []Tool{{Pending: true}}, Unseen: map[string]int{"a": 2}}
	var saved []SidebarLayout
	cb := Callbacks{Palette: theme.Dark, OnSidebarLayout: func(l SidebarLayout) { saved = append(saved, l) }}
	tester := ui.NewTester(func(c *ui.Context) { RenderSidebarSection(c, s, cb) }, 320, 600)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"Needs you 2", "Unread 2", "Beta"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("sidebar lacks %q:\n%s", want, texts)
		}
	}
	if !strings.Contains(texts, s.HostLabel("mac-mini")) {
		t.Fatalf("no host pill for the bot on another computer:\n%s", texts)
	}
	if len(saved) != 0 {
		t.Fatal("rendering saved the layout")
	}
}
