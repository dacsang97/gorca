package settings

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func botsFixture() *BotsStatus {
	return &BotsStatus{Machines: []BotsMachine{
		{
			Name: "Local Mac", Enabled: true, Cleanup: new(false),
			Bots: []BotSummary{{ID: "nazz", Name: "nazz", Detail: "OMP · Active"}, {ID: "scout", Name: "Scout", Detail: "Claude Code · Paused"}},
			Connectors: []BotConnector{
				{Kind: "discord", Name: "Discord", State: "Listening", Detail: "Scout", BotID: "scout", Live: true},
				{Kind: "github", Name: "GitHub", State: "Not signed in", BotID: "nazz"},
				{Kind: "webhooks", Name: "Webhooks", State: "None yet", BotID: "nazz"},
			},
		},
		{ID: "studio", Name: "Studio", Enabled: false},
		{ID: "desk", Name: "Desk", Failed: true},
	}}
}

func botsTester(t *testing.T, s *State, cb Callbacks) (*ui.Tester, func(string)) {
	s.ActiveTab = TabBots
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{Connected: true} }, theme.Colors, cb)
	}, 1000, 1100)
	tester.Frame()
	return tester, func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v: %v", err, tester.Texts())
		}
		tester.Frame()
	}
}

func TestBotItemKeysRecordConflictAndReset(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabKeybindings
	defaults := s.BotItemKeys
	changes := 0
	tt := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{} }, theme.Colors, Callbacks{
			OnBotItemKeys: func(keys bots.ItemKeys) { changes++ },
		})
	}, 1000, 1100)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("Next item shortcut")
	tt.Key(ui.Cmd|ui.Alt, ui.KeyUp)
	tt.Frame()
	if changes != 0 || s.BotItemKeys != defaults {
		t.Fatal("accepted the previous item shortcut for next")
	}
	tt.Key(ui.Cmd, ui.KeyJ)
	tt.Frame()
	if changes != 1 || s.BotItemKeys[bots.ItemNext] != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyJ}) {
		t.Fatalf("recording did not apply: %v", s.BotItemKeys)
	}
	click("Reset bot shortcuts")
	if changes != 2 || s.BotItemKeys != defaults {
		t.Fatal("reset did not restore the defaults")
	}
}

func TestBotWorkDefaultsByMachine(t *testing.T) {
	s := NewState()
	s.Bots = botsFixture()
	m := &s.Bots.Machines[1]
	m.Enabled, m.CodeWork, m.Questions = true, "workers", "chat"
	s.BotWorkTarget = BotsBusyKey("studio", BotsQuestionsSwitch)
	var changed []string
	tt, click := botsTester(t, s, Callbacks{
		OnSetBotWorkers: func(id string, on bool) {
			if !on {
				changed = append(changed, id+":self")
			}
		},
		OnSetBotQuestions: func(id string, on bool) {
			if on {
				changed = append(changed, id+":needs-you")
			}
		},
	})
	saveSettingsSnapshot(t, "work-defaults", tt)
	click("Use worker agents on Studio")
	click("Track tasks and questions on Studio")
	if !slices.Equal(changed, []string{"studio:self", "studio:needs-you"}) || slices.Contains(tt.Texts(), "Use worker agents") {
		t.Fatal(changed, tt.Texts())
	}
}

func TestBotsPageSwitchesAskForWhatTheyName(t *testing.T) {
	s := NewState()
	s.Bots = botsFixture()
	var asked []string
	said := func(what string) func(string, bool) {
		return func(id string, on bool) {
			if on {
				asked = append(asked, what+":"+id+":on")
			} else {
				asked = append(asked, what+":"+id+":off")
			}
		}
	}
	tester, click := botsTester(t, s, Callbacks{
		OnSetBots: said("bots"), OnSetBotCleanup: said("cleanup"),
		OnAskBotAgentSwitch: func(ask bool) { s.AskBotAgentSwitch = ask },
		OnRefreshBots:       func() { asked = append(asked, "refresh") },
	})
	saveSettingsSnapshot(t, "settings-bots", tester)
	click("Enable bots")
	click("Enable bots on Studio")
	click("Delete finished bot workspaces")
	click("Ask before switching a bot’s agent")
	click("Retry Desk")
	if want := []string{"bots::off", "bots:studio:on", "cleanup::on", "refresh"}; !slices.Equal(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
	if s.AskBotAgentSwitch {
		t.Fatal("the agent switch question stayed on")
	}
	// A machine whose runtime cannot clean up offers no switch that would do nothing.
	if tester.HasText("Delete finished bot workspaces on Studio") {
		t.Fatal("cleanup is offered where it does not exist")
	}
}

func TestBotsPageOpensABotAndAConnector(t *testing.T) {
	s := NewState()
	s.Bots = botsFixture()
	var opened []string
	tester, click := botsTester(t, s, Callbacks{OnOpenBot: func(machine, bot string, connectors bool) {
		if connectors {
			bot += "/connectors"
		}
		opened = append(opened, machine+":"+bot)
	}})
	click("nazz")
	click("Discord")
	if want := []string{":nazz", ":scout/connectors"}; !slices.Equal(opened, want) {
		t.Fatalf("opened %v, want %v", opened, want)
	}
	click("Local Mac")
	if tester.HasText("OMP · Active") {
		t.Fatal("a folded machine still shows its bots")
	}
}

func TestBotsPageHidesBotsWhileOffButKeepsCleanup(t *testing.T) {
	s := NewState()
	s.Bots = botsFixture()
	s.Bots.Machines[0].Enabled = false
	tester, _ := botsTester(t, s, Callbacks{})
	if tester.HasText("nazz") || tester.HasText("Ask before switching a bot’s agent") || !tester.HasText("Delete finished bot workspaces") {
		t.Fatal(tester.Texts())
	}
	s.Bots = nil
	refresh(s, tester)
	if !tester.HasText("Loading bots…") {
		t.Fatal(tester.Texts())
	}
	s.BotsFailed = true
	refresh(s, tester)
	if !tester.HasText("Couldn’t read bots") {
		t.Fatal(tester.Texts())
	}
}
