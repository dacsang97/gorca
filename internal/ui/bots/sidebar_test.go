package bots

import (
	"testing"
	"time"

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
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Background(cb.Palette.BgSidebar).Children(func() { RenderSidebar(c, s, cb, active) })
	}, 280, 340)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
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
}

func TestSidebarSearchShowsMatchingChatsWithoutChangingFolds(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}})
	s.Collapsed = map[string]bool{"a": true}
	s.Details["a"] = &Detail{Chats: []Chat{{ID: "open", Title: "Find docs"}, {ID: "other", Title: "Review project"}, {ID: "closed", Closed: true, Title: "Old docs"}}}
	s.SearchOpen, s.Search = true, "docs"
	tt := ui.NewTester(func(c *ui.Context) { RenderSidebar(c, s, Callbacks{Palette: theme.Light}, false) }, 210, 400)
	tt.Frame()
	if !tt.HasText("Find docs") || tt.HasText("Review project") || tt.HasText("Old docs") {
		t.Fatal(tt.Texts())
	}
	s.Search = ""
	tt.Frame()
	if tt.HasText("Find docs") || !s.Collapsed["a"] {
		t.Fatal("search changed expansion")
	}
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
	tt := ui.NewTester(func(c *ui.Context) { RenderSidebar(c, s, Callbacks{Palette: theme.Dark}, true) }, 240, 360)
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
	tt := ui.NewTester(func(c *ui.Context) { c.SetTheme(cb.Palette.UITheme()); RenderSidebar(c, s, cb, false) }, 280, 460)
	tt.Frame()
	choose := func(label string) {
		t.Helper()
		for _, target := range []string{"Bot options", label} {
			if err := tt.Click(target); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Frame()
		}
	}
	choose("Agent Activity")
	if got := s.sidebarEntries(cb, false); got[0].bot.ID != "c" || got[1].bot.ID != "b" {
		t.Fatal(got)
	}
	choose("Recent")
	if got := s.sidebarEntries(cb, false); got[0].bot.ID != "a" || got[1].bot.ID != "b" {
		t.Fatal(got)
	}
	choose("Hide sleeping bots")
	if got := s.sidebarEntries(cb, false); len(got) != 2 {
		t.Fatal(got)
	}
	s.SelectedID = "z"
	choose("Hide paused bots")
	if got := s.sidebarEntries(cb, true); len(got) != 3 {
		t.Fatal(got)
	}
	choose("Reset bot options")
	if got := s.sidebarEntries(cb, false); len(got) != 4 || got[0].bot.ID != "a" || got[3].bot.ID != "z" || s.view.order != "" || s.Details["b"].Chats[0].Status != "" {
		t.Fatal(got)
	}
}

func TestBotPanelSearchAnswers(t *testing.T) {
	s := NewState()
	b := Bot{ID: "b", Name: "Scout"}
	s.Details[b.ID] = &Detail{Chats: []Chat{{ID: "home", Home: true, LastAnswer: "Summary\nTests passed"}, {ID: "side", Title: "Another chat"}, {ID: "closed", Closed: true, Title: "Tests"}}}
	s.Panel.search = "tests"
	tt := ui.NewTester(func(c *ui.Context) { renderPanelChats(c, s, b, Callbacks{Palette: theme.Light}) }, 300, 400)
	tt.Frame()
	if !tt.HasText("Home chat") || !tt.HasText("Summary") || tt.HasText("Another chat") || tt.HasText("Tests") {
		t.Fatal(tt.Texts())
	}
	if len(s.Detail(b.ID).Chats) != 3 {
		t.Fatal("search changed the host list")
	}
}
