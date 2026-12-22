package bots

import (
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func rightPanelTester(t *testing.T, b Bot, width int, cb Callbacks) (*State, *ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &Detail{}
	cb.Palette = theme.Dark
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderRightPanel(c, s, b, cb) })
	}, width, 700)
	tt.Frame()
	tt.Frame()
	return s, tt, func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
}

func TestRightPanelConnectorsTabShowsWhatOrcadReports(t *testing.T) {
	var st ConnectorStatus
	if err := json.Unmarshal([]byte(`{"services":[{"source":"discord","signedIn":true,"wakes":true,"detail":"as scout-bot; connected"},{"source":"github","signedIn":true,"wakes":false,"detail":"as @octo; events are polled"}],"connectors":[{"kind":"discord","instance":"200000000000000001","place":"Team","state":"on"},{"kind":"webhooks","instance":"wh_1","place":"Deploys","state":"live"}]}`), &st); err != nil {
		t.Fatal(err)
	}
	loads := 0
	b := Bot{ID: "b", Name: "Scout", Agent: "claude"}
	s, tt, click := rightPanelTester(t, b, 380, Callbacks{LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) { loads++; done(st, nil) }})
	click("Bot Connectors")
	for _, want := range []string{"Discord", "Listening", "Team · on", "GitHub", "Signed in as @octo", "Webhooks", "1 webhook", "Deploys · live"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %v", want, tt.Texts())
		}
	}
	if loads != 1 {
		t.Errorf("the tab read the connectors %d times", loads)
	}
	click("Manage connectors")
	if s.Panel.tab != panelHome || !s.Panel.settings || s.Panel.prefs.page != "Connectors" {
		t.Fatalf("Manage connectors did not open the Connectors settings: tab=%d settings=%v page=%q", s.Panel.tab, s.Panel.settings, s.Panel.prefs.page)
	}
}

func TestRightPanelConnectorsTabSaysWhenNothingIsConnected(t *testing.T) {
	var st ConnectorStatus
	_ = json.Unmarshal([]byte(`{"services":[{"source":"discord","signedIn":false},{"source":"github","signedIn":false}],"connectors":[]}`), &st)
	_, tt, click := rightPanelTester(t, Bot{ID: "b", Name: "Scout"}, 380, Callbacks{LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) { done(st, nil) }})
	click("Bot Connectors")
	for _, want := range []string{"Not connected", "Not signed in to GitHub CLI", "None yet"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %v", want, tt.Texts())
		}
	}
}

func TestRightPanelPeopleListsAddsAndRemovesWithoutLosingOthers(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude", Members: []Member{
		{ID: "12345", Name: "octo", Source: "github"},
		{ID: "400000000000000001", Name: "Dana", Source: "discord"},
		{ID: "&500000000000000001", Name: "Maintainers", Source: "discord"},
	}}
	var saved [][]Member
	s, tt, click := rightPanelTester(t, b, 380, Callbacks{OnMembers: func(_ Bot, list []Member) { saved = append(saved, list) }})
	click("Bot People")
	for _, want := range []string{"Dana", "Maintainers", "Discord role", "octo", "GitHub"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %v", want, tt.Texts())
		}
	}
	click("Remove")
	if len(saved) != 1 || len(saved[0]) != 2 || saved[0][0].Name != "Dana" {
		t.Fatalf("removing the first person: %+v", saved)
	}
	// A GitHub person is added by login alone: orcad looks up their id.
	click("Add from GitHub")
	click("Person id from GitHub")
	tt.Type("@hubot")
	tt.Frame()
	click("Add person")
	last := saved[len(saved)-1]
	if got := last[len(last)-1]; got.Source != "github" || got.ID != "hubot" || len(last) != 4 {
		t.Fatalf("adding a GitHub login: %+v", last)
	}
	// Someone already on the list is not added twice.
	s.Panel.people = peopleDraft{source: 0, id: "400000000000000001", name: "Dana again"}
	tt.Frame()
	before := len(saved)
	if err := tt.Click("Add person"); err == nil && len(saved) != before {
		t.Fatal("a person already listed was added again")
	}
}

func TestRightPanelPeopleIsReadOnlyAwayFromTheOwnersApp(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Members: []Member{{ID: "400000000000000001", Name: "Dana", Source: "discord"}}}
	var saved int
	s, tt, click := rightPanelTester(t, b, 380, Callbacks{OnMembers: func(Bot, []Member) { saved++ }})
	s.IsDesktop = false
	click("Bot People")
	if !tt.HasText("Dana") || tt.HasText("Add person") {
		t.Fatalf("a non-owner window offers to add people: %v", tt.Texts())
	}
	if err := tt.Click("Remove"); err == nil && saved != 0 {
		t.Fatal("a non-owner window removed someone")
	}
}

func TestRightPanelTabsKeepTheirNamesWhenThePaneIsNarrow(t *testing.T) {
	_, tt, _ := rightPanelTester(t, Bot{ID: "b", Name: "Scout"}, 280, Callbacks{})
	for _, name := range []string{"Bot Home", "Bot Connectors", "Bot Chats", "Bot People", "Bot Files"} {
		if !tt.HasText(name) {
			t.Errorf("no %s tab at 280px: %v", name, tt.Texts())
		}
	}
	if tt.HasText("Connectors") && !tt.HasText("Bot Connectors") {
		t.Error("a narrow pane still spends its width on labels")
	}
}

func TestRightPanelConnectorRowOpensConnectorsSettings(t *testing.T) {
	var st ConnectorStatus
	_ = json.Unmarshal([]byte(`{"services":[{"source":"discord","signedIn":false},{"source":"github","signedIn":false}],"connectors":[]}`), &st)
	s, _, click := rightPanelTester(t, Bot{ID: "b", Name: "Scout"}, 380, Callbacks{LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) { done(st, nil) }})
	click("Bot Connectors")
	click("Discord")
	if s.Panel.tab != panelHome || !s.Panel.settings || s.Panel.prefs.page != "Connectors" {
		t.Fatalf("the Discord row did not open the Connectors settings: tab=%d settings=%v page=%q", s.Panel.tab, s.Panel.settings, s.Panel.prefs.page)
	}
}

func TestOpeningSettingsWarmsTheAgentList(t *testing.T) {
	asked := 0
	s, _, _ := rightPanelTester(t, Bot{ID: "b", Name: "Scout"}, 380, Callbacks{SettingsAgents: func() map[string]bool { asked++; return nil }})
	if asked != 0 {
		t.Fatalf("the agent list was read before Settings opened: %d", asked)
	}
	s.Panel.openPreferences(Bot{ID: "b", Name: "Scout"}, "")
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).Fill().Children(func() {
			renderRightPanel(c, s, Bot{ID: "b", Name: "Scout"}, Callbacks{Palette: theme.Dark, SettingsAgents: func() map[string]bool { asked++; return nil }})
		})
	}, 380, 700)
	tt.Frame()
	if asked == 0 {
		t.Fatal("opening Settings did not start reading the agent list, so Generate a picture appears late")
	}
}
