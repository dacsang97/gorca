package bots

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func rightPanelTester(t *testing.T, b Bot, width float32, cb Callbacks) (*State, *ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{b})
	s.Details[b.ID] = &Detail{}
	cb.Palette = theme.Dark
	tt := mountBot(t, s, cb, b.ID, (*view).rightPanel, width, 700)
	return s, tt, clicker(t, tt)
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

// A bot with no items whose chats wait for the owner lists those chats, approvals first, instead of
// saying there is nothing; a row opens its chat at the prompt.
func TestRightPanelHomeListsChatsWaitingForTheOwner(t *testing.T) {
	const empty = "No items yet"
	b := Bot{ID: "b", Name: "Scout", Agent: "claude"}
	var opened []Chat
	selected := ""
	s, tt, click := rightPanelTester(t, b, 380, Callbacks{
		OnSelect:    func(id string) { selected = id },
		OnRevealAsk: func(_ Bot, ch Chat) { opened = append(opened, ch) },
	})
	settle(tt)
	if !tt.HasText(empty) || tt.HasText("Needs you") {
		t.Fatalf("nothing waits: %v", tt.Texts())
	}
	home := Chat{ID: "home", Home: true, Status: "running", NeedsReply: true, Ask: ChatAsk{ItemID: "q1", Text: "Which env?"}}
	side := Chat{ID: "side", Title: "Audit", Status: "running", NeedsReply: true, Ask: ChatAsk{ItemID: "p1", Approval: true, Tool: "bash", Text: "git log\n--oneline"}}
	busy := Chat{ID: "busy", Title: "Busy chat", Status: "running"}
	s.Details["b"] = &Detail{Chats: []Chat{home, busy, side}}
	s.Rev.Touch()
	settle(tt)
	for _, want := range []string{"Needs you", "2 need your attention", "Your chat with Scout", "Which env?", "Audit", "Permission · bash · git log --oneline"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %v", want, tt.Texts())
		}
	}
	if tt.HasText(empty) || tt.HasText("Busy chat") {
		t.Errorf("shows what does not wait: %v", tt.Texts())
	}
	approval, _ := tt.Find("Audit")
	question, _ := tt.Find("Your chat with Scout")
	if approval.Y >= question.Y {
		t.Errorf("the approval at %v is not over the question at %v", approval.Y, question.Y)
	}
	click("Audit")
	if len(opened) != 1 || opened[0].ID != "side" || opened[0].Ask.ItemID != "p1" || selected != "b" || s.ChatID != "side" {
		t.Fatalf("opened %+v, bot %q, chat %q", opened, selected, s.ChatID)
	}
	click("Your chat with Scout")
	if len(opened) != 2 || opened[1].Ask.ItemID != "q1" || s.ChatID != "" {
		t.Fatalf("opened %+v, chat %q", opened, s.ChatID)
	}

	// Answered: the row goes and the empty state is back.
	home.NeedsReply, side.NeedsReply = false, false
	s.Details["b"] = &Detail{Chats: []Chat{home, busy, side}}
	s.Rev.Touch()
	settle(tt)
	if !tt.HasText(empty) || tt.HasText("Needs you") {
		t.Fatalf("still waiting: %v", tt.Texts())
	}
}

func TestItemEditBeforeSending(t *testing.T) {
	for _, multi := range []bool{false, true} {
		s, tt, click := rightPanelTester(t, Bot{ID: "scout", Name: "Scout"}, 400, Callbacks{OnAnswer: func(_ Bot, _ Item, _ int, answer, _ string) { t.Fatalf("sent before confirmation: %q", answer) }})
		s.Details["scout"] = &Detail{Items: []Item{{Number: 239, Title: "Review demo", Status: "needs_you", Questions: []Question{{Text: "What should we test?", Multi: multi, Options: []string{"Ambient | Compare ten minutes", "Focus | Check the loop"}, Recommended: 2}}}}}
		s.Rev.Touch()
		settle(tt)
		click("Review demo")
		for _, tc := range []struct {
			key    ui.Key
			target string
		}{{ui.KeyDown, "Focus"}, {ui.KeyDown, "Ambient"}, {ui.KeyDown, "Other answer"}, {ui.KeyDown, "Focus"}, {ui.KeyUp, "Other answer"}} {
			tt.Key(ui.Cmd, tc.key)
			settle(tt)
			if !tt.Focused(tc.target) {
				t.Fatalf("focus should be on %s: %v", tc.target, tt.Texts())
			}
		}
		click("Reply to item")
		tt.Type("Test")
		want := "Test Ambient "
		if multi {
			click("Focus")
			click("Other answer")
			tt.Type("Wind")
			want = "Test Focus, Ambient, Wind "
		}
		tt.HoldModifiers(choose(multi, ui.Alt, ui.Shift))
		click("Ambient")
		tt.HoldModifiers(0)
		if got := s.Drafts["item-scout-239"]; got != want || !tt.Focused("Reply to item") {
			t.Fatalf("draft %q, expected %q with composer focus", got, want)
		}
		checkReactive(t, tt)
	}
}

func TestItemMultiPicksSendOnlyLabels(t *testing.T) {
	var replies []string
	s, tt, click := rightPanelTester(t, Bot{ID: "research", Name: "Research"}, 405, Callbacks{OnAnswer: func(_ Bot, _ Item, _ int, option, _ string) { replies = append(replies, option) }})
	s.Details["research"] = &Detail{Items: []Item{{
		Number: 239, Title: "Review demo", Status: "needs_you",
		Questions: []Question{{Text: "What should we test?", Multi: true, Options: []string{"Ambient | Loop for ten minutes", "Focus | Compare against the sample", "Sleep"}}},
	}}}
	s.Rev.Touch()
	settle(tt)
	click("Review demo")
	tt.Key(0, ui.Key2)
	settle(tt)
	click("Ambient")
	if len(replies) != 0 {
		t.Fatalf("picked before Send: %v", replies)
	}
	click("Other answer")
	tt.Type("Wind")
	settle(tt)
	click("Send")
	if len(replies) != 1 || replies[0] != "Ambient, Focus, Wind" {
		t.Fatalf("reply: %v", replies)
	}
}

// Long answers wrap inside the item's card, recommended or not; a short one keeps its size.
func TestItemPageWrapsLongAnswers(t *testing.T) {
	const width = 360
	long := "Đợt 1: mất mail, mất dữ liệu khi import, editor mất phần đang gõ, rồi tới các lỗi còn lại"
	other := "Sửa hết 15 lỗi Critical và High trên main trước khi làm bất cứ việc nào khác trong tuần này"
	answered := ""
	b := Bot{ID: "b", Name: "OverLord", Agent: "claude"}
	s, tt, click := rightPanelTester(t, b, width, Callbacks{OnAnswer: func(_ Bot, _ Item, _ int, option, _ string) { answered = option }})
	s.Details["b"] = &Detail{Items: []Item{{
		Number: 1, Title: "Audit repo", Status: "needs_you",
		Questions: []Question{{Text: "Sửa phần nào trước?", Options: []string{long, other, "Chưa sửa"}, Recommended: 1}},
	}}}
	s.Rev.Touch()
	settle(tt)
	click("Audit repo")
	short, ok := tt.Find("Chưa sửa")
	if !ok {
		t.Fatalf("no short answer: %v", tt.Texts())
	}
	if !tt.HasText("Suggested") {
		t.Fatalf("missing Suggested badge on recommended row: %v", tt.Texts())
	}
	for _, label := range []string{long, other} {
		at, ok := tt.Find(label)
		if !ok {
			t.Fatalf("%q missing: %v", label, tt.Texts())
		}
		// The card's own padding is inside the panel's.
		if at.X < 20 || at.X+at.W > width-20 {
			t.Errorf("%q leaves the card: %+v", label, at)
		}
		if at.H < short.H+10 {
			t.Errorf("%q is not on more lines: %+v, short %+v", label, at, short)
		}
		if at.Y+at.H > short.Y {
			t.Errorf("%q at %+v runs into the next answer at %+v", label, at, short)
		}
	}
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "item-long-answers.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	click(long)
	if answered != long {
		t.Fatalf("answered %q", answered)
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
	s.Rev.Touch()
	settle(tt)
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
	s.Rev.Touch()
	settle(tt)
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
	s.Rev.Touch()
	mountBot(t, s, Callbacks{Palette: theme.Dark, SettingsAgents: func() map[string]bool { asked++; return nil }}, "b", (*view).rightPanel, 380, 700)
	if asked == 0 {
		t.Fatal("opening Settings did not start reading the agent list, so Generate a picture appears late")
	}
}
