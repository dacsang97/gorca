package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestNewBotKeyboardPictureModelAndDynamicPermissions(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "old", Name: "Scout", Avatar: "mascot:A1"}})
	s.StartNewBot()
	var requests []NewBotRequest
	cb := Callbacks{
		Palette: theme.Dark,
		LocalActions: LocalActions{OnCreate: func(r NewBotRequest) {
			requests = append(requests, r)
		}},
		AgentModels: func(_, agent string) tabstrip.LauncherModels {
			if agent == "codex" {
				return tabstrip.LauncherModels{
					Models: []tabstrip.LauncherModel{
						{ID: "gpt-5.3-codex", Label: "GPT-5.3 Codex", IsDefault: true, Efforts: []tabstrip.LauncherEffort{{Value: "medium", Label: "Medium"}, {Value: "high", Label: "High"}}, SupportsFast: true},
						{ID: "o4-mini", Label: "o4-mini", Efforts: []tabstrip.LauncherEffort{{Value: "low", Label: "Low"}}},
					},
				}
			}
			return tabstrip.LauncherModels{}
		},
		HostPermissions: func(string) (orcarpc.AgentPermissions, bool) {
			return orcarpc.AgentPermissions{Default: orcarpc.PermAuto}, true
		},
	}
	tt := ui.NewTester(func() {
		RenderNewBot(s, cb, func() map[string]bool { return map[string]bool{"codex": true, "pi": true} })
	}, 780, 760)
	tt.Frame()
	click := clicker(t, tt)
	tt.Type("scout")
	tt.Frame()
	click("Create")
	if len(requests) != 0 || !tt.HasText("A bot already uses this name.") {
		t.Fatal(tt.Texts(), s.NewBot.Name)
	}
	s.NewBot.Name = "Tess"
	s.Rev.Touch()
	tt.Frame()
	click("Identity")
	tt.Type("Check diffs")
	tt.Key(0, ui.KeyEnter)
	tt.Type("Ask first")
	tt.Frame()
	click("Change picture")
	click("Mascot K2")
	click("Color #45B7A5")
	click("Done")

	// Model picker shows Codex models; selecting GPT-5.3 Codex records model on Launch.
	click("GPT-5.3 Codex")
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(requests) != 1 {
		t.Fatalf("got %v, %v", requests, tt.Texts())
	}
	r := requests[0]
	// Mode is "" because Default (inheriting Settings -> Agents "auto") was kept.
	if r.Agent != "codex" || r.Avatar != "mascot:K2" || r.Mode != "" || r.Launch.Model != "gpt-5.3-codex" || r.Purpose != "Check diffs\nAsk first" || r.Name != "Tess" || r.Color != "#45B7A5" {
		t.Fatalf("%+v", r)
	}
	checkReactive(t, tt)
}

func TestNewBotTemplateAndCancel(t *testing.T) {
	s := NewState()
	s.StartNewBot()
	tt := ui.NewTester(func() { RenderNewBot(s, Callbacks{Palette: theme.Light}, nil) }, 720, 640)
	tt.Frame()
	for _, label := range []string{"Template", "Pull request review", "Use template"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		settle(tt)
	}
	checkReactive(t, tt)
	if s.NewBot.Template == nil || s.NewBot.Purpose.String() == "" {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if s.NewBot != nil {
		t.Fatal("escape kept draft open")
	}
	s.StartNewBot()
	if s.NewBot.Name != "" || s.NewBot.Template != nil {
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

func TestLocalTemplateChoices(t *testing.T) {
	seen := map[string]bool{}
	for _, category := range templateCategories {
		browser := templateBrowser{category: category}
		rows := browser.matches()
		if len(rows) == 0 {
			t.Fatal(category)
		}
		for _, tmpl := range rows {
			d := NewBotDraft{}
			d.useTemplate(tmpl)
			req, problem := d.request(nil)
			if problem != "" || req.Params()["templateId"] != tmpl.ID || Picture(req.Avatar) == nil || seen[tmpl.ID] || len(req.Schedules) != len(tmpl.Schedules) {
				t.Fatal(tmpl.ID, problem)
			}
			seen[tmpl.ID] = true
		}
	}
	if len(seen) != 24 || len(seen) != len(bottemplates.Catalog) {
		t.Fatal(len(seen))
	}
	b := templateBrowser{query: "  EMAIL digest "}
	if got := b.matches(); len(got) != 1 || got[0].ID != "email-digest" {
		t.Fatal(got)
	}
	d := NewBotDraft{}
	d.useTemplate(bottemplates.Find("email-digest"))
	d.WithSchedules[0] = false
	r, _ := d.request(nil)
	if len(r.Schedules) != 1 || r.Schedules[0].RRule != "0 14 * * 1-5" {
		t.Fatal(r)
	}
	d.useTemplate(bottemplates.Find("pr-review"))
	d.WithSkill = false
	r, _ = d.request(nil)
	if r.Params()["omitSkill"] != true || len(r.Schedules) != 0 {
		t.Fatal(r)
	}
}

func TestNewBotInventoryAndRescan(t *testing.T) {
	inventory := []orcarpc.InstalledAgent{{ID: "claude"}, {ID: "codex"}, {ID: "gemini"}, {ID: "opencode"}, {ID: "amp"}, {ID: "omp"}, {ID: "antigravity"}, {ID: "pi"}}
	others := OtherInstalledAgents(inventory)
	if strings.Join(others, ",") != "Gemini CLI,OpenCode,Amp" {
		t.Fatal(others)
	}
	s := NewState()
	s.StartNewBot()
	scans := 0
	cb := Callbacks{Palette: theme.Dark, OtherAgents: func() []string { return others }, OnRescan: func() { scans++ }}
	tt := ui.NewTester(func() { RenderNewBot(s, cb, func() map[string]bool { return map[string]bool{"omp": true} }) }, 780, 680)
	tt.Frame()
	if agents[s.NewBot.Agent] != "omp" {
		t.Fatal(s.NewBot.Agent)
	}
	if err := tt.Click("Rescan agents"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if scans != 1 {
		t.Fatal(scans)
	}
	checkReactive(t, tt)
}

func TestChatAgentsKeepsHostOrderAndAvailability(t *testing.T) {
	installed := false
	host := []orcarpc.RegisteredAgent{{Agent: "codex"}, {Agent: "pi"}, {Agent: "omp"}, {Agent: "gemini"}, {Agent: "claude", Available: &installed}}
	got := ChatAgents(host)
	if len(got) != 4 || got[0].Key() != "codex" || got[1].Key() != "pi" || got[2].Key() != "omp" || got[3].Key() != "claude" || got[3].Runnable() {
		t.Fatalf("bot picker changed host inventory or lost status: %+v", got)
	}
}
