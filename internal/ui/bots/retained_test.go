package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func areaState() *State {
	s := NewState()
	s.SetBots([]Bot{
		{ID: "a", Name: "Scout", Agent: "claude", Avatar: "mascot:A1", ChatSessionID: "home-a"},
		{ID: "b", Name: "Tess", Agent: "codex", Avatar: "mascot:E1", ChatSessionID: "home-b"},
	})
	s.Details["a"] = &Detail{
		Chats:       []Chat{{ID: "home-a", Home: true}, {ID: "side", Title: "Plan"}},
		Items:       []Item{{Number: 1, Title: "Ship", Status: "needs_you", Questions: []Question{{Text: "Now?", Options: []string{"Yes", "No"}}}}, {Number: 2, Title: "Write docs", Status: "working"}},
		Automations: []Automation{{ID: "am", Name: "Morning brief", Enabled: true}},
		Suggestions: []Suggestion{{ID: "pr", Title: "Review changes", Why: "Ready"}},
		Tools:       []Tool{{Name: "fetch", Pending: true}},
	}
	s.Details["b"] = &Detail{Chats: []Chat{{ID: "home-b", Home: true}, {ID: "work", Title: "Summarize commits"}}}
	return s
}

// made counts the nodes a change makes.
func made(tt *ui.Tester, change func()) int {
	settle(tt)
	before := tt.Stats().Made
	change()
	settle(tt)
	return tt.Stats().Made - before
}

func TestAreaMakesNothingForAnUnrelatedTouch(t *testing.T) {
	for name, view := range map[string]func(*State, Callbacks){
		"area":    Render,
		"sidebar": func(s *State, cb Callbacks) { RenderSidebar(s, cb, rx.Const(true)) },
	} {
		s := areaState()
		tt := ui.NewTester(func() { view(s, Callbacks{Palette: theme.Light}) }, 1100, 800)
		settle(tt)
		if n := made(tt, func() { s.Applied++; s.Rev.Touch() }); n != 0 {
			t.Errorf("%s: a touch that changed nothing shown made %d nodes", name, n)
		}
		checkReactive(t, tt)
	}
}

func TestAreaMakesAChatOnceForEachChatShown(t *testing.T) {
	s := areaState()
	var chats []string
	cb := Callbacks{Palette: theme.Light, RenderChat: func(b Bot) {
		chats = append(chats, b.ID+" "+b.ChatSessionID)
		ui.Text("chat of " + b.Name)
	}}
	tt := ui.NewTester(func() { Render(s, cb) }, 1100, 800)
	settle(tt)
	step := func(want string, change func()) {
		t.Helper()
		n := len(chats)
		change()
		s.Rev.Touch()
		settle(tt)
		got := ""
		if len(chats) > n {
			got = chats[len(chats)-1]
		}
		if got != want || len(chats) > n+1 {
			t.Fatalf("mounted %q, want %q", chats[n:], want)
		}
	}
	step("", func() { s.Bots[0].Name = "Ranger" })
	step("", func() { s.Details["a"].Chats[1].Status = "running" })
	step("a side", func() { s.ChatID = "side" })
	step("b home-b", func() { s.SelectedID, s.ChatID = "b", "" })
	checkReactive(t, tt)
}

func TestSidebarKeepsTheOtherBotsWhenOneChanges(t *testing.T) {
	s := areaState()
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Dark}, rx.Const(true)) }, 280, 600)
	settle(tt)
	if n := made(tt, func() {
		s.Bots[0].Name = "Ranger"
		s.Details["b"].Chats[1].Title = "Summarize releases"
		s.Rev.Touch()
	}); n != 0 {
		t.Errorf("new texts made %d nodes", n)
	}
	if !tt.HasText("Ranger") || !tt.HasText("Summarize releases") {
		t.Fatal(tt.Texts())
	}
	all := tt.Stats().Made
	n := made(tt, func() {
		s.Details["b"].Chats = append(s.Details["b"].Chats, Chat{ID: "new", Title: "Fresh chat"})
		s.Rev.Touch()
	})
	if !tt.HasText("Fresh chat") || n == 0 || n > all/4 {
		t.Errorf("one more chat made %d nodes of %d", n, all)
	}
	checkReactive(t, tt)
}

func TestOverviewPagesFollowTheState(t *testing.T) {
	s := NewState()
	tt := ui.NewTester(func() { Render(s, Callbacks{Palette: theme.Light}) }, 1000, 700)
	settle(tt)
	step := func(want string, change func()) {
		t.Helper()
		change()
		s.Rev.Touch()
		settle(tt)
		if !tt.HasText(want) {
			t.Fatalf("no %q in %q", want, tt.Texts())
		}
	}
	step("Create your first bot", func() {})
	step("Loading bots…", func() { s.Loading = true })
	step("Bots aren't available here", func() { s.Loading, s.Unavailable = false, "Update orcad" })
	step("Import Scout", func() {
		s.Unavailable = ""
		s.SetBots([]Bot{{ID: "a", Name: "Scout", Status: "imported"}, {ID: "b", Name: "Tess"}})
	})
	step("Choose two or more bots to work together.", func() { s.openPage("group") })
	step("Opening group…", func() { s.openPage(""); s.GroupID = "g" })
	checkReactive(t, tt)
}
