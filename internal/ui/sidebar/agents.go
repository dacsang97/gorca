package sidebar

import (
	"slices"
	"strconv"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentRowKind is the shape of an Activity row.
type agentRowKind uint8

const (
	agentRow agentRowKind = iota
	statusHeader
	groupHeader
)

type agentRef struct {
	key  string
	kind agentRowKind
}

// agentsModel is one reading of Activity.
type agentsModel struct {
	order []agentRef
	rows  map[string]flatAgentRow
	// targets are the agents the filter field's arrows and Enter move through.
	targets []string
	total   int
	machine string // the active one
}

// agentList is the mounted Activity section.
type agentList struct {
	*view
	model  *ui.Memo[agentsModel]
	cursor *ui.Selector[string]
}

// newAgentList makes the section's memos over the agents that shown returns.
// searching reports whether the filter field has the focus.
func (v *view) newAgentList(searching func() bool, shown func() state.Snapshot) *agentList {
	l := &agentList{view: v}
	l.model = ui.NewMemoFunc(func() agentsModel { return v.agentsModel(shown()) }, never)
	l.cursor = ui.NewSelector(ui.NewMemo(func() string {
		targets := l.model.Get().targets
		if len(targets) == 0 || !searching() {
			return ""
		}
		return targets[clampCursor(v.s.filterCursor.Get(), len(targets))]
	}))
	return l
}

func (v *view) agentsModel(snap state.Snapshot) agentsModel {
	st, machines := v.s, v.machines()
	var projects map[string]state.Worktree
	if st.AgentSortMode == "project" {
		projects = make(map[string]state.Worktree)
		for _, m := range machines {
			names := map[string]string{}
			for _, p := range m.Projects {
				names[p.ID] = p.Name
			}
			for _, wt := range m.Spaces {
				if wt.RepoName == "" {
					wt.RepoName = names[wt.RepoID]
				}
				projects[agentMachineKey(m.ID, wt.ID)] = wt
			}
		}
	}
	rows, _, _ := groupAgentRows(snap.Agents, st.CollapsedParents, st.pinnedAgents, snap.HostFilter, st.ShowIdleAgents, st.AgentSortMode, projects)
	model := agentsModel{rows: make(map[string]flatAgentRow, len(rows)), machine: activeMachineID(machines)}
	byPriority := st.AgentSortMode == "priority" || st.AgentSortMode == ""
	folded := false
	for _, row := range rows {
		if !row.isHeader {
			model.total++
		} else if byPriority {
			folded = row.headerKey == "" && st.collapsedStatuses[row.headerUrg]
		}
		if folded && !row.isHeader {
			continue
		}
		ref := agentRef{kind: agentRow}
		switch {
		case !row.isHeader:
			ref.key = agentMachineKey(row.agent.MachineID, row.agent.ID)
		case row.headerKey != "":
			ref = agentRef{"space-agents:" + row.headerKey, groupHeader}
		case byPriority:
			ref = agentRef{"hdr:" + row.header, statusHeader}
		default:
			ref = agentRef{"hdr:" + row.header, groupHeader}
		}
		for n, base := 2, ref.key; ; n++ {
			if _, taken := model.rows[ref.key]; !taken {
				break
			}
			ref.key = base + "#" + strconv.Itoa(n)
		}
		if !row.isHeader {
			model.targets = append(model.targets, ref.key)
		}
		model.rows[ref.key] = row
		model.order = append(model.order, ref)
	}
	return model
}

// agent is a row's agent as it is now, for a handler; nil once it went.
func (l *agentList) agent(key string) *state.AgentItem { return l.model.Peek().rows[key].agent }

// openTarget opens the agent the filter's cursor is on.
func (l *agentList) openTarget() {
	targets := l.model.Peek().targets
	if len(targets) == 0 || l.cb.OnJumpToAgent == nil {
		return
	}
	if a := l.agent(targets[clampCursor(l.s.filterCursor.Peek(), len(targets))]); a != nil {
		l.cb.OnJumpToAgent(a)
	}
}

type agentsState uint8

const (
	agentsShown agentsState = iota
	agentsNoMatch
	agentsNone
)

func (l *agentList) render() {
	st, p := l.s, l.p
	body := ui.NewMemo(func() agentsState {
		switch {
		case l.model.Get().total > 0:
			return agentsShown
		case st.FilterActive():
			return agentsNoMatch
		}
		return agentsNone
	})
	order := ui.NewMemoFunc(func() []agentRef { return l.model.Get().order }, slices.Equal)
	ui.Column().Style(fillBoth, style.MinWidth(0), style.MinHeight(0), style.Overflow(style.Clip), style.Background(p.BgSidebar)).Children(func() {
		uikit.SidebarSectionHeader(p, uikit.SidebarHeader{Title: activityTitle, Count: func() string {
			if n := l.model.Get().total; n > 0 {
				return strconv.Itoa(n)
			}
			return ""
		}, Actions: func() {
			l.optionsMenu(false)
			l.activityBell()
		}})
		ui.Show(func() bool { return l.railVisible() && st.Activity }, l.activityToolbar)
		ui.DynamicOn(body.Get, func(shown agentsState) {
			switch shown {
			case agentsNoMatch:
				ui.Column().Style(fillWidth, style.Padding(10), style.Gap(8)).Children(func() {
					ui.Text("No activity matches the filters").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
					uikit.Button("Clear filter", p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(func() { st.resetFilters(l.cb) })
				})
			case agentsNone:
				ui.Column().Style(fillBoth, style.PaddingX(8), style.PaddingY(10), style.Gap(4)).Children(func() {
					ui.Text("No active agents").Style(style.FontSize(theme.FontSM), weight(theme.WeightMedium), style.TextColor(p.TextSecondary))
					ui.Text("Claude, Codex & ACP sessions appear here by urgency once running.").
						Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Pretty(true))
				})
			default:
				ui.List(order, func(r agentRef) string { return r.key }, func(r agentRef, _ ui.ListRow) {
					switch r.kind {
					case statusHeader:
						l.statusRow(r.key)
					case groupHeader:
						l.groupRow(r.key)
					default:
						l.agentRow(r.key)
					}
				}).KeepOffset(true).Style(listFill)
			}
		})
	})
}

// agentHeader is what a header row of Activity shows.
type agentHeader struct {
	title         string
	count, unread int
	urgency       state.Urgency
	blocked       bool // in the color of what waits for the user
	folded        bool
}

func (l *agentList) headerView(key string) agentHeader {
	row, ok := l.model.Get().rows[key]
	if !ok {
		return agentHeader{}
	}
	h := agentHeader{
		title: row.header, count: row.count, urgency: row.headerUrg,
		blocked: l.s.AgentSortMode != "grouped" && row.headerUrg == state.UrgencyBlocked, folded: l.s.collapsedStatuses[row.headerUrg],
	}
	if row.headerUrg == state.UrgencyDone {
		h.unread = row.unreadCount
	}
	return h
}

func (l *agentList) groupRow(key string) {
	now := ui.NewMemo(func() agentHeader { return l.headerView(key) })
	ui.Row().Style(fillWidth, style.PaddingLeft(9), style.PaddingRight(6), style.PaddingTop(7), style.PaddingBottom(3), style.Align(style.Center)).Children(func() {
		ui.Text(func() string { return now.Get().title }).Style(style.FontSize(theme.FontXS), weight(theme.WeightSemibold), tabularNums, style.SingleLine(true),
			style.TextColor(l.p.TextMuted), style.When(func() bool { return now.Get().blocked }, style.TextColor(l.p.UrgencyBlocked)))
	})
}

func (l *agentList) statusRow(key string) {
	st, p := l.s, l.p
	now := ui.NewMemo(func() agentHeader { return l.headerView(key) })
	title := func() string { return now.Get().title }
	ui.Row().Style(fillWidth, style.PaddingX(5)).Children(func() {
		ui.ButtonBase().Label(title).Style(fillWidth, style.PaddingLeft(4), style.PaddingRight(6), style.Height(theme.ControlSM),
			style.Radius(theme.RadiusSM), pointer, hoverFill(p.BgHover)).OnClick(func() {
			if st.collapsedStatuses == nil {
				st.collapsedStatuses = make(map[state.Urgency]bool)
			}
			h := now.Peek()
			st.collapsedStatuses[h.urgency] = !h.folded
			st.Rev.Touch()
		}).Children(func() {
			ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(title).Style(style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted),
					style.When(func() bool { return now.Get().blocked }, style.TextColor(p.UrgencyBlocked)))
				ui.Text(func() string { return strconv.Itoa(now.Get().count) }).Style(style.FontSize(theme.FontXS), tabularNums, style.TextColor(p.TextMuted))
				ui.Show(func() bool { return now.Get().unread > 0 }, func() {
					ui.Row().Style(style.Height(16), style.PaddingX(5), style.Gap(3), style.Radius(theme.RadiusPill), style.NoShrink(true),
						style.Background(p.WarningSoft), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.BellFilled).Style(size(9, 9), style.TextColor(p.Warning), style.NoShrink(true))
						ui.Text(func() string { return strconv.Itoa(now.Get().unread) }).Style(style.FontSize(10), weight(theme.WeightSemibold),
							tabularNums, style.TextColor(p.Warning), style.SingleLine(true))
					})
				})
				ui.Box().Style(style.Grow(1))
				ui.Row().Style(size(16, 16), style.NoShrink(true), centered).Children(func() {
					ui.Icon(chevronGlyph(func() bool { return !now.Get().folded })).Style(size(11, 11), style.TextColor(p.TextMuted))
				})
			})
		})
	})
}
