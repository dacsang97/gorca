package shell

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestPerBotSettingsNotificationsLookAroundToolsAndModel(t *testing.T) {
	s := phase7BotsState()
	s.Bots[0].Notifications = map[string]bool{"needsPermission": true, "taskComplete": true, "couldNotFinish": true}
	s.Bots[0].LookAroundOn = true
	s.Bots[0].LookAroundEvery = "every-4h"
	s.Bots[0].LookAroundWeekdaysOnly = true
	s.Bots[0].Model = "stored-model"
	s.Bots[0].UsageStop = &bots.UsageStop{Agent: "claude"}
	s.Tab = bots.TabSettings
	d := s.Details["b1"]
	d.UpNext = &bots.UpNext{
		State: bots.UpNextState{SeenAt: 1},
		Items: []bots.Suggestion{{ID: "s1", Title: "Review PR #12", Why: "waits on you", Ask: "Review PR #12", CreatedAt: 2}},
	}
	d.Tools = []bots.Tool{
		{Name: "fetch", Detail: "uvx", Kind: "stdio", Pending: true, Env: []string{"API_KEY"}},
		{Name: "remote", Detail: "mcp.example.com/mcp", Kind: "http", Remote: true, SignIn: true, SignedIn: false},
	}
	d.ToolProblems = map[string]bots.ToolProblem{"fetch": {Kind: "pending", Detail: "waiting for approval"}}
	d.ToolDetails = map[string]bots.ToolDetails{"remote": {Name: "remote", URL: "https://mcp.example.com/mcp", Remote: true, SignIn: true}}
	d.InheritedTools = []string{"owner-linear"}
	d.Connectors = []bots.ConnectorEntry{{Kind: "telegram", Title: "Telegram", State: "on", On: true, HowToAsk: "Send @alpha_bot a direct message"}}

	var calls []string
	cb := bots.Callbacks{
		Palette: theme.Dark,
		OnNotification: func(_ bots.Bot, key string, on bool) {
			calls = append(calls, "notif:"+key+":"+map[bool]string{true: "on", false: "off"}[on])
		},
		OnSetModel: func(_ bots.Bot, model, effort string) { calls = append(calls, "model:"+model) },
		OnLookAroundUpdate: func(_ bots.Bot, changes map[string]any) {
			b, _ := json.Marshal(changes)
			calls = append(calls, "look:"+string(b))
		},
		OnLookNow:           func(_ bots.Bot) { calls = append(calls, "looknow") },
		OnSuggestionStart:   func(_ bots.Bot, sug bots.Suggestion) { calls = append(calls, "start:"+sug.ID) },
		OnSuggestionDismiss: func(_ bots.Bot, sug bots.Suggestion) { calls = append(calls, "dismiss:"+sug.ID) },
		OnHostMcp:           func(_ bots.Bot, on bool) { calls = append(calls, "hostmcp") },
		OnToolDetails:       func(_ bots.Bot, t bots.Tool) { calls = append(calls, "details:"+t.Name) },
		OnToolEdit: func(_ bots.Bot, t bots.Tool, cfg map[string]any) {
			b, _ := json.Marshal(cfg)
			calls = append(calls, "tooledit:"+t.Name+":"+string(b))
		},
		OnToolAdd:       func(_ bots.Bot, source, name string) { calls = append(calls, "tooladd:"+name+":"+source) },
		OnToolAddConfig: func(_ bots.Bot, name string, cfg map[string]any) { calls = append(calls, "toolpaste:"+name) },
		OnToolConnect:   func(_ bots.Bot, t bots.Tool) { calls = append(calls, "connect:"+t.Name) },
		OnToolFinishSignIn: func(_ bots.Bot, t bots.Tool, addr string) {
			calls = append(calls, "finish:"+t.Name+":"+addr)
		},
		OnApproveTool: func(_ bots.Bot, t bots.Tool) { calls = append(calls, "approve:"+t.Name) },
		OnRemoveTool:  func(_ bots.Bot, t bots.Tool) { calls = append(calls, "remove:"+t.Name) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 12000)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"When it needs your permission", "When it finishes", "When it could not finish",
		"Look around", "Every 4 hours (weekdays 8–20)", "Twice a day (8 and 13)", "Weekdays only",
		"Review PR #12", "stops while claude is at its usage limit",
		"Own tools", "Add tool", "fetch", "env: API_KEY", "Problem: waiting for approval", "Approve",
		"remote", "Details", "Edit", "Remove", "Your own MCP servers", "owner-linear",
		"Telegram", "Send @alpha_bot a direct message", "stored-model",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("bot settings missing %q:\n%s", want, all)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("render fired callbacks: %v", calls)
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click(%s): %v", label, err)
		}
		tester.Frame()
	}
	click("Toggle When it finishes")
	click("Toggle look around")
	click("Twice a day (8 and 13)")
	click("Toggle weekdays only")
	s.FocusDraft, s.FocusDraftFor = "PRs waiting on me", "b1"
	tester.Frame()
	click("Save focus")
	click("Look now")
	click("Start")
	click("Dismiss")
	s.ModelDraft = "new-model"
	tester.Frame()
	click("Save model")
	click("Toggle host MCP servers")
	click("Approve")
	click("Details")
	click("Sign in")
	click("Edit")
	s.ToolEditSource = "https://mcp.example.com/other"
	tester.Frame()
	click("Save tool")
	s.ToolFinishDraft = map[string]string{"remote": "http://127.0.0.1/callback?code=abc"}
	tester.Frame()
	click("Finish sign-in")
	click("Remove")
	// Add tool form.
	click("Add tool")
	s.ToolDraftSource, s.ToolDraftName = "https://mcp.example/mcp", "notes"
	tester.Frame()
	click("Add")
	// Paste MCP servers config (the add form closed after Add).
	click("Add tool")
	s.ToolPasteDraft = `{"mcpServers":{"pasted":{"command":"npx","args":["-y","srv"]}}}`
	tester.Frame()
	click("Add pasted servers")
	want := []string{
		"notif:taskComplete:off",
		`look:{"on":false}`,
		`look:{"every":"twice-daily"}`,
		`look:{"weekdaysOnly":false}`,
		`look:{"focus":"PRs waiting on me"}`,
		"looknow", "start:s1", "dismiss:s1", "model:new-model", "hostmcp",
		"approve:fetch", "details:fetch", "connect:remote",
		`tooledit:fetch:{"url":"https://mcp.example.com/other"}`,
		"finish:remote:http://127.0.0.1/callback?code=abc", "remove:fetch",
		"tooladd:notes:https://mcp.example/mcp", "toolpaste:pasted",
	}
	for _, w := range want {
		found := false
		for _, g := range calls {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing callback %q; got %v", w, calls)
		}
	}
}

func TestPerBotSettingsNeverWritesUnknownAgentOrModelOnRender(t *testing.T) {
	s := phase7BotsState()
	s.Bots[0].Agent = "unknown-agent"
	s.Bots[0].Model = "custom//model"
	s.Bots[0].PermissionMode = "mysteryMode"
	s.Tab = bots.TabSettings
	var writes []string
	cb := bots.Callbacks{
		Palette:       theme.Dark,
		OnSetAgent:    func(_ bots.Bot, a string) { writes = append(writes, "agent:"+a) },
		OnSetPermMode: func(_ bots.Bot, m string) { writes = append(writes, "mode:"+m) },
		OnSetModel:    func(_ bots.Bot, m, e string) { writes = append(writes, "model:"+m) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 9000)
	tester.Frame()
	tester.Frame()
	if len(writes) != 0 {
		t.Fatalf("render fired writes: %v", writes)
	}
	all := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "custom//model") {
		t.Fatalf("unknown stored model not shown:\n%s", all)
	}
	if s.Bots[0].Agent != "unknown-agent" || s.Bots[0].PermissionMode != "mysteryMode" {
		t.Fatalf("stored values rewritten: %+v", s.Bots[0])
	}
}
