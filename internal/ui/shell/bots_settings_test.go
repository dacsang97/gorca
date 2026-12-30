package shell

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotWorkIntroCard(t *testing.T) {
	app := sampleBotsApp(t)
	app.mergeBotWorkIntros(map[string]botWorkIntro{"": {card: true}})
	tester := newAppTester(app, func() { app.View() }, 1280, 800)
	tester.Frame()
	snapshot(t, tester, "bot-intro")
	if !tester.HasText("New in Bots") {
		t.Fatal(tester.Texts())
	}
	app.mergeBotWorkIntros(map[string]botWorkIntro{"studio": {questions: true}})
	app.Bots.Rev.Touch()
	tester.Frame()
	if tester.HasText("New in Bots") {
		t.Fatal("card repeated after another host explained questions")
	}
	defer app.StopSettingsWatch()
	app.openChatLink("", "folder:ws1", "bot-settings:questions")
	if app.currentSection() != apprail.SectionSettings || app.settings.ActiveTab != settings.TabBots || app.settings.BotWorkTarget != settings.BotsBusyKey("", settings.BotsQuestionsSwitch) {
		t.Fatal("inherited question did not open the host default")
	}
	app.backFromSettings()
	b := app.botOfWorkspace("", "folder:ws1")
	b.CodeWork, b.Questions = "self", "needs-you"
	for _, link := range []string{"bot-settings:code-work", "bot-settings:questions"} {
		app.openChatLink("", "folder:ws1", link)
		if app.Bots.SelectedID != "b1" || app.Bots.Panel.Hidden {
			t.Fatal(link)
		}
		app.Bots.Panel.Hidden = true
	}
}

func TestBotsSettingsReadSaveAndOpenABot(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	defer app.StopSettingsWatch()
	var mu sync.Mutex
	saved := map[string]any{"gorcaBotsEnabled": true, "gorcaBotWorkspaceCleanup": false, "botCodeWork": "workers", "botQuestions": "needs-you"}
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "bots.list":
			return map[string]any{
				"botsEnabled": saved["gorcaBotsEnabled"], "workspaceCleanup": saved["gorcaBotWorkspaceCleanup"],
				"botCodeWork": saved["botCodeWork"], "botQuestions": saved["botQuestions"],
				"bots": []any{map[string]any{"id": "b1", "name": "Alpha", "agent": "omp"}},
			}, nil
		case "bots.connectors":
			return map[string]any{"services": []any{map[string]any{"source": "discord", "signedIn": true, "wakes": true}}}, nil
		case "settings.update":
			_ = json.Unmarshal(req.Params, &saved)
			return map[string]any{}, nil
		}
		return map[string]any{}, nil
	})
	queued := make(chan func(), 64)
	app.PostUI = func(fn func()) { queued <- fn }
	until := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !ok() {
			select {
			case fn := <-queued:
				fn()
			case <-deadline:
				t.Fatal("never: " + what)
			}
		}
	}
	go app.refreshBotsSettings()
	local := func() *settings.BotsMachine {
		if app.settings.Bots == nil {
			return nil
		}
		return &app.settings.Bots.Machines[0]
	}
	until("connectors", func() bool { return local() != nil && len(local().Connectors) == 3 })
	if m := local(); !m.Enabled || *m.Cleanup || m.Bots[0].Detail != orcarpc.BotAgentLabel("omp")+" · Active" || m.Connectors[0].State != "Listening" || m.Connectors[0].Detail != "Alpha" {
		t.Fatalf("read %+v", *m)
	}

	app.settings.ActiveTab = settings.TabBots
	tt := newAppTester(app, func() { app.renderSettings(theme.Colors) }, 1000, 1100)
	tt.Frame()
	if !tt.HasText("Listening") {
		t.Fatalf("connectors are not shown: %v", tt.Texts())
	}
	app.setBotsOption("", settings.BotsCleanupSwitch, "gorcaBotWorkspaceCleanup", true, "Automatic cleanup")
	until("cleanup on", func() bool { return *local().Cleanup })
	app.settings.Rev.Touch()
	tt.Frame()
	if box, ok := tt.AccessByRole(ui.RoleSwitch, "Delete finished bot workspaces"); !ok || !box.Checked {
		t.Fatal("the switch shows off while cleanup is on")
	}
	mu.Lock()
	if saved["gorcaBotWorkspaceCleanup"] != true || saved["gorcaBotsEnabled"] != true {
		t.Fatalf("saved %v", saved)
	}
	mu.Unlock()

	var cb settings.Callbacks
	app.botsSettingsCallbacks(&cb, theme.Dark)
	cb.OnSetBotWorkers("", false)
	until("self", func() bool { return local().CodeWork == "self" })
	cb.OnSetBotQuestions("", false)
	until("chat", func() bool { return local().Questions == "chat" })
	mu.Lock()
	if saved["botCodeWork"] != "self" || saved["botQuestions"] != "chat" {
		t.Errorf("work defaults: %v", saved)
	}
	mu.Unlock()
	app.openBotSettings("", "b1", true)
	until("bot settings", func() bool { return app.currentSection() == apprail.SectionBots })
	if app.Bots.SelectedID != "b1" || app.Bots.Panel.Hidden {
		t.Fatalf("selected %q", app.Bots.SelectedID)
	}
}

func TestBotConnectorSummaryNamesTheBotsThatUseEach(t *testing.T) {
	list := []settings.BotSummary{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}}
	status := func(raw string) *bots.ConnectorStatus {
		var st bots.ConnectorStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		return &st
	}
	got := summarizeBotConnectors(list, []*bots.ConnectorStatus{
		status(`{"services":[{"source":"github","signedIn":true}]}`),
		status(`{"services":[{"source":"github","signedIn":true,"wakes":true},{"source":"discord"}],"connectors":[{"kind":"webhooks","state":"live"},{"kind":"webhooks","state":"off"}]}`),
	})
	want := []settings.BotConnector{
		{Kind: "discord", Name: "Discord", State: "Not connected", BotID: "a"},
		{Kind: "github", Name: "GitHub", State: "Watching", Detail: "Beta", BotID: "b", Live: true},
		{Kind: "webhooks", Name: "Webhooks", State: "2 webhooks", Detail: "Beta", BotID: "b", Live: true},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %+v, want %+v", got[i], want[i])
		}
	}
	if none := summarizeBotConnectors(list, []*bots.ConnectorStatus{nil, nil}); none[0].State != "Unavailable" {
		t.Fatalf("unread connectors say %q", none[0].State)
	}
}

func TestBotItemKeysRememberSwapsAndClears(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = filepath.Join(t.TempDir(), "preferences.json")
	var cb settings.Callbacks
	app.botsSettingsCallbacks(&cb, theme.Dark)
	keys := bots.DefaultItemKeys()
	keys[bots.ItemBack] = ui.KeyShortcut{}
	keys[bots.ItemNext], keys[bots.ItemPrevious] = keys[bots.ItemPrevious], keys[bots.ItemNext]
	cb.OnBotItemKeys(keys)
	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = app.PreferencesPath
	next.LoadAppPreferences()
	if got := *next.botsCallbacks(theme.Dark).ItemKeys; got != keys {
		t.Fatalf("restored %v, want %v", got, keys)
	}
	if got := loadBotItemKeys(map[string]string{"next": "A", "back": "CmdOrCtrl+P", "previous": "bad key"}); got != bots.DefaultItemKeys() {
		t.Fatalf("loaded typing, workspace or invalid shortcut: %v", got)
	}
}

func TestBotAgentSwitchQuestionIsRemembered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	if !app.settings.AskBotAgentSwitch {
		t.Fatal("asking is not the default")
	}
	app.settings.AskBotAgentSwitch = false
	app.saveAppPreferences()
	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	if next.settings.AskBotAgentSwitch {
		t.Fatal("the choice was forgotten")
	}
}
