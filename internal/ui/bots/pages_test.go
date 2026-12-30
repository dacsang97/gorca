package bots

import (
	"errors"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestScheduleATaskAndItsPrecheck(t *testing.T) {
	s := areaState()
	s.Tab = TabSchedules
	var scheduled, precheck string
	cb := Callbacks{
		Palette:       theme.Light,
		OnSetPrecheck: func(_ Bot, a Automation, command string) { precheck = a.ID + " " + command },
		LocalActions: LocalActions{OnSchedule: func(b Bot, name, prompt, rule string) {
			scheduled = strings.Join([]string{b.ID, name, prompt, rule}, "|")
		}},
	}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 900)
	settle(tt)
	click := clicker(t, tt)
	click("+ Schedule a task")
	tt.Type("Brief")
	click("Instructions")
	tt.Type("Read updates")
	click("Weekdays")
	click("Schedule")
	if scheduled != "a|Brief|Read updates|FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=0" {
		t.Fatalf("scheduled %q", scheduled)
	}
	s.Schedule = Schedule{}
	s.Rev.Touch()
	settle(tt)
	click("Precheck for Morning brief")
	tt.Type("make ok")
	settle(tt)
	click("Set")
	if precheck != "am make ok" || !s.Busy["precheck-set-am"] {
		t.Fatalf("precheck %q", precheck)
	}
	checkReactive(t, tt)
}

func TestGroupIsMade(t *testing.T) {
	s := areaState()
	var made string
	cb := Callbacks{Palette: theme.Light, LocalActions: LocalActions{
		OnGroupCreate: func(name string, members []string) { made = name + " " + strings.Join(members, ",") },
	}}
	tt := ui.NewTester(func() { Render(s, cb) }, 1000, 700)
	settle(tt)
	s.openPage("group")
	s.Rev.Touch()
	settle(tt)
	click := clicker(t, tt)
	tt.Type("Crew")
	click("Scout")
	click("Create group")
	if made != "" {
		t.Fatal("made a group of one bot")
	}
	click("Tess")
	click("Create group")
	if made != "Crew a,b" {
		t.Fatalf("made %q", made)
	}
	checkReactive(t, tt)
}

func TestTemplateGalleryByKeyboard(t *testing.T) {
	for _, width := range []float32{1200, 700} {
		s := NewState()
		s.StartNewBot()
		s.NewBot.Panel = "template"
		tt := ui.NewTester(func() { RenderNewBot(s, Callbacks{Palette: theme.Light}, nil) }, width, 800)
		settle(tt)
		rows := s.NewBot.browser.matches()
		for range 12 {
			tt.Key(0, ui.KeyDown)
		}
		settle(tt)
		want := rows[12]
		if s.NewBot.browser.selected != want.ID {
			t.Fatalf("%g: selected %q, want %q", width, s.NewBot.browser.selected, want.ID)
		}
		if err := tt.Click(want.Name); err != nil {
			t.Fatalf("%g: the selected row is not in view: %v", width, err)
		}
		settle(tt)
		checkReactive(t, tt)
		if width < 780 {
			if tt.HasText("Bot templates") || !tt.HasText("Use template") {
				t.Fatal(tt.Texts())
			}
			clicker(t, tt)("Use template")
		} else {
			clicker(t, tt)("Search templates")
			tt.Key(0, ui.KeyEnter)
			settle(tt)
		}
		if s.NewBot.Template != want || s.NewBot.Panel != "" {
			t.Fatalf("%g: used %v", width, s.NewBot.Template)
		}
	}
}

func TestImportABot(t *testing.T) {
	s := NewState()
	s.StartNewBot()
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnImport: func() { s.Busy["sources"] = true }}}
	tt := ui.NewTester(func() { RenderNewBot(s, cb, nil) }, 700, 700)
	settle(tt)
	click := clicker(t, tt)
	click("Import")
	if !tt.HasText("Looking for local bots…") {
		t.Fatal(tt.Texts())
	}
	src := Source{App: "Hermes"}
	DecodeInto([]map[string]any{{"name": "Old", "absolutePath": "/old", "runtimeAgent": "codex"}}, &src.Bots)
	delete(s.Busy, "sources")
	s.Sources = []Source{src}
	s.Rev.Touch()
	settle(tt)
	click("Old · Hermes")
	if d := s.NewBot; d.Name != "Old" || d.ImportPath != "/old" || agents[d.Agent] != "codex" || !tt.HasText("Import bot") {
		t.Fatalf("%+v %v", s.NewBot, tt.Texts())
	}
	// A dialog at work does not close.
	s.Busy["create"] = true
	s.Rev.Touch()
	settle(tt)
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if s.NewBot == nil || !tt.HasText("Import bot") {
		t.Fatal("escape dropped a bot being made")
	}
	delete(s.Busy, "create")
	s.Rev.Touch()
	settle(tt)
	click("Cancel")
	if s.NewBot != nil {
		t.Fatal("cancel kept the draft")
	}
	checkReactive(t, tt)
}

func TestSettingsPagesOfABot(t *testing.T) {
	s := areaState()
	b := s.Bots[0]
	b.WorkspaceID = "folder:a"
	b.LookAroundOn = true // the page shows its options for a bot that looks
	s.Bots[0] = b
	loads := 0
	var renamed string
	look := map[string]any{}
	cb := Callbacks{
		Palette:       theme.Light,
		OnRename:      func(_ Bot, name string) { renamed = name },
		OnLookOptions: func(_ Bot, updates map[string]any) { look = updates },
		LoadSkills: func(_ Bot, finish func([]string, error)) {
			if loads++; loads == 1 {
				finish(nil, errors.New("no folder"))
				return
			}
			finish([]string{"deploy"}, nil)
		},
	}
	tt := ui.NewTester(func() { newView(s, cb).aboutID("a").settings() }, 420, 1400)
	settle(tt)
	click := clicker(t, tt)
	click("Rename bot")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Tess")
	settle(tt)
	if !tt.HasText("A bot already uses this name.") {
		t.Fatal(tt.Texts())
	}
	tt.Type("a")
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if renamed != "Tessa" {
		t.Fatalf("renamed %q", renamed)
	}
	click("Open Skills")
	if !tt.HasText("no folder") {
		t.Fatal(tt.Texts())
	}
	click("Refresh skills")
	if !tt.HasText("deploy") || loads != 2 {
		t.Fatal(loads, tt.Texts())
	}
	click("Back to Settings")
	click("Open Look around")
	click("Mornings")
	if look["every"] != "mornings" {
		t.Fatal(look)
	}
	click("Focus")
	tt.Type("flaky tests")
	settle(tt)
	click("Save focus")
	if look["focus"] != "flaky tests" {
		t.Fatal(look)
	}
	checkReactive(t, tt)
}

func TestItemsPageAnswersAQuestion(t *testing.T) {
	s := areaState()
	s.Tab = TabItems
	var option string
	cb := Callbacks{Palette: theme.Light, OnAnswer: func(b Bot, it Item, ask int, o, _ string) { option = b.ID + it.Title + o }}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 900)
	settle(tt)
	clicker(t, tt)("Yes")
	if option != "aShipYes" {
		t.Fatalf("answered %q", option)
	}
	checkReactive(t, tt)
}

func TestToolArgumentsMoveUpWhenOneGoes(t *testing.T) {
	s := NewState()
	e := &ToolEditor{Name: "fetch", Version: 1, Command: "uvx", Args: []string{"one", "two", "three"}}
	s.Panel.prefs.editor = e
	s.Panel.prefs.page = "Tools"
	cb := Callbacks{Palette: theme.Light, LocalActions: LocalActions{SaveTool: func(Bot, *ToolEditor) {}}}
	tt := ui.NewTester(func() { newView(s, cb).about(rx.Const(Bot{ID: "b", Name: "Scout"})).settings() }, 700, 800)
	settle(tt)
	click := clicker(t, tt)
	click("Remove argument 2")
	click("Argument 2")
	tt.Type("!")
	settle(tt)
	click("Add argument")
	if got := strings.Join(e.Args, ","); !strings.Contains(got, "one,") || !strings.Contains(got, "!") || strings.Contains(got, "two") || len(e.Args) != 3 {
		t.Fatal(got)
	}
	checkReactive(t, tt)
}

func TestSidebarStartsABotAndAGroup(t *testing.T) {
	s := NewState()
	tt := ui.NewTester(func() { RenderSidebar(s, Callbacks{Palette: theme.Light}, rx.Const(false)) }, 300, 500)
	settle(tt)
	click := clicker(t, tt)
	click("New bot")
	if s.NewBot == nil {
		t.Fatal("no dialog")
	}
	s.NewBot = nil
	s.SetBots([]Bot{{ID: "a", Name: "Scout"}, {ID: "b", Name: "Tess"}})
	s.Rev.Touch()
	settle(tt)
	click("New bot, group or folder")
	click("New group")
	if s.Page != "group" {
		t.Fatal(s.Page)
	}
	click("New bot, group or folder")
	click("Browse templates")
	if s.NewBot == nil || s.NewBot.Panel != "template" {
		t.Fatal(s.NewBot)
	}
	checkReactive(t, tt)
}

func TestStructuredWorkerRowOpensWorkerSessionInsideBotTabStrip(t *testing.T) {
	s := areaState()
	s.Details["a"].Chats = []Chat{
		{ID: "home-a", Home: true, Title: "Home"},
		{ID: "side-a", Title: "Design polish"},
	}
	s.Details["a"].Work = []Work{
		{
			DispatchID:   "dsp_structured_1",
			ChatID:       "side-a",
			TaskID:       "task_1",
			Title:        "Audit CozyMotion curves",
			WorkerStatus: "running",
			SessionID:    "sess_worker_1",
			Agent:        "codex",
			WorktreeID:   "wt_child_1",
		},
	}
	var renderedSession, renderedAgent, renderedWorkspace string
	cb := Callbacks{
		Palette: theme.Light,
		RenderChat: func(b Bot) {
			renderedSession = b.ChatSessionID
			renderedAgent = b.Agent
			renderedWorkspace = b.WorkspaceID
			ui.Text("chat:" + b.ChatSessionID)
		},
	}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 900)
	settle(tt)

	// Open Bot Chats panel and click the structured worker -> opens `sess_worker_1`
	// as a tab inside the Bot (NOT jumping to Projects), carrying the worker's agent and workspace!
	click := clicker(t, tt)
	click("Bot Chats")
	click("Audit CozyMotion curves")
	if s.ChatID != "sess_worker_1" {
		t.Fatalf("expected clicking structured worker to open sess_worker_1, got %q", s.ChatID)
	}
	if renderedSession != "sess_worker_1" || renderedAgent != "codex" || renderedWorkspace != "wt_child_1" {
		t.Fatalf("expected worker tab rendered with sess_worker_1/codex/wt_child_1, got %q/%q/%q", renderedSession, renderedAgent, renderedWorkspace)
	}
	if !tt.HasText("Worker") || !tt.HasText("Audit CozyMotion curves") {
		t.Fatalf("expected Worker tab title in bot tabstrip, got texts: %v", tt.Texts())
	}
	checkReactive(t, tt)

	// Also verify Bots sidebar shows the live worker indented under its chat and opens it on click!
	s.ChatID = ""
	s.Rev.Touch()
	sb := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(true)) }, 320, 600)
	settle(sb)
	clicker(t, sb)("Audit CozyMotion curves")
	if s.ChatID != "sess_worker_1" {
		t.Fatalf("expected clicking sidebar worker row to open sess_worker_1, got %q", s.ChatID)
	}
	checkReactive(t, sb)

	// The worker and the active item independently keep the bot at work.
	working := func() bool {
		for _, entry := range s.sidebarEntries(cb, true) {
			if entry.bot.ID == "a" {
				return entry.running
			}
		}
		return false
	}
	s.Details["a"].Items[1].Status = "done"
	if !working() {
		t.Fatal("a running worker does not have its bot at work")
	}
	s.Details["a"].Items[1].Status = "working"
	s.ChatID = ""
	s.Details["a"].Work[0].WorkerStatus = "idle"
	s.Rev.Touch()
	settle(sb)
	if !working() {
		t.Fatal("a resting worker hid the active item")
	}
	s.Details["a"].Items[1].Status = "done"
	s.Rev.Touch()
	settle(sb)
	if working() || !sb.HasText("Audit CozyMotion curves") {
		t.Fatalf("a resting worker: working=%v, sidebar %v", working(), sb.Texts())
	}
	checkReactive(t, sb)
}
