package shell

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
)

// appTester drives a view of an App as its window does: a refresh the App asks
// for runs on the test's goroutine, before the next frame. A change nobody
// asks a refresh for stays off the screen, as it would in the window.
type appTester struct {
	*ui.Tester
	app     *App
	window  bool // The view is the whole window, which refreshes the App as it shows.
	pending atomic.Bool
}

// lateRefreshes holds, by App, the tester that refreshes go to once there is one.
var lateRefreshes sync.Map

// refreshLater readies an App whose goroutines start before its tester exists:
// like the app itself, it sets Invalidate before any of them can read it.
func refreshLater(t *testing.T, app *App) {
	tester := new(atomic.Pointer[appTester])
	lateRefreshes.Store(app, tester)
	t.Cleanup(func() { lateRefreshes.Delete(app) })
	app.Invalidate = func() {
		if to := tester.Load(); to != nil {
			to.pending.Store(true)
		}
	}
	app.Store.SetInvalidate(app.InvalidateViews)
}

func newAppTester(app *App, view func(), width, height float32) *appTester {
	t := &appTester{app: app}
	if late, ok := lateRefreshes.Load(app); ok {
		late.(*atomic.Pointer[appTester]).Store(t)
	} else {
		asked := app.Invalidate
		app.Invalidate = func() {
			t.pending.Store(true)
			if asked != nil {
				asked()
			}
		}
		app.Store.SetInvalidate(app.InvalidateViews)
	}
	app.touch() // What the test set up so far.
	app.refreshing.Store(true)
	t.Tester = ui.NewTester(view, width, height)
	t.window = !app.refreshing.Load()
	return t
}

// refresh runs the refresh asked for, if any.
func (t *appTester) refresh() {
	for range 4 { // A refresh may ask for another.
		if !t.pending.Swap(false) {
			return
		}
		if t.window {
			t.app.Refresh()
			continue
		}
		// The refresh of a window asks the host for more than a part of it shows.
		t.app.Store.Drain()
		t.app.touchModels()
		t.app.touch()
	}
}

func (t *appTester) Frame() {
	t.refresh()
	t.Tester.Frame()
}

// after shows what an input event changed.
func (t *appTester) after() {
	if t.pending.Load() {
		t.Frame()
	}
}

func (t *appTester) Click(label string) error {
	defer t.after()
	return t.Tester.Click(label)
}

func (t *appTester) ClickAt(p ui.Point) {
	t.Tester.ClickAt(p)
	t.after()
}

func (t *appTester) Key(mods ui.Modifiers, key ui.Key) {
	t.Tester.Key(mods, key)
	t.after()
}

func (t *appTester) ChooseMenuItem(path ...string) error {
	defer t.after()
	return t.Tester.ChooseMenuItem(path...)
}

// changed has the views show what the test itself changed in the App's models.
func (t *appTester) changed() {
	t.app.InvalidateViews()
	t.Frame()
}

// checkRetained fails the test if the views made so far read or write signals
// where MyGo cannot follow them.
func (t *appTester) checkRetained(tb testing.TB) {
	tb.Helper()
	for what, found := range map[string][]string{
		"untracked reads": t.Untracked(), "writes from views": t.OwnedWrites(), "effects that follow nothing": t.StaticEffects(),
	} {
		for _, at := range found {
			tb.Errorf("%s: %s", what, at)
		}
	}
}
