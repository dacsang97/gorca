package tabstrip

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// State is what a strip remembers beside its tabs.
type State struct {
	launcher launcherState
}

func NewState() *State {
	return &State{launcher: launcherState{open: ui.NewSignal(false)}}
}

// Callbacks configures a strip. The functions reading state are followed.
type Callbacks struct {
	Palette theme.Palette
	Zoomed  func() bool
	// NewTab says what the + button's popover offers; it is read only while the popover shows.
	NewTab func() Launcher
	// Urgency reports a tab's live agent status. Without it the strip falls
	// back to the status the tab was opened with.
	Urgency func(splittree.Tab) state.Urgency
	// Unread reports whether a finished agent tab has an unacknowledged completion.
	Unread func(splittree.Tab) bool
	// Agent reports the coding agent provider active in a terminal or chat tab (e.g. "claude", "codex").
	Agent func(splittree.Tab) string
	// Shell reports the shell identifier for a non-agent terminal tab (e.g. "pwsh", "cmd", "wsl", "zsh").
	Shell func(splittree.Tab) string
	// ContinueInChat returns what hands a terminal tab's agent conversation to
	// a chat, or nil for a tab that has no such hand-off.
	ContinueInChat func(splittree.Tab) func()
	Trailing       func()
	OnSelect       func(paneID string, idx int)
	CanClose       func(splittree.Tab) bool
	OnClose        func(paneID string, idx int)
	OnReorder      func(paneID string, fromIdx, toIdx int)
}

// tabView is what the strip shows of a tab.
type tabView struct {
	tab                      splittree.Tab
	index                    int
	label                    tabLabel
	urgency                  state.Urgency
	active, unread, closable bool
	// separated draws the line to the next tab, which has no background.
	separated bool
}

// lit tabs show in full ink.
func (t tabView) lit() bool { return t.active || t.unread }

type stripView struct {
	paneID string
	active int
	tabs   []tabView
}

func (v stripView) tab(id string) (tabView, bool) {
	for _, t := range v.tabs {
		if t.tab.ID == id {
			return t, true
		}
	}
	return tabView{}, false
}

func newStripView(leaf splittree.Node, cb Callbacks) stripView {
	v := stripView{paneID: leaf.PaneID, active: leaf.ActiveTab, tabs: make([]tabView, len(leaf.Tabs))}
	labels := labelsForTabs(leaf.Tabs)
	for i, tab := range leaf.Tabs {
		// The caller's tabs may share the pages with a tree that changes.
		tab.BrowserPages = slices.Clone(tab.BrowserPages)
		t := tabView{tab: tab, index: i, label: labels[i], urgency: tab.Urgency, active: i == leaf.ActiveTab}
		if cb.Urgency != nil {
			t.urgency = cb.Urgency(tab)
		}
		t.unread = !t.active && cb.Unread != nil && cb.Unread(tab) &&
			t.urgency != state.UrgencyWorking && t.urgency != state.UrgencyBlocked
		t.closable = cb.CanClose == nil || cb.CanClose(tab)
		v.tabs[i] = t
	}
	for i := range len(v.tabs) - 1 {
		v.tabs[i].separated = !v.tabs[i].lit() && !v.tabs[i+1].lit()
	}
	return v
}

// strip is a mounted strip.
type strip struct {
	cb   Callbacks
	view *ui.Memo[stripView]
	tabs *ui.TabsParts
}

// Render draws the workspace header with a separate, softly rounded active
// tab. leaf reads the pane to show, and is followed.
func Render(leaf func() splittree.Node, st *State, cb Callbacks) {
	p := cb.Palette
	v := &strip{cb: cb, view: rx.DeriveDeep(func() stripView { return newStripView(leaf(), cb) })}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.BgBase)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(theme.HeaderH), s.Padding(0, 10, 0, theme.Space1), s.Align(s.Center)).Children(func() {
			ui.Show(func() bool { return len(v.view.Get().tabs) > 0 }, v.list)

			renderNewTab(&st.launcher, cb)

			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).DragWindow()

			if cb.Trailing != nil {
				ui.Row().Style(s.Height(theme.TabH), s.NoShrink(true), s.Margin(0, 0, 0, theme.Space1), s.Gap(theme.Space1), s.Align(s.Center)).Children(cb.Trailing)
			}
		})
	})
}

// list draws the row of tabs.
func (v *strip) list() {
	selected := rx.Mirror(func() int { return v.view.Get().active })
	v.tabs = ui.TabsBase(selected)
	// The keys choose a tab here; a click runs the tab's own OnClick. Either
	// way the caller decides, and the strip shows the tab it then gives.
	v.tabs.List.OnChange(func() {
		if now := v.view.Peek(); selected.Peek() < len(now.tabs) {
			v.choose(now.tabs[selected.Peek()].tab.ID)
		}
		selected.Set(v.view.Peek().active)
	})
	ids := ui.NewMemoFunc(func() []string {
		tabs := v.view.Get().tabs
		ids := make([]string, len(tabs))
		for i, t := range tabs {
			ids[i] = t.tab.ID
		}
		return ids
	}, slices.Equal)

	c := ui.Current()
	rows := map[string]ui.Element{}
	v.tabs.List.Style(s.Shrink(1), s.MinWidth(0), s.Height(theme.HeaderH), s.Margin(0, theme.Space1, 0, 0)).Children(func() {
		// Center the tabs above the scrollbar's separate bottom gutter.
		scroll := ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.MinWidth(0), s.Height(theme.HeaderH), s.Padding((theme.HeaderH-theme.TabH)/2, 0, 0, 0), s.Align(s.Start), s.Gap(2)).
			ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: theme.Space1, ThumbWidth: 2})
		width := scroll.Size()
		scroll.Children(func() {
			ui.For(ids, func(id string) string { return id }, func(id string) {
				row := v.tab(id)
				rows[id] = row
				ui.OnCleanup(func() {
					if rows[id] == row {
						delete(rows, id)
					}
				})
			})
		})

		type place struct {
			paneID, tabID string
			index         int
			scroll, win   float32
		}
		ui.Watch(func() place {
			now := v.view.Get()
			at := place{paneID: now.paneID, index: now.active, scroll: width.Get().Width, win: c.Size().Get().Width}
			if at.index >= 0 && at.index < len(now.tabs) {
				at.tabID = now.tabs[at.index].tab.ID
			}
			return at
		}, func(at, _ place) {
			// The selected tab can be clipped when a sidebar takes some of the strip's width.
			if row, ok := rows[at.tabID]; ok {
				row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.End})
			}
		})
	})
}

func (v *strip) choose(id string) {
	now := v.view.Peek()
	if t, ok := now.tab(id); ok && v.cb.OnSelect != nil {
		v.cb.OnSelect(now.paneID, t.index)
	}
}

type tabLabel struct {
	display, accessible string
}

func labelsForTabs(tabs []splittree.Tab) []tabLabel {
	labels := make([]tabLabel, len(tabs))
	counts := map[string]int{}
	for i, tab := range tabs {
		title := tab.DisplayTitle()
		if title == "" {
			title = string(tab.Kind)
		}
		labels[i] = tabLabel{display: title, accessible: title}
		counts[title]++
	}

	var duplicates []int
	for i, label := range labels {
		if counts[label.display] > 1 {
			duplicates = append(duplicates, i)
		}
	}
	// Use ID order so reordering the strip doesn't change which tab a name refers to.
	slices.SortFunc(duplicates, func(a, b int) int {
		if byTitle := strings.Compare(labels[a].display, labels[b].display); byTitle != 0 {
			return byTitle
		}
		return strings.Compare(tabs[a].ID, tabs[b].ID)
	})
	prev, ordinal := "", 0
	for _, i := range duplicates {
		title := labels[i].display
		if title != prev {
			prev, ordinal = title, 0
		}
		for {
			ordinal++
			name := title + " (" + strconv.Itoa(ordinal) + ")"
			if counts[name] == 0 {
				labels[i].accessible = name
				break
			}
		}
	}
	return labels
}
