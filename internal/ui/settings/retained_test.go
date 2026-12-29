package settings

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// newTester shows view in GOrca's dark or light theme. The test fails at its
// end if the view read what it does not follow, or misused signals.
func newTester(t *testing.T, dark bool, view func(), width, height float32) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func() {
		ui.Current().SetThemes(theme.Light.UITheme(), theme.Dark.UITheme())
		view()
	}, width, height)
	tester.SetDark(dark)
	tester.Advance(time.Second) // the colors move to the other theme's
	t.Cleanup(func() { checkReactive(t, tester) })
	return tester
}

func checkReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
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

// refresh tells the views the model changed, as the app does, and draws.
func refresh(s *State, tester *ui.Tester) {
	s.Rev.Touch()
	tester.Frame()
}

// everyPage is a state in which each page has something to show.
func everyPage() *State {
	s := agentsFixture()
	s.Tailnet = &orcarpc.TailnetStatus{Enabled: true, State: "running", Endpoint: "ws://100.99.88.77:6768", Account: "owner@example.com", PreferredHostname: "team-orcad"}
	s.Developer = &orcarpc.DeveloperStatus{DeveloperMode: true, Logs: []orcarpc.DeveloperLogFile{{Name: "orcad", Path: "/p/orcad.log", Size: 2048}, {Name: "desktop", Path: "/p/desktop.log", Size: 10}}}
	s.AgentHooks = &agenthooks.SetupStatus{Enabled: true, Providers: []agenthooks.ProviderStatus{{Provider: "codex", DisplayName: "Codex", State: "ready"}, {Provider: "claude", DisplayName: "Claude Code", State: "error"}}}
	s.OrchestrationSkill = &orcaskills.Status{Installed: true, Agents: []orcaskills.AgentStatus{{Agent: "claude", Installed: true}, {Agent: "codex"}}}
	s.MacPermissions.Supported, s.MacPermissions.TargetPath = true, "/p/orcad"
	s.Helpers = HelperStatus{Managed: true, Installed: "1.2.3", Available: "1.2.4"}
	s.SavedRemotes = []orcarpc.SavedRemoteSummary{{ID: "studio", Name: "Studio"}, {ID: "desk", Name: "Desktop"}}
	s.SSHTargets = []orcarpc.SSHTarget{{ID: "ssh", Label: "Build box"}}
	s.InboundDevices = []orcarpc.SanitizedPairedDevice{{DeviceID: "one", Name: "First desktop", Scope: "runtime"}, {DeviceID: "two", Name: "Second desktop", Scope: "runtime"}}
	s.Bots = botsFixture()
	return s
}

func TestUnrelatedChangesMakeNothing(t *testing.T) {
	s := everyPage()
	s.addMachineOpen.Set(true)
	s.shareMachineOpen.Set(true)
	rt := state.RuntimeStatus{Connected: true, PID: 7, BindHost: "127.0.0.1", UserDataDir: t.TempDir()}
	profiles := func() []orcarpc.ProfileSummaryItem {
		return []orcarpc.ProfileSummaryItem{{ID: "a", Name: "Work"}, {ID: "b"}}
	}
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return rt }, theme.Colors, Callbacks{
			Profiles: profiles, ActiveProfileID: func() string { return "a" }, OnInboundAccess: func(string) {}, OnCreateRemoteLink: func(string, string) {},
			OnAddRemoteLink: func(string) {}, OnAddSSH: func(orcarpc.SSHTarget) {}, OnRemoveRemote: func(string) {}, OnRenameMachine: func(string, string) {},
			OnHelperAction: func(string) {}, OnRetryMachine: func(string) {},
		})
	}, 900, 900)
	for tab, pg := range pages {
		s.ActiveTab = Tab(tab)
		refresh(s, tester)
		if !tester.HasText(pg.description) {
			t.Fatalf("%s did not open: %v", pg.title, tester.Texts())
		}
		made := tester.Stats().Made
		refresh(s, tester)
		if got := tester.Stats().Made - made; got != 0 {
			t.Errorf("%s: a change it does not show made %d nodes", pg.title, got)
		}
	}
}

func TestAChangedRowLeavesTheOthersAlone(t *testing.T) {
	s := everyPage()
	s.ActiveTab = TabHosts
	probe := map[string]string{}
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{Connected: true} }, theme.Colors, Callbacks{
			MachineProbeStatus: func(id string) string { return probe[id] },
			OnInboundAccess:    func(string) {}, OnRenameMachine: func(string, string) {},
		})
	}, 900, 900)
	tester.Frame()
	made := tester.Stats().Made
	s.MachineNames = map[string]string{"studio": "Render box"}
	probe["desk"] = "Loading…"
	devices := s.InboundDevices
	s.InboundDevices = []orcarpc.SanitizedPairedDevice{devices[0], {DeviceID: "two", Name: "Renamed desktop", Scope: "runtime"}}
	refresh(s, tester)
	if !tester.HasText("Render box") || !tester.HasText("Checking…") || !tester.HasText("Renamed desktop") {
		t.Fatalf("the rows do not follow their machines: %v", tester.Texts())
	}
	if got := tester.Stats().Made - made; got != 0 {
		t.Errorf("changed names and a status made %d nodes", got)
	}
}

// The row the pointer or keyboard is on must act on the machine it shows,
// whatever came or went before it.
func TestMachineActionsFollowTheirRow(t *testing.T) {
	s := everyPage()
	s.ActiveTab = TabHosts
	removed := ""
	tester := newTester(t, false, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{Connected: true} }, theme.Colors, Callbacks{OnRemoveRemote: func(id string) { removed = id }})
	}, 900, 900)
	tester.Frame()
	s.SavedRemotes = s.SavedRemotes[1:]
	refresh(s, tester)
	if err := tester.Click("Remove machine Desktop"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Remove machine"); err != nil || removed != "desk" {
		t.Fatalf("removed %q: %v", removed, err)
	}
}

func TestDownloadStepsChangeOnlyTheirButton(t *testing.T) {
	s := everyPage()
	s.ActiveTab = TabUpdates
	s.Helpers.Busy, s.Helpers.Operation = true, "check"
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{Connected: true} }, theme.Colors, Callbacks{OnHelperAction: func(string) {}})
	}, 900, 700)
	tester.Frame()
	made := tester.Stats().Made
	for _, step := range []struct{ operation, label string }{{"download", "Downloading…"}, {"install", "Installing…"}} {
		s.Helpers.Operation = step.operation
		refresh(s, tester)
		if !tester.HasText(step.label) || tester.Stats().Made != made {
			t.Fatalf("%s made %d nodes: %v", step.operation, tester.Stats().Made-made, tester.Texts())
		}
	}
}

// The app hands over the helper controls some time after Settings opened.
func TestUpdatesFollowHelpersThatComeLater(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabUpdates
	s.Helpers = HelperStatus{Managed: true, Installed: "1.2.3"}
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{} }, theme.Colors, Callbacks{})
	}, 900, 700)
	if !tester.HasText("Managed externally") {
		t.Fatalf("no helper controls yet: %v", tester.Texts())
	}
	action := ""
	s.RunHelperAction = func(a string) { action = a }
	refresh(s, tester)
	if err := tester.Click("Check Web Shell"); err != nil || action != "check" {
		t.Fatalf("ran %q: %v", action, err)
	}
}

func TestEscapeLeavesConfirmationThenSearchThenSettings(t *testing.T) {
	s := NewState()
	s.ActiveTab, s.CanRestartHelpers = TabUpdates, true
	s.Helpers = HelperStatus{Managed: true, Installed: "1.2.3", RestartFailed: true, ForceTargetPID: 42}
	backed := 0
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{} }, theme.Colors, Callbacks{OnBack: func() { backed++ }, OnHelperAction: func(string) {}})
	}, 900, 700)
	tester.Frame()
	if !tester.Focused("Search Settings") {
		t.Fatal("opening Settings should put the keyboard in the search field")
	}
	tester.Type("font")
	if err := tester.Click("Force restart…"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyEscape)
	if s.ConfirmForcePID.Peek() != 0 || s.search.Peek() == "" || backed != 0 {
		t.Fatalf("the first Escape must only cancel the restart: search=%q back=%d", s.search.Peek(), backed)
	}
	tester.Key(0, ui.KeyEscape)
	if s.search.Peek() != "" || backed != 0 {
		t.Fatalf("the second must only clear the search: search=%q back=%d", s.search.Peek(), backed)
	}
	tester.Key(0, ui.KeyEscape)
	if backed != 1 {
		t.Fatalf("the third must leave Settings: back=%d", backed)
	}
	if err := tester.Click("Force restart…"); err != nil {
		t.Fatal(err)
	}
	s.ActiveTab = TabAppearance
	refresh(s, tester)
	if s.ConfirmForcePID.Peek() != 0 {
		t.Fatal("a confirmation outlived its page")
	}
}

// A choice the app does not take must not stay on the screen.
func TestChoicesShowWhatTheAppKept(t *testing.T) {
	s := NewState()
	s.ActiveTab, s.ThemeMode = TabAppearance, theme.ModeDark
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return state.RuntimeStatus{} }, theme.Colors, Callbacks{OnChangeTheme: func(m theme.Mode) {
			if m == theme.ModeLight {
				s.ThemeMode = m
			}
		}})
	}, 900, 700)
	for _, c := range []struct {
		click string
		light bool
	}{{"System", false}, {"Light", true}} {
		if err := tester.Click(c.click); err != nil {
			t.Fatal(err)
		}
		if got := s.ThemeMode == theme.ModeLight; got != c.light {
			t.Fatalf("clicking %s: light = %v", c.click, got)
		}
	}
}
