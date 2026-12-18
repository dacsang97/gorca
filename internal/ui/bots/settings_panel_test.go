package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type panelCalls struct {
	pause  []bool
	notif  []string
	agent  []string
	tab    []int
	shared int
}

func panelFixture(width, height int) (*State, *panelCalls, *ui.Tester) {
	s := phase2State()
	s.SetBots([]Bot{{
		ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", Specialty: "Keeps the repo tidy.",
		HomePath: "/tmp/bots/alpha", ItemsStale: "7", Notifications: map[string]bool{"needsPermission": true},
	}})
	s.SelectedID, s.Tab = "b1", TabChat
	calls := &panelCalls{}
	cb := Callbacks{
		Palette:        theme.Dark,
		OnPause:        func(_ Bot, paused bool) { calls.pause = append(calls.pause, paused) },
		OnNotification: func(_ Bot, key string, on bool) { calls.notif = append(calls.notif, key) },
		OnSetAgent:     func(_ Bot, agent string) { calls.agent = append(calls.agent, agent) },
		OnTab:          func(tab int) { calls.tab = append(calls.tab, tab); s.Tab = tab },
		OnPrepareShare: func(Bot) { calls.shared++ },
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, width, height)
	tester.Frame()
	return s, calls, tester
}

func TestSettingsPanelDefaultsOpenWithGroupedRows(t *testing.T) {
	_, calls, tester := panelFixture(1440, 900)
	texts := textsOf(tester)
	for _, want := range []string{
		"Agent", "Permission mode", "Active", "Computer", "Project", "alpha", "Memory upkeep", "Look around",
		"Items stale after", "Soul and memory", "Soul", "Memory", "Access", "Connectors", "Who can ask", "Tools",
		"Skills", "Sharing", "Notifications", "When it needs your permission", "When it finishes", "When it could not finish",
		"Keeps the repo tidy.",
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("panel missing %q:\n%s", want, texts)
		}
	}
	if len(calls.pause)+len(calls.notif)+len(calls.agent) != 0 {
		t.Fatalf("rendering wrote: %+v", calls)
	}
}

func TestSettingsPanelToggleHidesAndShows(t *testing.T) {
	s, _, tester := panelFixture(1440, 900)
	if err := tester.Click("Hide settings panel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.SettingsPanelClosed || strings.Contains(textsOf(tester), "Who can ask") {
		t.Fatalf("panel still shown after hide:\n%s", textsOf(tester))
	}
	if err := tester.Click("Show settings panel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.SettingsPanelClosed || !strings.Contains(textsOf(tester), "Who can ask") {
		t.Fatal("panel did not return")
	}
}

func TestSettingsPanelDrillInAndWritesOnlyOnClick(t *testing.T) {
	s, calls, tester := panelFixture(1440, 900)
	if err := tester.Click("Agent settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "agent" {
		t.Fatalf("section = %q", s.PanelSection)
	}
	texts := textsOf(tester)
	if !strings.Contains(texts, "Back to settings") && !strings.Contains(texts, "Agent") {
		t.Fatalf("no drill-in view:\n%s", texts)
	}
	if len(calls.agent) != 0 {
		t.Fatalf("drill-in wrote: %+v", calls.agent)
	}
	if err := tester.Click("Back to settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "" {
		t.Fatal("back did not return to the overview")
	}
	// Toggles write once, on click: Active and a notification.
	if err := tester.Click("Toggle Active"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls.pause) != 1 || !calls.pause[0] {
		t.Fatalf("pause calls = %v (turning Active off pauses)", calls.pause)
	}
	if err := tester.Click("Toggle When it finishes"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls.notif) != 1 || calls.notif[0] != "taskComplete" {
		t.Fatalf("notif calls = %v", calls.notif)
	}
	// Soul drill-in reuses the SOUL panel.
	if err := tester.Click("Soul settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "soul" {
		t.Fatalf("section = %q", s.PanelSection)
	}
}

func TestSettingsPanelHiddenOnSettingsTabAndNarrowWindows(t *testing.T) {
	s, calls, tester := panelFixture(1440, 900)
	s.Tab = TabSettings
	tester.Frame()
	if strings.Contains(textsOf(tester), "Soul and memory") {
		t.Fatal("panel should not double up with the Settings tab")
	}
	// Narrow: no panel beside the chat; the header button opens the Settings tab.
	s2, calls2, narrow := panelFixture(1000, 800)
	if strings.Contains(textsOf(narrow), "Soul and memory") {
		t.Fatal("panel drawn in a narrow window")
	}
	if err := narrow.Click("Open settings"); err != nil {
		t.Fatal(err)
	}
	narrow.Frame()
	if len(calls2.tab) != 1 || calls2.tab[0] != TabSettings || s2.Tab != TabSettings {
		t.Fatalf("narrow toggle tab calls = %v", calls2.tab)
	}
	_ = calls
}
