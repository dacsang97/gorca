package sidebar

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BotMark is the bot whose home an agent runs in: its inbox row is the bot's.
type BotMark struct {
	Name string
	// Face draws the bot's picture in a square of size; nil draws the agent's own mark.
	Face func(size float32)
}

// BotItemActivity identifies an item on its host, separately from its chat's agent.
// OthersLast is the event the user actually saw, never a newer, unseen one.
type BotItemActivity struct {
	MachineID, BotID, ProjectID, UID, Title string
	Bot                                     *BotMark
	At, OthersLast                          int64
	Number                                  int
	Unread                                  bool
}

type BotItemAction int

const (
	ReadBotItem BotItemAction = iota
	UnreadBotItem
	ClearBotItem
)

// inboxEntry is one row of the Activity inbox. The inbox lists what is addressed to the owner: an
// agent that waits on them, and each finished turn until they clear it. Work that merely runs, or
// sits idle, stays on its workspace.
type inboxEntry struct {
	key    string
	agent  *state.AgentItem
	item   *BotItemActivity
	bot    *BotMark
	todo   bool // blocked on the owner now: it stays until it is answered
	failed bool
	unread bool
	at     int64 // when its state began, in Unix nanoseconds
}

// top reports whether the entry sorts above the read rows.
func (e inboxEntry) top() bool { return e.todo || e.unread }

// inboxAt is when an agent's state began, the time its row shows and is cleared by.
func inboxAt(a *state.AgentItem) time.Time {
	if !a.StateSince.IsZero() {
		return a.StateSince
	}
	return a.UpdatedAt
}

// inboxEntries narrows the agents Activity shows to the inbox's rows, unordered. A row cleared
// since its agent last changed state stays away.
func inboxEntries(agents []*state.AgentItem, cleared map[string]int64, botOf func(machineID, worktreeID string) *BotMark) []inboxEntry {
	var out []inboxEntry
	for _, a := range agents {
		failed, todo := agentFailed(a), a.RolledUrgency == state.UrgencyBlocked
		if !todo && !failed && a.RolledUrgency != state.UrgencyDone {
			continue
		}
		at := inboxAt(a)
		if at.IsZero() {
			at = time.Unix(0, 0)
		}
		if until, ok := cleared[a.AttentionKey()]; ok && !todo && at.UnixMilli() <= until {
			continue
		}
		e := inboxEntry{
			key: agentMachineKey(a.MachineID, a.ID), agent: a, todo: todo, failed: failed,
			unread: a.Unread || a.RolledUnread, at: at.UnixNano(),
		}
		if botOf != nil {
			e.bot = botOf(a.MachineID, a.WorktreeID)
		}
		out = append(out, e)
	}
	return out
}

func (v *view) appendBotItems(entries []inboxEntry) []inboxEntry {
	if v.cb.BotItems == nil || v.s.Status == "Done" || v.s.Status == "Failed" {
		return entries
	}
	all := v.machines()
	machines := scopedMachines(v.s.ActivityMachines, all)
	scope := v.s.ActivityScope.resolved(all)
	query := newProjectFilter(v.s.activityQuery, false, false)
	items := v.cb.BotItems()
	for i := range items {
		it := &items[i]
		if v.s.UnreadOnly && !it.Unread {
			continue
		}
		m := slices.IndexFunc(machines, func(m MachineCatalog) bool { return m.ID == it.MachineID })
		if m < 0 || !scope.includes(machines[m].key(), it.ProjectID) {
			continue
		}
		if len(query.terms) != 0 && !query.textMatch(it.Bot.Name, it.Title, strconv.Itoa(it.Number), machines[m].Name) {
			continue
		}
		entries = append(entries, inboxEntry{
			key:  "item:" + it.MachineID + "\x00" + it.BotID + "\x00" + it.UID,
			item: it, bot: it.Bot, unread: it.Unread, at: time.UnixMilli(it.At).UnixNano(),
		})
	}
	return entries
}

// inboxRank is the group a row was first listed in, and the time it had then.
type inboxRank struct {
	at  int64
	top bool
}

// orderInbox puts unread rows and to-dos above read ones, newest first within each. A row keeps
// the group it was listed in while its time is unchanged, so reading it never moves it out from
// under the pointer. It returns the ranks to keep for the next reading.
func orderInbox(kept map[string]inboxRank, entries []inboxEntry) map[string]inboxRank {
	ranks := make(map[string]inboxRank, len(entries))
	for _, e := range entries {
		rank, ok := kept[e.key]
		if !ok || rank.at != e.at {
			rank = inboxRank{e.at, e.top()}
		}
		ranks[e.key] = rank
	}
	slices.SortStableFunc(entries, func(a, b inboxEntry) int {
		switch ta, tb := ranks[a.key].top, ranks[b.key].top; {
		case ta != tb && ta:
			return -1
		case ta != tb:
			return 1
		case a.at != b.at && a.at > b.at:
			return -1
		case a.at != b.at:
			return 1
		case a.key < b.key:
			return -1
		case a.key > b.key:
			return 1
		}
		return 0
	})
	return ranks
}

// inboxModel is one reading of the inbox.
type inboxModel struct {
	order   []string
	rows    map[string]inboxEntry
	unread  int    // rows Mark all read would read
	machine string // the active one
}

// inboxList is the mounted Activity inbox.
type inboxList struct {
	*view
	model  *ui.Memo[inboxModel]
	cursor *ui.Selector[string]
	ranks  map[string]inboxRank
}

func (v *view) newInboxList(searching func() bool, shown func() state.Snapshot) *inboxList {
	l := &inboxList{view: v}
	l.model = ui.NewMemoFunc(func() inboxModel {
		v.s.Rev.Track()
		entries := inboxEntries(shown().Agents, v.s.ActivityCleared, v.cb.BotOf)
		entries = v.appendBotItems(entries)
		l.ranks = orderInbox(l.ranks, entries)
		m := inboxModel{rows: make(map[string]inboxEntry, len(entries)), machine: activeMachineID(v.machines())}
		for _, e := range entries {
			m.order, m.rows[e.key] = append(m.order, e.key), e
			if e.unread && !e.todo {
				m.unread++
			}
		}
		return m
	}, never)
	l.cursor = ui.NewSelector(ui.NewMemo(func() string {
		order := l.model.Get().order
		if len(order) == 0 || !searching() {
			return ""
		}
		return order[clampCursor(v.s.filterCursor.Get(), len(order))]
	}))
	return l
}

func (l *inboxList) open(key string) {
	e := l.model.Peek().rows[key]
	if e.item != nil && l.cb.OnOpenBotItem != nil {
		l.cb.OnOpenBotItem(*e.item)
	} else if e.agent != nil && l.cb.OnJumpToAgent != nil {
		l.cb.OnJumpToAgent(e.agent)
	}
}

func (l *inboxList) toggleRead(key string) {
	e := l.model.Peek().rows[key]
	if e.item != nil {
		action := ReadBotItem
		if !e.unread {
			action = UnreadBotItem
		}
		l.cb.OnMarkBotItems([]BotItemActivity{*e.item}, action)
	} else if e.agent != nil {
		if e.unread {
			l.markRead(e.agent)
		} else {
			l.cb.OnSetAgentUnread(e.agent, true)
		}
	}
}

// openTarget opens the row the filter's cursor is on.
func (l *inboxList) openTarget() {
	if order := l.model.Peek().order; len(order) > 0 {
		l.open(order[clampCursor(l.s.filterCursor.Peek(), len(order))])
	}
}

// clear takes a row off the list until its agent changes state again. Nothing is closed.
func (l *inboxList) clear(key string) {
	e, ok := l.model.Peek().rows[key]
	if !ok || e.todo {
		return
	}
	if e.item != nil {
		l.cb.OnMarkBotItems([]BotItemActivity{*e.item}, ClearBotItem)
		return
	}
	st := l.s
	if st.ActivityCleared == nil {
		st.ActivityCleared = make(map[string]int64)
	}
	st.ActivityCleared[e.agent.AttentionKey()] = time.Unix(0, e.at).UnixMilli()
	if e.unread {
		l.markRead(e.agent)
	}
	st.Rev.Touch()
	saveOptions(l.cb)
}

// markRead marks an agent and the agents it started as read: a row is unread for any of them.
func (l *inboxList) markRead(a *state.AgentItem) {
	if l.cb.OnSetAgentUnread == nil {
		return
	}
	if a.Unread {
		l.cb.OnSetAgentUnread(a, false)
	}
	for _, child := range a.Children {
		l.markRead(child)
	}
}

func (l *inboxList) markAllRead() {
	m := l.model.Peek()
	var items []BotItemActivity
	for _, key := range m.order {
		if e := m.rows[key]; e.unread && !e.todo {
			if e.item != nil {
				items = append(items, *e.item)
			} else {
				l.markRead(e.agent)
			}
		}
	}
	if len(items) > 0 && l.cb.OnMarkBotItems != nil {
		l.cb.OnMarkBotItems(items, ReadBotItem)
	}
}

// PruneActivityCleared forgets the cleared marks of agents their machine lists no more. Only a
// machine that is reachable and lists agents is evidence: one that is away, or whose agents have
// not been read yet, keeps its marks.
func (s *State) PruneActivityCleared(machines []MachineCatalog) bool {
	if len(s.ActivityCleared) == 0 {
		return false
	}
	read, live := map[string]bool{}, map[string]bool{}
	for _, m := range machines {
		if (m.Active || machineOnline(m)) && len(m.Agents) > 0 {
			read[m.ID] = true
		}
		var mark func(*state.AgentItem)
		mark = func(a *state.AgentItem) {
			live[a.AttentionKey()] = true
			for _, child := range a.Children {
				mark(child)
			}
		}
		for _, a := range m.Agents {
			mark(a)
		}
	}
	pruned := false
	for key := range s.ActivityCleared {
		machineID, _, remote := strings.Cut(key, "\x00")
		if !remote {
			machineID = ""
		}
		if read[machineID] && !live[key] {
			delete(s.ActivityCleared, key)
			pruned = true
		}
	}
	return pruned
}

func (l *inboxList) render() {
	st, p := l.s, l.p
	const (
		shown = iota
		noMatch
		caughtUp
	)
	body := ui.NewMemo(func() int {
		switch {
		case len(l.model.Get().order) > 0:
			return shown
		case st.FilterActive():
			return noMatch
		}
		return caughtUp
	})
	order := ui.NewMemoFunc(func() []string { return l.model.Get().order }, slices.Equal)
	ui.Column().Style(fillBoth, style.MinWidth(0), style.MinHeight(0), style.Overflow(style.Clip), style.Background(p.BgSidebar)).Children(func() {
		uikit.SidebarSectionHeader(p, uikit.SidebarHeader{Title: activityTitle, Count: func() string {
			if n := len(l.model.Get().order); n > 0 {
				return strconv.Itoa(n)
			}
			return ""
		}, Actions: func() {
			uikit.HeaderIcon(icons.Check, p, uikit.ActionIconProps{
				Title:    "Mark all as read",
				Disabled: func() bool { return l.model.Get().unread == 0 },
			}).OnClick(l.markAllRead)
			l.optionsMenu(false)
			l.activityBell()
		}})
		l.activityToolbar()
		ui.DynamicOn(body.Get, func(state int) {
			if state == shown {
				ui.List(order, func(key string) string { return key }, func(key string, _ ui.ListRow) { l.row(key) }).
					KeepOffset(true).Style(listFill, style.Padding(6, 6, 8, 6))
				return
			}
			ui.Column().Style(fillWidth, style.Padding(40, 24), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Check).Style(size(20, 20), style.TextColor(p.TextMuted))
				if state == noMatch {
					ui.Text("No matching activity").Style(style.FontSize(theme.FontBase), weight(theme.WeightMedium), style.TextColor(p.TextPrimary))
					uikit.Button("Clear filters", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).OnClick(func() { st.resetFilters(l.cb) })
					return
				}
				ui.Text("You’re all caught up").Style(style.FontSize(theme.FontBase), weight(theme.WeightMedium), style.TextColor(p.TextPrimary))
				ui.Text("Agents waiting on you, bots with tasks for you and finished work show up here. Running agents stay on their workspace cards.").
					Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Pretty(true))
			})
		})
	})
}

// inboxView is what a row shows.
type inboxView struct {
	title, line, context, provider, description string
	since                                       int64
	urgency                                     state.Urgency
	bot                                         *BotMark
	todo, failed, unread, active                bool
	item, markable                              bool
}

func (l *inboxList) rowView(key string) inboxView {
	m := l.model.Get()
	e, ok := m.rows[key]
	if !ok {
		return inboxView{}
	}
	if it := e.item; it != nil {
		context := "Needs you · #" + strconv.Itoa(it.Number)
		description := context + " · " + it.Title
		if e.unread {
			description += " · Unread"
		} else {
			description += " · Read"
		}
		return inboxView{
			title: it.Bot.Name, line: it.Title, context: context, description: description,
			bot: it.Bot, item: true, markable: it.OthersLast > 0 && l.cb.OnMarkBotItems != nil,
			since: e.at, urgency: state.UrgencyBlocked, unread: e.unread,
		}
	}
	cb, a := l.cb, e.agent
	v := inboxView{
		provider: a.Provider, since: e.at, urgency: a.RolledUrgency, bot: e.bot,
		todo: e.todo, failed: e.failed, unread: e.unread, active: isAgentActive(a, m.machine, cb),
	}
	task := cleanAgentTitle(a.Name)
	v.line = cleanAgentTitle(a.Summary)
	if a.TerminalHandle != "" {
		pane := ""
		if cb.MachineTerminalTitle != nil {
			pane = cb.MachineTerminalTitle(a.MachineID, a.TerminalHandle, a.Provider)
		} else if a.MachineID == m.machine && cb.TerminalTitle != nil {
			pane = cb.TerminalTitle(a.TerminalHandle)
		}
		if pane = cleanAgentTitle(pane); pane != "" {
			task = pane
		}
		// As on Orca's rows, the agent's last reply says more than its prompt.
		if cb.TerminalSummary != nil {
			if reply := cleanAgentTitle(cb.TerminalSummary(a.MachineID, a.TerminalHandle)); reply != "" {
				v.line = reply
			}
		}
	}
	if task == "" {
		task = cleanAgentTitle(a.Provider)
	}
	if task == "" {
		task = a.ID
	}
	status := "Done"
	switch {
	case e.failed:
		status = "Failed"
	case e.todo:
		status = "Needs you"
	}
	// A bot's row is the bot's: its task is where the work is. An agent's row names its workspace.
	where := a.WorktreeName
	v.title = task
	if e.bot != nil {
		v.title, where = e.bot.Name, task
	}
	v.context = status
	if where != "" {
		v.context += " · " + where
	}
	v.description = v.context
	if !e.todo {
		if e.unread {
			v.description += " · Unread"
		} else {
			v.description += " · Read"
		}
	}
	return v
}

func (l *inboxList) row(key string) {
	p, cb := l.p, l.cb
	now := ui.NewMemo(func() inboxView { return l.rowView(key) })
	title := func() string { return now.Get().title }
	read := func() bool { v := now.Get(); return !v.unread && !v.todo }
	news := func() bool { v := now.Get(); return !v.todo && (!v.item || v.markable) }
	ink := style.Of(style.TextColor(p.TextPrimary), style.When(read, style.TextColor(p.TextSecondary)))
	outer := ui.Box().Style(fillWidth, style.PaddingBottom(2), style.Position(style.Relative))
	hovered := hot(outer)
	acting := func() bool { return news() && hovered() }
	outer.Children(func() {
		ui.ButtonBase().Label(title).Description(func() string { return now.Get().description }).
			Selected(func() bool { return now.Get().active }).
			Style(fillWidth, style.Padding(6), style.Radius(theme.RadiusMD), pointer, theme.ButtonTransition,
				hoverFill(p.BgHover), style.When(func() bool { return l.cursor.Is(key) }, fill(p.BgHover)),
				chosen(func() bool { return now.Get().active }, p)).
			OnClick(func() { l.open(key) }).
			Children(func() {
				ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Start)).Children(func() {
					ui.Row().Style(size(16, 16), style.Margin(2, 0, 0, 0), style.NoShrink(true), centered).Children(func() {
						type mark struct {
							bot, provider string
							face          bool
						}
						ui.DynamicOn(func() mark {
							v := now.Get()
							if v.bot != nil {
								return mark{bot: v.bot.Name, face: v.bot.Face != nil, provider: v.provider}
							}
							return mark{provider: v.provider}
						}, func(m mark) {
							if m.face {
								now.Peek().bot.Face(16)
								return
							}
							icons.RenderAgent(m.provider, 14, p.TextSecondary)
						})
					})
					ui.Column().Style(grow, style.Gap(2)).Children(func() {
						ui.Row().Style(fillWidth, style.Gap(8), style.Align(style.Center), style.MinHeight(20)).Children(func() {
							ui.Text(title).Style(grow, oneLine, style.FontSize(theme.FontBase), ink, weight(700), style.When(read, weight(400)))
							ui.Show(func() bool { return now.Get().todo }, func() {
								ui.Row().Style(style.Height(16), style.PaddingX(4), style.Radius(theme.RadiusXS), style.NoShrink(true), style.Align(style.Center),
									style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Text("To do").Style(style.FontSize(10), weight(theme.WeightMedium), style.TextColor(p.TextMuted), style.SingleLine(true))
								})
							})
							// The actions take the time's place while the pointer is on the row.
							ui.Show(func() bool { return !acting() }, func() {
								ui.Row().Style(style.NoShrink(true)).Children(func() { inboxAge(func() int64 { return now.Get().since }, ink) })
							})
						})
						ui.Show(func() bool { return now.Get().line != "" }, func() {
							ui.Text(func() string { return now.Get().line }).Style(fillWidth, style.FontSize(theme.FontBase), style.LineHeight(1.5), style.MaxLines(2), style.Ellipsis("…"), ink)
						})
						ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center), style.PaddingTop(2)).Children(func() {
							ui.Row().Style(size(12, 12), style.NoShrink(true), centered).Children(func() {
								ui.DynamicOn(func() bool { return now.Get().failed }, func(failed bool) {
									if failed {
										ui.Icon(icons.Close).Style(size(11, 11), style.TextColor(p.Danger))
										return
									}
									uikit.AgentStatus(func() state.Urgency { return now.Get().urgency }, true, p)
								})
							})
							ui.Text(func() string { return now.Get().context }).Style(grow, oneLine, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
						})
					})
				})
			})
		ui.Show(acting, func() {
			ui.Row().Style(style.Position(style.Absolute), style.Top(4), style.Right(6), style.Padding(1), style.Gap(2), style.Align(style.Center),
				style.Radius(theme.RadiusMD), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
				ui.Show(func() bool { return now.Get().item || cb.OnSetAgentUnread != nil }, func() {
					uikit.ActionIcon(nil, p, uikit.ActionIconProps{
						BoxSize: 20, GlyphSize: 12,
						Glyph: func() *ui.SVG {
							if now.Get().unread {
								return icons.Check
							}
							return icons.Bell
						},
						TitleFunc: func() string {
							if now.Get().unread {
								return "Mark as read"
							}
							return "Mark as unread"
						},
					}).OnClick(func() { l.toggleRead(key) })
				})
				uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 12, Title: "Clear"}).OnClick(func() { l.clear(key) })
			})
		})
	})
}

// inboxAge is a row's time, in the row's own ink.
func inboxAge(since func() int64, ink style.Attr) {
	c, tick := ui.Current(), ui.NewSignal(0)
	cancel := func() {}
	var wait func()
	wait = func() {
		cancel()
		cancel = func() {}
		if at := ui.Untrack(since); at != 0 {
			cancel = c.After(untilAgeChanges(time.Since(time.Unix(0, at))), func() {
				tick.Set(tick.Peek() + 1)
				wait()
			})
		}
	}
	ui.Watch(since, func(_, _ int64) { wait() })
	ui.OnCleanup(func() { cancel() })
	ui.Text(func() string {
		tick.Get()
		if at := since(); at != 0 {
			return uikit.FormatElapsed(time.Unix(0, at))
		}
		return ""
	}).Style(style.FontSize(theme.FontSM), weight(theme.WeightMedium), tabularNums, style.SingleLine(true), ink)
}
