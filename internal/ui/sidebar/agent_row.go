package sidebar

import (
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentView is what an agent's row shows.
type agentView struct {
	title, sub, description, provider    string
	depth                                int
	since                                int64 // when its state began, in Unix nanoseconds; 0 is unknown
	urgency                              state.Urgency
	kids, open                           bool
	active, unread, failed               bool
	pinned, peekable, closable, detailed bool
}

func (l *agentList) agentView(key string) agentView {
	m := l.model.Get()
	row, ok := m.rows[key]
	if !ok {
		return agentView{}
	}
	st, cb, a := l.s, l.cb, row.agent
	v := agentView{
		title: cleanAgentTitle(a.Name), sub: a.WorktreeName, provider: a.Provider, depth: row.depth, urgency: a.RolledUrgency,
		kids: row.hasKids, open: row.expanded, active: isAgentActive(a, m.machine, cb),
		unread: a.Unread || row.hasKids && !row.expanded && a.RolledUnread, failed: a.Status == "failed" || a.Status == "error",
		pinned: st.pinnedAgents[agentMachineKey(a.MachineID, a.ID)], peekable: cb.OnPeekAgent != nil && a.TerminalHandle != "", closable: cb.OnCloseAgent != nil && agentClosable(row), detailed: st.Detailed,
	}
	since := a.StateSince
	if since.IsZero() {
		since = a.UpdatedAt
	}
	if !since.IsZero() {
		v.since = since.UnixNano()
	}
	if a.TerminalHandle != "" {
		pane := ""
		if cb.MachineTerminalTitle != nil {
			pane = cb.MachineTerminalTitle(a.MachineID, a.TerminalHandle, a.Provider)
		} else if a.MachineID == m.machine && cb.TerminalTitle != nil {
			pane = cb.TerminalTitle(a.TerminalHandle)
		}
		if pane = cleanAgentTitle(pane); pane != "" {
			v.title = pane
		}
	}
	if v.title == "" {
		v.title = cleanAgentTitle(a.Provider)
	}
	if v.title == "" {
		v.title = a.ID
	}
	summary := cleanAgentTitle(a.Summary)
	// Like Orca's agent rows, the last assistant reply describes the agent better than its prompt.
	if a.TerminalHandle != "" && cb.TerminalSummary != nil {
		if reply := cleanAgentTitle(cb.TerminalSummary(a.MachineID, a.TerminalHandle)); reply != "" {
			summary = reply
		}
	}
	if summary != "" {
		if v.sub != "" {
			v.sub += " · "
		}
		v.sub += summary
	}
	v.description = urgencySectionTitle(a.RolledUrgency)
	if v.failed {
		v.description = "Failed"
	}
	if a.Status == "monitoring" && a.RolledUrgency == state.UrgencyWorking {
		// Orca's label for an agent kept open only by background tasks.
		v.description = "Monitoring background tasks"
	}
	if v.unread {
		v.description += " · Unread"
	} else if a.RolledUrgency == state.UrgencyDone {
		v.description += " · Read"
	}
	if v.active {
		v.description += " · Active"
	}
	if v.sub != "" {
		v.description += " · " + v.sub
	}
	return v
}

var (
	unreadHover = theme.Colors.Warning.Alpha(0.20)
	bellHover   = theme.Colors.Warning.Alpha(0.22)
)

// agentMark is what closes an agent's row.
type agentMark uint8

const (
	markStatus agentMark = iota
	markFailed
	markUnread
	markDone
)

func (l *agentList) agentRow(key string) {
	st, p, cb := l.s, l.p, l.cb
	now := ui.NewMemo(func() agentView { return l.agentView(key) })
	title := func() string { return now.Get().title }
	active := func() bool { return now.Get().active }
	unread := func() bool { return now.Get().unread }
	child := func() bool { return now.Get().depth > 0 }
	ui.Row().Style(fillWidth, style.PaddingLeft(func() float32 { return float32(5 + now.Get().depth*14) }), style.PaddingRight(5), style.PaddingY(1)).Children(func() {
		btn := ui.ButtonBase()
		hovered := hot(btn)
		btn.Label(title).Description(func() string { return now.Get().description }).Selected(active).
			Style(fillWidth, style.PaddingX(7), style.Radius(theme.RadiusMD), pointer, theme.ButtonTransition,
				style.Height(func() float32 {
					switch a := now.Get(); {
					case a.detailed && a.sub != "":
						return 46
					case a.depth > 0 && !a.detailed:
						return 26
					}
					return theme.ControlMD
				}),
				hoverFill(p.BgHover), style.When(func() bool { return l.cursor.Is(key) }, fill(p.BgHover)),
				style.When(unread, style.Background(p.WarningSoft), hoverFill(unreadHover)),
				chosen(active, p)).
			OnClick(func() {
				if a := l.agent(key); a != nil && cb.OnJumpToAgent != nil {
					cb.OnJumpToAgent(a)
				}
			})
		btn.Children(func() {
			ui.Row().Style(fillWidth, style.Gap(7), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool { return now.Get().kids }, func() {
					uikit.ActionIcon(nil, p, uikit.ActionIconProps{
						BoxSize: 18, GlyphSize: 11, Title: "Toggle sub-agents",
						Glyph: chevronGlyph(func() bool { return now.Get().open }),
					}).OnClick(func() {
						if a := l.agent(key); a != nil {
							id := agentMachineKey(a.MachineID, a.ID)
							if st.CollapsedParents == nil {
								st.CollapsedParents = make(map[string]bool)
							}
							st.CollapsedParents[id] = !st.CollapsedParents[id]
							st.Rev.Touch()
						}
					})
				}, func() {
					ui.Show(child, func() {
						// A tree connector elbow, drawn rather than a box-drawing glyph.
						ui.Box().Style(size(9, 12), style.NoShrink(true), style.Margin(0, -2, 0, 2),
							style.BorderWidth(1.5), style.BorderColor(p.Border), style.Radius(3))
					})
				})
				l.agentGlyph(now)
				ui.DynamicOn(func() bool { return now.Get().detailed }, func(detailed bool) { l.agentText(now, detailed) })
				ui.Row().Style(size(24, 24), style.NoShrink(true), centered).Children(func() {
					ui.Show(func() bool { a := now.Get(); return a.depth == 0 && (a.pinned || hovered()) }, func() {
						uikit.ActionIcon(icons.Pin, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 12, TitleFunc: func() string {
							if a := now.Get(); a.pinned {
								return "Unpin " + a.title
							}
							return "Pin " + title()
						}, Active: func() bool { return now.Get().pinned }}).OnClick(func() { l.togglePin(key) })
					}, func() { ageLabel(func() int64 { return now.Get().since }, p) })
				})
				ui.Show(func() bool { return now.Get().peekable && hovered() }, func() {
					uikit.ActionIcon(icons.Eye, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 12, TitleFunc: func() string { return "Peek " + title() }, Tooltip: "Peek terminal"}).
						OnClick(func() {
							if a := l.agent(key); a != nil && cb.OnPeekAgent != nil {
								cb.OnPeekAgent(a)
							}
						})
				})
				ui.Row().Style(size(18, 18), style.NoShrink(true), centered).Children(func() { l.agentMark(key, now, hovered) })
				ui.Show(func() bool { return now.Get().closable && hovered() }, func() {
					uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 11, TitleFunc: func() string { return "Close " + title() }, Tooltip: "Close agent"}).
						OnClick(func() {
							if a := l.agent(key); a != nil {
								cb.OnCloseAgent(a)
							}
						})
				})
			})
		})
	})
}

func (l *agentList) togglePin(key string) {
	a := l.agent(key)
	if a == nil {
		return
	}
	st, id := l.s, agentMachineKey(a.MachineID, a.ID)
	if st.pinnedAgents[id] {
		delete(st.pinnedAgents, id)
	} else {
		if st.pinnedAgents == nil {
			st.pinnedAgents = make(map[string]bool)
		}
		st.pinnedAgents[id] = true
	}
	st.Rev.Touch()
}

// agentGlyph draws the logo of the agent's provider.
func (l *agentList) agentGlyph(now *ui.Memo[agentView]) {
	p := l.p
	type glyph struct {
		provider string
		child    bool
		strong   bool
		idle     bool
	}
	ui.DynamicOn(func() glyph {
		a := now.Get()
		strong := a.active || a.unread
		return glyph{a.provider, a.depth > 0, strong, !strong && a.urgency == state.UrgencyIdle}
	}, func(g glyph) {
		ink, size := p.TextSecondary, float32(15)
		if g.strong {
			ink = p.TextPrimary
		} else if g.idle {
			ink = p.TextMuted
		}
		if g.child {
			size = 14
		}
		icons.RenderAgent(g.provider, size, ink)
	})
}

// agentText names the agent and says what it is about: under the name when
// detailed, else after it.
func (l *agentList) agentText(now *ui.Memo[agentView], detailed bool) {
	p := l.p
	strong := func() bool { a := now.Get(); return a.active || a.unread }
	quiet := func() bool {
		a := now.Get()
		return !a.active && !a.unread && (a.urgency == state.UrgencyIdle || a.urgency == state.UrgencyDone)
	}
	about := func() bool { return now.Get().sub != "" }
	along, align := style.Horizontal, style.Center
	if detailed {
		along, align = style.Vertical, style.Start
	}
	ui.Box().Style(style.Direction(along), grow, style.Gap(4), style.Align(align), style.Overflow(style.Clip)).Children(func() {
		name := ui.Text(func() string { return now.Get().title }).Style(style.FontSize(theme.FontSM), style.MinWidth(0), oneLine,
			style.TextColor(p.TextPrimary), style.When(quiet, style.TextColor(p.TextSecondary)), style.When(strong, weight(theme.WeightMedium)))
		sub := style.Of(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine)
		if detailed {
			ui.Show(about, func() { ui.Text(func() string { return now.Get().sub }).Style(sub, fillWidth) })
			return
		}
		name.Style(style.When(about, style.MaxWidth(style.Percent(72))))
		ui.Show(about, func() {
			ui.Text(func() string { return "· " + now.Get().sub }).Style(sub, grow, style.Basis(0))
		})
	})
}

func (l *agentList) agentMark(key string, now *ui.Memo[agentView], hovered func() bool) {
	p, set := l.p, l.cb.OnSetAgentUnread
	bell := func(icon *ui.SVG, unread bool, ink, over style.Color) {
		label := "read"
		if unread {
			label = "unread"
		}
		ui.ButtonBase().Style(size(18, 18), style.Radius(theme.RadiusXS), centered, pointer, hoverFill(over)).
			Label(func() string { return "Mark " + now.Get().title + " as " + label }).Tooltip("Mark as " + label).
			OnClick(func() {
				if a := l.agent(key); a != nil && set != nil {
					set(a, unread)
				}
			}).Children(func() { ui.Icon(icon).Style(size(12, 12), style.TextColor(ink)) })
	}
	ui.DynamicOn(func() agentMark {
		switch a := now.Get(); {
		case a.failed:
			return markFailed
		case a.unread:
			return markUnread
		case a.urgency == state.UrgencyDone:
			return markDone
		}
		return markStatus
	}, func(mark agentMark) {
		switch mark {
		case markFailed:
			ui.Icon(icons.Close).Style(size(13, 13), style.TextColor(p.Danger)).Tooltip("Failed")
		case markUnread:
			bell(icons.BellFilled, false, p.Warning, bellHover)
		case markDone:
			ui.Show(func() bool { return set != nil && hovered() }, func() { bell(icons.Bell, true, p.TextMuted, p.BgHover) }, func() {
				ui.Icon(icons.Check).Style(size(12, 12), style.TextColor(p.TextMuted))
			})
		default:
			uikit.AgentStatus(func() state.Urgency { return now.Get().urgency }, true, p)
		}
	})
}

// ageLabel says how long ago since was. It wakes when its text is next due to
// change, and only while it shows.
func ageLabel(since func() int64, p theme.Palette) {
	c, tick := ui.Current(), ui.NewSignal(0)
	text := func() string {
		tick.Get()
		if at := since(); at != 0 {
			return uikit.FormatElapsed(time.Unix(0, at))
		}
		return ""
	}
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
	ui.Show(func() bool { return text() != "" }, func() {
		ui.Text(text).Style(style.FontSize(theme.FontXS), tabularNums, style.TextColor(p.TextMuted), style.SingleLine(true))
	})
}

// untilAgeChanges is how long uikit.FormatElapsed gives the same text for an
// age: it counts whole minutes, then hours, then days.
func untilAgeChanges(age time.Duration) time.Duration {
	unit := time.Minute
	switch {
	case age >= 24*time.Hour:
		unit = 24 * time.Hour
	case age >= time.Hour:
		unit = time.Hour
	}
	return unit - max(age, 0)%unit
}
