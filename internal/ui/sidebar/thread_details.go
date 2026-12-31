package sidebar

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep the front conversation and attention marks, even beyond the first six.
func (l *threadList) capSections(m *threadsModel) {
	const limit = 6
	if len(m.targets) <= limit+1 {
		return
	}
	front := activeMachineID(l.machines())
	session, terminal := get(l.cb.ActiveSessionID), get(l.cb.ActiveTerminalHandle)
	keep := func(ref threadRef) bool {
		row := m.rows[ref]
		a := &row.Agent
		return a.Unread || a.RolledUnread || agentFailed(a) || row.urgency() >= state.UrgencyWorking || a.MachineID == front && (session != "" && a.SessionID == session || terminal != "" && a.TerminalHandle == terminal)
	}
	var out []threadRef
	start := 0
	for i := 0; i < len(m.order); {
		header := m.order[i]
		i++
		if header.section == "" {
			break
		}
		first := i
		for i < len(m.order) && !m.order[i].header {
			i++
		}
		if i-first <= limit+1 {
			continue
		}
		tail := m.order[first+limit : i]
		hidden := 0
		for _, r := range tail {
			if !keep(r) {
				hidden++
				if hidden == 2 {
					break
				}
			}
		}
		if hidden < 2 {
			continue
		}
		if out == nil {
			out = make([]threadRef, 0, len(m.order)+1)
		}
		out = append(out, m.order[start:first+limit]...)
		expanded := l.s.threadExpanded[l.s.threadSectionKey(header.section)]
		for _, r := range tail {
			if expanded || keep(r) {
				out = append(out, r)
			}
		}
		out = append(out, threadRef{section: header.section, more: true})
		start = i
	}
	if out == nil {
		return
	}
	m.order = append(out, m.order[start:]...)
	m.targets = m.targets[:0]
	for _, r := range m.order {
		if !r.header && !r.more {
			m.targets = append(m.targets, r)
		}
	}
}

func (l *threadList) detailedThread(now func() threadView, held func() bool) {
	p := l.p
	actionWidth := func() float32 {
		t := now()
		if t.pending {
			return 0
		}
		width := float32(22)
		if !t.done && !t.snoozed {
			width += 24
		}
		if t.closable {
			width += 24
		}
		return width
	}
	ui.Column().Style(fillWidth, style.Gap(3)).Children(func() {
		ui.Show(func() bool { return now().projectName != "" }, func() {
			ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center), style.PaddingRight(actionWidth)).Children(func() {
				ui.Icon(icons.Folder).Style(size(13, 13), style.TextColor(p.TextMuted))
				ui.Text(func() string { return now().projectName }).Style(grow, oneLine, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			})
		})
		ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Start)).Children(func() {
			ui.Text(func() string { return now().title }).Style(grow, style.FontSize(theme.FontBase), style.LineHeight(1.5), style.MaxLines(2), style.Ellipsis("…"), style.TextColor(p.TextPrimary), style.When(func() bool { return now().closed || now().done }, style.TextColor(p.TextSecondary)))
			ui.Row().Style(style.NoShrink(true), style.Height(18), style.Align(style.Center), style.Justify(style.End),
				style.Dynamic(func() style.Attr {
					if now().projectName != "" {
						return style.MinWidth(0)
					}
					return style.MinWidth(actionWidth())
				}),
				style.When(func() bool { return !now().pending }, style.GroupHover(style.Opacity(0))), style.When(held, style.Opacity(0))).Children(func() {
				ui.DynamicOn(func() string {
					t := now()
					if t.mark && !t.snoozed && !t.done {
						switch {
						case t.failed:
							return "Failed"
						case t.urgency == state.UrgencyBlocked:
							return "Needs you"
						case t.urgency == state.UrgencyWorking:
							return "working"
						case t.unread:
							return "unread"
						}
					}
					if t.time && t.since != 0 {
						return "time"
					}
					return ""
				}, func(mark string) {
					switch mark {
					case "Failed", "Needs you":
						ink := p.UrgencyBlocked
						if mark == "Failed" {
							ink = p.Danger
						}
						ui.Text(mark).Style(style.FontSize(theme.FontSM), style.TextColor(ink))
					case "working":
						uikit.Spinner(12, p.UrgencyWorking)
					case "unread":
						ui.Box().Style(size(7, 7), style.Radius(4), style.Background(p.Accent))
					case "time":
						ageLabel(func() int64 { return now().since }, p)
					}
				})
			})
		})
		ui.Show(func() bool { t := now(); return t.subtitle != "" || t.icon || t.review != "" }, func() {
			ui.Row().Style(fillWidth, style.Gap(6), style.Height(16), style.Align(style.Center)).Children(func() {
				ui.Text(func() string { return now().subtitle }).Style(grow, oneLine, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
				ui.Show(func() bool { return now().review != "" }, func() {
					ui.Icon(icons.Branch).Style(size(14, 14), style.TextColor(p.UrgencyDone)).Tooltip(func() string { return "Pull request: " + now().review })
				})
				ui.DynamicOn(func() string {
					if now().icon {
						return now().provider
					}
					return ""
				}, func(provider string) {
					if provider != "" {
						icons.RenderAgent(provider, 14, p.TextMuted)
					}
				})
			})
		})
	})
}
