package shell

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func chatBotState(t *testing.T) *bots.State {
	t.Helper()
	s := bots.NewState()
	s.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", Agent: "claude", ChatSessionID: "sess_home", HostID: "local"}})
	s.SelectedID = "b1"
	s.Details = map[string]*bots.Detail{
		"b1": {
			Loaded: map[string]bool{},
			ChatTree: bots.ChatTree{
				Chats: []bots.ChatTreeChat{
					{ChatID: "sess_home", Title: "Home Chat", Origin: "home", Live: "idle", Preview: "Say hi", LastActiveAt: 40},
					{ChatID: "sess_side", Title: "Release notes", Origin: "side", Live: "replying", Preview: "Checking changelog", LastActiveAt: 30, Unseen: true,
						Running: []bots.ChatTreeWorker{{Key: "worker:1", Title: "Fix flaky test", State: "running", WorktreeID: "wt_w", Branch: "fix/flaky"}}},
					{ChatID: "sess_closed", Title: "Old chat", Origin: "side", Live: "idle", Preview: "Done", LastActiveAt: 5, Closed: true},
				},
				WorkspaceChats: map[string]string{},
			},
		},
	}
	return s
}

func TestHomeTabPolishPausedUsageRetryAndCancelledWaits(t *testing.T) {
	s := chatBotState(t)
	s.Tab = bots.TabChat
	b := &s.Bots[0]
	b.Paused = true
	b.UsageStop = &bots.UsageStop{Agent: "claude", Auto: true, At: 1700000000000}
	b.TurnedOff = "Look around turned off: the last 3 looks failed."
	b.CancelledWaits = []bots.CancelledWait{{AutomationID: "auto_1"}}
	s.Details["b1"].ChatTree.Chats[0].Run = map[string]any{"runId": "run_9", "status": "failed"}
	var pauseCalls []bool
	var resetCalls []string
	var sendAgain []string
	renderChatCalls := 0
	cb := bots.Callbacks{
		Palette:     theme.Dark,
		RenderChat:  func(c *ui.Context, _ bots.Bot) { renderChatCalls++ },
		OnPause:     func(_ bots.Bot, paused bool) { pauseCalls = append(pauseCalls, paused) },
		OnResetChat: func(bot bots.Bot) { resetCalls = append(resetCalls, bot.ID) },
		OnSendRunAgain: func(_ bots.Bot, ch bots.ChatTreeChat, runID string) {
			sendAgain = append(sendAgain, ch.ChatID+":"+runID)
		},
	}
	tester, texts := renderBotsState(t, s, cb)
	tester.Frame()
	got := texts()
	for _, want := range []string{
		"Home Chat", "Paused. Nothing runs for you until you turn it back on.", "Resume",
		"Look around turned off: the last 3 looks failed.",
		"Usage limit", "Cancelled wait · auto_1",
		"Send again", "Reset chat", "Alpha",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("home tab missing %q:\n%s", want, got)
		}
	}
	if renderChatCalls == 0 {
		t.Fatal("RenderChat was not called")
	}
	if err := tester.Click("Resume"); err != nil {
		t.Fatalf("Click(Resume): %v", err)
	}
	tester.Frame()
	if len(pauseCalls) != 1 || pauseCalls[0] != false {
		t.Fatalf("pause calls: %v", pauseCalls)
	}
	if err := tester.Click("Send again"); err != nil {
		t.Fatalf("Click(Send again): %v", err)
	}
	tester.Frame()
	if len(sendAgain) != 1 || sendAgain[0] != "sess_home:run_9" {
		t.Fatalf("send again: %v", sendAgain)
	}
	if err := tester.Click("Reset chat"); err != nil {
		t.Fatalf("Click(Reset chat): %v", err)
	}
	tester.Frame()
	if len(resetCalls) != 1 || resetCalls[0] != "b1" {
		t.Fatalf("reset calls: %v", resetCalls)
	}
}

func TestFirstScreenOnboardingTryAgain(t *testing.T) {
	s := bots.NewState()
	s.SetBots([]bots.Bot{{ID: "b1", Name: "Newbie", Agent: "claude", FirstRun: true, HostID: "local"}})
	s.SelectedID = "b1"
	s.Tab = bots.TabChat
	s.Details = map[string]*bots.Detail{"b1": {Loaded: map[string]bool{}}}
	var retried []string
	cb := bots.Callbacks{
		Palette:        theme.Dark,
		OnKickoffRetry: func(b bots.Bot) { retried = append(retried, b.ID) },
	}
	tester, texts := renderBotsState(t, s, cb)
	tester.Frame()
	got := texts()
	for _, want := range []string{"Newbie", "Your new bot · runs your claude", "Create bot", "Start claude", "First message", "Getting to know your setup…", "Try again"} {
		if !strings.Contains(got, want) {
			t.Fatalf("first screen missing %q:\n%s", want, got)
		}
	}
	if err := tester.Click("Try again"); err != nil {
		t.Fatalf("Click(Try again): %v", err)
	}
	tester.Frame()
	if len(retried) != 1 || retried[0] != "b1" {
		t.Fatalf("kickoff retry calls: %v", retried)
	}
}

func TestChatsTabFiltersPreviewAndRowControls(t *testing.T) {
	s := chatBotState(t)
	s.Tab = bots.TabChats
	var searched []string
	var opened []string
	var seen []string
	var stopped []string
	var steered []string
	var renamed []string
	var deleted []string
	cb := bots.Callbacks{
		Palette: theme.Dark,
		OnSearchChats: func(_ bots.Bot, query, person string) {
			searched = append(searched, query+"|"+person)
		},
		OnOpenBotChat:  func(_ bots.Bot, ch bots.ChatTreeChat) { opened = append(opened, ch.ChatID) },
		OnMarkChatSeen: func(_ bots.Bot, ids []string) { seen = append(seen, ids...) },
		OnStopChat:     func(_ bots.Bot, ch bots.ChatTreeChat) { stopped = append(stopped, ch.ChatID) },
		OnSteerChat: func(_ bots.Bot, ch bots.ChatTreeChat, text string) {
			steered = append(steered, ch.ChatID+":"+text)
		},
		OnRenameChat: func(_ bots.Bot, ch bots.ChatTreeChat, title string) {
			renamed = append(renamed, ch.ChatID+":"+title)
		},
		OnDeleteChat: func(_ bots.Bot, ch bots.ChatTreeChat) { deleted = append(deleted, ch.ChatID) },
		OnNewChat:    func(_ bots.Bot) {},
		OnOpenWorker: func(_ bots.Bot, _ bots.ChatTreeChat, w bots.ChatTreeWorker) {
			opened = append(opened, "worker:"+w.Key)
		},
	}
	tester, texts := renderBotsState(t, s, cb)
	tester.Frame()
	got := texts()
	for _, want := range []string{
		"Search chats and workers", "My chats", "All chats", "Unseen only", "Filter by person", "You", "Everyone",
		"Search", "Reset chat", "Home Chat", "Release notes", "Checking changelog", "Side chat · Replying…",
		"Old chat", "closed", "Unfold Release notes",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("chats tab missing %q:\n%s", want, got)
		}
	}
	// Search fires the callback only from a click with a non-empty query, with the person filter.
	s.Phase6().ChatsQuery = "release"
	s.Phase6().ChatsPerson = "everyone"
	tester.Frame()
	if err := tester.Click("Search"); err != nil {
		t.Fatalf("Click(Search): %v", err)
	}
	tester.Frame()
	if len(searched) != 1 || searched[0] != "release|everyone" {
		t.Fatalf("search calls: %v", searched)
	}
	// Search results/error states render and Try again re-fires the search.
	s.Phase6().SearchDone = true
	s.Phase6().SearchErr = "boom"
	tester.Frame()
	if !strings.Contains(texts(), "Couldn't search this bot's chats: boom") {
		t.Fatalf("search error missing:\n%s", texts())
	}
	if err := tester.Click("Try again"); err != nil {
		t.Fatalf("Click(Try again): %v", err)
	}
	tester.Frame()
	if len(searched) != 2 {
		t.Fatalf("search retry calls: %v", searched)
	}
	s.Phase6().SearchErr = ""
	s.Phase6().SearchDone = false
	s.Phase6().ChatsQuery = ""
	s.Phase6().ChatsPerson = ""
	tester.Frame()

	// Unseen-only filter keeps only the unseen chat; toggling shows all again.
	if err := tester.Click("Unseen only"); err != nil {
		t.Fatalf("Click(Unseen only): %v", err)
	}
	tester.Frame()
	if !s.Phase6().ChatsUnseenOnly || strings.Contains(texts(), "closed") || !strings.Contains(texts(), "Checking changelog") {
		t.Fatalf("unseen filter state=%v:\n%s", s.Phase6().ChatsUnseenOnly, texts())
	}
	if err := tester.Click("Unseen only ✓"); err != nil {
		t.Fatalf("Click(Unseen only ✓): %v", err)
	}
	tester.Frame()
	if !strings.Contains(texts(), "closed") {
		t.Fatalf("unseen filter did not turn off:\n%s", texts())
	}

	// Tree toggle shows the worker row and clicking it opens the worker workspace.
	if err := tester.Click("Unfold Release notes"); err != nil {
		t.Fatalf("Click(Unfold Release notes): %v", err)
	}
	tester.Frame()
	if !s.Phase6().ChatsUnfolded["sess_side"] {
		t.Fatalf("unfold did not record the chat as unfolded")
	}
	if err := tester.Click("Fix flaky test"); err != nil {
		t.Fatalf("Click(worker): %v", err)
	}
	tester.Frame()
	if len(opened) != 1 || opened[0] != "worker:worker:1" {
		t.Fatalf("open worker calls: %v", opened)
	}
	if err := tester.Click("Fold all"); err != nil {
		t.Fatalf("Click(Fold all): %v", err)
	}
	tester.Frame()
	if s.Phase6().ChatsUnfolded["sess_side"] {
		t.Fatalf("Fold all left the chat unfolded")
	}
	if !strings.Contains(texts(), "Unfold Release notes") {
		t.Fatalf("Fold all did not restore the Unfold label:\n%s", texts())
	}

	// Row click opens the chat and marks it seen.
	if err := tester.Click("Release notes"); err != nil {
		t.Fatalf("Click(Release notes): %v", err)
	}
	tester.Frame()
	if len(opened) < 2 || opened[len(opened)-1] != "sess_side" {
		t.Fatalf("opened chats: %v", opened)
	}
	if len(seen) != 1 || seen[0] != "sess_side" {
		t.Fatalf("seen calls: %v", seen)
	}

	// Stop and Steer on a replying chat.
	if err := tester.Click("Stop"); err != nil {
		t.Fatalf("Click(Stop): %v", err)
	}
	tester.Frame()
	if len(stopped) != 1 || stopped[0] != "sess_side" {
		t.Fatalf("stop calls: %v", stopped)
	}
	if err := tester.Click("Steer"); err != nil {
		t.Fatalf("Click(Steer): %v", err)
	}
	tester.Frame()
	s.Phase6().ChatSteerDraft = "hurry up"
	tester.Frame()
	if err := tester.Click("Send steer"); err != nil {
		t.Fatalf("Click(Send steer): %v", err)
	}
	tester.Frame()
	if len(steered) != 1 || steered[0] != "sess_side:hurry up" {
		t.Fatalf("steer calls: %v", steered)
	}

	// Rename inline (first Rename button belongs to Home Chat), Save title fires callback.
	if err := tester.Click("Rename"); err != nil {
		t.Fatalf("Click(Rename): %v", err)
	}
	tester.Frame()
	s.Phase6().ChatRenameDraft = "Main home"
	tester.Frame()
	if err := tester.Click("Save title"); err != nil {
		t.Fatalf("Click(Save title): %v", err)
	}
	tester.Frame()
	if len(renamed) == 0 || renamed[0] != "sess_home:Main home" {
		t.Fatalf("rename calls: %v", renamed)
	}

	// Delete chat: the live Home has no Delete, the side chat does.
	if !strings.Contains(texts(), "Delete chat") {
		t.Fatalf("expected Delete chat on the side chats, got:\n%s", texts())
	}
	if err := tester.Click("Delete chat"); err != nil {
		t.Fatalf("Click(Delete chat): %v", err)
	}
	tester.Frame()
	if len(deleted) != 1 || (deleted[0] != "sess_side" && deleted[0] != "sess_closed") {
		t.Fatalf("delete calls: %v", deleted)
	}

	// Reset chat from the Chats tab header.
	if err := tester.Click("Reset chat"); err != nil {
		t.Fatalf("Click(Reset chat): %v", err)
	}
}

// The shell's search callback parses bots.chats.search results and errors.
func TestChatsTabSearchLoader(t *testing.T) {
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method == "bots.chats.search" {
			var p struct {
				BotID string `json:"botId"`
				Query string `json:"query"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Query == "fail" {
				return nil, &orcarpc.RPCError{Code: "invalid_argument", Message: "query is too long"}
			}
			return map[string]any{
				"chats": []any{map[string]any{
					"chatId": "sess_found", "title": "Found chat", "origin": "side", "live": "idle",
					"lastActiveAt": 1, "unread": false, "closed": false,
					"running": []any{}, "runningTotal": 0, "finished": []any{}, "finishedTotal": 0, "failedTotal": 0,
				}},
				"matches": []any{map[string]any{"chatId": "sess_found", "workerKeys": []any{"worker:9"}}},
				"more":    3,
			}, nil
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", HostID: "local"}})
	cb := app.botsCallbacks(theme.Dark, true)
	cb.OnSearchChats(bots.Bot{ID: "b1", Name: "Alpha"}, "found", "")
	waitState(t, func() bool { return app.Bots.Phase6().SearchDone })
	p := app.Bots.Phase6()
	if p.SearchErr != "" || len(p.SearchChats) != 1 || p.SearchChats[0].Title != "Found chat" || !p.SearchMatches["sess_found"]["worker:9"] || p.SearchMore != 3 {
		t.Fatalf("search state: %+v", p)
	}
	cb.OnSearchChats(bots.Bot{ID: "b1", Name: "Alpha"}, "fail", "")
	waitState(t, func() bool { return app.Bots.Phase6().SearchDone && app.Bots.Phase6().SearchErr != "" })
	if !strings.Contains(app.Bots.Phase6().SearchErr, "too long") {
		t.Fatalf("search error: %q", app.Bots.Phase6().SearchErr)
	}
}

func waitState(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for state")
}
