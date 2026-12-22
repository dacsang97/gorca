package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func groupState() *State {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Ada", Agent: "claude"}, {ID: "z", Name: "Zed", Agent: "claude"}})
	g := Group{ID: "g", Name: "Platform"}
	g.Members = []struct{ BotID string }{{"a"}, {"z"}}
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
	cb := Callbacks{Palette: theme.Dark, Embedded: true, RenderRoom: func(_ *ui.Context, g Group) { drawn = g.ID }}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		Render(c, s, cb)
	}, 1200, 700)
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
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		RenderSidebar(c, s, cb, false)
	}, 320, 600)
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

func TestReplyPickerSetsWhoAnswers(t *testing.T) {
	s := groupState()
	g := s.Groups[0]
	g.ReplyMode.Kind, g.ReplyMode.BotID = "bot", "a"
	var kind, bot string
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		s.RenderReplyPicker(c, g, theme.Dark, true, func(k, b string) { kind, bot = k, b })
	}, 500, 500)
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
	for row, want := range map[string]string{"All bots": "all", "Only when mentioned": "mentions"} {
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
