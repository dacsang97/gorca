package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// Theme and font size are this app's own: saved beside its local state and
// read back from there, never from a runtime.
func TestAppPreferencesStayWithThisApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	app.setThemeMode(theme.ModeLight)
	app.setFontSize(17)
	app.saveAppPreferences()
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"light"`) || !strings.Contains(string(raw), "17") {
		t.Fatalf("preferences not saved: %s %v", raw, err)
	}

	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	if next.settings.ThemeMode != theme.ModeLight || next.settings.FontSize != 17 {
		t.Fatalf("preferences not restored: %q %d", next.settings.ThemeMode, next.settings.FontSize)
	}
	if !next.prefsLoaded.Load() {
		t.Fatal("a saved file must stop runtimes from supplying the theme")
	}

	fresh := NewApp(state.NewStore(nil), nil, "")
	fresh.PreferencesPath = filepath.Join(t.TempDir(), "missing.json")
	fresh.LoadAppPreferences()
	if fresh.prefsLoaded.Load() {
		t.Fatal("without a saved file, this computer's runtime may still supply the earlier choice once")
	}
}

func TestExperimentalUnifiedSidebar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	for _, label := range []string{"On", "Off"} {
		app := NewApp(state.NewStore(nil), nil, "")
		app.PreferencesPath = path
		app.LoadAppPreferences()
		if app.Sidebar.LegacySidebar != (label == "Off") {
			t.Fatalf("expected unified sidebar %s at launch", label)
		}
		defer app.StopSettingsWatch()
		tester := newAppTester(app, app.View, 1080, 800)
		tester.Frame()
		app.openSettings()
		tester.Frame()
		if err := tester.Click("Experimental"); err != nil {
			t.Fatal(err, tester.Texts())
		}
		tester.Frame()
		if !tester.HasText("Unified sidebar") {
			t.Fatal(tester.Texts())
		}
		if label == "On" {
			for _, target := range []string{"New chats start in", "Last workspace"} {
				if err := tester.Click(target); err != nil {
					t.Fatal(err, tester.Texts())
				}
				tester.Frame()
			}
		}
		if err := tester.Click(label); err != nil {
			t.Fatal(err, tester.Texts())
		}
		tester.Frame()
		if app.Sidebar.LegacySidebar != (label == "On") {
			t.Fatalf("sidebar did not switch from %s during the session", label)
		}
	}
	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	if next.Sidebar.LegacySidebar {
		t.Fatal("re-enabled unified sidebar did not survive relaunch")
	}
	if next.Sidebar.NewChatsStartIn != "last" {
		t.Fatal("explicit workspace placement lost on relaunch")
	}
}

func TestThreadPreferencesSurviveRelaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	now := time.Unix(123456, 0)
	done := sidebar.Thread{Agent: state.AgentItem{MachineID: "mini", WorktreeID: "project", SessionID: "one"}}
	later := done
	later.Agent.SessionID = "two"
	app.Sidebar.SetThreadDone(done, true)
	app.Sidebar.SnoozeThread(later, now.Add(time.Hour))
	app.Sidebar.ThreadsFolded = true
	app.Sidebar.ThreadsHeight = 314
	app.Sidebar.ThreadDisplay.HideWorkspace = true
	app.saveAppPreferences()

	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	s := next.Sidebar
	if !s.ThreadsFolded || s.ThreadsHeight != 314 || !s.ThreadDisplay.HideWorkspace {
		t.Fatalf("lost thread layout: %+v", s.Preferences)
	}
	if !s.ThreadChoiceFor(done, now).Done || s.ThreadChoiceFor(later, now).SnoozedUntil != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("lost thread choices: %+v", s.ThreadChoices)
	}
}

// Folding Bots from its header lasts into the next launch, as folding Projects does.
func TestBotsFoldIsSavedWithThisApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	app.settings.ShowAppRail = false
	tester := newAppTester(app, func() { app.View() }, 1024, 720)
	tester.Frame()
	if err := tester.Click("Collapse Bots"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.Frame()
	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	if !next.Bots.Folded {
		raw, _ := os.ReadFile(path)
		t.Fatalf("Bots fold not restored: %s", raw)
	}
}
