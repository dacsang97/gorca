package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

// newTester mounts view and, when the test ends, checks that it follows what
// it reads and writes no signal while it is made.
func newTester(t *testing.T, view func(), w, h float32) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(view, w, h)
	t.Cleanup(func() {
		t.Helper()
		for what, at := range map[string][]string{
			"signals read once and never followed": tester.Untracked(),
			"signals written while a view is made": tester.OwnedWrites(),
			"effects that follow nothing":          tester.StaticEffects(),
		} {
			if len(at) > 0 {
				t.Errorf("%s: %v", what, at)
			}
		}
	})
	return tester
}

// withSnap is cb over a snapshot that stays as it is.
func withSnap(snap state.Snapshot, cb Callbacks) Callbacks {
	cb.Snap = func() state.Snapshot { return snap }
	return cb
}

func notSearching() bool { return false }

func renderProjectsSection(s *State, snap state.Snapshot, cb Callbacks) {
	newView(s, withSnap(snap, cb), false).newProjectList(notSearching).render()
}

// renderAgentsSection lists the snapshot's own agents.
func renderAgentsSection(s *State, snap state.Snapshot, cb Callbacks) {
	v := newView(s, withSnap(snap, cb), false)
	v.newAgentList(notSearching, func() state.Snapshot { return v.data.Get().snap }).render()
}

func renderSidebarFooter(s *State, snap state.Snapshot, cb Callbacks) {
	newView(s, withSnap(snap, cb), false).footer()
}

func renderNewSpaceDialog(s *State, cb Callbacks) { newView(s, cb, false).renderNewSpaceDialog() }

func center(r ui.Rect) ui.Point { return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2} }
