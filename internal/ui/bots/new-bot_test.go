package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestNewBotKeyboardAndPicture(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "old", Name: "Scout", Avatar: "mascot:A1"}})
	s.StartNewBot()
	var requests []NewBotRequest
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnCreate: func(r NewBotRequest) { requests = append(requests, r) }}}
	tt := ui.NewTester(func(c *ui.Context) { RenderNewBot(c, s, cb, map[string]bool{"codex": true}) }, 780, 620)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tt.Type("scout")
	tt.Frame()
	click("Create")
	if len(requests) != 0 || !tt.HasText("A bot already uses this name.") {
		t.Fatal(tt.Texts(), s.NewBot.Name)
	}
	s.NewBot.Name = "Tess"
	click("Identity")
	tt.Type("Check diffs")
	tt.Key(0, ui.KeyEnter)
	tt.Type("Ask first")
	tt.Frame()
	click("Change picture")
	click("Mascot K2")
	click("Color #45B7A5")
	click("Done")
	click("Plan")
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(requests) != 1 {
		t.Fatalf("got %v, %v", requests, tt.Texts())
	}
	r := requests[0]
	if r.Agent != "codex" || r.Avatar != "mascot:K2" || r.Mode != "plan" || r.Purpose != "Check diffs\nAsk first" || r.Name != "Tess" || r.Color != "#45B7A5" {
		t.Fatalf("%+v", r)
	}
}

func TestNewBotTemplateAndCancel(t *testing.T) {
	s := NewState()
	s.StartNewBot()
	tt := ui.NewTester(func(c *ui.Context) { RenderNewBot(c, s, Callbacks{Palette: theme.Light}, nil) }, 720, 580)
	tt.Frame()
	for _, label := range []string{"Template", "Use template"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if !s.NewBot.Template || s.NewBot.Purpose.String() == "" {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.NewBot != nil {
		t.Fatal("escape kept draft open")
	}
	s.StartNewBot()
	if s.NewBot.Name != "" || s.NewBot.Template {
		t.Fatal("stale draft")
	}
	s.NewBot.Name = strings.Repeat("界", 64)
	s.NewBot.Purpose.Set(strings.Repeat("界", 1000))
	if _, problem := s.NewBot.request(nil); problem != "" {
		t.Fatal(problem)
	}
	s.NewBot.Purpose.Set(strings.Repeat("界", 1001))
	if _, problem := s.NewBot.request(nil); problem == "" {
		t.Fatal("long identity accepted")
	}
}
