package bots

import (
	"testing"
	"time"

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
