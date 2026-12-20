package bots

import (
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
