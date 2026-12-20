package sidebar

import (
	"cmp"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

func renderThreads(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	var rows []Thread
	var loading bool
	if cb.LoadThreads != nil {
		rows, loading = cb.LoadThreads(cb.Machines)
	}
	if s.threadQuery != "" {
		filter := newProjectFilter(s.threadQuery, false, false)
		rows = slices.DeleteFunc(rows, func(row Thread) bool {
			return !filter.textMatch(row.Agent.Name, row.Agent.Provider, row.WorkspaceName, row.MachineName)
		})
	}
	orderThreads(rows)
	s.threadTargets = rows
	ui.Column(c).Fill().MinHeight(0).Children(func() {
		ui.Text(c, "Threads").Padding(6, 10).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
		if len(rows) == 0 {
			label, detail := "No threads yet", "Start a chat or terminal agent in a workspace to see its conversation here."
			if s.threadQuery != "" {
				label, detail = "No threads match", "Try a different conversation, workspace or machine name."
			} else if loading {
				label, detail = "Loading threads…", ""
			}
			ui.Column(c).Fill().PaddingX(10).PaddingY(8).Gap(4).Children(func() {
				ui.Text(c, label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
				if detail != "" {
					ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
				}
			})
			return
		}
		s.threadsList.Key = func(i int) any { return rows[i].Key() }
		s.threadsList.KeepOffset = true
		activeMachine := activeMachineID(cb.Machines)
		ui.List(c, &s.threadsList, len(rows), func(i int) {
			row := rows[i]
			a := row.Agent
			title := theme.CleanDisplayText(a.Name)
			if title == "" {
				title = "New conversation"
			}
			context := row.WorkspaceName
			if context == "" {
				context = a.WorktreeID
			}
			if len(cb.Machines) > 1 && row.MachineName != "" {
				context += " · " + row.MachineName
			}
			verb := "Open thread"
			if row.Closed {
				verb = "Reopen thread"
				context += " · History"
			}
			active := !row.Closed && a.MachineID == activeMachine && (a.SessionID != "" && a.SessionID == cb.ActiveSessionID ||
				a.TerminalHandle != "" && a.TerminalHandle == cb.ActiveTerminalHandle)
			ui.Row(c).FillWidth().PaddingX(5).PaddingY(1).Gap(3).AlignItems(ui.Center).Children(func() {
				btn := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(40).Radius(theme.RadiusSM).PaddingX(6).
					Label(verb + ": " + title).Description(context).Tooltip(title + " — " + context).
					Cursor(ui.CursorPointer).Disabled(row.Pending)
				if active {
					btn.Background(p.BgActive)
				} else if btn.Hovered() || btn.Focused() || s.filterFocused && s.threadQuery != "" && s.filterCursor == i {
					btn.Background(p.BgHover)
				}
				btn.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
						color := p.TextMuted
						if !row.Closed && a.Urgency != state.UrgencyIdle {
							color = p.UrgencyColor(a.Urgency)
						}
						ui.Icon(c, icons.MessageSquare).Size(13, 13).Shrink(0).TextColor(color)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, title).SingleLine().FontSize(theme.FontSM).TextColor(p.TextPrimary)
							ui.Text(c, context).SingleLine().FontSize(theme.FontXS).TextColor(p.TextMuted)
						})
					})
				})
				if btn.Clicked() && cb.OnOpenThread != nil {
					cb.OnOpenThread(row)
				}
				if !row.Closed && !row.Pending && a.SessionID != "" && a.TerminalHandle == "" && cb.OnCloseThread != nil &&
					uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{Title: "Close thread: " + title, Tooltip: "Close chat tab", BoxSize: 22, GlyphSize: 12}).Clicked() {
					cb.OnCloseThread(row)
				}
			})
		}).Fill().MinHeight(0)
	})
}
