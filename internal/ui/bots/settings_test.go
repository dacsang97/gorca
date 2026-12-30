package bots

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestBotSettingsPanel(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "b", "name": "Alpha", "agent": "claude", "folderWorkspaceId": "ws1", "tidyUp": map[string]any{"on": true, "every": "week", "at": "21:15"}})
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "")
	var paused, enabled bool
	var every, at, mode, agent, upkeepAgent string
	cb := Callbacks{
		Palette: theme.Dark, OnPause: func(_ Bot, v bool) { paused = v },
		OnTidyUp:       func(_ Bot, v bool, e, a string) { enabled, every, at = v, e, a },
		OnUpkeepNow:    func(b Bot) { upkeepAgent = b.Agent },
		OnSetPermMode:  func(_ Bot, v string) { mode = v },
		SettingsAgents: func() map[string]bool { return map[string]bool{"claude": true, "omp": true} },
		OnSetAgent:     func(_ Bot, v string) { agent = v },
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			newView(s, cb).about(func() Bot { return b }).settings()
		})
	}, 280, 1100)
	tt.Frame()
	click := clicker(t, tt)
	click("Open Connectors")
	tt.Key(0, ui.KeyEscape)
	settle(tt)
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
	settle(tt)
	click("Permissions")
	click("Approve for me")
	if mode != "auto" || s.Panel.prefs.page != "" {
		t.Fatal(mode, s.Panel.prefs.page)
	}
	click("Open Agent and model")
	if !tt.HasText("Unavailable on this computer") {
		t.Fatal(tt.Texts())
	}
	click("Oh My Pi")
	if agent != "omp" {
		t.Fatal(agent)
	}
	b = BotFromRecord(map[string]any{"id": "b", "agent": "codex", "lookAroundSupported": false, "lookAroundWhy": "Codex can’t look around yet."})
	s.Rev.Touch()
	tt.Frame()
	// A bot that can't look around can still run tool-free memory upkeep.
	if !tt.HasText("Memory upkeep") || !tt.HasText("Look around") || !tt.HasText("Not available for Codex") {
		t.Fatal(tt.Texts())
	}
	click("Configure Memory upkeep")
	click("Run now")
	if upkeepAgent != "codex" {
		t.Fatalf("ran upkeep for %q instead of Codex", upkeepAgent)
	}
	checkReactive(t, tt)
}

// The models a host lists come in after the page opens, and are picked from on it.
func TestBotSettingsPicksAModel(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "b", "name": "Alpha", "agent": "claude", "folderWorkspaceId": "ws1"})
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "")
	models := tabstrip.LauncherModels{Status: uikit.ModelsLoading}
	cb := Callbacks{
		Palette:     theme.Dark,
		AgentModels: func(string, string) tabstrip.LauncherModels { return models },
		OnSetBotSetup: func(b Bot, agent string, launch *BotLaunch) {
			b.Agent, b.Launch = agent, BotLaunch{}
			if launch != nil {
				b.Launch = *launch
			}
			s.SetBots([]Bot{b})
		},
	}
	tt := mountBot(t, s, cb, "b", func(v *view) { v.settings() }, 280, 1100)
	click := clicker(t, tt)
	click("Open Agent and model")

	models = tabstrip.LauncherModels{Models: []tabstrip.LauncherModel{
		{ID: "opus", Label: "Opus", IsDefault: true, SupportsFast: true, Efforts: []tabstrip.LauncherEffort{{Value: "low", Label: "Low"}, {Value: "high", Label: "High"}}},
		{ID: "sonnet", Label: "Sonnet"},
		{ID: "haiku", Label: "Haiku"},
		{ID: "x/one", Label: "One"},
		{ID: "x/two", Label: "Two"},
	}}
	s.Rev.Touch()
	settle(tt)
	click("Fast mode")
	if !s.byID("b").Launch.Fast {
		t.Fatal("the Fast switch did not take")
	}
	click("Sonnet")
	if got := s.byID("b").Launch; got != (BotLaunch{Model: "sonnet"}) {
		t.Fatalf("launch = %+v", got)
	}
	click("Use chat defaults")
	if got := s.byID("b").Launch; !got.Empty() {
		t.Fatalf("launch = %+v", got)
	}

	models = tabstrip.LauncherModels{Status: uikit.ModelsFailed}
	s.Rev.Touch()
	settle(tt)
	if tt.HasExactText("Sonnet") {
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
	var renderedHook string
	var renderedNotice bool
	cb := Callbacks{
		Palette: theme.Dark,
		RenderCloudWebhooksNotice: func() {
			renderedNotice = true
			ui.Text("Orca Cloud notice").Style()
		},
		RenderCloudWebhook: func(id string) {
			renderedHook = id
			ui.Text("Cloud URL for " + id).Style()
		},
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
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			newView(s, cb).about(func() Bot { return b }).settings()
		})
	}, 280, 900)
	click := clicker(t, tt)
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
	if !renderedNotice || renderedHook != "wh_123" || !tt.HasText("Cloud URL for wh_123") || !tt.HasText("Deploy") || !tt.HasText("Signed in as @owner.") {
		t.Fatal(tt.Texts())
	}
	if tt.HasText("Show key") || tt.HasText("New key") || tt.HasText("Local listener") {
		t.Fatal("local listener controls should not be shown:", tt.Texts())
	}
	click("Deploy")
	if tt.HasText("Cloud URL for wh_123") {
		t.Fatal("collapsed webhook still shows its cloud controls")
	}
	click("Deploy")
	if !tt.HasText("Cloud URL for wh_123") {
		t.Fatal("re-expanded webhook did not show cloud controls")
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
		s.Rev.Touch()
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
	checkReactive(t, tt)
}

func TestBotWebhookDetailsAndRecentCalls(t *testing.T) {
	b := Bot{ID: "alpha", Name: "Alpha"}
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &Detail{
		Hooks: []Hook{{
			HookID:         "wh_123",
			AutomationName: "GOrca PR Hook",
			State:          "live",
			ResultsTo:      "chat",
			Filters:        map[string]any{"textContains": "pull_request"},
			LastCall:       &HookLastCall{At: 1700000000000, State: "started", SignatureValid: true},
		}},
	}
	s.Panel.openPreferences(b, "Connectors")
	var finishCalls func([]HookCall, error)
	cb := Callbacks{
		Palette: theme.Dark,
		LoadConnectors: func(_ Bot, _ bool, done func(ConnectorStatus, error)) {
			done(ConnectorStatus{Connectors: []connectorSummary{{Kind: "webhooks", Instance: "wh_123", Place: "GOrca PR Hook", State: "live"}}}, nil)
		},
		LoadWebhookCalls: func(_ Bot, hookID string, done func([]HookCall, error)) {
			if hookID != "wh_123" {
				t.Fatalf("unexpected hookID %q", hookID)
			}
			finishCalls = done
		},
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			newView(s, cb).about(func() Bot { return b }).settings()
		})
	}, 320, 900)
	tt.Frame()
	if finishCalls == nil {
		t.Fatal("expected LoadWebhookCalls to be invoked for expanded hook")
	}
	if !tt.HasText("Checks") || !tt.HasText("Starts") || !tt.HasText("Only when") || !tt.HasText("contains pull_request") {
		t.Fatalf("missing webhook metadata rows: %v", tt.Texts())
	}
	calls := make([]HookCall, 0, 6)
	for i := range 6 {
		calls = append(calls, HookCall{
			Kind:       "call",
			CallID:     string(rune('a' + i)),
			ReceivedAt: 1700000000000,
			State:      "started",
			Sample:     i == 0,
		})
	}
	finishCalls(calls, nil)
	tt.Frame()
	if !tt.HasText("Recent calls (6)") || !tt.HasText("Show all") || !tt.HasText("sample") {
		t.Fatalf("missing recent calls UI: %v", tt.Texts())
	}
	clicker(t, tt)("Show all")
	if !tt.HasText("Show fewer") {
		t.Fatalf("expected Show fewer after expanding calls: %v", tt.Texts())
	}
	checkReactive(t, tt)
}

// A bot with a chat is moved to another agent only after a question, unless the owner turned it off.
func TestBotAgentSwitchAsksUnlessTurnedOff(t *testing.T) {
	for _, skip := range []bool{false, true} {
		b := BotFromRecord(map[string]any{"id": "b", "name": "Alpha", "agent": "claude", "folderWorkspaceId": "ws1", "chatSessionId": "home"})
		s := NewState()
		s.SetBots([]Bot{b})
		s.Panel.openPreferences(b, "")
		agent := ""
		tt := mountBot(t, s, Callbacks{
			Palette: theme.Dark, SkipAgentSwitchConfirm: func() bool { return skip },
			OnSetBotSetup: func(_ Bot, to string, _ *BotLaunch) { agent = to },
		}, "b", func(v *view) { v.settings() }, 280, 1100)
		click := clicker(t, tt)
		click("Open Agent and model")
		click("Codex")
		if asked := tt.HasText("Switch agent"); asked == skip || (agent == "codex") != skip {
			t.Fatalf("skip %v: asked %v, switched to %q", skip, asked, agent)
		}
	}
}
