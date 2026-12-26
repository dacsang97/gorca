package shell

import (
	"image/png"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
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
	if want := []string{"app:0.9.0"}; !reflect.DeepEqual(noticeIDs(got), want) {
		t.Fatalf("notices = %v, want %v", noticeIDs(got), want)
	}
	app.updates.appVersion = ""
	got = app.updateNotices()
	got[0].run()
	if !reflect.DeepEqual(ran, []string{"install"}) {
		t.Fatalf("helper update ran %v, want install", ran)
	}
	app.settings.Helpers.Busy, app.settings.Helpers.Operation = true, "download"
	if got := app.updateNotices(); got[0].ID != "helpers-busy" || !got[0].Busy {
		t.Fatalf("a running helper download shows its progress, got %+v", got[0])
	}

	// Downloaded updates apply quietly, including while Orcad defers them for a while.
	app.settings.Helpers = settings.HelperStatus{Managed: true, Installed: "1.3.0", Available: "1.3.0", RestartRequired: true, BusyRefused: true}
	if got = app.updateNotices(); len(got) != 0 {
		t.Fatalf("deferred restart showed a notice: %+v", got)
	}

	// One that waits for long says so, and why, also while a retry runs.
	app.settings.Helpers.RestartOverdue, app.settings.Helpers.BusyReason = true, "A bot is looking around."
	for _, retrying := range []bool{false, true} {
		app.settings.Helpers.Busy, app.settings.Helpers.BusyRefused = retrying, !retrying
		app.settings.Helpers.Operation = map[bool]string{true: "auto-restart"}[retrying]
		got = app.updateNotices()
		if len(got) != 1 || got[0].Action != "Details" || !strings.Contains(got[0].Hint, "A bot is looking around.") {
			t.Fatalf("overdue restart (retrying=%v) = %+v", retrying, got)
		}
	}
	got[0].run()
	if app.settings.ActiveTab != settings.TabUpdates {
		t.Fatal("the notice does not lead to Updates")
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
	tester := newAppTester(app, func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		app.renderUpdateNotices(theme.Dark)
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
	if !ok || tester.HasText("Orca Web Shell 1.3.0 is available") {
		t.Fatalf("duplicate or missing update notice: %v", tester.Texts())
	}
	if appText.X < w/2 || appText.Y < h-120 {
		t.Fatalf("notice not in the bottom right: %+v", appText)
	}

	if err := tester.Click("Hide until the next version"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("GOrca 0.9.0 is available") || !tester.HasText("Orca Web Shell 1.3.0 is available") {
		t.Fatalf("closing the first notice left %v", tester.Texts())
	}
}

func TestSettingsUsesInstalledDesktopReleaseAfterNoticeDismissal(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.ActiveTab = settings.TabUpdates
	app.settings.Helpers = settings.HelperStatus{
		Managed: true, CorePID: 1442, CoreVersion: "f40f434f", DesktopVersion: "0.16.0",
		Installed: "1.2.3", Available: "1.2.3",
	}
	var helperAction string
	app.settings.RunHelperAction = func(action string) { helperAction = action }
	app.updates.appVersion = "0.16.1"
	app.updates.dismissed = map[string]bool{"app-ready:0.16.1": true}
	prev := relaunchProcess
	defer func() { relaunchProcess = prev }()
	restarts := 0
	relaunchProcess = func() { restarts++ }
	app.openUpdatesSettings()
	tester := newAppTester(app, app.View, 700, 450)
	tester.Frame()
	if !tester.HasText("Update GOrca…") || tester.HasText("Restart GOrca") {
		t.Fatalf("download should precede relaunch: %v", tester.Texts())
	}
	app.updates.appInstalled = "0.16.1"
	tester.changed()
	if err := tester.Click("Restart GOrca"); err != nil || restarts != 1 || helperAction != "" {
		t.Fatalf("desktop restart: %v, calls=%d, runtime action=%q", err, restarts, helperAction)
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
