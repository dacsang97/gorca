package bots

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotSettingsPanel(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "b", "name": "Alpha", "agent": "claude", "folderWorkspaceId": "ws1", "tidyUp": map[string]any{"on": true, "every": "week", "at": "21:15"}})
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "")
	var paused, enabled bool
	var every, at, mode, agent string
	cb := Callbacks{
		Palette: theme.Dark, OnPause: func(_ Bot, v bool) { paused = v },
		OnTidyUp:       func(_ Bot, v bool, e, a string) { enabled, every, at = v, e, a },
		OnSetPermMode:  func(_ Bot, v string) { mode = v },
		SettingsAgents: func() map[string]bool { return map[string]bool{"claude": true, "omp": true} },
		OnSetAgent:     func(_ Bot, v string) { agent = v },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Background(cb.Palette.BgSidebar).Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 280, 1100)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("Open Connectors")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click("Toggle Active")
	if !paused {
		t.Fatal("turning off Active should pause the bot")
	}
	click("Toggle Memory upkeep")
	if enabled || every != "week" || at != "21:15" {
		t.Fatal(enabled, every, at)
	}
	click("Configure Memory upkeep")
	click("Nightly")
	if !enabled || every != "night" || at != "21:15" {
		t.Fatal(enabled, every, at)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	click("Permissions")
	click("Plan")
	if mode != "plan" || s.Panel.prefs.page != "" {
		t.Fatal(mode, s.Panel.prefs.page)
	}
	click("Open Agent")
	if !tt.HasText("Unavailable on this computer") {
		t.Fatal(tt.Texts())
	}
	click("Oh My Pi")
	if agent != "omp" {
		t.Fatal(agent)
	}
	b = BotFromRecord(map[string]any{"id": "b", "agent": "codex"})
	tt.Frame()
	if tt.HasText("Memory upkeep") || tt.HasText("Look around") {
		t.Fatal(tt.Texts())
	}
}

func TestBotScheduleDefaults(t *testing.T) {
	b := BotFromRecord(map[string]any{"agent": "claude"})
	if !b.TidyUpOn || b.TidyEvery != "night" || b.TidyAt != "03:00" || b.LookAroundOn || !b.WeekdaysOnly || b.LookAroundAt != "every-4h" {
		t.Fatalf("unexpected default schedule: %+v", b)
	}
}

func TestBotConnectorSettings(t *testing.T) {
	b := Bot{ID: "alpha", Name: "Alpha"}
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "Connectors")
	var finish func(ConnectorStatus, error)
	var refreshed bool
	var created string
	cb := Callbacks{
		Palette: theme.Dark,
		LoadConnectors: func(bot Bot, refresh bool, done func(ConnectorStatus, error)) {
			if bot.ID != b.ID {
				t.Fatal(bot.ID)
			}
			refreshed, finish = refresh, done
		},
		OnAddConnector: func(bot Bot, name, prompt, trigger string, done func()) {
			if bot.ID != b.ID || name != "Review" || prompt != "Summarize" {
				t.Fatal(bot.ID, name, prompt)
			}
			created = trigger
			done()
		},
		OnTab: func(tab int) { s.Tab = tab },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 280, 900)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	tt.Frame()
	if !tt.HasText("Checking connectors…") || refreshed {
		t.Fatal(tt.Texts())
	}
	finish(ConnectorStatus{}, errors.New("offline"))
	tt.Frame()
	click("Retry")
	if !refreshed {
		t.Fatal("retry reused cached login")
	}
	var status ConnectorStatus
	if err := json.Unmarshal([]byte(`{"services":[{"source":"github","signedIn":true,"detail":"as @owner"}],"connectors":[{"kind":"webhooks","instance":"wh_123","place":"Deploy","state":"live"}]}`), &status); err != nil {
		t.Fatal(err)
	}
	finish(status, nil)
	tt.Frame()
	if !tt.HasText("Show key") || !tt.HasText("Deploy") || !tt.HasText("Local") || !tt.HasText("live") || !tt.HasText("Signed in as @owner.") {
		t.Fatal(tt.Texts())
	}
	if _, ok := tt.Find("New key"); !ok {
		t.Fatal("missing local rotation", tt.Texts())
	}
	click("Deploy")
	if tt.HasText("Show key") {
		t.Fatal("collapsed webhook still shows its key controls")
	}
	click("Deploy")
	click("Local listener")
	if s.Tab == TabApprovals || s.Panel.prefs.page != "Connectors" || !tt.HasText("Listener address") {
		t.Fatal(tt.Texts())
	}
	click("Manage automations")
	if s.Tab != TabSchedules {
		t.Fatal(s.Tab)
	}
	for _, tc := range []struct{ button, trigger string }{{"Watch pull requests", "github.pr_opened in=owner/repo"}, {"Add webhook", "webhook.call"}} {
		if tc.button == "Watch pull requests" {
			click("GitHub")
		}
		click(tc.button)
		d := s.Panel.prefs.connectors
		d.name, d.prompt = "Review", "Summarize"
		if d.kind == "GitHub" {
			d.repo = "owner/repo from=me"
			if d.trigger() != "" {
				t.Fatal("accepted extra filters")
			}
			d.repo = "owner/repo"
		}
		tt.Frame()
		click("Create")
		if created != tc.trigger || !d.loading {
			t.Fatal(created, d.loading)
		}
		finish(status, nil)
		tt.Frame()
	}
	click("Refresh")
	status.Services[0].SignedIn = false
	finish(status, nil)
	tt.Frame()
	if !refreshed || tt.HasText("Watch pull requests") || !tt.HasText("Add webhook") {
		t.Fatal(tt.Texts())
	}
}
