package bots

import (
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// settle runs what a change starts, with the dialogs and menus it opens or closes.
func settle(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
}

func clicker(t *testing.T, tt *ui.Tester) func(label string) {
	return func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		settle(tt)
	}
}

// checkReactive fails for a view that would miss a change, or that writes what it follows.
func checkReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("untracked reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("owned writes: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("static effects: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Errorf("disposed memos: %v", got)
	}
}

// mountBot mounts part of one bot's page, as the page does, checked for reading and writing state
// as views may once the test is over.
func mountBot(t *testing.T, s *State, cb Callbacks, id string, part func(*view), width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		if window := cb.Palette.UITheme(); window.Dark {
			ui.Current().SetTheme(window)
		}
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { part(newView(s, cb).aboutID(id)) })
	}, width, height)
	t.Cleanup(func() { checkReactive(t, tt) })
	settle(tt)
	return tt
}
