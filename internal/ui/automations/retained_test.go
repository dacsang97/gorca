package automations

import (
	"fmt"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// checkReactive reports reads no part of the view follows, and other misuse of signals.
func checkReactive(t *testing.T, testers ...*ui.Tester) {
	t.Helper()
	for _, tt := range testers {
		if got := tt.Untracked(); len(got) != 0 {
			t.Errorf("untracked reads: %v", got)
		}
		if got := tt.OwnedWrites(); len(got) != 0 {
			t.Errorf("writes in the view: %v", got)
		}
		if got := tt.StaticEffects(); len(got) != 0 {
			t.Errorf("effects that follow nothing: %v", got)
		}
		if got := tt.DisposedMemos(); len(got) != 0 {
			t.Errorf("memos used after their view went: %v", got)
		}
	}
}

// poll returns the daemon's answer for three automations, made anew as each
// poll's is, with the given status of the first one's latest run.
func poll(status string) orcarpc.AutomationListResponse {
	var resp orcarpc.AutomationListResponse
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("auto-%d", i)
		resp.Automations = append(resp.Automations, orcarpc.AutomationItem{
			ID: id, Name: fmt.Sprintf("Audit %d", i), Prompt: "Audit the repo.", AgentID: "claude", Surface: "terminal",
			WorkspaceMode: "new_per_run", ProjectID: "repo-1", Enabled: true, Timezone: "UTC",
			RRule: "FREQ=DAILY;BYHOUR=9;BYMINUTE=0", UpdatedAt: int64(1000 * i),
		})
		resp.Items = append(resp.Items, orcarpc.AutomationListEntry{AutomationID: id, Selector: orcarpc.AutomationSelectorWire{Kind: "local"}})
		run := orcarpc.AutomationRunItem{ID: "run-" + id, AutomationID: id, RunNumber: i, Status: "completed", Trigger: "scheduled", CreatedAt: int64(10_000 * i)}
		if i == 1 {
			run.Status = status
		}
		resp.LatestRuns = append(resp.LatestRuns, run)
	}
	return resp
}

func polled(s *State, status string) {
	resp := poll(status)
	s.UpsertMachineCatalog("", "This computer", resp)
	for _, run := range resp.LatestRuns {
		s.UpsertRuns("", run.AutomationID, []orcarpc.AutomationRunItem{run})
	}
	s.Rev.Touch()
}

func testMachines() []MachineInfo {
	return []MachineInfo{{
		Name: "This computer", Online: true,
		Projects: []state.Project{{ID: "repo-1", Name: "gorca", Kind: "git", Path: "/code/gorca"}},
		Spaces:   []state.Worktree{{ID: "ws-1", RepoID: "repo-1", RepoName: "gorca", Name: "main", Path: "/code/gorca"}},
	}}
}

func mount(t *testing.T, s *State, cb Callbacks) *ui.Tester {
	t.Helper()
	cb.Palette = theme.Colors
	if cb.Machines == nil {
		cb.Machines = testMachines
	}
	tt := ui.NewTester(func() { Render(s, cb) }, 1200, 800)
	tt.Frame()
	tt.Advance(time.Second)
	return tt
}

func TestAPollWithTheSameAnswerMakesNothing(t *testing.T) {
	pages := map[string]func(s *State){
		"automations": func(*State) {},
		"runs":        func(s *State) { s.ShowRunsList("") },
		"detail":      func(s *State) { s.OpenDetail(RowKey("", "auto-1")) },
		"run":         func(s *State) { s.OpenRun(RowKey("", "auto-1"), "run-auto-1") },
	}
	for name, open := range pages {
		t.Run(name, func(t *testing.T) {
			s := NewState()
			polled(s, "completed")
			open(s)
			tt := mount(t, s, Callbacks{})
			before := tt.Stats()
			polled(s, "completed")
			tt.Frame()
			after := tt.Stats()
			if after.Made != before.Made || after.Measured != before.Measured || after.Arranged != before.Arranged {
				t.Errorf("an unchanged poll made %d nodes, measured %d, arranged %d",
					after.Made-before.Made, after.Measured-before.Measured, after.Arranged-before.Arranged)
			}
			checkReactive(t, tt)
		})
	}
}

func TestARunsStatusUpdatesItsRowAlone(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	tt := mount(t, s, Callbacks{})
	if tt.HasText("Failed") {
		t.Fatal("no run failed yet")
	}

	before := tt.Stats().Made
	polled(s, "dispatch_failed")
	tt.Frame()
	if !tt.HasText("Failed") {
		t.Fatal("the row does not show its run failed")
	}
	// The mark is another dot.
	if made := tt.Stats().Made - before; made > 2 {
		t.Errorf("one run's status made %d nodes", made)
	}
	checkReactive(t, tt)
}

func TestARunsStatusUpdatesTheDetailShowingIt(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	s.OpenDetail(RowKey("", "auto-1"))
	tt := mount(t, s, Callbacks{})
	if !tt.HasText("Succeeded · #1") {
		t.Fatal("the health strip does not show the latest run")
	}
	before := tt.Stats().Made
	polled(s, "dispatch_failed")
	tt.Frame()
	if !tt.HasText("Failed · #1") || !tt.HasText("Latest run failed") {
		t.Fatal("the detail does not follow its run")
	}
	// Two marks and the alert; the page has over a hundred nodes.
	if made := tt.Stats().Made - before; made > 20 {
		t.Errorf("one run's status made %d nodes of the detail", made)
	}
	checkReactive(t, tt)
}

func TestAPollKeepsWhatIsTypedInTheEditor(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	machines := ui.NewSignal(0)
	tt := mount(t, s, Callbacks{Machines: func() []MachineInfo { machines.Get(); return testMachines() }})
	if err := tt.Click("New Automation"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if err := tt.Click("Automation name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Nightly")
	if err := tt.Click("Automation prompt"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Run the")

	buf := s.Editor.PromptBuf.Peek()
	made := tt.Stats().Made
	polled(s, "completed")
	machines.Set(1)
	tt.Frame()
	if got := tt.Stats().Made; got != made {
		t.Errorf("a poll made %d nodes under the editor", got-made)
	}
	polled(s, "dispatch_failed")
	tt.Frame()
	tt.Type(" tests")
	if name := s.Editor.Name.Peek(); name != "Nightly" {
		t.Errorf("name = %q", name)
	}
	if s.Editor.PromptBuf.Peek() != buf || buf.String() != "Run the tests" {
		t.Errorf("prompt = %q; the poll took the keyboard or the text", buf.String())
	}
	checkReactive(t, tt)
}

func TestTheEditorSubmitsWhatItShows(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	var got []EditorSubmission
	tt := mount(t, s, Callbacks{OnSubmitEditor: func(sub EditorSubmission) { got = append(got, sub) }})
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	click("New Automation")
	click("Create automation")
	if !tt.HasText("Automation name is required.") || !s.Editor.Open.Peek() || len(got) != 0 {
		t.Fatal("an unnamed automation was not refused")
	}
	click("Use template")
	click("Release readiness")
	if !tt.HasText("Friday") || tt.HasText("Automation name is required.") {
		t.Fatal("the form does not show the template")
	}
	click("Create automation")
	if len(got) != 1 || got[0].Payload["name"] != "Release readiness" || s.Editor.Open.Peek() {
		t.Fatalf("submitted %+v", got)
	}

	// Opening it again starts another draft.
	click("New Automation")
	if s.Editor.Name.Peek() != "" || s.Editor.PromptBuf.Peek().String() != "" {
		t.Error("the new draft holds the previous one")
	}
	checkReactive(t, tt)
}

func TestScheduleFieldsFollowThePresetAndAdvancedOpens(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	tt := mount(t, s, Callbacks{})
	s.OpenCreateModal("", testMachines())
	tt.Advance(time.Second)
	for _, tc := range []struct{ preset, field string }{
		{"daily", "Time (24h)"},
		{"hourly", "Interval"},
		{"weekly", "Day"},
		{"custom", "Cron or RRULE"},
	} {
		s.Editor.Preset.Set(tc.preset)
		tt.Frame()
		if !tt.HasText(tc.field) {
			t.Errorf("preset %q has no field %q", tc.preset, tc.field)
		}
	}
	// The custom schedule preview can push the last control below the fold.
	advanced, ok := tt.Find("Advanced options")
	if !ok {
		t.Fatal("missing advanced options")
	}
	tt.Scroll(ui.Point{X: advanced.Center().X, Y: 400}, 0, 800)
	tt.Advance(time.Second)
	if err := tt.Click("Advanced options"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Precheck command") || tt.HasText("Precheck timeout") {
		t.Error("the advanced fields are wrong with no precheck")
	}
	s.Editor.PrecheckCommand.Set("true")
	tt.Frame()
	if !tt.HasText("Precheck timeout") {
		t.Error("a precheck has no timeout field")
	}
	checkReactive(t, tt)
}

func TestChangingTheBranchChecksItsSetupOnceEach(t *testing.T) {
	s := NewState()
	var asked []string
	tt := mount(t, s, Callbacks{OnLoadRepoHooks: func(_, _, branch string) { asked = append(asked, branch) }})
	s.OpenCreateModal("", testMachines())
	d := &s.Editor
	d.WorkspaceIndex.Set(1)
	d.SetupIndex.Set(1)
	tt.Frame()
	d.BaseBranch.Set("dev")
	tt.Frame()
	if len(asked) != 1 || asked[0] != "" {
		t.Fatalf("asked for %q while the first check runs", asked)
	}
	d.HooksErr.Set("Unreachable.")
	d.HooksLoading.Set(false)
	tt.Frame()
	if len(asked) != 2 || asked[1] != "dev" {
		t.Fatalf("asked for %q after the branch changed", asked)
	}
	d.HooksErr.Set("Unreachable.")
	d.HooksLoading.Set(false)
	tt.Advance(time.Second)
	if err := tt.Click("Retry setup check"); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 3 || asked[2] != "dev" {
		t.Fatalf("retrying asked for %q", asked)
	}
	checkReactive(t, tt)
}

func TestSearchFiltersAndSortTheTable(t *testing.T) {
	s := NewState()
	polled(s, "dispatch_failed")
	tt := mount(t, s, Callbacks{})
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	has := func(want ...string) {
		t.Helper()
		for i := 1; i <= 3; i++ {
			name := fmt.Sprintf("Audit %d", i)
			wanted := false
			for _, w := range want {
				wanted = wanted || w == name
			}
			if tt.HasText(name) != wanted {
				t.Errorf("shows %q = %t", name, !wanted)
			}
		}
	}

	click("Filter automations")
	tt.Type("audit 2")
	tt.Frame()
	has("Audit 2")
	s.SearchQuery.Set("")

	click("Filters")
	click("Failed")
	has("Audit 1")
	if !tt.HasText("Last run: Failed") || !s.FilterMenuOpen.Peek() {
		t.Error("the filter has no chip, or closed its menu")
	}
	click("Clear all filters")
	has("Audit 1", "Audit 2", "Audit 3")
	if s.FilterMenuOpen.Peek() {
		t.Error("clearing the filters left their menu open")
	}

	top := func(name string) float32 { r, _ := tt.Find(name); return r.Y }
	if top("Audit 1") > top("Audit 3") || top("Audit 3") > top("Audit 2") {
		t.Error("failed automation should precede active rows ordered by last run")
	}
	click("Sort by Name")
	if top("Audit 1") > top("Audit 2") || top("Audit 2") > top("Audit 3") {
		t.Error("sorting by name should preserve group priority")
	}
	checkReactive(t, tt)
}

func TestDeletingAsksFirstAndLeavesTheDetail(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	s.OpenDetail(RowKey("", "auto-2"))
	deleted := ""
	tt := mount(t, s, Callbacks{OnDelete: func(row HostAutomationRow) { deleted = row.Automation.ID }})
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	click("More actions")
	click("Delete automation…")
	if !tt.HasText(`Permanently remove "Audit 2" from This computer. Existing git worktrees on disk are preserved.`) {
		t.Fatal("the confirmation does not name what it deletes")
	}
	click("Cancel")
	if deleted != "" || s.EffectivePageView() != "detail" {
		t.Fatal("cancelling deleted it")
	}
	click("More actions")
	click("Delete automation…")
	click("Delete")
	if deleted != "auto-2" || s.EffectivePageView() != "automations" || s.ConfirmDeleteOpen.Peek() {
		t.Fatalf("deleted %q, on page %q", deleted, s.EffectivePageView())
	}
	checkReactive(t, tt)
}

func TestPauseRunAndCancelActOnTheCurrentRow(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	s.OpenDetail(RowKey("", "auto-1"))
	var did []string
	tt := mount(t, s, Callbacks{
		OnToggleEnabled: func(row HostAutomationRow, on bool) {
			did = append(did, fmt.Sprintf("enable %s %t", row.Automation.ID, on))
			for i := range s.Rows {
				if s.Rows[i].Key() == row.Key() {
					s.Rows[i].Automation.Enabled = on
				}
			}
			s.Rev.Touch()
		},
		OnRunNow: func(row HostAutomationRow) { did = append(did, "run "+row.Automation.ID) },
		OnCancelRun: func(_ HostAutomationRow, run orcarpc.AutomationRunItem) {
			did = append(did, "cancel "+run.ID)
		},
	})
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("Pause")
	click("Resume")
	click("Run Now")
	s.BusyByKey[RowKey("", "auto-1")] = true
	s.Rev.Touch()
	tt.Frame()
	_ = tt.Click("Run Now") // disabled while the request runs
	delete(s.BusyByKey, RowKey("", "auto-1"))
	polled(s, "dispatching")
	tt.Frame()
	click("Inspect last run")
	click("Cancel Run")
	want := "[enable auto-1 false enable auto-1 true run auto-1 cancel run-auto-1]"
	if got := fmt.Sprint(did); got != want {
		t.Errorf("did %s, want %s", got, want)
	}
	checkReactive(t, tt)
}

func TestRelativeTimesFollowTheClock(t *testing.T) {
	var text func(int64) string
	show := ui.NewSignal(true)
	reads := 0
	tt := ui.NewTester(func() {
		ui.Show(show, func() {
			text = relativeTime()
			ui.Text(func() string { reads++; return text(time.Now().UnixMilli()) })
		})
	}, 200, 100)
	tt.Frame()
	before := reads
	tt.Advance(61 * time.Second)
	if reads <= before {
		t.Error("the text did not follow the time")
	}
	show.Set(false)
	tt.Frame()
	before = reads
	tt.Advance(61 * time.Second)
	if reads != before {
		t.Error("a hidden text still follows the time")
	}
}

func TestNarrowWindowsKeepTheActions(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	s.OpenDetail(RowKey("", "auto-1"))
	tt := ui.NewTester(func() {
		Render(s, Callbacks{Palette: theme.Colors, RailVisible: rx.Const(true), Machines: testMachines})
	}, 600, 700)
	tt.Frame()
	for _, text := range []string{"Last run", "Next run", "Est. spend", "Recent runs", "Schedule", "Execution"} {
		if !tt.HasText(text) {
			t.Errorf("a narrow detail has no %q", text)
		}
	}
	s.OpenCreateModal("", testMachines())
	tt.Advance(time.Second)
	if _, ok := tt.Find("Automation prompt"); !ok {
		t.Error("a narrow editor has no prompt")
	}
	checkReactive(t, tt)
}
