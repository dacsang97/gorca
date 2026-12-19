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
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func renderBotsState(t *testing.T, s *bots.State, cb bots.Callbacks) (*ui.Tester, func() string) {
	t.Helper()
	if cb.Palette == (theme.Palette{}) {
		cb.Palette = theme.Dark
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 900)
	return tester, func() string { return strings.Join(tester.Texts(), "\n") }
}

func openFirstTextMenu(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	r, ok := tester.Find(label)
	if !ok {
		t.Fatalf("no control labelled %q to open a menu from", label)
	}
	tester.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tester.Frame()
}

// The sidebar Bots section is gated: no bots state or BotsEnabled false renders exactly as before
// (no Bots header), while enabling it with an empty list shows the empty state and New bot.
func TestSidebarBotsSectionIsGatedAndShowsEmptyState(t *testing.T) {
	s := sidebar.NewState()
	splitY := float32(280)
	tester := ui.NewTester(func(c *ui.Context) {
		sidebar.Render(c, s, state.Snapshot{}, &splitY, false, sidebar.Callbacks{Palette: theme.Dark})
	}, 280, 700)
	tester.Frame()
	if tester.HasText("Bots") {
		t.Fatalf("bots section rendered with zero Callbacks:\n%s", strings.Join(tester.Texts(), "\n"))
	}

	botsState := bots.NewState()
	cb := sidebar.Callbacks{Palette: theme.Dark, BotsEnabled: true, Bots: botsState, BotsCallbacks: bots.Callbacks{Palette: theme.Dark}}
	tester2 := ui.NewTester(func(c *ui.Context) {
		sidebar.Render(c, s, state.Snapshot{}, &splitY, false, cb)
	}, 280, 700)
	tester2.Frame()
	texts := strings.Join(tester2.Texts(), "\n")
	if !strings.Contains(texts, "Bots") || !strings.Contains(texts, "No bots yet") || !strings.Contains(texts, "New bot") {
		t.Fatalf("empty sidebar bots section missing texts:\n%s", texts)
	}
}

// Bot rows show avatar/agent/paused, attention/Needs you, chat tree with paging older chats,
// workers, collapse all, keyboard cycle and New menu entries.
func TestSidebarBotsRowsTreePagingAndCycle(t *testing.T) {
	app := samplePhase6App(t)
	detail := app.Bots.Details["b1"]
	detail.Items = []bots.Item{{Number: 1, Title: "Ship", Status: "needs_you"}}
	detail.ChatTree.Chats[0].Title = "Alpha"
	detail.ChatTree.Chats[2].Title = "Alpha"
	var selected []string
	var openedChat []string
	var openedWorker []string
	var cycled []int
	var selectedTabs []int
	cb := bots.Callbacks{
		Palette:  theme.Dark,
		OnSelect: func(id string) { selected = append(selected, id) },
		OnOpenBotChat: func(_ bots.Bot, ch bots.ChatTreeChat) {
			openedChat = append(openedChat, ch.ChatID)
		},
		OnOpenWorker: func(_ bots.Bot, _ bots.ChatTreeChat, w bots.ChatTreeWorker) {
			openedWorker = append(openedWorker, w.Key)
		},
		OnCycleBot: func(d int) { cycled = append(cycled, d) },
		OnTab:      func(tab int) { selectedTabs = append(selectedTabs, tab) },
	}
	tester, texts := renderBotsState(t, app.Bots, cb)
	tester.Frame()
	got := texts()
	for _, want := range []string{"Alpha", "Beta", "Ready when you are", "codex · paused", "Needs you", "Home Chat", "Fix the flaky test", "Release notes", "Side chat"} {
		if !strings.Contains(got, want) {
			t.Fatalf("sidebar bots list missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\nRunning\n") {
		t.Fatalf("idle Home Chat claimed to be running:\n%s", got)
	}
	// Paging older chats: 4 shown, the 5th is behind Show 1 older.
	if strings.Contains(got, "Fifth chat") {
		t.Fatalf("fifth chat should be paged out:\n%s", got)
	}
	if err := tester.Click("Show 1 older"); err != nil {
		t.Fatalf("Click(Show 1 older): %v", err)
	}
	tester.Frame()
	if !strings.Contains(texts(), "Fifth chat") {
		t.Fatalf("fifth chat still hidden after paging:\n%s", texts())
	}
	// Clicking a chat opens it and marks it seen.
	if err := tester.Click("Release notes"); err != nil {
		t.Fatalf("Click(Release notes): %v", err)
	}
	tester.Frame()
	if len(openedChat) != 1 || openedChat[0] != "sess_side" {
		t.Fatalf("opened chats: %v", openedChat)
	}
	if err := tester.Click("Side chat"); err != nil {
		t.Fatalf("Click(Side chat): %v", err)
	}
	tester.Frame()
	if len(openedChat) != 2 || openedChat[1] != "sess_old" {
		t.Fatalf("origin-labelled chat opened the wrong session: %v", openedChat)
	}
	// Clicking a worker opens its workspace.
	if err := tester.Click("Fix the flaky test"); err != nil {
		t.Fatalf("Click(worker): %v", err)
	}
	tester.Frame()
	if len(openedWorker) != 1 || openedWorker[0] != "worker:1" {
		t.Fatalf("opened workers: %v", openedWorker)
	}
	// Collapse all hides the chat tree; Unfold all brings it back.
	if err := tester.Click("Collapse all"); err != nil {
		t.Fatalf("Click(Collapse all): %v", err)
	}
	tester.Frame()
	if strings.Contains(texts(), "Release notes") {
		t.Fatalf("collapse all did not hide chats:\n%s", texts())
	}
	if err := tester.Click("Unfold all"); err != nil {
		t.Fatalf("Click(Unfold all): %v", err)
	}
	tester.Frame()
	if !strings.Contains(texts(), "Release notes") {
		t.Fatalf("unfold all did not show chats:\n%s", texts())
	}
	// Keyboard cycle buttons fire the shell callback with direction.
	if err := tester.Click("Next bot"); err != nil {
		t.Fatalf("Click(Next bot): %v", err)
	}
	tester.Frame()
	if err := tester.Click("Previous bot"); err != nil {
		t.Fatalf("Click(Previous bot): %v", err)
	}
	tester.Frame()
	if len(cycled) != 2 || cycled[0] != 1 || cycled[1] != -1 {
		t.Fatalf("cycle calls: %v", cycled)
	}
	// Selecting a bot row.
	if err := tester.Click("Beta"); err != nil {
		t.Fatalf("Click(Beta): %v", err)
	}
	tester.Frame()
	if len(selected) == 0 || selected[len(selected)-1] != "b2" {
		t.Fatalf("selected=%v", selected)
	}
	_ = selectedTabs
}

// The row context menu offers Rename (inline via bots.update), Pause/Resume, Bot settings…,
// Delete bot…, New chat and Hand to bot….
func TestSidebarBotContextMenuActions(t *testing.T) {
	app := samplePhase6App(t)
	var paused []bool
	var renamed []string
	var newChats []string
	var tabs []int
	cb := bots.Callbacks{
		Palette:         theme.Dark,
		OnPause:         func(_ bots.Bot, p bool) { paused = append(paused, p) },
		OnRename:        func(_ bots.Bot, name string) { renamed = append(renamed, name) },
		OnNewChat:       func(b bots.Bot) { newChats = append(newChats, b.ID) },
		OnTab:           func(tab int) { tabs = append(tabs, tab) },
		OnHandToBotOpen: func(_ bots.Bot, _ string) {},
	}
	tester, texts := renderBotsState(t, app.Bots, cb)
	tester.Frame()
	// First menu belongs to the first bot row (Alpha).
	openFirstTextMenu(t, tester, "⋯")
	if menu := strings.Join(tester.Menu(), ","); !strings.Contains(menu, "Rename") || !strings.Contains(menu, "Pause bot") {
		t.Fatalf("context menu items: %v", tester.Menu())
	}
	if err := tester.ChooseMenuItem("Pause bot"); err != nil {
		t.Fatalf("ChooseMenuItem(Pause bot): %v", err)
	}
	tester.Frame()
	if len(paused) != 1 || paused[0] != true {
		t.Fatalf("pause calls: %v", paused)
	}
	// Re-open menu and rename inline; Save fires OnRename with the drafted name.
	openFirstTextMenu(t, tester, "⋯")
	if err := tester.ChooseMenuItem("Rename"); err != nil {
		t.Fatalf("ChooseMenuItem(Rename): %v", err)
	}
	tester.Frame()
	app.Bots.Phase6().RenameBotDraft = "Scout"
	tester.Frame()
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("Click(Save): %v", err)
	}
	tester.Frame()
	if len(renamed) != 1 || renamed[0] != "Scout" {
		t.Fatalf("rename calls: %v", renamed)
	}
	// New chat from the menu.
	openFirstTextMenu(t, tester, "⋯")
	if err := tester.ChooseMenuItem("New chat"); err != nil {
		t.Fatalf("ChooseMenuItem(New chat): %v", err)
	}
	tester.Frame()
	if len(newChats) != 1 || newChats[0] != "b1" {
		t.Fatalf("new chat calls: %v", newChats)
	}
	// Settings menu item selects the bot and its Settings tab.
	openFirstTextMenu(t, tester, "⋯")
	if err := tester.ChooseMenuItem("Bot settings…"); err != nil {
		t.Fatalf("ChooseMenuItem(Bot settings…): %v", err)
	}
	tester.Frame()
	if len(tabs) == 0 || tabs[len(tabs)-1] != bots.TabSettings {
		t.Fatalf("tabs=%v", tabs)
	}
	// Delete asks for confirmation instead of deleting on the spot.
	openFirstTextMenu(t, tester, "⋯")
	if err := tester.ChooseMenuItem("Delete bot…"); err != nil {
		t.Fatalf("ChooseMenuItem(Delete bot…): %v", err)
	}
	tester.Frame()
	if !app.Bots.DeleteConfirmOpen || app.Bots.DeleteTargetID != "b1" {
		t.Fatalf("delete confirm: open=%v target=%q", app.Bots.DeleteConfirmOpen, app.Bots.DeleteTargetID)
	}
	_ = texts
}

// Hand to bot… is available from a normal chat's composer, and confirming calls bots.takeOver
// with the workspace, goal and chat choice.
func TestHandToBotFromNormalChat(t *testing.T) {
	var mu = make(chan map[string]any, 1)
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method != "bots.takeOver" {
			return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
		}
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		select {
		case mu <- params:
		default:
		}
		return map[string]any{"sessionId": "sess_new"}, nil
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"}})
	app.Bots.SelectedID = "b1"

	// The composer shows Hand to bot… when bots are enabled.
	sess := chatpane.NewSessionState("sess_main", "wt_ctx", "claude")
	tester := ui.NewTester(func(c *ui.Context) { chatpane.Render(c, sess, app.chatCallbacks(theme.Dark)) }, 900, 700)
	tester.Frame()
	if !tester.HasText("Hand to bot…") {
		t.Fatalf("composer missing Hand to bot…:\n%s", strings.Join(tester.Texts(), "\n"))
	}
	if err := tester.Click("Hand to bot…"); err != nil {
		t.Fatalf("Click(Hand to bot…): %v", err)
	}
	tester.Frame()
	p6 := app.Bots.Phase6()
	if !p6.HandOpen || p6.HandSource != "wt_ctx" {
		t.Fatalf("hand state: open=%v source=%q", p6.HandOpen, p6.HandSource)
	}
	// Disabled bots offer no hand entry.
	app.botsMeta.enabled.Store(false)
	tester2 := ui.NewTester(func(c *ui.Context) { chatpane.Render(c, sess, app.chatCallbacks(theme.Dark)) }, 900, 700)
	tester2.Frame()
	if tester2.HasText("Hand to bot…") {
		t.Fatal("hand-to-bot entry shown while bots disabled")
	}
	app.botsMeta.enabled.Store(true)

	// Confirming the modal calls bots.takeOver with workspace id, goal and new chat choice.
	p6.HandGoal = "Finish the release notes"
	p6.HandNewChat = true
	shellCB := app.botsCallbacks(theme.Dark, true)
	modalTester := ui.NewTester(func(c *ui.Context) { bots.RenderHandToBotModal(c, app.Bots, theme.Dark, shellCB) }, 900, 700)
	modalTester.Frame()
	if !modalTester.HasText("Hand to bot…") || !modalTester.HasText("Alpha") {
		t.Fatalf("hand modal missing bot picker:\n%s", strings.Join(modalTester.Texts(), "\n"))
	}
	if err := modalTester.Click("Hand over"); err != nil {
		t.Fatalf("Click(Hand over): %v", err)
	}
	var params map[string]any
	deadline := time.After(3 * time.Second)
	select {
	case params = <-mu:
	case <-deadline:
		t.Fatal("bots.takeOver not called")
	}
	if params["botId"] != "b1" || params["chat"] != "new" {
		t.Fatalf("takeOver params: %+v", params)
	}
	to, _ := params["takeOver"].(map[string]any)
	ws, _ := to["workspace"].(map[string]any)
	if ws["id"] != "wt_ctx" || to["goal"] != "Finish the release notes" {
		t.Fatalf("takeOver payload: %+v", params)
	}
}
