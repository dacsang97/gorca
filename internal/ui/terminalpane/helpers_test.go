package terminalpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func showSession(sess *PaneSession) {
	Render(ViewProps{Session: rx.Const(sess), Palette: theme.Colors})
}

func clickWith(tt *ui.Tester, mods ui.Modifiers, p ui.Point) {
	tt.Press(p, mods)
	tt.Release(p)
}

// clean fails the test for state read outside a binding, or a signal
// written that another component owns.
func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for what, found := range map[string][]string{"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(), "static effects": tt.StaticEffects()} {
		if len(found) > 0 {
			t.Errorf("%s: %v", what, found)
		}
	}
}

// settle makes a frame and the next: the terminal measures itself, and takes
// in new output, from what the last frame laid out.
func settle(tt *ui.Tester) {
	tt.Frame()
	tt.Frame()
}
