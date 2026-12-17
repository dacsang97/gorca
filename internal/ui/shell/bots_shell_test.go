package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// sampleBotsApp is the Bots area with one bot that needs its owner: a question on an item, a
// command tool to approve, a webhook and an automation with a precheck.
func sampleBotsApp(t *testing.T) *App {
	t.Helper()
	app := NewApp(state.NewStore(nil), nil, "")
	app.botsMeta.enabled.Store(true)
	app.botsMeta.lastPoll.Store(time.Now().UnixMilli()) // no orcad here: never poll
	app.activeSection = apprail.SectionBots
	alpha := bots.BotFromRecord(map[string]any{
		"id": "b1", "name": "Alpha", "agent": "claude", "chatSessionId": "sess_alpha", "folderWorkspaceId": "ws1",
		"notifications": map[string]any{"needsPermission": true, "taskComplete": true, "couldNotFinish": false},
		"tidyUp":        map[string]any{"on": true}, "lookAround": map[string]any{"on": true, "every": "twice-daily"},
	})
	beta := bots.BotFromRecord(map[string]any{"id": "b2", "name": "Beta", "agent": "codex", "paused": true})
	app.Bots.AgentChoices = &bots.AgentChoices{
		Agents:       []string{"claude", "codex", "omp"},
		DefaultAgent: "claude",
		PermissionModes: map[string][]string{
			"claude": {"default", "acceptEdits", "plan", "fullAccess"},
			"codex":  {"default", "acceptEdits", "plan"},
			"omp":    {"default", "acceptEdits", "plan"},
		},
	}
	app.Bots.SetBots([]bots.Bot{alpha, beta})
	app.Bots.Details = map[string]*bots.Detail{
		"b1": {
			Items: []bots.Item{
				{Number: 1, Title: "Ship 1.2", Status: "needs_you", DoneMeans: "1.2 is on the store", Questions: []bots.Question{{Text: "Retry or rewrite?", Options: []string{"Retry", "Rewrite"}, Recommended: 2}}},
				{Number: 2, Title: "Watch the release checks", Status: "waiting"},
			},
			Tools: []bots.Tool{
				{Name: "fetch", Detail: "uvx mcp-server-fetch", Kind: "stdio", Pending: true, Env: []string{"API_KEY"}},
				{Name: "notion", Detail: "mcp.notion.com/mcp", Kind: "http", Remote: true, SignIn: true, SignedIn: true},
			},
			Hooks:       []bots.Hook{{HookID: "wh_123", State: "live", AutomationName: "Deploys"}},
			Listener:    bots.Listener{Bind: "127.0.0.1:8787", PlainKeys: true},
			Automations: []bots.Automation{{ID: "a1", Name: "Morning brief", Precheck: "test -f ~/ready"}},
		},
	}
	return app
}

// samplePhase6App is the phase 6 fixture: bots with a chat tree (Home, side chats, a worker,
// cancelled waits and a failed run) ready to exercise the sidebar, Home, Chats, workers/activity,
// groups and hand-to-bot surfaces without any orcad.
func samplePhase6App(t *testing.T) *App {
	t.Helper()
	app := NewApp(state.NewStore(nil), nil, "")
	app.botsMeta.enabled.Store(true)
	app.botsMeta.lastPoll.Store(time.Now().UnixMilli())
	app.activeSection = apprail.SectionBots
	alpha := bots.Bot{
		ID: "b1", Name: "Alpha", Agent: "claude", ChatSessionID: "sess_home",
		WorkspaceID: "folder:ws1", HostID: "local",
		HomePath: "/tmp/bots/alpha", Specialty: "Keeps releases moving",
	}
	beta := bots.Bot{ID: "b2", Name: "Beta", Agent: "codex", Paused: true, HostID: "local"}
	app.Bots.SetBots([]bots.Bot{alpha, beta})
	app.Bots.SelectedID = "b1"
	app.Bots.Details = map[string]*bots.Detail{
		"b1": {
			Loaded: map[string]bool{},
			ChatTree: bots.ChatTree{
				Chats: []bots.ChatTreeChat{
					{
						ChatID: "sess_home", Title: "Home Chat", Origin: "home", Live: "idle",
						Preview: "Ready when you are", LastActiveAt: 50,
						Run: map[string]any{"runId": "run_1", "status": "failed"},
						Running: []bots.ChatTreeWorker{{
							Key: "worker:1", Title: "Fix the flaky test", State: "running",
							WorktreeID: "wt_worker", Branch: "fix/flaky", Agent: "claude",
						}},
					},
					{
						ChatID: "sess_side", Title: "Release notes", Origin: "side", Live: "replying",
						Preview: "Checking changelog", LastActiveAt: 40, Unseen: true,
					},
					{
						ChatID: "sess_old", Title: "Old chat", Origin: "side", Live: "idle",
						Preview: "Done long ago", LastActiveAt: 10, Closed: true,
					},
					{
						ChatID: "sess_4", Title: "Fourth chat", Origin: "side", Live: "idle",
						Preview: "fourth", LastActiveAt: 8,
					},
					{
						ChatID: "sess_5", Title: "Fifth chat", Origin: "side", Live: "idle",
						Preview: "fifth", LastActiveAt: 4,
					},
				},
				WorkspaceChats: map[string]string{},
				CancelledWaits: []bots.CancelledWait{{AutomationID: "auto_wait", At: 100}},
			},
		},
		"b2": {Loaded: map[string]bool{}},
	}
	return app
}

func snapshot(t *testing.T, tester *ui.Tester, name string) {
	dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_ = png.Encode(f, tester.Image())
}

func TestBotsAreaShowsWhatABotNeeds(t *testing.T) {
	app := sampleBotsApp(t)
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1280, 800)
	tester.Frame()
	has := func(texts ...string) {
		t.Helper()
		all := strings.Join(tester.Texts(), "\n")
		for _, want := range texts {
			if !strings.Contains(all, want) {
				t.Fatalf("%q not drawn:\n%s", want, all)
			}
		}
	}
	has("Bots", "Alpha", "Beta", "claude", "codex · paused", "Items (1)", "Approvals (1)")
	snapshot(t, tester, "bots-chat")

	for _, step := range []struct {
		tab   int
		name  string
		texts []string
	}{
		{bots.TabItems, "bots-items", []string{"Ship 1.2", "needs you", "Retry or rewrite?", "Rewrite (recommended)", "Done means: 1.2 is on the store", "Watch the release checks"}},
		{bots.TabApprovals, "bots-approvals", []string{"fetch", "uvx mcp-server-fetch · env: API_KEY", "Approve", "Prechecks", "Morning brief", "Show key", "New key", "Listener", "Look around"}},
		{bots.TabSettings, "bots-settings", []string{"Name", "Agent", "Permission mode", "Paused", "When it could not finish", "Nightly tidy-up", "Open SOUL.md", "Open MEMORY.md", "Your own MCP servers"}},
	} {
		app.Bots.Tab = step.tab
		tester.Frame()
		has(step.texts...)
		snapshot(t, tester, step.name)
	}
	// The other bot's page.
	if err := tester.Click("Beta"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if app.Bots.SelectedID != "b2" {
		t.Fatalf("selected %q", app.Bots.SelectedID)
	}
	has("Paused")
}

func TestMemoryEditsBecomeForgetsAndAdds(t *testing.T) {
	old := "# Memory\n\n- 2026-12-01: Owner prefers short answers.\n- Always run tests.\n- 2026-12-02: VPN for staging.\n"
	next := "# Memory\n\n- 2026-12-01: Owner prefers short, plain answers.\n- Always run tests.\n- 2026-12-17: Release day is Thursday.\n"
	removed, added := memoryLineChanges(old, next)
	if strings.Join(removed, "|") != "2026-12-01: Owner prefers short answers.|2026-12-02: VPN for staging." && strings.Join(removed, "|") != "2026-12-02: VPN for staging.|2026-12-01: Owner prefers short answers." {
		t.Fatalf("removed: %q", removed)
	}
	if len(added) != 2 {
		t.Fatalf("added: %q", added)
	}
	if r, a := memoryLineChanges(old, old); len(r)+len(a) != 0 {
		t.Fatalf("no change: %q %q", r, a)
	}
}

// The bot's home is a folder workspace; orcad names it "folder:<id>", and its chat, SOUL.md and
// MEMORY.md are reached by that name.
func TestABotsHomeIsItsFolderWorkspace(t *testing.T) {
	if got := bots.BotFromRecord(map[string]any{"id": "b1", "folderWorkspaceId": "f123"}).WorkspaceID; got != "folder:f123" {
		t.Fatalf("workspace %q", got)
	}
	if got := bots.BotFromRecord(map[string]any{"id": "b1"}).WorkspaceID; got != "" {
		t.Fatalf("no home: %q", got)
	}
}

// itemsStale is a number of days or "never"; a record without it means the default week.
func TestItemsStaleReadsDaysNeverAndDefault(t *testing.T) {
	for in, want := range map[any]string{float64(14): "14", "never": "never", nil: "7"} {
		r := map[string]any{"id": "b1"}
		if in != nil {
			r["itemsStale"] = in
		}
		if got := bots.BotFromRecord(r).ItemsStale; got != want {
			t.Fatalf("itemsStale %v: %q, want %q", in, got, want)
		}
	}
}

// A webhook key shown once is gone when the owner leaves the screen, picks another bot or tab.
func TestShownKeysGoWhenTheOwnerMovesOn(t *testing.T) {
	for name, move := range map[string]func(*App){
		"leaves Bots": func(a *App) { a.SetActiveSection(apprail.SectionWorkspaces) },
		"other bot":   func(a *App) { a.botsCallbacks(theme.Palette{}, true).OnSelect("b2") },
		"other tab":   func(a *App) { a.botsCallbacks(theme.Palette{}, true).OnTab(bots.TabItems) },
	} {
		app := sampleBotsApp(t)
		app.Bots.ShowKey("wh_123", "secret", false, time.Now())
		app.Bots.ShowKey("wh_123", "fresh", true, time.Now())
		move(app)
		if len(app.Bots.Revealed)+len(app.Bots.NewKeys) != 0 {
			t.Fatalf("%s: a key is still shown", name)
		}
	}
}

func TestAutomationsAreGroupedByBot(t *testing.T) {
	got := botsAutomationsOf([]map[string]any{
		{"id": "a1", "name": "One", "bot": map[string]any{"botId": "b1"}, "precheck": map[string]any{"command": "true"}},
		{"id": "a2", "name": "Two", "bot": map[string]any{"botId": "b2"}},
		{"id": "a3", "name": "Plain"},
		{"id": "a4", "name": "Three", "bot": map[string]any{"botId": "b1"}},
	})
	if len(got["b1"]) != 2 || got["b1"][0].Precheck != "true" || len(got["b2"]) != 1 || len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

// renderBotSettings renders one bot's Settings page with recording callbacks.
func renderBotSettings(t *testing.T, b bots.Bot, choices *bots.AgentChoices) (*bots.State, *[]string, *[]string, *ui.Tester) {
	t.Helper()
	s := bots.NewState()
	s.AgentChoices = choices
	s.SetBots([]bots.Bot{b})
	s.SelectedID = b.ID
	s.Tab = bots.TabSettings
	var agentCalls, modeCalls []string
	cb := bots.Callbacks{
		Palette:       theme.Dark,
		OnSetAgent:    func(_ bots.Bot, agent string) { agentCalls = append(agentCalls, agent) },
		OnSetPermMode: func(_ bots.Bot, mode string) { modeCalls = append(modeCalls, mode) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 800)
	return s, &agentCalls, &modeCalls, tester
}

func sampleAgentChoices() *bots.AgentChoices {
	return &bots.AgentChoices{
		Agents:       []string{"claude", "codex", "omp"},
		DefaultAgent: "claude",
		PermissionModes: map[string][]string{
			"claude": {"default", "acceptEdits", "plan", "fullAccess"},
			"codex":  {"default", "acceptEdits", "plan"},
			"omp":    {"default", "acceptEdits", "plan"},
		},
	}
}

// (a) Opening Settings for an omp bot neither rewrites it nor fires OnSetAgent.
func TestBotsSettingsDoNotRewriteAnOmpBot(t *testing.T) {
	b := bots.Bot{ID: "b1", Name: "Ops", Agent: "omp", PermissionMode: "default", ItemsStale: "7"}
	s, agentCalls, modeCalls, tester := renderBotSettings(t, b, sampleAgentChoices())
	tester.Frame()
	tester.Frame()
	if len(*agentCalls) != 0 || len(*modeCalls) != 0 {
		t.Fatalf("render fired writes: agents=%v modes=%v", *agentCalls, *modeCalls)
	}
	if s.Bots[0].Agent != "omp" {
		t.Fatalf("omp bot became %q", s.Bots[0].Agent)
	}
	if texts := strings.Join(tester.Texts(), "\n"); !strings.Contains(texts, "omp") {
		t.Fatalf("omp option not drawn:\n%s", texts)
	}
}

// And the shell's own Settings screen leaves an omp bot as omp after frames.
func TestBotsShellOmpSettingsStayOmp(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.SetBots([]bots.Bot{{ID: "b3", Name: "Gamma", Agent: "omp", PermissionMode: "default", ItemsStale: "7"}})
	app.Bots.SelectedID = "b3"
	app.Bots.Tab = bots.TabSettings
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1280, 800)
	tester.Frame()
	tester.Frame()
	if got := app.Bots.Selected().Agent; got != "omp" {
		t.Fatalf("shell rewrote omp to %q", got)
	}
	if texts := strings.Join(tester.Texts(), "\n"); !strings.Contains(texts, "omp") {
		t.Fatalf("omp not shown:\n%s", texts)
	}
}

// (b) Changing agent fires OnSetAgent only on a click of the new agent.
func TestBotsSettingsAgentChangeFiresOnlyOnClick(t *testing.T) {
	b := bots.Bot{ID: "b1", Name: "Ops", Agent: "omp", PermissionMode: "default", ItemsStale: "7"}
	_, agentCalls, modeCalls, tester := renderBotSettings(t, b, sampleAgentChoices())
	tester.Frame()
	if len(*agentCalls) != 0 {
		t.Fatalf("agent changed during render: %v", *agentCalls)
	}
	if err := tester.Click("claude"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(*agentCalls) != 1 || (*agentCalls)[0] != "claude" {
		t.Fatalf("after clicking claude: agents=%v", *agentCalls)
	}
	if len(*modeCalls) != 0 {
		t.Fatalf("agent click touched permission mode: %v", *modeCalls)
	}
	// The callback did not update the bot (the shell reloads it): no repeat write on redraw.
	tester.Frame()
	if len(*agentCalls) != 1 {
		t.Fatalf("redraw fired again: %v", *agentCalls)
	}
}

// (c) A stored permission mode the choices do not offer is shown read-only and not rewritten.
func TestBotsSettingsUnknownPermissionModeIsNotRewritten(t *testing.T) {
	b := bots.Bot{ID: "b1", Name: "Odd", Agent: "claude", PermissionMode: "customMode", ItemsStale: "7"}
	s, agentCalls, modeCalls, tester := renderBotSettings(t, b, sampleAgentChoices())
	tester.Frame()
	tester.Frame()
	if len(*modeCalls) != 0 || len(*agentCalls) != 0 {
		t.Fatalf("render fired writes: modes=%v agents=%v", *modeCalls, *agentCalls)
	}
	if s.Bots[0].PermissionMode != "customMode" {
		t.Fatalf("unknown mode became %q", s.Bots[0].PermissionMode)
	}
	if texts := strings.Join(tester.Texts(), "\n"); !strings.Contains(texts, "customMode (not offered)") {
		t.Fatalf("unknown mode not shown read-only:\n%s", texts)
	}
	// An explicit click on an offered mode does change it.
	if err := tester.Click("plan"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(*modeCalls) != 1 || (*modeCalls)[0] != "plan" {
		t.Fatalf("after clicking plan: modes=%v", *modeCalls)
	}
}

// A mode that is offered for the bot's agent is written only when clicked, and fullAccess is
// offered for claude only.
func TestBotsSettingsPermissionModesFollowAgentChoices(t *testing.T) {
	b := bots.Bot{ID: "b1", Name: "Claude bot", Agent: "claude", PermissionMode: "default", ItemsStale: "7"}
	_, _, modeCalls, tester := renderBotSettings(t, b, sampleAgentChoices())
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(all, "fullAccess") {
		t.Fatalf("claude fullAccess missing:\n%s", all)
	}
	if len(*modeCalls) != 0 {
		t.Fatalf("render fired mode write: %v", *modeCalls)
	}
	b.Agent = "omp"
	_, _, ompModeCalls, ompTester := renderBotSettings(t, b, sampleAgentChoices())
	ompTester.Frame()
	ompAll := strings.Join(ompTester.Texts(), "\n")
	if strings.Contains(ompAll, "fullAccess") || len(*ompModeCalls) != 0 {
		t.Fatalf("omp offered fullAccess or wrote: %v\n%s", *ompModeCalls, ompAll)
	}
}

// Where orcad does not know this GOrca as the owner's app, the Approvals tab says to use the paired
// phone and does not offer buttons that would each be refused.
func TestApprovalsPointToThePhoneWhenTheDesktopIsNotRecognised(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Tab = bots.TabApprovals
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1280, 800)
	tester.Frame()
	if strings.Contains(strings.Join(tester.Texts(), "\n"), "paired phone") {
		t.Fatal("the phone note shown to a recognised desktop")
	}
	app.Bots.IsDesktop = false
	tester.Frame()
	if !strings.Contains(strings.Join(tester.Texts(), "\n"), "paired phone") {
		t.Fatal("no note about the phone")
	}
}
