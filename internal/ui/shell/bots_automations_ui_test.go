package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestAutomationsTabPauseHistoryPrecheckAllAndResults(t *testing.T) {
	s := phase7BotsState()
	next := time.Now().Add(time.Hour)
	s.Details["b1"].Automations = []bots.Automation{
		{ID: "a1", Name: "Morning brief", Prompt: "Summarize PRs", Enabled: true, RRule: "FREQ=DAILY", NextRunAt: next.UnixMilli(), RunsIn: "new", ResultsTo: "chat", BotID: "b1", IsBot: true},
		{ID: "a2", Name: "Evening wrap", Enabled: false, RunsIn: "chat", ResultsTo: "none", BotID: "b1", IsBot: true},
	}
	s.Details["b2"].Automations = []bots.Automation{{ID: "a3", Name: "Beta sweep", Enabled: true, BotID: "b2", IsBot: true, ResultsTo: "chat"}}
	s.OpenAutomation("b1", "a1")

	var calls []string
	cb := bots.Callbacks{
		Palette: theme.Dark,
		OnAutomationToggle: func(_ bots.Bot, a bots.Automation, enabled bool) {
			calls = append(calls, "toggle:"+a.ID+":"+map[bool]string{true: "on", false: "off"}[enabled])
		},
		OnAutomationRuns: func(_ bots.Bot, a bots.Automation) { calls = append(calls, "runs:"+a.ID) },
		OnSetPrecheck: func(_ bots.Bot, a bots.Automation, command string) {
			calls = append(calls, "precheck:"+a.ID+":"+command)
		},
	}
	tester, texts := renderBotsPhase7(t, s, cb)
	tester.Frame()
	all := texts()
	for _, want := range []string{
		"Automations", "Set one up in chat", "Morning brief", "From chat", "Next run", "New chat · results in chat",
		"FREQ=DAILY", "Pause", "Resume", "Run history", "Evening wrap", "results nowhere", "This bot", "All automations",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("automations tab missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "Beta sweep") {
		t.Fatalf("per-bot list showed another bot's automation:\n%s", all)
	}
	if len(calls) != 0 {
		t.Fatalf("render fired callbacks: %v", calls)
	}
	if err := tester.Click("Pause"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Run history"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	s.PrecheckDrafts["a1"] = "test -f ready"
	tester.Frame()
	if err := tester.Click("Set precheck"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls) < 3 || calls[0] != "toggle:a1:off" || calls[1] != "runs:a1" || calls[2] != "precheck:a1:test -f ready" {
		t.Fatalf("callbacks: %v", calls)
	}
	// Injected run history renders statuses and errors.
	s.Details["b1"].AutomationRuns = map[string][]bots.AutomationRun{"a1": {
		{ID: "r1", Status: "completed", ScheduledFor: next.UnixMilli()},
		{ID: "r2", Status: "failed", Error: "precheck failed"},
	}}
	tester.Frame()
	if got := texts(); !strings.Contains(got, "completed") || !strings.Contains(got, "precheck failed") {
		t.Fatalf("run history not drawn:\n%s", got)
	}
	// All automations lists every bot's entries.
	if err := tester.Click("All automations"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := texts(); !strings.Contains(got, "Beta sweep") {
		t.Fatalf("all automations missing Beta sweep:\n%s", got)
	}
}

func TestChatRunCardDeepLinksToAutomation(t *testing.T) {
	s := phase7BotsState()
	s.Tab = bots.TabChat
	s.Details["b1"].ChatTree = bots.ChatTree{Chats: []bots.ChatTreeChat{{
		ChatID: "sess_1", Title: "Automation run", Origin: "automation",
		Run: map[string]any{"runId": "r1", "status": "failed", "automationId": "a1"},
	}}}
	var opened []string
	tester := ui.NewTester(func(c *ui.Context) {
		bots.Render(c, s, bots.Callbacks{Palette: theme.Dark, OnOpenAutomation: func(_ bots.Bot, id string) {
			opened = append(opened, id)
			s.OpenAutomation("b1", id)
		}})
	}, 1280, 1600)
	tester.Frame()
	if err := tester.Click("Open automation"); err != nil {
		t.Fatalf("Click(Open automation): %v", err)
	}
	if len(opened) != 1 || opened[0] != "a1" {
		t.Fatalf("opened: %v", opened)
	}
	if s.Tab != bots.TabAutomations || s.FocusAutomationID != "a1" {
		t.Fatalf("deep link state: tab=%d focus=%q", s.Tab, s.FocusAutomationID)
	}
}
