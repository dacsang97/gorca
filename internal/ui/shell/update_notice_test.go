package shell

import (
	"image/png"
	"os"
	"reflect"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func noticeIDs(ns []updateNotice) []string {
	ids := make([]string, 0, len(ns))
	for _, n := range ns {
		ids = append(ids, n.ID)
	}
	return ids
}

func TestUpdateNoticesOfferDesktopAndHelperReleases(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	var ran []string
	app.settings.RunHelperAction = func(action string) { ran = append(ran, action) }
	app.settings.CanRestartHelpers = true

	if got := app.updateNotices(); len(got) != 0 {
		t.Fatalf("nothing is waiting, got %v", noticeIDs(got))
	}

	app.updates.appVersion = "0.9.0"
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.2.0", Available: "1.3.0"}
	got := app.updateNotices()
	if want := []string{"app:0.9.0", "helpers:1.3.0"}; !reflect.DeepEqual(noticeIDs(got), want) {
		t.Fatalf("notices = %v, want %v", noticeIDs(got), want)
	}

	got[1].run()
	if !reflect.DeepEqual(ran, []string{"install"}) {
		t.Fatalf("helper update ran %v, want install", ran)
	}
	app.settings.Helpers.Busy, app.settings.Helpers.Operation = true, "download"
	if got := app.updateNotices(); got[1].ID != "helpers-busy" || !got[1].Busy {
		t.Fatalf("a running helper download shows its progress, got %+v", got[1])
	}

	// Downloaded while Orcad runs: the next step is a restart.
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.3.0", Available: "1.3.0", RestartRequired: true}
	got = app.updateNotices()
	if got[1].ID != "helpers-restart:1.3.0" || got[1].Action != "Restart" {
		t.Fatalf("restart notice = %+v", got[1])
	}
	got[1].run()
	if ran[len(ran)-1] != "restart" {
		t.Fatalf("restart notice ran %v", ran)
	}
}

func TestUpdateNoticesStayQuietForBackgroundWorkAndDismissedVersions(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.RunHelperAction = func(string) {}

	// A check the pill did not start shows neither progress nor its failure.
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.2.0", Busy: true, Operation: "check"}
	if got := app.updateNotices(); len(got) != 0 {
		t.Fatalf("background check showed %v", noticeIDs(got))
	}
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.2.0", Error: "offline"}
	if got := app.updateNotices(); len(got) != 0 {
		t.Fatalf("background failure showed %v", noticeIDs(got))
	}

	// Restart is offered only where GOrca may restart the runtime itself.
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.3.0", RestartRequired: true}
	if got := app.updateNotices(); len(got) != 0 {
		t.Fatalf("restart offered without restart rights: %v", noticeIDs(got))
	}

	// Closing hides that version only.
	app.updates.appVersion = "0.9.0"
	app.updates.dismissed = map[string]bool{"app:0.9.0": true}
	if got := app.updateNotices(); len(got) != 0 {
		t.Fatalf("dismissed version showed %v", noticeIDs(got))
	}
	app.updates.appVersion = "0.9.1"
	if got := noticeIDs(app.updateNotices()); !reflect.DeepEqual(got, []string{"app:0.9.1"}) {
		t.Fatalf("newer version after dismissal = %v", got)
	}
}

func TestUpdateNoticeReportsFailureOfAnUpdateItStarted(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.RunHelperAction = func(string) {}
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.2.0", Available: "1.3.0"}
	app.updateNotices()[0].run()

	app.settings.Helpers.Error = "checksum mismatch"
	got := app.updateNotices()
	if len(got) != 1 || got[0].Action != "Details" || got[0].Hint != "checksum mismatch" {
		t.Fatalf("failure notice = %+v", got)
	}
	// It stays until the user looks at it.
	if again := app.updateNotices(); len(again) != 1 || again[0].ID != got[0].ID {
		t.Fatalf("failure notice vanished: %+v", again)
	}
}

func TestUpdateNoticeSitsInTheBottomRightCornerAndCloses(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.RunHelperAction = func(string) {}
	app.updates.appVersion = "0.9.0"
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.2.0", Available: "1.3.0"}
	const w, h = 1000, 700
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		app.renderUpdateNotices(c, theme.Dark)
	}, w, h)
	tester.Frame()
	if path := os.Getenv("GORCA_UPDATE_NOTICE_PNG"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(f, tester.Image())
		_ = f.Close()
	}

	appText, ok := tester.Find("GOrca 0.9.0 is available")
	helperText, ok2 := tester.Find("Orca Web Shell 1.3.0 is available")
	if !ok || !ok2 {
		t.Fatalf("notices not drawn: %v", tester.Texts())
	}
	if appText.X < w/2 || helperText.Y < h-120 || appText.Y >= helperText.Y {
		t.Fatalf("notices not stacked in the bottom right: app %+v, helpers %+v", appText, helperText)
	}

	if err := tester.Click("Hide until the next version"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("GOrca 0.9.0 is available") || !tester.HasText("Orca Web Shell 1.3.0 is available") {
		t.Fatalf("closing the first notice left %v", tester.Texts())
	}
}

func TestUpdateNoticeOffersRestartOnceTheDesktopUpdateIsInstalled(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	relaunched := 0
	prev := relaunchProcess
	relaunchProcess = func() { relaunched++ }
	t.Cleanup(func() { relaunchProcess = prev })

	app.updates.appVersion = "0.16.0"
	if got := app.updateNotices(); len(got) != 1 || got[0].ID != "app:0.16.0" || got[0].Action != "Update" {
		t.Fatalf("a found release offers the update, got %+v", got)
	}

	// Automatic downloads installed it in the background.
	app.updates.appInstalled = "0.16.0"
	got := app.updateNotices()
	if len(got) != 1 || got[0].ID != "app-ready:0.16.0" || got[0].Action != "Restart" {
		t.Fatalf("an installed release offers the relaunch, got %+v", got)
	}
	got[0].run()
	if relaunched != 1 {
		t.Fatalf("restart relaunched %d times, want 1", relaunched)
	}

	// A newer release found later is offered again, not as ready.
	app.updates.appVersion = "0.17.0"
	if got := app.updateNotices(); got[0].ID != "app:0.17.0" {
		t.Fatalf("a newer release after install = %+v", got[0])
	}
}
