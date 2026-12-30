package sidebar

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestThreadExpandedSectionKeepsAttention(t *testing.T) {
	s := NewState()
	s.ThreadsView = true
	rows := []Thread{}
	for i, name := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J"} {
		rows = append(rows, Thread{ThreadHome: true, Agent: state.AgentItem{Name: name, SessionID: name, Unread: name == "I"}, Latest: time.Unix(int64(100-i), 0)})
	}
	tt := newTester(t, func() {
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{Palette: theme.Dark, LoadThreads: func([]MachineCatalog) ([]Thread, bool) { return rows, false }, ActiveSessionID: func() string { return "J" }}))
	}, 320, 840)
	tt.Frame()
	for _, name := range []string{"I", "J"} {
		if _, ok := tt.Find("Open thread: " + name); !ok {
			t.Fatal("hidden active or unread conversation", tt.Texts())
		}
	}
	if _, ok := tt.Find("Open thread: G"); ok {
		t.Fatal("group not capped", tt.Texts())
	}
	if err := tt.Click("Show more"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if _, ok := tt.Find("Open thread: G"); !ok {
		t.Fatal("missing expanded conversation", tt.Texts())
	}
	if err := tt.Click("Show fewer"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("Open thread: G"); ok {
		t.Fatal("group not collapsed")
	}
}

func TestThreadUnifiedSwitchAndCustomWake(t *testing.T) {
	s := NewState()
	const title = "Fix the failing totals in the checkout summary"
	rows := []Thread{
		{ThreadHome: true, HostTabID: "tab-a", Agent: state.AgentItem{Name: title, WorktreeID: "home", SessionID: "a", Provider: "codex", CanForkTerminal: true, Urgency: state.UrgencyDone}},
		{ThreadHome: true, HostTabID: "tab-b", Agent: state.AgentItem{Name: "Audio prototype", WorktreeID: "home", SessionID: "b", Provider: "omp", Urgency: state.UrgencyWorking}},
		{Agent: state.AgentItem{Name: "Release checklist", SessionID: "c", WorktreeID: "wt", Provider: "omp", Urgency: state.UrgencyBlocked}, WorkspaceName: "Website"},
	}
	var opened string
	tt := newTester(t, func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Dark.BgBase)).Children(func() {
			ui.Column().Style(style.Width(320), style.Height(style.Fill)).Children(func() {
				Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
					Palette:              theme.Dark,
					LoadThreads:          func([]MachineCatalog) ([]Thread, bool) { return rows, false },
					OnOpenThread:         func(r Thread) { opened = r.Agent.SessionID },
					OnForkThreadTerminal: func(r Thread) { opened = "fork:" + r.HostTabID },
					OnLaunchThread:       func(machine, wt string) { opened = "launch:" + machine + ":" + wt },
				}))
			})
		})
	}, 1280, 900)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	capture := func(name string) {
		if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
	}
	click("Show Threads")
	if !s.ThreadsView || !tt.HasText("Release checklist") || tt.HasText("Open Project Folder…") {
		t.Fatal(tt.Texts())
	}
	click("New thread")
	if opened != "launch::" {
		t.Fatal(opened)
	}
	click("Thread display")
	click("Group threads by Agent status")
	tt.Advance(time.Second)
	tt.Frame()
	capture("unified")
	if err := tt.RightClick("Open thread: Audio prototype"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.Contains(tt.Menu(), "Continue with Terminal Agent") {
		t.Fatal("offered a terminal copy without a saved conversation")
	}
	tt.CloseMenu()
	tt.Frame()
	for _, row := range rows[1:] {
		click("Mark as done: " + row.Agent.Name)
		if s.ThreadChoiceFor(row, time.Now()).Done || opened != "launch::" {
			t.Fatal("disabled action archived or opened a busy thread")
		}
	}
	if err := tt.RightClick("Open thread: " + title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy ID"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "orcaTabId: tab-a\ntabKind: chat\norcaSessionId: a" {
		t.Fatalf("wrong thread reference: %q", got)
	}
	if err := tt.RightClick("Open thread: " + title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Continue with Terminal Agent"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if opened != "fork:tab-a" {
		t.Fatalf("wrong copy target: %q", opened)
	}
	click("Snooze: " + title)
	for _, label := range []string{"15 minutes", "1 hour", "3 hours", "Tomorrow"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %s: %v", label, tt.Texts())
		}
	}
	click("Custom…")
	tt.Advance(time.Second)
	tt.Frame()
	capture("custom-wake")
	tt.Resize(400, 460)
	tt.Frame()
	capture("compact-wake")
	if r, ok := tt.Find("Snooze"); !ok || r.Y+r.H > 460 || r.Y < 0 {
		t.Fatalf("snooze action clipped on short screen: %+v", r)
	}
	tt.Resize(1280, 900)
	tt.Frame()
	tomorrow := threadMorning(time.Now(), false)
	if !threadWakeTime(s.threadSnooze.day.Peek(), s.threadSnooze.clock.Peek().Format("15:04"), time.Now()).Equal(tomorrow) {
		t.Fatal("expected tomorrow morning")
	}
	if err := tt.Focus(tomorrow.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	click("Snooze")
	if got := s.ThreadChoiceFor(rows[0], time.Now()).SnoozedUntil; got != tomorrow.AddDate(0, 0, 1).UnixMilli() {
		t.Fatalf("arrow navigation picked %v", time.UnixMilli(got))
	}
	if !tt.HasText("Snoozed") || tt.HasText("Open thread: "+title) {
		t.Fatal(tt.Texts())
	}
	click("Expand Snoozed threads")
	click("Wake thread: " + title)
	click("Open thread: " + title)
	if opened != "a" {
		t.Fatalf("woke wrong conversation: %s", opened)
	}
	click("Show Workspaces")
	if s.ThreadsView || !tt.HasText(title) || !tt.HasText("Audio prototype") {
		t.Fatal(tt.Texts())
	}
}

func TestThreadHomeMachinePickerAndPreview(t *testing.T) {
	s := NewState()
	var launches []string
	tt := newTester(t, func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(300), style.Height(style.Fill)).Children(func() {
				Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
					Palette: theme.Dark,
					Machines: func() []MachineCatalog {
						return []MachineCatalog{{Name: "Laptop"}, {Name: "Studio", ID: "studio", Active: true}, {Name: "Offline", ID: "off", Status: "Disconnected"}}
					},
					LoadThreads: func([]MachineCatalog) ([]Thread, bool) {
						return []Thread{{ThreadHome: true, MachineName: "Studio", WorkspaceName: "internal-folder", Agent: state.AgentItem{SessionID: "s", MachineID: "studio", Name: "Design review", Provider: "codex", Urgency: state.UrgencyDone, Unread: true}}}, false
					},
					OnStartThread: func(machine, workspace string) { launches = append(launches, machine+":"+workspace) },
				}))
			})
		})
	}, 680, 520)
	tt.Frame()
	if tt.HasText("internal-folder") {
		t.Fatal("Home leaked internal folder name")
	}
	if err := tt.Hover("Open thread: Design review"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("Agent finished · Unread") || !tt.HasText("No project · Studio") {
		t.Fatalf("wrong hover details: %v", tt.Texts())
	}
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "thread-home.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	for _, label := range []string{"New thread", "New thread in…", "New thread in Home · Laptop"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if tt.HasText("No project · Offline") {
			t.Fatal("offered disconnected Home")
		}
	}
	if !slices.Equal(launches, []string{"studio:", ":"}) {
		t.Fatalf("wrong machines: %v", launches)
	}
}

func TestThreadsTimelineAndOwnerChoices(t *testing.T) {
	s := NewState()
	s.LegacySidebar = true
	at := time.Now().Add(-5 * time.Minute)
	working := Thread{
		Agent:         state.AgentItem{Name: "Live request", MachineID: "local", WorktreeID: "docs", SessionID: "shared", Urgency: state.UrgencyDone},
		WorkspaceName: "Documentation", Latest: at,
	}
	blocked := Thread{
		Agent:         state.AgentItem{Name: "Approve deploy", MachineID: "local", WorktreeID: "docs", TerminalHandle: "term-1", Provider: "codex", Urgency: state.UrgencyBlocked},
		WorkspaceName: "Documentation", Latest: at.Add(-time.Minute),
	}
	saved := Thread{
		Agent:         state.AgentItem{Name: "Earlier incident", MachineID: "studio", WorktreeID: "service", SessionID: "shared"},
		WorkspaceName: "Service", Latest: at.Add(time.Second), Closed: true,
	}
	botChat := Thread{
		Agent:         state.AgentItem{Name: "Bot chatter", MachineID: "local", WorktreeID: "bot-home", SessionID: "bot", Urgency: state.UrgencyWorking},
		WorkspaceName: "Bot", Latest: at,
	}
	rows := []Thread{saved, working, blocked, botChat}
	var opened, closed ThreadKey
	var closedAgent string
	var started [][2]string
	tester := newTester(t, func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		Render(s, nil, withSnap(state.Snapshot{}, Callbacks{
			Palette:  theme.Dark,
			BotHomes: func() map[string]bool { return map[string]bool{BotHomeKey("local", "bot-home"): true} },
			Machines: func() []MachineCatalog {
				return []MachineCatalog{{
					ID: "local", Name: "Laptop", Active: true, Projects: []state.Project{{ID: "p1", Name: "Orbit", Path: "/repos/orbit"}},
					Spaces: []state.Worktree{{ID: "docs", RepoID: "p1", Name: "Documentation", Path: "/repos/orbit/docs"}, {ID: "bot-home", Name: "Bot", Path: "/bots/one"}},
				}}
			},
			OnStartThread: func(machine, workspace string) { started = append(started, [2]string{machine, workspace}) },
			LoadThreads:   func([]MachineCatalog) ([]Thread, bool) { return slices.Clone(rows), false },
			OnOpenThread:  func(row Thread) { opened = row.Key() },
			OnCloseThread: func(row Thread) { closed = row.Key() },
			OnCloseAgent:  func(a *state.AgentItem) { closedAgent = a.TerminalHandle },
		}))
	}, 300, 700)
	tester.Frame()
	// Threads shows beside Projects without a setting or a click.
	needs, seenNeeds := tester.Find("Open thread: Approve deploy")
	live, seenLive := tester.Find("Open thread: Live request")
	earlier, seenEarlier := tester.Find("Reopen thread: Earlier incident")
	if !seenNeeds || !seenLive || !seenEarlier || !(earlier.Y < live.Y && live.Y < needs.Y) {
		t.Fatalf("live and closed conversations should share recency order: %v", tester.Texts())
	}
	projects, _ := tester.Find("Projects")
	threads, _ := tester.Find("Collapse Threads")
	if !(projects.Y < threads.Y) {
		t.Fatalf("Threads should sit under Projects: projects=%+v threads=%+v", projects, threads)
	}
	if !tester.HasText("Documentation") {
		t.Fatalf("a thread should name its workspace by default: %v", tester.Texts())
	}
	if err := tester.Click("Thread display"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Workspace name"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.ThreadDisplay.HideWorkspace || tester.HasText("Documentation") {
		t.Fatalf("the display menu should hide the workspace name: %v", tester.Texts())
	}
	if err := tester.Click("Workspace name"); err != nil || s.ThreadDisplay.HideWorkspace {
		t.Fatalf("the display menu should show the workspace name again, err %v", err)
	}
	s.threadDisplayOpen.Set(false)
	tester.Frame()
	if err := tester.Click("New thread"); err != nil || len(started) != 1 || started[0] != [2]string{"local", ""} {
		t.Fatalf("New thread should start in Home: %v, err %v", started, err)
	}
	if err := tester.Click("New thread in…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("New thread in Home"); !ok {
		t.Fatalf("the picker should offer Home: %v", tester.Texts())
	}
	if tester.HasText("Bot") {
		t.Fatal("a bot's home is no place to start a thread")
	}
	if err := tester.Click("New thread in Orbit / Documentation"); err != nil || len(started) != 2 || started[1] != [2]string{"local", "docs"} {
		t.Fatalf("the picker should start in the chosen workspace: %v, err %v", started, err)
	}
	tester.Frame()
	if _, ok := tester.Find("Resize projects and threads"); !ok {
		t.Fatal("Threads should have a seam to drag against Projects")
	}
	if tester.HasText("Bot chatter") {
		t.Fatal("a bot's chat belongs to Bots")
	}
	if err := tester.Click("Close thread: Approve deploy"); err != nil || closedAgent != "term-1" {
		t.Fatalf("closing a terminal agent routed to %q, err %v", closedAgent, err)
	}
	if err := tester.Click("Close thread: Live request"); err != nil || closed != working.Key() {
		t.Fatalf("closing a chat routed to %+v, err %v", closed, err)
	}
	if opened != (ThreadKey{}) {
		t.Fatalf("close must not open the thread: %+v", opened)
	}
	if err := tester.Click("Mark as done: Live request"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Live request") || !tester.HasText("Earlier incident") || opened != (ThreadKey{}) {
		t.Fatalf("moving to Done opened or hid a different session: %v", tester.Texts())
	}
	if err := tester.Click("Expand Done threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "threads-v2.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tester.Click("Mark as not done: Live request"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Live request") || s.ThreadChoiceFor(working, time.Now()).Done || opened != (ThreadKey{}) {
		t.Fatalf("restoring a thread should not open its tab: %v", tester.Texts())
	}
	if err := tester.Click("Reopen thread: Earlier incident"); err != nil || opened != saved.Key() {
		t.Fatalf("history click routed to %+v, err %v", opened, err)
	}
	if _, ok := tester.Find("Close thread: Earlier incident"); ok {
		t.Fatal("history has no tab to close")
	}
	if err := tester.RightClick("Open thread: Live request"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.ChooseMenuItem("Snooze", "1 hour"); err != nil {
		t.Fatal(err, tester.Menu())
	}
	tester.Frame()
	if tester.HasText("Live request") || !tester.HasText("Snoozed") || opened != saved.Key() {
		t.Fatalf("snooze should move only the selected thread: %v", tester.Texts())
	}
	if err := tester.Click("Search projects and workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Type("live")
	tester.Frame()
	if !tester.HasText("Live request") || tester.HasText("Approve deploy") {
		t.Fatalf("search should narrow threads and unfold their sections: %v", tester.Texts())
	}
	tester.Type(" nothing matching")
	tester.Frame()
	if !tester.HasText("No threads match") {
		t.Fatal("search did not say that no thread matches")
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Collapse Threads"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.ThreadsFolded || tester.HasText("Approve deploy") {
		t.Fatal("folding Threads should hide its list and be remembered")
	}
	if err := tester.Click("Expand Threads"); err != nil {
		t.Fatal(err)
	}
	rows = nil
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("No threads yet. Start a chat here or in a workspace.") {
		t.Fatalf("no conversations should say what will show here: %v", tester.Texts())
	}
}
