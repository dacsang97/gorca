package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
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

// Folding Bots from its header lasts into the next launch, as folding Projects does.
func TestBotsFoldIsSavedWithThisApp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	app.settings.ShowAppRail = false
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1024, 720)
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
