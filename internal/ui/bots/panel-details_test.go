package bots

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestNestedBotPanel(t *testing.T) {
	b := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a", ChatSessionID: "main"}
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &Detail{
		Chats:       []Chat{{ID: "main", Home: true}, {ID: "side", Title: "Plan"}},
		Tools:       []Tool{{Name: "fetch", Pending: true, Detail: "fetch --stdio", Env: []string{"TOKEN"}}},
		Automations: []Automation{{ID: "am", Name: "Morning brief", Prompt: "Read updates"}},
		Suggestions: []Suggestion{{ID: "pr", Title: "Review changes", Why: "Ready for review"}},
		Items:       []Item{{Number: 1, Title: "Ship", ChatID: "side", Status: "working", Description: "Test first"}},
	}
	var file, act string
	cb := Callbacks{
		Palette: theme.Dark, OnOpenFile: func(_ Bot, v string) { file = v; s.Editing = v }, OnCloseFile: func() { s.Editing = "" },
		LoadTopics: func(_ Bot, finish func([]string, error)) { finish([]string{"archive.md", "deploy.md"}, nil) },
		LoadItemEvents: func(_ Bot, it Item, finish func([]ItemEvent, bool, error)) {
			event := ItemEvent{Kind: "commented"}
			event.Actor.Kind = "owner"
			event.Body.Text = "Run checks"
			finish([]ItemEvent{event}, false, nil)
		},
		LocalActions: LocalActions{OnAutomation: func(a Automation, v string) { act = a.ID + v }, OnSuggestion: func(_ Bot, id, v string) { act = id + v }},
	}
	tt := ui.NewTester(func(c *ui.Context) { c.SetTheme(cb.Palette.UITheme()); renderDetail(c, s, b, cb) }, 1100, 1050)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("Morning brief")
	if !tt.HasText("Read updates") {
		t.Fatal(tt.Texts())
	}
	click("Resume")
	if act != "amupdate" {
		t.Fatal(act)
	}
	click("Delete…")
	click("Cancel")
	click("Back to bot home")
	click("Review changes")
	click("Dismiss")
	if act != "prdismiss" {
		t.Fatal(act)
	}
	click("Back to bot home")
	click("Ship")
	if !tt.HasText("Run checks") || !tt.HasText("Test first") {
		t.Fatal(tt.Texts())
	}
	click("Open related chat")
	if s.ChatID != "side" {
		t.Fatal(s.ChatID)
	}
	click("Back to bot home")
	click("Bot settings")
	click("Open Tools")
	click("Review fetch")
	if !tt.HasText("fetch --stdio") || !tt.HasText("Environment variables · TOKEN") {
		t.Fatal(tt.Texts())
	}
	click("Remove tool…")
	click("Cancel")
	click("Back to Tools")
	click("Back to Settings")
	click("Open Memory")
	click("deploy.md")
	tt.Frame()
	if file != "memory/deploy.md" {
		t.Fatal(file)
	}
	click("archive.md")
	tt.Frame()
	if file != "memory/archive.md" || len(s.Panel.files) != 2 {
		t.Fatal(file, s.Panel.files)
	}
	click("Close deploy.md")
	if s.Editing != "memory/archive.md" || len(s.Panel.files) != 1 {
		t.Fatal(s.Editing, s.Panel.files)
	}
	click("Close archive.md")
	if s.ChatID != "side" || s.Editing != "" {
		t.Fatal(s.ChatID, s.Editing)
	}
	click("Back to Settings")
	click("Open Computer")
	click("Browse bot files")
	if s.Panel.tab != panelFiles {
		t.Fatal(s.Panel.tab)
	}
}

func TestBotHistorySearchIgnoresLateResults(t *testing.T) {
	b := Bot{ID: "a"}
	s := NewState()
	s.Details[b.ID] = &Detail{Chats: []Chat{{ID: "one", Title: "First thread"}, {ID: "two", Title: "Second thread"}}}
	pending := map[string]func([]string, int, error){}
	cb := Callbacks{Palette: theme.Light, SearchChats: func(_ Bot, q string, finish func([]string, int, error)) { pending[q] = finish }}
	tt := ui.NewTester(func(c *ui.Context) { renderPanelChats(c, s, b, cb) }, 300, 480)
	for _, query := range []string{"old", "new"} {
		s.Panel.search = query
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		if pending[query] == nil {
			t.Fatal(query, tt.Texts())
		}
	}
	pending["new"]([]string{"two"}, 0, nil)
	pending["old"]([]string{"one"}, 0, nil)
	tt.Frame()
	if tt.HasText("First thread") || !tt.HasText("Second thread") {
		t.Fatal(tt.Texts())
	}
}

func TestBotToolListAndEditor(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude"}
	s := NewState()
	s.SetBots([]Bot{b})
	on := true
	s.Details[b.ID] = &Detail{HostServers: &on, Inherited: []InheritedTool{{Name: "issues", Plugin: true}}, Tools: []Tool{{Name: "fetch", Detail: "uvx fetch"}, {Name: "wiki", Remote: true, SignIn: true}}}
	s.Panel.openPreferences(b, "Tools")
	var saved, login string
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{
		LoadTool: func(_ Bot, e *ToolEditor) {
			e.Loading = false
			e.Version = 2
			e.Command = "uvx"
			e.Args = []string{"fetch"}
		},
		SaveTool:     func(_ Bot, e *ToolEditor) { saved = e.Command + " " + e.Args[0]; e.Saved = true },
		OnToolSignIn: func(_ Bot, tool Tool, _ string) { login = tool.Name },
	}}
	tt := ui.NewTester(func(c *ui.Context) { c.SetTheme(cb.Palette.UITheme()); renderSettings(c, s, b, theme.Dark, cb) }, 460, 920)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("Inherited tools")
	if !tt.HasText("Plugin") || !tt.HasText("Read-only here. Change them in Claude Code.") {
		t.Fatal(tt.Texts())
	}
	click("Review fetch")
	click("Edit tool")
	if !tt.HasText("Argument 1") {
		t.Fatal(tt.Texts())
	}
	click("Save")
	if saved != "uvx fetch" || s.Panel.prefs.editor != nil {
		t.Fatal(saved, tt.Texts())
	}
	click("Review wiki")
	click("Sign in")
	if login != "wiki" || !tt.HasText("Sign-in address") {
		t.Fatal(login, tt.Texts())
	}
}

// Only the open tab of the bot panel carries its title, at any width; the others keep their glyph,
// their name and tooltip, and Home its count of what waits.
func TestNestedBotPanelTitlesOnlyTheOpenTab(t *testing.T) {
	b := Bot{ID: "a", Name: "Scout", Agent: "claude", WorkspaceID: "folder:a", ChatSessionID: "main"}
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &Detail{Chats: []Chat{{ID: "main", Home: true}}, Tools: []Tool{{Name: "fetch", Pending: true}}}
	cb := Callbacks{Palette: theme.Light}
	for _, width := range []int{320, 1100} {
		s.Panel.tab = panelHome
		tt := ui.NewTester(func(c *ui.Context) { c.SetTheme(cb.Palette.UITheme()); renderRightPanel(c, s, b, cb) }, width, 700)
		tt.Frame()
		texts := func() map[string]bool {
			m := map[string]bool{}
			for _, x := range tt.Texts() {
				m[x] = true
			}
			return m
		}
		got := texts()
		if !got["Home 1"] || got["Chats"] || got["Files"] {
			t.Fatalf("%dpx, Home open: %v", width, tt.Texts())
		}
		for _, name := range []string{"Bot Home", "Bot Chats", "Bot Files"} {
			if _, ok := tt.Find(name); !ok {
				t.Fatalf("%dpx: no %q", width, name)
			}
		}
		if err := tt.Click("Bot Chats"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		got = texts()
		if !got["Chats"] || got["Home"] || got["Home 1"] || !got["1"] || got["Files"] {
			t.Fatalf("%dpx, Chats open: %v", width, tt.Texts())
		}
	}
}
