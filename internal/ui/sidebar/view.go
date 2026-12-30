package sidebar

import (
	"slices"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// catalog is what the window shows now: the active machine's snapshot and
// every machine's projects, spaces and agents.
type catalog struct {
	snap     state.Snapshot
	machines []MachineCatalog
}

// view is what the parts of one mounted sidebar share.
type view struct {
	s  *State
	cb Callbacks
	p  theme.Palette
	// data is read once per change of the window's state. Agents change in
	// place, so it cannot tell that it is unchanged: the memos over it do.
	data *ui.Memo[catalog]
	// projectsBody is the Projects section, whose height bounds the seam above it.
	projectsBody ui.Element
	threads      *threadList
}

func never[T any](_, _ T) bool { return false }

// newDialogView is a view that only reads the catalog. asMachine shows a window
// without machines as one machine.
func newDialogView(st *State, cb Callbacks, asMachine bool) *view {
	v := &view{s: st, cb: cb, p: cb.Palette}
	v.data = ui.NewMemoFunc(func() catalog {
		st.Rev.Track()
		d := catalog{snap: get(cb.Snap), machines: get(cb.Machines)}
		if asMachine && len(d.machines) == 0 {
			_, name := machineSection(d.snap)
			d.machines = []MachineCatalog{{Name: name, Active: true, Projects: d.snap.Projects, Spaces: d.snap.Worktrees, Agents: d.snap.Agents}}
		}
		return d
	}, never)
	return v
}

// newView makes the memos the sidebar's parts share.
func newView(st *State, cb Callbacks, asMachine bool) *view {
	v := newDialogView(st, cb, asMachine)
	ui.WatchFunc(func() []string {
		d := v.data.Get()
		machines := d.machines
		if len(machines) == 0 {
			machines = []MachineCatalog{{Projects: d.snap.Projects, Spaces: d.snap.Worktrees}}
		}
		return linkablePaths(machines)
	}, func(paths, _ []string) { st.followPaths(paths) }, slices.Equal)
	return v
}

// machines lists the machines, followed where it is read.
func (v *view) machines() []MachineCatalog { return v.data.Get().machines }

// now is the catalog for a handler.
func (v *view) now() catalog { return ui.Untrack(v.data.Get) }

// track reads the sidebar's own state in a binding.
func track[T any](v *view, fn func() T) func() T {
	return func() T {
		v.s.Rev.Track()
		return fn()
	}
}

func (v *view) railVisible() bool {
	v.s.Rev.Track()
	return get(v.cb.RailVisible)
}

// botsShown reports whether the Bots section shares the column with Projects.
func (v *view) botsShown() bool {
	v.s.Rev.Track()
	return v.cb.RenderBots != nil && (v.cb.ShowBots == nil || v.cb.ShowBots())
}

func (v *view) botsFolded() bool {
	v.s.Rev.Track()
	return get(v.cb.BotsFolded)
}

// projectsFolded reports a folded Projects section. Projects folds only while Bots shows, so the
// list always comes back when bots go away.
func (v *view) projectsFolded() bool {
	return v.botsShown() && v.s.ProjectsFolded && (v.s.LegacySidebar || !v.s.ThreadsView || v.cb.LoadThreads == nil)
}

// hot reports whether the pointer is over el or it has the focus, for the
// controls that a row makes only then.
func hot(el ui.Element) func() bool {
	over := ui.NewSignal(false)
	el.OnHover(over.Set)
	return func() bool { return over.Get() || el.Focused() }
}

// fill paints a row in one color whatever the pointer does.
func fill(c s.Color) s.Attr {
	return s.Of(s.Background(c), s.Hover(s.Background(c)), s.Focused(s.Background(c)))
}

// hoverFill paints a row while the pointer is on it or it has the focus.
func hoverFill(c s.Color) s.Attr {
	return s.Of(s.Hover(s.Background(c)), s.Focused(s.Background(c)))
}

// chosen paints a row that is Selected while active holds, over the accent
// MyGo gives such a row, whatever the pointer does.
func chosen(active func() bool, p theme.Palette) s.Attr {
	return s.Of(s.When(active, fill(p.BgSidebarActive)), s.Checked(s.Background(p.BgSidebarActive), s.TextColor(p.TextPrimary)))
}

func size(w, h float32) s.Attr { return s.Of(s.Width(w), s.Height(h)) }

func weight(w int) s.Attr { return s.FontWeight(s.Weight(w)) }

var (
	fillWidth   = s.Width(s.Fill)
	fillBoth    = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	grow        = s.Of(s.Grow(1), s.MinWidth(0))
	centered    = s.Of(s.Align(s.Center), s.Justify(s.Center))
	oneLine     = s.Of(s.SingleLine(true), s.Ellipsis("…"))
	pointer     = s.Cursor(s.CursorPointer)
	tabularNums = s.FontFeatures("tnum")
	dot         = s.Of(size(6, 6), s.Radius(theme.RadiusPill), s.NoShrink(true))
	// cornerDot marks the top right corner of a rail avatar.
	cornerDot = s.Of(s.Position(s.Absolute), s.Top(3), s.Right(3), size(6, 6), s.Radius(theme.RadiusPill))
	listFill  = s.Of(fillWidth, s.Grow(1), s.MinHeight(0))
)
