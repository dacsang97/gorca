package bots

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestSidebarChatsAcrossSections(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Pull request review", Agent: "omp", Avatar: "mascot:A1"}, {ID: "b", Name: "Release notes", Agent: "codex", Avatar: "mascot:E1"}})
	now := time.Now().Add(-3 * time.Minute).UnixMilli()
	s.Details["a"] = &Detail{Chats: []Chat{{ID: "x", Title: "New chat", LastAsk: "Review changes to the sidebar", UpdatedAt: now}, {ID: "home", Home: true, UpdatedAt: now - 3600000}}}
	s.Details["b"] = &Detail{Chats: []Chat{{ID: "y", Title: "Summarize commits", Status: "running", UpdatedAt: now}}}
	active := false
	created := ""
	cb := Callbacks{Palette: theme.Dark, OnOpen: func() { active = true }, OnSelect: func(id string) { s.SelectedID = id; s.ChatID = "" }, LocalActions: LocalActions{OnNewChat: func(b Bot) { created = b.ID }}}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, func() bool { s.Rev.Track(); return active }) }, 280, 340)
	tt.Frame()
	click := clicker(t, tt)
	click("Collapse Pull request review")
	if active || tt.HasText("Home chat") || !tt.HasText("Summarize commits") {
		t.Fatal(tt.Texts())
	}
	click("Summarize commits")
	if !active || s.SelectedID != "b" || s.ChatID != "y" {
		t.Fatal("failed to open another bot's chat from Projects")
	}
	click("Expand Pull request review")
	click("Home chat")
	if s.SelectedID != "a" || s.ChatID != "" {
		t.Fatal("home chat did not follow its bot")
	}
	click("New chat with Release notes")
	if created != "b" || s.SelectedID != "b" {
		t.Fatal("new chat routed to the wrong bot")
	}
	checkReactive(t, tt)
}

func TestSidebarSearchShowsMatchingChatsWithoutChangingFolds(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}})
	s.Collapsed = map[string]bool{"a": true}
	s.Details["a"] = &Detail{Chats: []Chat{{ID: "open", Title: "Find docs"}, {ID: "other", Title: "Review project"}, {ID: "closed", Closed: true, Title: "Old docs"}}}
	s.SearchOpen, s.Search = true, "docs"
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Light}, rx.Const(false)) }, 210, 400)
	tt.Frame()
	if !tt.HasText("Find docs") || tt.HasText("Review project") || tt.HasText("Old docs") {
		t.Fatal(tt.Texts())
	}
	s.Search = ""
	s.Rev.Touch()
	tt.Frame()
	if tt.HasText("Find docs") || !s.Collapsed["a"] {
		t.Fatal("search changed expansion")
	}
	checkReactive(t, tt)
}

func TestSidebarOlderChatsKeepHomeAndActiveVisible(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}})
	s.ChatID = "selected"
	old := time.Now().Add(-25 * time.Hour).UnixMilli()
	s.Details["a"] = &Detail{Chats: []Chat{
		{ID: "home", Home: true, Status: "idle", UpdatedAt: old},
		{ID: "selected", Title: "Current", Status: "idle", UpdatedAt: old},
		{ID: "old", Title: "Previous", Status: "idle", UpdatedAt: old},
		{ID: "live", Title: "In progress", Status: "running", UpdatedAt: old},
	}}
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Dark}, rx.Const(true)) }, 240, 360)
	tt.Frame()
	if !tt.HasText("Home chat") || !tt.HasText("Current") || !tt.HasText("In progress") || tt.HasText("Previous") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("Show 1 older"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Previous") || !tt.HasText("Hide older") {
		t.Fatal(tt.Texts())
	}
	checkReactive(t, tt)
}

func TestBotOptionsAndActivity(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "z", Name: "Zed", Paused: true}, {ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "c", Name: "Charlie"}})
	s.Details["a"] = &Detail{Chats: []Chat{{ID: "1", UpdatedAt: 2}}}
	s.Details["b"] = &Detail{Chats: []Chat{{ID: "2", UpdatedAt: 1}}}
	s.Details["c"] = &Detail{Items: []Item{{Status: "needs_you"}}}
	cb := Callbacks{Palette: theme.Dark, LiveChat: func(ch Chat) Chat {
		if ch.ID == "2" {
			ch.Status = "running"
		}
		return ch
	}}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 280, 460)
	tt.Frame()
	choose := func(label string) {
		t.Helper()
		for _, target := range []string{"Bot options", label} {
			if err := tt.Click(target); err != nil {
				t.Fatal(err, tt.Texts())
			}
			settle(tt)
		}
	}
	choose("Agent Activity")
	if got := s.sidebarEntries(cb, false); got[0].bot.ID != "c" || got[1].bot.ID != "b" {
		t.Fatal(got)
	}
	choose("Recent")
	if got := s.sidebarEntries(cb, false); got[0].bot.ID != "c" || got[1].bot.ID != "a" || got[2].bot.ID != "b" {
		t.Fatal(got)
	}
	choose("Hide sleeping bots")
	if got := s.sidebarEntries(cb, false); len(got) != 2 {
		t.Fatal(got)
	}
	s.SelectedID = "z"
	s.Rev.Touch()
	choose("Hide paused bots")
	if got := s.sidebarEntries(cb, true); len(got) != 3 {
		t.Fatal(got)
	}
	choose("Reset bot options")
	if got := s.sidebarEntries(cb, false); !slices.Equal(ids(got), []string{"c", "b", "a", "z"}) || s.view.order != "" || s.Details["b"].Chats[0].Status != "" {
		t.Fatal(got)
	}
	checkReactive(t, tt)
}

func TestBotPanelSearchAnswers(t *testing.T) {
	s := NewState()
	b := Bot{ID: "b", Name: "Scout"}
	s.Details[b.ID] = &Detail{Chats: []Chat{{ID: "home", Home: true, LastAnswer: "Summary\nTests passed"}, {ID: "side", Title: "Another chat"}, {ID: "closed", Closed: true, Title: "Tests"}}}
	s.Panel.search = "tests"
	tt := ui.NewTester(func() { newView(s, Callbacks{Palette: theme.Light}).about(func() Bot { return b }).panelChats() }, 300, 400)
	tt.Frame()
	if !tt.HasText("Home chat") || !tt.HasText("Summary") || tt.HasText("Another chat") || tt.HasText("Tests") {
		t.Fatal(tt.Texts())
	}
	if len(s.Detail(b.ID).Chats) != 3 {
		t.Fatal("search changed the host list")
	}
}

func TestSidebarHomeChatLeadsAndNeverFoldsUnderOlder(t *testing.T) {
	old := time.Now().Add(-72 * time.Hour).UnixMilli()
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}})
	s.Details["a"] = &Detail{Chats: []Chat{
		{ID: "x", Title: "Recent thread", Status: "idle", UpdatedAt: time.Now().UnixMilli()},
		{ID: "y", Title: "Stale thread", Status: "idle", UpdatedAt: old},
		{ID: "home", Home: true, Status: "idle", UpdatedAt: old},
	}}
	if got := homeFirst(s.Details["a"].Chats); got[0].ID != "home" || got[1].ID != "x" || got[2].ID != "y" {
		t.Fatalf("order: %+v", got)
	}
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Dark}, rx.Const(false)) }, 260, 400)
	tt.Frame()
	if !tt.HasText("Home chat") || !tt.HasText("Recent thread") || tt.HasText("Stale thread") || !tt.HasText("Show 1 older") {
		t.Fatal(tt.Texts())
	}
}

func TestSidebarHeaderFoldsTheSectionAndEveryBot(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}, {ID: "b", Name: "Notes"}})
	s.Details["a"] = &Detail{Chats: []Chat{{ID: "home", Home: true}}}
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Dark}, rx.Const(false)) }, 280, 400)
	tt.Frame()
	click := clicker(t, tt)
	click("Collapse all bots")
	if !s.Collapsed["a"] || !s.Collapsed["b"] || tt.HasText("Home chat") || !tt.HasText("Scout") {
		t.Fatal(s.Collapsed, tt.Texts())
	}
	click("Expand all bots")
	if s.Collapsed["a"] || s.Collapsed["b"] || !tt.HasText("Home chat") {
		t.Fatal(s.Collapsed, tt.Texts())
	}
	click("Collapse Bots")
	if !s.Folded || tt.HasText("Collapse all bots") || tt.HasText("New chat with Scout") || !tt.HasText("Scout · Idle") {
		t.Fatal(tt.Texts())
	}
	click("Expand Bots")
	if s.Folded || !tt.HasText("Scout") {
		t.Fatal(tt.Texts())
	}
	checkReactive(t, tt)
}

// Folded Bots keeps each bot a face away: bots that need you first, and a face opens its bot.
func TestFoldedBotsShowEachBotsFace(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}, {ID: "b", Name: "Notes"}})
	s.Details["b"] = &Detail{Chats: []Chat{{ID: "x", NeedsReply: true}}}
	s.Folded = true
	selected := ""
	cb := Callbacks{Palette: theme.Dark, OnSelect: func(id string) { selected = id }}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 280, 200)
	tt.Frame()
	texts := tt.Texts()
	notes, scout := slices.Index(texts, "Notes · Needs you"), slices.Index(texts, "Scout · Idle")
	if notes < 0 || scout < 0 || notes > scout || tt.HasText("Collapse all bots") {
		t.Fatal(texts)
	}
	if err := tt.Click("Scout · Idle"); err != nil || selected != "a" {
		t.Fatal(err, selected)
	}
	checkReactive(t, tt)
}

func TestRemoteBotShowsMachineNameAndPerBotDesktopFlag(t *testing.T) {
	remoteDesktop := false
	s := NewState()
	s.SetBots([]Bot{
		{ID: "local-1", Name: "Hehe", Agent: "omp"},
		{ID: "remote-1", Name: "Samwise", Agent: "omp", MachineID: "mini-1", MachineName: "Mac Mini 1", IsDesktop: &remoteDesktop},
	})
	if !s.BotIsDesktop(s.Bots[0]) || s.BotIsDesktop(s.Bots[1]) {
		t.Fatalf("unexpected BotIsDesktop values: local=%v remote=%v", s.BotIsDesktop(s.Bots[0]), s.BotIsDesktop(s.Bots[1]))
	}
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Dark}, rx.Const(false)) }, 280, 320)
	tt.Frame()
	if !tt.HasText("Hehe") || !tt.HasText("Samwise") || !tt.HasText("Mac Mini 1") {
		t.Fatalf("expected remote bot and machine label, got %v", tt.Texts())
	}
	s.SearchOpen, s.Search = true, "mac mini 1"
	s.Rev.Touch()
	tt.Frame()
	if !tt.HasText("Samwise") || tt.HasText("Hehe") {
		t.Fatalf("expected search by machine name to match only remote bot, got %v", tt.Texts())
	}
	checkReactive(t, tt)
}
