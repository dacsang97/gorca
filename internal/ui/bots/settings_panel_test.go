package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type panelCalls struct {
	pause  []bool
	notif  []string
	agent  []string
	tab    []int
	shared int
	upkeep []string
	stale  []string
	open   []string
}

func panelFixture(width, height int) (*State, *panelCalls, *ui.Tester) {
	s := phase2State()
	s.SetBots([]Bot{{
		ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", Specialty: "Keeps the repo tidy.",
		HomePath: "/tmp/bots/alpha", ItemsStale: "7", Notifications: map[string]bool{"needsPermission": true},
	}})
	s.SelectedID, s.Tab = "b1", TabChat
	calls := &panelCalls{}
	cb := Callbacks{
		Palette:        theme.Dark,
		OnPause:        func(_ Bot, paused bool) { calls.pause = append(calls.pause, paused) },
		OnNotification: func(_ Bot, key string, on bool) { calls.notif = append(calls.notif, key) },
		OnSetAgent:     func(_ Bot, agent string) { calls.agent = append(calls.agent, agent) },
		OnTab:          func(tab int) { calls.tab = append(calls.tab, tab); s.Tab = tab },
		OnPrepareShare: func(Bot) { calls.shared++ },
		OnSetTidyUp: func(_ Bot, on bool, every, at string) {
			if on {
				calls.upkeep = append(calls.upkeep, every+" "+at)
			}
		},
		OnItemsStale: func(_ Bot, value string) { calls.stale = append(calls.stale, value) },
		OnOpenFile:   func(_ Bot, path string) { calls.open = append(calls.open, path) },
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, width, height)
	tester.Frame()
	return s, calls, tester
}

func TestSettingsPanelDefaultsOpenWithGroupedRows(t *testing.T) {
	_, calls, tester := panelFixture(1440, 900)
	texts := textsOf(tester)
	for _, want := range []string{
		"Agent", "Permission mode", "Active", "Computer", "Home folder", "Bound project", "alpha", "Memory upkeep", "Look around",
		"Items stale after", "Soul and memory", "Soul", "Memory", "Access", "Connectors", "Who can ask", "Tools",
		"Skills", "Sharing", "Notifications", "When it needs your permission", "When it finishes", "When it could not finish",
		"Keeps the repo tidy.",
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("panel missing %q:\n%s", want, texts)
		}
	}
	if len(calls.pause)+len(calls.notif)+len(calls.agent) != 0 {
		t.Fatalf("rendering wrote: %+v", calls)
	}
}

func TestSettingsPanelAccessSummaries(t *testing.T) {
	own := &OwnSkillsView{}
	for _, tc := range []struct {
		name string
		scan *SkillScan
		want string
	}{
		{"not loaded", nil, ""},
		{"own unavailable", &SkillScan{}, ""},
		{"empty", &SkillScan{Own: own}, "None"},
		{"sources not skills", &SkillScan{
			Own:      &OwnSkillsView{Skills: []SkillInfo{{Name: "one"}, {Name: "two"}}, AgentOnly: []SkillInfo{{Name: "three"}}},
			Projects: []SkillProjectView{{Status: "local", ReviewStatus: "approved"}, {Status: "local", ReviewStatus: "needsReview"}, {Status: "remote"}, {Status: "missing"}},
		}, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := skillSourcesLabel(tc.scan); got != tc.want {
				t.Fatalf("skills summary = %q, want %q", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		shares []OwnedShare
		want   string
	}{{nil, ""}, {[]OwnedShare{}, "Off"}, {[]OwnedShare{{ID: "one"}}, "On"}} {
		if got := sharingLabel(tc.shares); got != tc.want {
			t.Fatalf("sharing summary = %q, want %q", got, tc.want)
		}
	}

	s, calls, tester := panelFixture(1440, 900)
	scan := &SkillScan{Own: &OwnSkillsView{Skills: []SkillInfo{{Name: "one"}}}}
	s.Apply(Refresh{Seq: s.Applied + 1, Bots: s.Bots, Details: map[string]*Detail{"b1": {Skills: scan}}, Shares: []OwnedShare{{ID: "share", BotID: "b1"}, {ID: "other", BotID: "b2"}}})
	tester.Frame()
	if got := skillSourcesLabel(s.Detail("b1").Skills); got != "1" {
		t.Fatalf("loaded skills summary = %q", got)
	}
	if got := sharingLabel(s.Detail("b1").Shares); got != "On" {
		t.Fatalf("loaded sharing summary = %q", got)
	}
	if len(calls.pause)+len(calls.notif)+len(calls.agent)+calls.shared != 0 {
		t.Fatalf("rendering wrote: %+v", calls)
	}
}

func TestSettingsPanelToggleHidesAndShows(t *testing.T) {
	s, _, tester := panelFixture(1440, 900)
	if err := tester.Click("Hide settings panel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.SettingsPanelClosed || strings.Contains(textsOf(tester), "Who can ask") {
		t.Fatalf("panel still shown after hide:\n%s", textsOf(tester))
	}
	if err := tester.Click("Show settings panel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.SettingsPanelClosed || !strings.Contains(textsOf(tester), "Who can ask") {
		t.Fatal("panel did not return")
	}
}

func TestSettingsPanelDrillInAndWritesOnlyOnClick(t *testing.T) {
	s, calls, tester := panelFixture(1440, 900)
	if err := tester.Click("Agent settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "agent" {
		t.Fatalf("section = %q", s.PanelSection)
	}
	texts := textsOf(tester)
	if !strings.Contains(texts, "Back to settings") && !strings.Contains(texts, "Agent") {
		t.Fatalf("no drill-in view:\n%s", texts)
	}
	if len(calls.agent) != 0 {
		t.Fatalf("drill-in wrote: %+v", calls.agent)
	}
	if err := tester.Click("Back to settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "" {
		t.Fatal("back did not return to the overview")
	}
	// Toggles write once, on click: Active and a notification.
	if err := tester.Click("Toggle Active"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls.pause) != 1 || !calls.pause[0] {
		t.Fatalf("pause calls = %v (turning Active off pauses)", calls.pause)
	}
	if err := tester.Click("Toggle When it finishes"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls.notif) != 1 || calls.notif[0] != "taskComplete" {
		t.Fatalf("notif calls = %v", calls.notif)
	}
	// Soul drill-in reuses the SOUL panel.
	if err := tester.Click("Soul settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.PanelSection != "soul" {
		t.Fatalf("section = %q", s.PanelSection)
	}
}

func TestSettingsPanelMemoryAndSchedule(t *testing.T) {
	s, calls, tester := panelFixture(1440, 1300)
	b := s.Bots[0]
	b.ItemsStale, b.TidyUpEvery, b.TidyUpAt = "30", "week", "05:00"
	d := &Detail{
		MemoryTopics: &MemoryTopicFiles{Files: []string{"release.md"}, Archive: true},
		MemoryHistory: []MemoryRow{{ID: "a", ByKind: "owner", Undoable: true},
			{ID: "b", ByKind: "undo", ByOf: "a"}},
		TidyUp: &TidyUpView{Last: &TidyUpSummary{Moved: 2}},
	}
	d.SetHomeFile("SOUL.md", "Keep releases moving.")
	d.SetHomeFile("MEMORY.md", "- Release checklists")
	s.Apply(Refresh{Seq: 1, Bots: []Bot{b}, Details: map[string]*Detail{b.ID: d}})
	tester.Frame()
	if got := textsOf(tester); !strings.Contains(got, "1 topic file") || !strings.Contains(got, "30 days") {
		t.Fatalf("overview did not show known values:\n%s", got)
	}
	if len(calls.upkeep)+len(calls.stale)+len(calls.open) != 0 {
		t.Fatalf("render produced callbacks: %+v", calls)
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("Toggle memory upkeep")
	if len(calls.upkeep) != 1 || calls.upkeep[0] != "week 05:00" {
		t.Fatalf("upkeep did not retain schedule: %v", calls.upkeep)
	}
	click("Stale after")
	click("5 days")
	if len(calls.stale) != 1 || calls.stale[0] != "5" {
		t.Fatalf("cannot replace legacy threshold: %v", calls.stale)
	}
	click("Memory upkeep settings")
	if !strings.Contains(textsOf(tester), "2 moved") {
		t.Fatal("persisted upkeep history missing from drill-in")
	}
	click("Back to settings")
	click("Memory settings")
	if !strings.Contains(textsOf(tester), "Release checklists") {
		t.Fatal("refreshed memory facts not shown")
	}
	click("History")
	if !strings.Contains(textsOf(tester), "Undone") {
		t.Fatal("refreshed memory history did not reflect undo")
	}
	click("Open archive.md")
	if len(calls.open) != 1 || calls.open[0] != "memory/archive.md" {
		t.Fatalf("archive drill-in: %v", calls.open)
	}
	click("Back to settings")
	click("Soul settings")
	if !strings.Contains(textsOf(tester), "Keep releases moving.") {
		t.Fatal("refreshed soul not shown")
	}
}

func TestSoulRefreshPreservesIntentionalEmptyDraft(t *testing.T) {
	d := &Detail{}
	h := d.SetHomeFile("SOUL.md", "old")
	editor := homeBuffer(d, "SOUL.md", h)
	editor.Set("")
	d.SetHomeFile("SOUL.md", "external change")
	if editor.String() != "" || !h.Conflict || h.Base != "old" {
		t.Fatalf("refresh discarded the blank draft: %+v", h)
	}
	d.SetHomeFile("SOUL.md", "")
	if h.Conflict || h.Base != "" || h.Disk != "" {
		t.Fatalf("confirmed empty save did not clear the conflict: %+v", h)
	}
}
func TestSettingsPanelHiddenOnSettingsTabAndNarrowWindows(t *testing.T) {
	s, calls, tester := panelFixture(1440, 900)
	s.Tab = TabSettings
	tester.Frame()
	if strings.Contains(textsOf(tester), "Soul and memory") {
		t.Fatal("panel should not double up with the Settings tab")
	}
	// Narrow: no panel beside the chat; the header button opens it as a drawer over the page.
	s2, calls2, narrow := panelFixture(1000, 800)
	if strings.Contains(textsOf(narrow), "Soul and memory") {
		t.Fatal("panel drawn in a narrow window")
	}
	if err := narrow.Click("Show settings drawer"); err != nil {
		t.Fatal(err)
	}
	narrow.Frame()
	if !s2.PanelDrawerOpen || s2.Tab == TabSettings || len(calls2.tab) != 0 {
		t.Fatalf("drawer open=%v tab=%d tab calls=%v", s2.PanelDrawerOpen, s2.Tab, calls2.tab)
	}
	if !strings.Contains(textsOf(narrow), "Soul and memory") {
		t.Fatalf("drawer lacks the panel:\n%s", textsOf(narrow))
	}
	if err := narrow.Click("Close drawer"); err != nil {
		t.Fatal(err)
	}
	narrow.Frame()
	if s2.PanelDrawerOpen || strings.Contains(textsOf(narrow), "Soul and memory") {
		t.Fatal("drawer did not close")
	}
	_ = calls
}

func TestBoundProjectRowBindsThroughCallbackAndShowsName(t *testing.T) {
	s := phase2State()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", ProjectID: "r1"}})
	s.SelectedID, s.Tab = "b1", TabChat
	s.Details["b1"] = &Detail{Loaded: map[string]bool{}, Skills: &SkillScan{Available: []SkillProjectView{{RepoID: "r1", Name: "Acme"}, {RepoID: "r2", Name: "Beta"}}}}
	var bound []string
	cb := Callbacks{Palette: theme.Dark, OnBindProject: func(_ Bot, id string) { bound = append(bound, id) }}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1440, 900)
	tester.Frame()
	if !strings.Contains(textsOf(tester), "Acme") {
		t.Fatalf("bound project name not shown:\n%s", textsOf(tester))
	}
	if len(bound) != 0 {
		t.Fatal("rendering bound a project")
	}
	if err := tester.Click("Bound project settings"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Use Beta"); err != nil {
		t.Fatal(err)
	}
	if len(bound) != 1 || bound[0] != "r2" {
		t.Fatalf("bind calls = %v", bound)
	}
}

func TestPanelConnectorCountWaitsForLoad(t *testing.T) {
	if got := connectorsCountLabel(&Detail{Loaded: map[string]bool{}}); got != "" {
		t.Fatalf("unloaded connectors = %q, want blank", got)
	}
	d := &Detail{Loaded: map[string]bool{}, Connectors: []ConnectorEntry{{Kind: "discord"}}}
	d.MarkTabLoaded(TabConnectors)
	if got := connectorsCountLabel(d); got != "1" {
		t.Fatalf("connectors = %q", got)
	}
	d.Tools, d.InheritedTools = []Tool{{}}, []string{"x", "y"}
	if got := toolsCountLabel(d); got != "3" {
		t.Fatalf("tools = %q", got)
	}
}
