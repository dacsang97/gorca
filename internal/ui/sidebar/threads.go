package sidebar

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ThreadKey struct {
	Machine, Workspace, Session, Terminal string
}

// Thread is either an open conversation or a structured chat that can be
// reopened by session ID on its original machine and workspace.
type Thread struct {
	Agent                      state.AgentItem
	MachineName, WorkspaceName string
	HostTabID                  string
	Latest                     time.Time
	Closed, Pending            bool
}

func (t Thread) Key() ThreadKey {
	a := t.Agent
	return ThreadKey{a.MachineID, a.WorktreeID, a.SessionID, a.TerminalHandle}
}

func orderThreads(rows []Thread) {
	slices.SortFunc(rows, func(a, b Thread) int {
		if n := b.Latest.Compare(a.Latest); n != 0 {
			return n
		}
		if a.Closed != b.Closed {
			if a.Closed {
				return 1
			}
			return -1
		}
		x, y := a.Key(), b.Key()
		if n := cmp.Compare(x.Machine, y.Machine); n != 0 {
			return n
		}
		if n := cmp.Compare(x.Workspace, y.Workspace); n != 0 {
			return n
		}
		if n := cmp.Compare(x.Session, y.Session); n != 0 {
			return n
		}
		return cmp.Compare(x.Terminal, y.Terminal)
	})
}

type threadsLoaded struct {
	rows    []Thread
	loading bool
}

// threadRef is a row of the Threads list. n tells apart rows with one key.
type threadRef struct {
	key ThreadKey
	n   int
}

type threadsModel struct {
	order   []threadRef
	rows    map[threadRef]Thread
	loading bool
}

// threadList is the mounted Threads section.
type threadList struct {
	*view
	model  *ui.Memo[threadsModel]
	cursor *ui.Selector[threadRef]
}

func (v *view) newThreadList(searching func() bool) *threadList {
	l := &threadList{view: v}
	loaded := ui.NewSignalFunc(threadsLoaded{}, func(a, b threadsLoaded) bool { return reflect.DeepEqual(a, b) })
	// Loading may start work, so it answers a change and never a binding.
	ui.WatchFunc(v.machines, func(machines, _ []MachineCatalog) {
		if v.cb.LoadThreads != nil {
			rows, loading := v.cb.LoadThreads(machines)
			loaded.Set(threadsLoaded{slices.Clone(rows), loading})
		}
	}, nil)
	l.model = ui.NewMemoFunc(func() threadsModel {
		v.s.Rev.Track()
		now := loaded.Get()
		rows := slices.Clone(now.rows)
		if v.s.threadQuery != "" {
			filter := newProjectFilter(v.s.threadQuery, false, false)
			rows = slices.DeleteFunc(rows, func(row Thread) bool {
				return !filter.textMatch(row.Agent.Name, row.Agent.Provider, row.WorkspaceName, row.MachineName)
			})
		}
		orderThreads(rows)
		m := threadsModel{rows: make(map[threadRef]Thread, len(rows)), loading: now.loading}
		for _, row := range rows {
			ref := threadRef{key: row.Key()}
			for {
				if _, taken := m.rows[ref]; !taken {
					break
				}
				ref.n++
			}
			m.rows[ref] = row
			m.order = append(m.order, ref)
		}
		return m
	}, never)
	l.cursor = ui.NewSelector(ui.NewMemo(func() threadRef {
		order := l.model.Get().order
		if len(order) == 0 || v.s.threadQuery == "" || !searching() {
			return threadRef{n: -1}
		}
		return order[clampCursor(v.s.filterCursor.Get(), len(order))]
	}))
	return l
}

// openTarget opens the thread the filter's cursor is on.
func (l *threadList) openTarget() {
	m := l.model.Peek()
	if len(m.order) > 0 && l.cb.OnOpenThread != nil {
		l.cb.OnOpenThread(m.rows[m.order[clampCursor(l.s.filterCursor.Peek(), len(m.order))]])
	}
}

func (l *threadList) render() {
	st, p := l.s, l.p
	order := ui.NewMemoFunc(func() []threadRef { return l.model.Get().order }, slices.Equal)
	ui.Column().Style(fillBoth, style.MinHeight(0)).Children(func() {
		ui.Text("Threads").Style(style.Padding(6, 10), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
		ui.Show(func() bool { return len(order.Get()) > 0 }, func() {
			ui.List(order, func(r threadRef) threadRef { return r }, func(r threadRef, _ ui.ListRow) { l.threadRow(r) }).
				KeepOffset(true).Style(fillBoth, style.MinHeight(0))
		}, func() {
			notice := func() (label, detail string) {
				switch m := l.model.Get(); {
				case st.threadQuery != "":
					return "No threads match", "Try a different conversation, workspace or machine name."
				case m.loading:
					return "Loading threads…", ""
				}
				return "No threads yet", "Start a chat or terminal agent in a workspace to see its conversation here."
			}
			detail := func() string { _, detail := notice(); return detail }
			ui.Column().Style(fillBoth, style.PaddingX(10), style.PaddingY(8), style.Gap(4)).Children(func() {
				ui.Text(func() string { label, _ := notice(); return label }).Style(style.FontSize(theme.FontSM), weight(theme.WeightMedium), style.TextColor(p.TextSecondary))
				ui.Show(func() bool { return detail() != "" }, func() {
					ui.Text(detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
				})
			})
		})
	})
}

// threadView is what a thread's row shows.
type threadView struct {
	title, context, verb      string
	urgency                   state.Urgency
	active, pending, closable bool
}

func (l *threadList) threadView(ref threadRef) threadView {
	row, ok := l.model.Get().rows[ref]
	if !ok {
		return threadView{}
	}
	machines, a := l.machines(), row.Agent
	t := threadView{title: theme.CleanDisplayText(a.Name), context: row.WorkspaceName, verb: "Open thread", pending: row.Pending, urgency: state.UrgencyIdle}
	if t.title == "" {
		t.title = "New conversation"
	}
	if t.context == "" {
		t.context = a.WorktreeID
	}
	if len(machines) > 1 && row.MachineName != "" {
		t.context += " · " + row.MachineName
	}
	if row.Closed {
		t.verb = "Reopen thread"
		t.context += " · History"
		return t
	}
	t.urgency = a.Urgency
	t.active = a.MachineID == activeMachineID(machines) && (a.SessionID != "" && a.SessionID == get(l.cb.ActiveSessionID) ||
		a.TerminalHandle != "" && a.TerminalHandle == get(l.cb.ActiveTerminalHandle))
	t.closable = !row.Pending && a.SessionID != "" && a.TerminalHandle == "" && l.cb.OnCloseThread != nil
	return t
}

func (l *threadList) threadRow(ref threadRef) {
	p, cb := l.p, l.cb
	now := ui.NewMemo(func() threadView { return l.threadView(ref) })
	act := func(fn func(Thread)) {
		if row, ok := l.model.Peek().rows[ref]; ok && fn != nil {
			fn(row)
		}
	}
	ui.Row().Style(fillWidth, style.PaddingX(5), style.PaddingY(1), style.Gap(3), style.Align(style.Center)).Children(func() {
		ui.ButtonBase().Label(func() string { t := now.Get(); return t.verb + ": " + t.title }).
			Description(func() string { return now.Get().context }).Tooltip(func() string { t := now.Get(); return t.title + " — " + t.context }).
			Disabled(func() bool { return now.Get().pending }).
			Style(grow, style.Height(40), style.Radius(theme.RadiusSM), style.PaddingX(6), pointer, hoverFill(p.BgHover),
				style.When(func() bool { return l.cursor.Is(ref) }, fill(p.BgHover)), style.When(func() bool { return now.Get().active }, fill(p.BgActive))).
			OnClick(func() { act(cb.OnOpenThread) }).Children(func() {
			ui.Row().Style(fillWidth, style.Align(style.Center), style.Gap(7)).Children(func() {
				ui.Icon(icons.MessageSquare).Style(size(13, 13), style.NoShrink(true), style.TextColor(func() style.Color {
					if u := now.Get().urgency; u != state.UrgencyIdle {
						return p.UrgencyColor(u)
					}
					return p.TextMuted
				}))
				ui.Column().Style(grow, style.Gap(2)).Children(func() {
					ui.Text(func() string { return now.Get().title }).Style(style.SingleLine(true), style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary))
					ui.Text(func() string { return now.Get().context }).Style(style.SingleLine(true), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
				})
			})
		})
		ui.Show(func() bool { return now.Get().closable }, func() {
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{TitleFunc: func() string { return "Close thread: " + now.Get().title }, Tooltip: "Close chat tab", BoxSize: 22, GlyphSize: 12}).
				OnClick(func() { act(cb.OnCloseThread) })
		})
	})
}
