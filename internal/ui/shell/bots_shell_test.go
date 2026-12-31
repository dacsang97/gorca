package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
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
	app.Bots.SetBots([]bots.Bot{alpha, beta})
	app.Bots.Details = map[string]*bots.Detail{
		"b1": {
			HostServers: new(bool),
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

func snapshot(t *testing.T, tester *appTester, name string) {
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
	tester := newAppTester(app, func() { app.View() }, 1280, 800)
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
	has("Bots", "Alpha", "Beta", "Claude Code", "Codex · Paused", "Collapse Alpha", "New chat with Beta", "Bot Home", "Bot Chats", "Bot Files", "Needs you", "Approvals (1)", "Ship 1.2", "Watch the release checks", "Morning brief")
	snapshot(t, tester, "bots-chat")

	for _, step := range []struct {
		tab   int
		name  string
		texts []string
	}{
		{bots.TabItems, "bots-items", []string{"Ship 1.2", "needs you", "Retry or rewrite?", "Rewrite", "Suggested", "Done means: 1.2 is on the store", "Watch the release checks"}},
		{bots.TabSchedules, "bots-automations", []string{"Prechecks", "Morning brief"}},
	} {
		app.Bots.Tab = step.tab
		tester.changed()
		has(step.texts...)
		if step.tab == bots.TabSchedules && (tester.HasText("Show key") || tester.HasText("New key") || tester.HasText("Local listener")) {
			t.Fatal("webhook management leaked into Automations")
		}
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
		"other bot":   func(a *App) { a.botsCallbacks(theme.Palette{}).OnSelect("b2") },
		"other tab":   func(a *App) { a.botsCallbacks(theme.Palette{}).OnTab(bots.TabItems) },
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
	var list orcarpc.AutomationListResponse
	if err := json.Unmarshal([]byte(`{"automations":[
		{"id":"a1","name":"One","bot":{"botId":"b1"},"precheck":{"command":"true"}},
		{"id":"a2","name":"Two","bot":{"botId":"b2"}},
		{"id":"a3","name":"Plain"},
		{"id":"a4","name":"Three","bot":{"botId":"b1"},"once":{"by":300}},
		{"id":"a5","bot":{"botId":"b1"},"once":{"by":100}},
		{"id":"a6","bot":{"botId":"b1"},"once":{"by":200}}
	],"items":[{"automationId":"a6","waitClaimed":true},{"automationId":"a5","waitClaimed":false,"usageSummary":{"lastRunStatus":"completed"}}]}`), &list); err != nil {
		t.Fatal(err)
	}
	got := botsAutomationsOf(list)
	if len(got["b1"]) != 3 || got["b1"][0].Precheck != "true" || got["b1"][1].ID != "a5" || got["b1"][2].ID != "a4" || len(got["b2"]) != 1 || len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestApprovalsPointToThePhoneWhenTheDesktopIsNotRecognised(t *testing.T) {
	app := sampleBotsApp(t)

	tester := newAppTester(app, func() { app.View() }, 1280, 800)
	tester.Frame()
	for _, label := range []string{"Approvals (1)", "Review fetch"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err, tester.Texts())
		}
		tester.Frame()
	}
	if app.Bots.Tab != bots.TabChat || !tester.HasText("Approve") || !tester.HasText("Environment variables · API_KEY") || !tester.HasText("uvx mcp-server-fetch") || tester.HasText("Show key") || tester.HasText("Local listener") {
		t.Fatal(tester.Texts())
	}
	snapshot(t, tester, "bot-review")
	if strings.Contains(strings.Join(tester.Texts(), "\n"), "paired phone") {
		t.Fatal("the phone note shown to a recognised desktop")
	}
	app.Bots.IsDesktop = false
	tester.changed()
	if !strings.Contains(strings.Join(tester.Texts(), "\n"), "paired phone") {
		t.Fatal("no note about the phone")
	}
}

func TestBotsLocalNavigation(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Bots[0].Avatar = "mascot:K2"
	app.Bots.Bots[0].Specialty = "Track unreviewed changes."
	app.Bots.Details["b1"].Chats = []bots.Chat{
		{ID: "sess_alpha", Home: true}, {ID: "side", Title: "Release notes"},
	}
	tester := newAppTester(app, func() { app.View() }, 1024, 720)
	tester.Frame()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %s: %v, visible: %v", label, err, tester.Texts())
		}
		tester.Frame()
	}
	if !tester.HasText("Start a chat with Alpha") || !tester.HasText("Track unreviewed changes.") {
		t.Fatalf("missing bot identity: %v", tester.Texts())
	}
	snapshot(t, tester, "bot-home")
	click("Release notes")
	if app.Bots.ChatID != "side" {
		t.Fatal("side chat was not selected")
	}
	click("Home chat")
	if app.Bots.ChatID != "" || !tester.HasText("Start a chat with Alpha") {
		t.Fatal("home chat was not selected")
	}
	click("New bot, group or folder")
	click("New bot")
	if !tester.HasText("Create") {
		t.Fatalf("missing create action: %v", tester.Texts())
	}
	snapshot(t, tester, "bot-create")
	click("Change picture")
	snapshot(t, tester, "bot-picker")
	click("Mascot B1")
	click("Done")
	if app.Bots.NewBot.Avatar != "mascot:B1" {
		t.Fatal("picture choice was lost")
	}
	click("Cancel")
	click("New bot, group or folder")
	click("New group")
	if !tester.HasText("Create group") {
		t.Fatal("missing group form")
	}
	snapshot(t, tester, "bot-group")
	click("Cancel")
	app.Bots.Tab = bots.TabSchedules
	tester.changed()
	click("+ Schedule a task")
	if !tester.HasText("Schedule") {
		t.Fatalf("missing schedule action: %v", tester.Texts())
	}
	snapshot(t, tester, "bot-schedule")
}

func TestBotsEmptyProfileStartsWithoutCLI(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.SetBots(nil)
	tester := newAppTester(app, func() { app.View() }, 820, 640)
	tester.Frame()
	if !tester.HasText("Create your first bot") {
		t.Fatal(tester.Texts())
	}
	snapshot(t, tester, "bot-empty")
	if err := tester.Click("New bot"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if app.Bots.NewBot == nil {
		t.Fatal("empty state did not open creation")
	}
	snapshot(t, tester, "bot-create-small")
}

func TestWorkspaceBotsAboveProjectsWithoutAppRail(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.ShowAppRail = false
	tester := newAppTester(app, func() { app.View() }, 1024, 720)
	tester.Frame()
	texts := "\n" + strings.Join(tester.Texts(), "\n") + "\n"
	if i := strings.Index(texts, "\nBots\n"); i < 0 || i >= strings.Index(texts, "\nProjects\n") || !tester.HasText("New bot") {
		t.Fatal(texts)
	}
	snapshot(t, tester, "workspace-bots")
	for _, label := range []string{"Collapse Bots", "Expand Bots", "New bot"} {
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if label == "Collapse Bots" && (tester.HasText("New bot") || !tester.HasText("Projects")) {
			t.Fatal(tester.Texts())
		}
	}
	if app.currentSection() != apprail.SectionWorkspaces || !tester.HasText("Create") || !tester.HasText("Projects") || app.settings.ShowAppRail {
		t.Fatal(tester.Texts())
	}
}

func TestBotSidebarSelectAndReturnToWorkspace(t *testing.T) {
	app := sampleBotsApp(t)
	app.activeSection = apprail.SectionWorkspaces
	tester := newAppTester(app, func() { app.View() }, 1024, 720)
	tester.Frame()
	if err := tester.Click("Alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if app.currentSection() != apprail.SectionBots || !tester.HasText("Projects") || !tester.HasText("Start a chat with Alpha") {
		t.Fatal(tester.Texts())
	}
	app.sidebarCallbacks(theme.Palette{}).OnSelectMachineSpace("", state.Worktree{ID: "w"})
	if app.currentSection() != apprail.SectionWorkspaces {
		t.Fatal("workspace selection left bot chat open")
	}
}

func TestWorkspaceTemplateGallery(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	tester := newAppTester(app, func() { app.View() }, 1160, 800)
	tester.Frame()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("New bot, group or folder")
	click("Browse templates")
	if !tester.HasText("Search templates") || !tester.HasText("Use template") {
		t.Fatal(tester.Texts())
	}
	snapshot(t, tester, "templates")
	click("Personal")
	tester.Frame()
	click("Email digest")
	tester.Frame()
	snapshot(t, tester, "templates-email")
	click("Use template")
	if d := app.Bots.NewBot; d.Template == nil || d.Template.ID != "email-digest" || len(d.WithSchedules) != 2 {
		t.Fatal(tester.Texts())
	}
	snapshot(t, tester, "template-config")
}

func TestBotHomesOnlyAppearUnderBots(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Groups = []bots.Group{{FolderWorkspaceID: "room"}}
	app.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: []state.Worktree{
		{ID: "folder:ws1", Name: "Duplicate bot home", RepoID: "internal", HostKind: "local"},
		{ID: "folder:room", Name: "Duplicate group home", RepoID: "internal", HostKind: "local"},
		{ID: "folder:normal", Name: "Real folder", RepoID: "other", HostKind: "local"},
	}})
	app.Store.Drain()
	tester := newAppTester(app, func() { app.View() }, 1280, 900)
	tester.Frame()
	if !tester.HasText("Real folder") || tester.HasText("Duplicate bot home") || tester.HasText("Duplicate group home") || len(app.Store.Snapshot().Worktrees) != 3 {
		t.Fatalf("workspace rows: real=%v bot=%v group=%v len=%d", tester.HasText("Real folder"), tester.HasText("Duplicate bot home"), tester.HasText("Duplicate group home"), len(app.Store.Snapshot().Worktrees))
	}
	app.botsMeta.enabled.Store(false)
	tester.changed()
	if !tester.HasText("Duplicate bot home") {
		t.Fatalf("disabled bots lost their folder: %v", tester.Texts())
	}
}

func TestBotDetailPanelNavigation(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Details["b1"].Chats = []bots.Chat{{ID: "sess_alpha", Home: true}, {ID: "side", Title: "Review backlog"}}
	app.Bots.Details["b1"].Work = []bots.Work{{DispatchID: "worker1", ChatID: "side", TaskID: "Check changelog", WorkerStatus: "working"}}
	before := app.Layout.RightPanelVisible
	// Tall enough for every settings row this test clicks, whatever the system font.
	tt := newAppTester(app, func() { app.View() }, 1024, 900)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	check := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			if !tt.HasText(label) {
				t.Fatalf("missing %q in %v", label, tt.Texts())
			}
		}
	}
	click("New tab")
	click("All items")
	check("Close Items", "Done means: 1.2 is on the store")
	click("Close Items")
	click("Collapse Waiting")
	if tt.HasText("Watch the release checks") {
		t.Fatal("waiting items did not collapse")
	}
	click("Expand Waiting")
	check("Watch the release checks")
	click("Ship 1.2")
	check("Reconnect to load this item’s activity.", "Start a chat with Alpha")
	if tt.HasText("Reply to item") {
		t.Fatal("offered to post before the item owner was confirmed")
	}
	connected := &itemLinks{App: app, t: t, tt: tt, queued: make(chan func(), 32)}
	app.PostUI = func(fn func()) { connected.queued <- fn }
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method == "bots.items.owner.show" {
			return map[string]any{"item": map[string]any{"botId": "b1", "number": 1}}, nil
		}
		return nil, &orcarpc.RPCError{Code: "unavailable", Message: "Not available in this fixture"}
	})
	click("Retry")
	connected.until("the item question", connected.shows("Retry or rewrite?"))
	check("Item #1", "Retry or rewrite?", "Reply to item")
	snapshot(t, tt, "panel-item")
	app.mu.Lock()
	app.client = nil
	app.mu.Unlock()
	app.InvalidateViews()
	tt.changed()
	click("Back to bot home")
	click("Bot settings")
	check("Settings", "Agent", "Permissions", "Computer", "Active", "Memory upkeep", "Soul", "Memory", "Tools", "Skills", "When it could not finish")
	snapshot(t, tt, "panel-settings")
	click("Permissions")
	check("Ask for approval", "Accept edits", "Approve for me", "Full access")
	snapshot(t, tt, "panel-permissions")
	click("Back to Settings")
	click("Memory")
	check("Open MEMORY.md")
	click("Back to Settings")
	click("Soul")
	check("Open SOUL.md")
	click("Back to Settings")
	click("Tools")
	check("Your MCP servers", "Add a tool")
	click("Back to Settings")
	click("Back to bot home")
	click("Bot Chats")
	check("Search chats and workers", "Check changelog")
	snapshot(t, tt, "panel-chats")
	click("Check changelog")
	if app.Bots.ChatID != "side" {
		t.Fatal("worker did not open its chat")
	}
	click("Bot Files")
	check("Bot folder unavailable")
	click("Toggle right sidebar")
	if tt.HasText("Bot Files") || app.Layout.RightPanelVisible != before {
		t.Fatal("bot toggle affected project layout")
	}
	app.dispatchCommand("rightpanel.toggle", app.Store.Snapshot())
	tt.Frame()
	check("Bot Files", "Bot folder unavailable")
	click("Bot Home")
	click("New automation")
	check("Schedule", "Task name")
	click("Close Automations")
	if app.Bots.Tab != bots.TabChat || app.Bots.ChatID != "side" {
		t.Fatal("closing automation lost active chat")
	}
	click("Close Review backlog")
	if app.Bots.ChatID != "" {
		t.Fatal("closing chat did not return to home")
	}
	click("Bot settings")
	click("Collapse Alpha") // Bots shares the column with Projects, so Alpha's chats push Beta out of view
	click("Beta")
	check("Codex · Paused", "Bot settings")
	if tt.HasText("Back to bot home") {
		t.Fatal("settings from previous bot stayed open")
	}
}

func TestBotFilesUseOnlySelectedBotHome(t *testing.T) {
	app := sampleBotsApp(t)
	app.Explorer.ResetForWorktree("project", "Project", "/project")
	bot := *app.Bots.Selected()
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		var params struct{ Worktree, RelativePath string }
		if json.Unmarshal(req.Params, &params) != nil || params.Worktree != orcarpc.WorktreeSelector(bot.WorkspaceID) {
			t.Errorf("unexpected file scope: %s", req.Params)
		}
		switch req.Method {
		case "files.readDir":
			return []orcarpc.DirEntry{{Name: "SOUL.md"}}, nil
		case "files.read":
			if params.RelativePath == "asset.bin" {
				return map[string]any{"isBinary": true}, nil
			}
			if params.RelativePath != "SOUL.md" {
				t.Errorf("read %s", params.RelativePath)
			}
			return map[string]any{"content": "Bot instructions"}, nil
		default:
			t.Errorf("unexpected call %s", req.Method)
			return nil, nil
		}
	})
	queued := make(chan func(), 8)
	app.PostUI = func(fn func()) { queued <- fn }
	cb := app.botsCallbacks(theme.Dark)
	tt := newAppTester(app, func() { cb.RenderFiles(bot) }, 320, 540)
	deadline := time.Now().Add(3 * time.Second)
	for tt.Frame(); !tt.HasText("SOUL.md") && time.Now().Before(deadline); tt.Frame() {
		time.Sleep(10 * time.Millisecond)
	}
	if tt.HasText("New file or folder") {
		t.Fatal("bot files offered project actions")
	}
	if err := tt.Click("SOUL.md"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	select {
	case fn := <-queued:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("file never opened")
	}
	if app.Bots.Editing != "SOUL.md" || app.botsMeta.editorDoc.FileText() != "Bot instructions" || app.Explorer.CurrentWorktreeID() != "project" {
		t.Fatal("bot file did not open independently")
	}

	original := app.botsMeta.editorDoc
	original.State.Insert("Draft ")
	app.openBotFile(bot, "asset.bin")
	select {
	case fn := <-queued:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("binary file never opened")
	}
	if !app.botsMeta.editorDoc.IsBinary {
		t.Fatal("expected binary preview")
	}
	app.openBotFile(bot, "SOUL.md")
	if app.botsMeta.editorDoc != original || !original.Dirty() {
		t.Fatal("opening another file dropped unsaved edits")
	}
	cb.OnCloseFile()
	app.openBotFile(bot, "SOUL.md")
	if app.botsMeta.editorDoc != original {
		t.Fatal("switching back to chat dropped unsaved edits")
	}
}

func TestBotPanelFitsMinimumWorkspaceWidth(t *testing.T) {
	app := sampleBotsApp(t)
	tt := newAppTester(app, func() { app.View() }, MinWorkspaceWidth, 720)
	tt.Frame()
	for _, label := range []string{"Bot settings", "Back to bot home", "Toggle right sidebar", "Toggle right sidebar"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if app.Bots.Panel.Hidden || !tt.HasText("Needs you") {
		t.Fatal("could not reopen the bot panel at minimum width")
	}
}

func TestBotConnectorSidebar(t *testing.T) {
	for _, width := range []int{880, 1100} {
		app := sampleBotsApp(t)
		app.Bots.IsDesktop = true
		if width == 1100 {
			app.settings.ThemeMode = theme.ModeLight
		}
		app.cloud = &cloudProfile{actions: make(chan orcacloud.HookAction, 1)}
		app.cloud.account.Email = "owner@example.com"
		app.cloud.hooks.Hooks = map[string]orcacloud.Hook{"wh_123": {State: "live", URL: "https://hooks.example.com/test"}}
		cb := app.botsCallbacks(app.palette())
		cb.LoadConnectors = func(b bots.Bot, refresh bool, done func(bots.ConnectorStatus, error)) {
			var status bots.ConnectorStatus
			if err := json.Unmarshal([]byte(`{"services":[{"source":"github"}],"connectors":[{"kind":"webhooks","instance":"wh_123","place":"Deploys","state":"live"}]}`), &status); err != nil {
				t.Fatal(err)
			}
			done(status, nil)
		}
		cb.LoadWebhookCalls = func(b bots.Bot, hookID string, done func([]bots.HookCall, error)) {
			done(nil, nil)
		}
		tester := newAppTester(app, func() {
			app.followThemeMode()
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { bots.Render(app.Bots, cb) })
		}, float32(width), 760)
		tester.SetDark(width == 880)
		tester.Frame()
		click := func(label string) {
			t.Helper()
			if err := tester.Click(label); err != nil {
				t.Fatal(err, tester.Texts())
			}
			tester.Frame()
		}
		click("Bot settings")
		tester.Scroll(ui.Point{X: float32(width) - 100, Y: 500}, 0, 200)
		tester.Frame()
		click("Open Connectors")
		tester.Frame()
		if !tester.HasText("Copy URL") || !tester.HasText("Copy key") || !tester.HasText("Send sample") || !tester.HasText("Pause") {
			t.Fatal(tester.Texts())
		}
		if tester.HasText("Show key") || tester.HasText("Local listener") {
			t.Fatal("local listener UI leaked into connectors:", tester.Texts())
		}
		snapshot(t, tester, fmt.Sprintf("connectors-%d", width))
		click("Delete…")
		if !tester.HasText("Delete webhook") {
			t.Fatal(tester.Texts())
		}
		click("Cancel")
		click("Webhooks")
		if tester.HasText("Copy URL") {
			t.Fatal("webhook did not collapse")
		}
		click("GitHub")
		if !tester.HasText("Run gh auth login on this computer, then refresh.") {
			t.Fatal(tester.Texts())
		}
	}
}

func TestBotFileSearchAndTopicScope(t *testing.T) {
	app := sampleBotsApp(t)
	b := *app.Bots.Selected()
	app.Explorer.ResetForWorktree("project", "Project", "/project")
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		var params struct{ Worktree, RelativePath, Query string }
		if json.Unmarshal(req.Params, &params) != nil || params.Worktree != orcarpc.WorktreeSelector(b.WorkspaceID) {
			t.Errorf("wrong search scope %s", req.Params)
		}
		switch req.Method {
		case "files.readDir":
			if params.RelativePath == "memory" {
				return []orcarpc.DirEntry{{Name: "release.md"}, {Name: "archive.md"}, {Name: "hidden.md", IsSymlink: true}, {Name: "data"}, {Name: "notes.md", IsDirectory: true}, {Name: "../outside.md"}}, nil
			}
			return []orcarpc.DirEntry{{Name: "SOUL.md"}}, nil
		case "files.searchPaths":
			return map[string]any{"paths": []string{"SOUL.md"}}, nil
		case "files.search":
			return map[string]any{"files": []any{map[string]any{"relativePath": "SOUL.md", "matches": []any{map[string]any{"line": 2, "column": 2, "lineContent": "a match"}}}}}, nil
		case "files.read":
			return map[string]any{"content": "first\na match"}, nil
		}
		t.Errorf("unexpected method %s", req.Method)
		return nil, nil
	})
	queued := make(chan func(), 16)
	app.PostUI = func(fn func()) { queued <- fn }
	flush := func() {
		t.Helper()
		select {
		case fn := <-queued:
			fn()
		case <-time.After(10 * time.Second):
			t.Fatal("missing UI callback")
		}
	}
	cb := app.botsCallbacks(theme.Dark)
	var topics []string
	cb.LoadTopics(b, func(names []string, err error) {
		if err != nil {
			t.Fatal(err)
		}
		topics = names
	})
	flush()
	if strings.Join(topics, ",") != "archive.md,release.md" {
		t.Fatal(topics)
	}
	tt := newAppTester(app, func() { cb.RenderFiles(b) }, 340, 600)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	click("Search")
	click("Search in workspace")
	tt.Type("match")
	tt.Frame()
	flush()
	tt.Frame()
	click("SOUL.md:2")
	flush()
	doc := app.botsMeta.editorDoc
	if doc == nil || doc.FilePath != "SOUL.md" {
		t.Fatal("missing bot document")
	}
	doc.State.Insert("X")
	if doc.FileText() != "first\naX match" || app.Explorer.CurrentWorktreeID() != "project" {
		t.Fatal(doc.FileText(), app.Explorer.CurrentWorktreeID())
	}
	click("Find bot file")
	flush()
	tt.Frame()
	click("SOUL.md")
	if app.botsMeta.editorDoc != doc || !doc.Dirty() {
		t.Fatal("quick open lost unsaved edits")
	}
}

func TestBotToolsForOMP(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Bots[0].Agent = "omp"
	app.Bots.Details["b1"].Tools = nil
	tt := newAppTester(app, func() { app.View() }, 1120, 850)
	tt.Frame()
	for _, label := range []string{"Bot settings", "Open Tools", "Add a tool", "Cancel"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		if label == "Open Tools" {
			if !tt.HasText("None") || !tt.HasText("Add a tool") || tt.HasText("No tools of its own") || tt.HasText("Manage tools and approvals") || tt.HasText("Prechecks") {
				t.Fatal(tt.Texts())
			}
			snapshot(t, tt, "bot-omp-tools")
		}
		if label == "Add a tool" {
			if !tt.HasText("Tool command or URL") {
				t.Fatal(tt.Texts())
			}
			snapshot(t, tt, "bot-add-tool")
		}
	}
	if app.Bots.Tab != bots.TabChat || tt.HasText("Tool command or URL") {
		t.Fatal(tt.Texts())
	}
}

// Sidebar layouts changed while a write is stuck or fails are written one at a time, the latest
// last, each to the client it was made on.
func TestSidebarLayoutSavesOneAtATimeAndKeepsTheLatest(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	flying := 0
	release := make(chan struct{})
	arrived := make(chan string, 16)
	host := func(name string) *orcarpc.Client {
		return newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			var params map[string]bots.SidebarLayout
			if req.Method != "ui.set" || json.Unmarshal(req.Params, &params) != nil {
				t.Errorf("unexpected call %s %s", req.Method, req.Params)
				return nil, nil
			}
			write := name + " " + params[bots.SidebarUIKey].Sort
			mu.Lock()
			writes = append(writes, write)
			first := len(writes) == 1
			flying++
			if flying > 1 {
				t.Errorf("%s began while another write was in flight", write)
			}
			mu.Unlock()
			arrived <- write
			if first {
				<-release
			}
			mu.Lock()
			flying--
			mu.Unlock()
			if first {
				return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "disk full"}
			}
			return nil, nil
		})
	}
	wait := func(want string) {
		t.Helper()
		for {
			select {
			case got := <-arrived:
				if got == want {
					return
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%q was never written", want)
			}
		}
	}
	app := sampleBotsApp(t)
	app.client = host("old")
	save := app.botsCallbacks(theme.Dark).OnSidebarLayout
	change := func(sort string) { save(bots.SidebarLayout{Sort: sort}) }

	change("1")
	wait("old 1")
	for _, sort := range []string{"2", "3", "4"} {
		change(sort)
	}
	app.client = host("new")
	change("5")
	change("6")
	close(release)
	wait("new 6")
	change("7") // the writer has drained, or is about to: either way this one is written
	wait("new 7")

	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(writes, ", "), "old 1, old 4, new 6, new 7"; got != want {
		t.Fatalf("writes = %s, want %s", got, want)
	}
}

func TestRemoteClientShowsBotsAndResetsOnSwitch(t *testing.T) {
	app := sampleBotsApp(t)
	app.client = &orcarpc.Client{} // remote paired client: Local is nil
	if !app.sidebarCallbacks(theme.Palette{}).ShowBots() {
		t.Fatal("ShowBots returned false for a remote client")
	}

	app.Bots.SelectedID = "b1"
	app.Bots.Unavailable = "stale"
	prevSeq := app.botsMeta.seq.Load()
	app.resetBotsForMachine()

	if len(app.Bots.Bots) != 0 || app.Bots.SelectedID != "" || app.Bots.Unavailable != "" {
		t.Fatalf("resetBotsForMachine left stale state: bots=%d selected=%q unavailable=%q", len(app.Bots.Bots), app.Bots.SelectedID, app.Bots.Unavailable)
	}
	if app.botsMeta.enabled.Load() {
		t.Fatal("resetBotsForMachine left bots enabled")
	}
	if app.botsMeta.lastPoll.Load() != 0 {
		t.Fatalf("resetBotsForMachine left lastPoll=%d, want 0", app.botsMeta.lastPoll.Load())
	}
	if app.Bots.Applied <= prevSeq {
		t.Fatalf("Applied=%d did not advance past prevSeq=%d", app.Bots.Applied, prevSeq)
	}
	if app.Bots.Apply(bots.Refresh{Seq: prevSeq, Bots: []bots.Bot{{ID: "old"}}}) {
		t.Fatal("stale in-flight refresh overwrote reset bots state")
	}
}

func TestPollBotsMetaRepollsAfterMachineSwitchDuringFlight(t *testing.T) {
	app := sampleBotsApp(t)
	app.client = &orcarpc.Client{}
	app.botsMeta.layoutRead.Store(true)
	app.botsMeta.polling.Store(true)
	app.resetBotsForMachine()
	if app.botsMeta.layoutRead.Load() {
		t.Fatal("resetBotsForMachine left layoutRead=true")
	}
	app.pollBotsMeta(false)
	if !app.botsMeta.repoll.Load() {
		t.Fatal("pollBotsMeta did not schedule repoll while outgoing poll was in flight")
	}
}

func TestReloadBotsAggregatesLocalAndConnectedRemoteMachines(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	localCalls := make([]string, 0)
	remoteCalls := make([]string, 0)
	var mu sync.Mutex

	localClient := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		mu.Lock()
		localCalls = append(localCalls, req.Method)
		mu.Unlock()
		switch req.Method {
		case "bots.list":
			return map[string]any{
				"botsEnabled": true,
				"isDesktop":   true,
				"bots": []map[string]any{
					{"id": "local-bot", "name": "Hehe", "agent": "omp", "folderWorkspaceId": "ws-local"},
				},
			}, nil
		case "bots.groups.list":
			return map[string]any{"groups": []any{}}, nil
		case "bots.chats":
			return map[string]any{"chats": []any{}}, nil
		case "ui.get":
			return map[string]any{"ui": map[string]any{}}, nil
		case "status.get":
			return map[string]any{"machineName": "Evan's Mac"}, nil
		}
		return nil, nil
	})

	remoteClient := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		mu.Lock()
		remoteCalls = append(remoteCalls, req.Method)
		mu.Unlock()
		switch req.Method {
		case "bots.list":
			return map[string]any{
				"botsEnabled": true,
				"isDesktop":   false,
				"bots": []map[string]any{
					{"id": "remote-samwise", "name": "Samwise", "agent": "omp", "folderWorkspaceId": "ws-samwise"},
					{"id": "remote-reviewer", "name": "GOrca Reviewer", "agent": "omp", "folderWorkspaceId": "ws-reviewer"},
				},
			}, nil
		case "bots.groups.list":
			return map[string]any{
				"groups": []map[string]any{
					{"id": "grp-mini", "name": "Mini Crew", "folderWorkspaceId": "ws-grp"},
				},
			}, nil
		case "bots.chats":
			return map[string]any{"chats": []any{}}, nil
		case "bots.session.start":
			return map[string]any{"sessionId": "sess-new"}, nil
		case "bots.chats.search":
			return map[string]any{"matches": []map[string]any{{"chatId": "c1"}}, "more": 0}, nil
		}
		return nil, nil
	})

	app.client = localClient
	app.machineOrder = []string{"", "mini-1"}
	app.machineNames = map[string]string{"mini-1": "Mac Mini 1"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{
		"":       {Name: "This computer"},
		"mini-1": {ID: "mini-1", Name: "GHTs-Mac-mini.local", Status: ""},
	}
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		if id == "mini-1" {
			return remoteClient, nil
		}
		return localClient, nil
	}

	queued := make(chan func(), 32)
	app.PostUI = func(fn func()) { queued <- fn }
	drainUI := func() {
		t.Helper()
		for {
			select {
			case fn := <-queued:
				fn()
			case <-time.After(150 * time.Millisecond):
				return
			}
		}
	}

	// Hold a view open during the poll. Its workers must not read signals
	// from the current MyGo owner, even when the active machine has bots.
	tt := ui.NewTester(func() {
		app.refreshBotsList()
		ui.Text(func() string {
			app.Bots.Rev.Track()
			if b := app.Bots.Selected(); b != nil {
				return app.botWorkspacePath(*b)
			}
			return ""
		})
	}, 320, 80)
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("bot polling read UI signals during mount: %v", reads)
	}
	drainUI()

	if len(app.Bots.Bots) != 3 {
		t.Fatalf("expected 3 aggregated bots, got %d: %+v", len(app.Bots.Bots), app.Bots.Bots)
	}
	if !app.botsMeta.enabled.Load() || app.Bots.Unavailable != "" {
		t.Fatalf("expected bots enabled, got enabled=%v unavailable=%q", app.botsMeta.enabled.Load(), app.Bots.Unavailable)
	}
	var samwise bots.Bot
	for _, b := range app.Bots.Bots {
		if b.ID == "remote-samwise" {
			samwise = b
		}
	}
	if samwise.MachineID != "mini-1" || samwise.MachineName != "Mac Mini 1" {
		t.Fatalf("remote bot metadata mismatch: %+v", samwise)
	}
	if !app.Bots.IsDesktop || app.Bots.BotIsDesktop(samwise) {
		t.Fatalf("expected local IsDesktop=true and remote BotIsDesktop=false, got state=%v bot=%v", app.Bots.IsDesktop, app.Bots.BotIsDesktop(samwise))
	}
	if len(app.Bots.Groups) != 1 || app.Bots.Groups[0].MachineID != "mini-1" || app.Bots.Groups[0].MachineName != "Mac Mini 1" {
		t.Fatalf("expected remote group stamped with Mac Mini 1, got %+v", app.Bots.Groups)
	}
	homes := app.botHomeIDs()
	if !homes["folder:ws-local"] || homes["folder:ws-samwise"] || !homes[sidebar.BotHomeKey("mini-1", "folder:ws-samwise")] {
		t.Fatalf("botHomeIDs should hold every machine's bot homes under their own machine: %+v", homes)
	}

	// Catalogs can arrive or change after bots.list, without another poll.
	app.Bots.SelectedID = "local-bot"
	app.Bots.Rev.Touch()
	app.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: []state.Worktree{
		{ID: "folder:ws-local", Path: "/local/home"},
		{ID: "folder:ws-samwise", Path: "/wrong-machine"},
	}})
	app.Store.Drain()
	app.touch()
	tt.Frame()
	if !tt.HasText("/local/home") {
		t.Fatalf("late local bot folder: %v", tt.Texts())
	}
	app.Bots.SelectedID = samwise.ID
	app.Bots.Rev.Touch()
	remote := app.machineCatalogs["mini-1"]
	remote.Spaces = []state.Worktree{{ID: samwise.WorkspaceID, Path: "/remote/home"}}
	app.machineCatalogs["mini-1"] = remote
	app.touch()
	tt.Frame()
	if !tt.HasText("/remote/home") {
		t.Fatalf("late remote bot folder: %v", tt.Texts())
	}

	// A machine that stops answering keeps the bots and groups it last listed.
	app.mu.Lock()
	mini := app.machineCatalogs["mini-1"]
	mini.Status = "Offline"
	app.machineCatalogs["mini-1"] = mini
	app.mu.Unlock()
	app.refreshBotsList()
	drainUI()
	if len(app.Bots.Bots) != 3 || len(app.Bots.Groups) != 1 || app.Bots.Unavailable != "" {
		t.Fatalf("an offline machine lost its bots: %d bots, %d groups, unavailable=%q", len(app.Bots.Bots), len(app.Bots.Groups), app.Bots.Unavailable)
	}
	mini.Status = ""
	app.mu.Lock()
	app.machineCatalogs["mini-1"] = mini
	app.mu.Unlock()

	// Remote bot actions route to Mac Mini 1, not This computer.
	app.botsCallbacks(theme.Dark).LocalActions.OnNewChat(samwise)
	done := make(chan []string, 1)
	app.searchBotChats(samwise, "status", func(ids []string, _ int, err error) {
		if err != nil {
			t.Errorf("searchBotChats failed: %v", err)
		}
		done <- ids
	})
	deadline := time.After(3 * time.Second)
	for {
		select {
		case fn := <-queued:
			fn()
		case ids := <-done:
			if len(ids) != 1 || ids[0] != "c1" {
				t.Fatalf("searchBotChats got %v", ids)
			}
			goto searched
		case <-deadline:
			t.Fatal("timed out waiting for searchBotChats")
		}
	}
searched:
	drainUI()

	mu.Lock()
	defer mu.Unlock()
	for _, m := range localCalls {
		if m == "bots.session.start" || m == "bots.chats.search" {
			t.Fatalf("remote bot RPC %q leaked to local client", m)
		}
	}
	var sawStart, sawSearch bool
	for _, m := range remoteCalls {
		if m == "bots.session.start" {
			sawStart = true
		}
		if m == "bots.chats.search" {
			sawSearch = true
		}
	}
	if !sawStart || !sawSearch {
		t.Fatalf("expected bots.session.start and bots.chats.search on remote client, got %v", remoteCalls)
	}
}

func TestReloadBotsShowsRemoteBotsWhenLocalBotsDisabled(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	localClient := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.list":
			return map[string]any{"botsEnabled": false, "isDesktop": true, "bots": []any{}}, nil
		case "ui.get":
			return map[string]any{"ui": map[string]any{}}, nil
		}
		return nil, nil
	})
	remoteClient := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.list":
			return map[string]any{
				"botsEnabled": true,
				"isDesktop":   false,
				"bots":        []map[string]any{{"id": "remote-1", "name": "Samwise", "agent": "omp"}},
			}, nil
		case "bots.groups.list":
			return map[string]any{"groups": []any{}}, nil
		case "bots.chats":
			return map[string]any{"chats": []any{}}, nil
		}
		return nil, nil
	})
	app.client = localClient
	app.machineOrder = []string{"", "mini-1"}
	app.machineNames = map[string]string{"mini-1": "Mac Mini 1"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{
		"":       {Name: "This computer"},
		"mini-1": {ID: "mini-1", Name: "GHTs-Mac-mini.local", Status: ""},
	}
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		if id == "mini-1" {
			return remoteClient, nil
		}
		return localClient, nil
	}

	queued := make(chan func(), 16)
	app.PostUI = func(fn func()) { queued <- fn }
	app.refreshBotsList()
	for {
		select {
		case fn := <-queued:
			fn()
		case <-time.After(150 * time.Millisecond):
			goto done
		}
	}
done:

	if !app.botsMeta.enabled.Load() || app.Bots.Unavailable != "" {
		t.Fatalf("expected bots enabled via remote host, got enabled=%v unavailable=%q", app.botsMeta.enabled.Load(), app.Bots.Unavailable)
	}
	if len(app.Bots.Bots) != 1 || app.Bots.Bots[0].Name != "Samwise" {
		t.Fatalf("expected Samwise from remote host, got %+v", app.Bots.Bots)
	}
}
