package sidebar

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type flatAgentRow struct {
	isHeader    bool
	header      string
	headerKey   string
	headerUrg   state.Urgency
	count       int
	unreadCount int
	colorIdx    int
	agent       *state.AgentItem
	depth       int
	hasKids     bool
	expanded    bool
}

func urgencySectionTitle(u state.Urgency) string {
	switch u {
	case state.UrgencyBlocked:
		return "Needs you"
	case state.UrgencyDone:
		return "Done"
	case state.UrgencyWorking:
		return "Working"
	default:
		return "Idle"
	}
}

func agentMachineKey(machineID, id string) string {
	if machineID == "" {
		return id
	}
	return machineID + "\x00" + id
}

func buildAgentRows(roots []*state.AgentItem, collapsed, pinnedAgents map[string]bool, hostFilter string, showIdle bool, sortMode string) (rows []flatAgentRow, blockedCount, idleCount int) {
	return groupAgentRows(roots, collapsed, pinnedAgents, hostFilter, showIdle, sortMode, nil)
}

func groupAgentRows(roots []*state.AgentItem, collapsed, pinnedAgents map[string]bool, hostFilter string, showIdle bool, sortMode string, projects map[string]state.Worktree) (rows []flatAgentRow, blockedCount, idleCount int) {
	var filtered, pinned []*state.AgentItem
	for _, a := range roots {
		if hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
			continue
		}
		if a.RolledUrgency == state.UrgencyBlocked {
			blockedCount++
		}
		if a.RolledUrgency == state.UrgencyIdle {
			idleCount++
			if !showIdle {
				continue
			}
		}
		if pinnedAgents[agentMachineKey(a.MachineID, a.ID)] {
			pinned = append(pinned, a)
			continue
		}
		filtered = append(filtered, a)
	}

	var appendTree func(items []*state.AgentItem, depth int)
	appendTree = func(items []*state.AgentItem, depth int) {
		for _, a := range items {
			if depth > 0 && hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
				continue
			}
			hasKids := len(a.Children) > 0
			expanded := !collapsed[agentMachineKey(a.MachineID, a.ID)]
			rows = append(rows, flatAgentRow{
				agent:    a,
				depth:    depth,
				hasKids:  hasKids,
				expanded: expanded,
			})
			if hasKids && expanded {
				appendTree(a.Children, depth+1)
			}
		}
	}
	if len(pinned) > 0 {
		rows = append(rows, flatAgentRow{isHeader: true, header: "Pinned", headerKey: "\x00pinned"})
		appendTree(pinned, 0)
	}

	if sortMode == "none" {
		appendTree(filtered, 0)
		return
	}
	if sortMode == "grouped" || sortMode == "agent" || sortMode == "project" {
		type spaceGroup struct {
			key    string
			label  string
			maxUrg state.Urgency
			items  []*state.AgentItem
		}
		bySpace := make(map[string]*spaceGroup)
		var order []*spaceGroup
		for _, a := range filtered {
			k, label := activityGroup(a, sortMode, projects)
			g, ok := bySpace[k]
			if !ok {
				lbl := label
				if lbl == "" {
					lbl = "Other"
				}
				g = &spaceGroup{key: k, label: lbl, maxUrg: a.RolledUrgency}
				bySpace[k] = g
				order = append(order, g)
			}
			if a.RolledUrgency > g.maxUrg {
				g.maxUrg = a.RolledUrgency
			}
			g.items = append(g.items, a)
		}
		// Spaces with the same urgency keep a stable, alphabetical place:
		// ordering by last activity made busy spaces swap on every refresh.
		sort.SliceStable(order, func(i, j int) bool {
			if order[i].maxUrg != order[j].maxUrg {
				return order[i].maxUrg > order[j].maxUrg
			}
			if li, lj := strings.ToLower(order[i].label), strings.ToLower(order[j].label); li != lj {
				return li < lj
			}
			return order[i].key < order[j].key
		})
		for idx, g := range order {
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    fmt.Sprintf("%s · %d", g.label, len(g.items)),
				headerKey: g.key,
				headerUrg: g.maxUrg,
				colorIdx:  idx,
			})
			appendTree(g.items, 0)
		}
		return rows, blockedCount, idleCount
	}

	// Priority mode: group into calm section headers (Needs you, Working, Done, Idle)
	var lastUrg state.Urgency = -1
	headerIndex := 0
	for _, a := range filtered {
		if a.RolledUrgency != lastUrg {
			lastUrg = a.RolledUrgency
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    urgencySectionTitle(a.RolledUrgency),
				headerUrg: a.RolledUrgency,
			})
			headerIndex = len(rows) - 1
		}
		rows[headerIndex].count++
		if a.Unread || a.RolledUnread {
			rows[headerIndex].unreadCount++
		}
		appendTree([]*state.AgentItem{a}, 0)
	}
	return rows, blockedCount, idleCount
}

// flattenAgents is kept for backwards compatibility with unit tests.
func flattenAgents(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string, showIdle bool) (rows []flatAgentRow, blockedCount, idleCount int) {
	all, blocked, idle := buildAgentRows(roots, collapsed, nil, hostFilter, showIdle, "priority")
	for _, r := range all {
		if !r.isHeader {
			rows = append(rows, r)
		}
	}
	return rows, blocked, idle
}

func renderAgentsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	var activeMachineID string
	for _, machine := range cb.Machines {
		if machine.Active {
			activeMachineID = machine.ID
			break
		}
	}
	byPriority := s.AgentSortMode == "priority" || s.AgentSortMode == ""
	var projects map[string]state.Worktree
	if s.AgentSortMode == "project" {
		projects = make(map[string]state.Worktree)
		for _, m := range cb.Machines {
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
	rows, _, _ := groupAgentRows(snap.Agents, s.CollapsedParents, s.pinnedAgents, snap.HostFilter, s.ShowIdleAgents, s.AgentSortMode, projects)
	totalAgents := 0
	for _, r := range rows {
		if !r.isHeader {
			totalAgents++
		}
	}
	if byPriority {
		visible := rows[:0]
		folded := false
		for _, row := range rows {
			if row.isHeader {
				folded = row.headerKey == "" && s.collapsedStatuses[row.headerUrg]
			}
			if row.isHeader || !folded {
				visible = append(visible, row)
			}
		}
		rows = visible
	}

	s.activityTargets = s.activityTargets[:0]
	for _, r := range rows {
		if !r.isHeader {
			s.activityTargets = append(s.activityTargets, r.agent)
		}
	}
	s.filterCursor = min(s.filterCursor, max(0, len(s.activityTargets)-1))
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Clip().Background(p.BgSidebar).Children(func() {
		uikit.SectionHeader(c, "Activity", totalAgents, p, func() { renderOptions(c, s, snap, cb) })
		if s.Activity && cb.RailVisible {
			s.activityToolbar(c, cb)
		}
		if totalAgents == 0 && s.FilterActive() {
			ui.Column(c).FillWidth().Padding(10).Gap(8).Children(func() {
				ui.Text(c, "No activity matches the filters").FontSize(theme.FontSM).TextColor(p.TextMuted)
				if uikit.Button(c, "Clear filter", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
					s.resetFilters(cb)
				}
			})
			return
		}
		if totalAgents == 0 {
			ui.Column(c).Fill().PaddingX(8).PaddingY(10).Gap(4).Children(func() {
				ui.Text(c, "No active agents").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
				ui.Text(c, "Claude, Codex & ACP sessions appear here by urgency once running.").
					FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap().Pretty()
			})
			return
		}

		s.AgentsList.Key = func(i int) any {
			if rows[i].isHeader {
				if rows[i].headerKey != "" {
					return "space-agents:" + rows[i].headerKey
				}
				return "hdr:" + rows[i].header
			}
			return agentMachineKey(rows[i].agent.MachineID, rows[i].agent.ID)
		}
		s.AgentsList.KeepOffset = true

		ui.List(c, &s.AgentsList, len(rows), func(i int) {
			row := rows[i]
			if row.isHeader {
				hdrCol := p.TextMuted
				if s.AgentSortMode != "grouped" && row.headerUrg == state.UrgencyBlocked {
					hdrCol = p.UrgencyBlocked
				}
				if byPriority && row.headerKey == "" {
					folded := s.collapsedStatuses[row.headerUrg]
					chevron := icons.ChevronDown
					if folded {
						chevron = icons.ChevronRight
					}
					ui.Row(c).FillWidth().PaddingX(5).Children(func() {
						btn := ui.ButtonBase(c).FillWidth().PaddingLeft(4).PaddingRight(6).Height(theme.ControlSM).
							Radius(theme.RadiusSM).Label(row.header).Cursor(ui.CursorPointer)
						if btn.Hovered() || btn.Focused() {
							btn.Background(p.BgHover)
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, row.header).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(hdrCol)
								ui.Text(c, fmt.Sprint(row.count)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted)
								if row.headerUrg == state.UrgencyDone && row.unreadCount > 0 {
									ui.Row(c).Height(16).PaddingX(5).Gap(3).Radius(theme.RadiusPill).Shrink(0).
										Background(p.WarningSoft).AlignItems(ui.Center).Children(func() {
										ui.Icon(c, icons.BellFilled).Size(9, 9).TextColor(p.Warning).Shrink(0)
										ui.Text(c, fmt.Sprint(row.unreadCount)).FontSize(10).FontWeight(theme.WeightSemibold).
											FontFeatures("tnum").TextColor(p.Warning).SingleLine()
									})
								}
								ui.Box(c).Grow(1)
								ui.Row(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
									ui.Icon(c, chevron).Size(11, 11).TextColor(p.TextMuted)
								})
							})
						})
						if btn.Clicked() {
							if s.collapsedStatuses == nil {
								s.collapsedStatuses = make(map[state.Urgency]bool)
							}
							s.collapsedStatuses[row.headerUrg] = !folded
						}
					})
					return
				}
				ui.Row(c).FillWidth().PaddingLeft(9).PaddingRight(6).PaddingTop(7).PaddingBottom(3).AlignItems(ui.Center).Children(func() {
					ui.Text(c, row.header).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
						FontFeatures("tnum").TextColor(hdrCol).SingleLine()
				})
				return
			}

			a := row.agent
			indent := float32(5 + row.depth*14)
			title := cleanAgentTitle(a.Name)
			if a.TerminalHandle != "" {
				if cb.MachineTerminalTitle != nil {
					if paneTitle := cleanAgentTitle(cb.MachineTerminalTitle(a.MachineID, a.TerminalHandle, a.Provider)); paneTitle != "" {
						title = paneTitle
					}
				} else if a.MachineID == activeMachineID && cb.TerminalTitle != nil {
					if paneTitle := cleanAgentTitle(cb.TerminalTitle(a.TerminalHandle)); paneTitle != "" {
						title = paneTitle
					}
				}
			}
			if title == "" {
				title = cleanAgentTitle(a.Provider)
			}
			if title == "" {
				title = a.ID
			}

			key := agentMachineKey(a.MachineID, a.ID)
			pinAllowed := row.depth == 0
			pinned := s.pinnedAgents[key]
			active := isAgentActive(a, activeMachineID, cb)
			closable := cb.OnCloseAgent != nil && agentClosable(row)
			isUnread := a.Unread || (row.hasKids && !row.expanded && a.RolledUnread)
			actionClicked := false
			sub := a.WorktreeName
			summary := cleanAgentTitle(a.Summary)
			// Like Orca's agent rows, the last assistant reply describes the agent better than its prompt.
			if a.TerminalHandle != "" && cb.TerminalSummary != nil {
				if reply := cleanAgentTitle(cb.TerminalSummary(a.MachineID, a.TerminalHandle)); reply != "" {
					summary = reply
				}
			}
			if summary != "" {
				if sub != "" {
					sub += " · "
				}
				sub += summary
			}
			description := urgencySectionTitle(a.RolledUrgency)
			if a.Status == "failed" || a.Status == "error" {
				description = "Failed"
			}
			if a.Status == "monitoring" && a.RolledUrgency == state.UrgencyWorking {
				// Orca's label for an agent kept open only by background tasks.
				description = "Monitoring background tasks"
			}
			if isUnread {
				description += " · Unread"
			} else if a.RolledUrgency == state.UrgencyDone {
				description += " · Read"
			}
			if active {
				description += " · Active"
			}
			if sub != "" {
				description += " · " + sub
			}
			rowHeight := float32(theme.ControlMD)
			if s.Detailed && sub != "" {
				rowHeight = 46
			}
			if row.depth > 0 && !s.Detailed {
				rowHeight = 26
			}
			ui.Row(c).FillWidth().PaddingLeft(indent).PaddingRight(5).PaddingY(1).Children(func() {
				btn := ui.ButtonBase(c).FillWidth().Height(rowHeight).PaddingX(7).Radius(theme.RadiusMD).
					Label(title).Description(description).Selected(active).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
				hovered := btn.Hovered() || btn.Focused()
				switch {
				case active:
					btn.Background(p.BgSidebarActive)
				case isUnread:
					if hovered {
						btn.Background(p.Warning.Alpha(0.20))
					} else {
						btn.Background(p.WarningSoft)
					}
				case hovered || s.filterFocused && len(s.activityTargets) > 0 && a == s.activityTargets[s.filterCursor]:
					btn.Background(p.BgHover)
				}

				btn.Children(func() {
					ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
						if row.hasKids {
							chev := icons.ChevronDown
							if !row.expanded {
								chev = icons.ChevronRight
							}
							if uikit.ActionIcon(c, chev, p, uikit.ActionIconProps{
								BoxSize:   18,
								GlyphSize: 11,
								Title:     "Toggle sub-agents",
							}).Clicked() {
								actionClicked = true
								s.CollapsedParents[key] = !s.CollapsedParents[key]
							}
						} else if row.depth > 0 {
							// Crisp Herdr tree connector elbow instead of raw Unicode box-drawing glyph
							ui.Box(c).Size(9, 12).Shrink(0).Margin(0, -2, 0, 2).
								Border(1.5, p.Border).Radius(3)
						}

						iconCol := p.TextSecondary
						if active || isUnread {
							iconCol = p.TextPrimary
						} else if a.RolledUrgency == state.UrgencyIdle {
							iconCol = p.TextMuted
						}
						iconSize := float32(15)
						if row.depth > 0 {
							iconSize = 14
						}
						icons.RenderAgent(c, a.Provider, iconSize, iconCol)

						layout := ui.Row
						if s.Detailed {
							layout = ui.Column
						}
						textBlock := layout(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip()
						if s.Detailed {
							textBlock.AlignItems(ui.Start)
						}
						textBlock.Children(func() {
							nameCol := p.TextPrimary
							if !active && !isUnread && (a.RolledUrgency == state.UrgencyIdle || a.RolledUrgency == state.UrgencyDone) {
								nameCol = p.TextSecondary
							}
							name := ui.Text(c, title).FontSize(theme.FontSM).TextColor(nameCol).
								MinWidth(0).SingleLine().Ellipsis("…")
							if active || isUnread {
								name.FontWeight(theme.WeightMedium)
							}
							if sub != "" {
								if !s.Detailed {
									name.MaxWidthPercent(72)
								} else {
									ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().FillWidth().Ellipsis("…")
									return
								}
								ui.Text(c, "· "+sub).FontSize(theme.FontXS).TextColor(p.TextMuted).
									Grow(1).Basis(0).MinWidth(0).SingleLine().Ellipsis("…")
							}
						})

						ui.Row(c).Size(24, 24).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							if pinAllowed && (pinned || hovered) {
								action := "Pin " + title
								if pinned {
									action = "Unpin " + title
								}
								if uikit.ActionIcon(c, icons.Pin, p, uikit.ActionIconProps{
									BoxSize: 24, GlyphSize: 12, Title: action, Active: pinned,
								}).Clicked() {
									actionClicked = true
									if pinned {
										delete(s.pinnedAgents, key)
									} else {
										if s.pinnedAgents == nil {
											s.pinnedAgents = make(map[string]bool)
										}
										s.pinnedAgents[key] = true
									}
								}
							} else {
								ts := a.StateSince
								if ts.IsZero() {
									ts = a.UpdatedAt
								}
								if age := formatElapsed(ts); age != "" {
									ui.Text(c, age).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
								}
							}
						})
						ui.Row(c).Size(18, 18).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							switch {
							case a.Status == "failed" || a.Status == "error":
								ui.Icon(c, icons.Close).Size(13, 13).TextColor(p.Danger).Tooltip("Failed")
							case isUnread:
								bellBtn := ui.ButtonBase(c).Size(18, 18).Radius(theme.RadiusXS).
									AlignItems(ui.Center).Justify(ui.Center).
									Label("Mark " + title + " as read").Tooltip("Mark as read").
									Cursor(ui.CursorPointer)
								if bellBtn.Hovered() || bellBtn.Focused() {
									bellBtn.Background(p.Warning.Alpha(0.22))
								}
								bellBtn.Children(func() {
									ui.Icon(c, icons.BellFilled).Size(12, 12).TextColor(p.Warning)
								})
								if bellBtn.Clicked() {
									actionClicked = true
									if cb.OnSetAgentUnread != nil {
										cb.OnSetAgentUnread(a, false)
									}
								}
							case a.RolledUrgency == state.UrgencyDone:
								if hovered && cb.OnSetAgentUnread != nil {
									bellBtn := ui.ButtonBase(c).Size(18, 18).Radius(theme.RadiusXS).
										AlignItems(ui.Center).Justify(ui.Center).
										Label("Mark " + title + " as unread").Tooltip("Mark as unread").
										Cursor(ui.CursorPointer)
									if bellBtn.Hovered() || bellBtn.Focused() {
										bellBtn.Background(p.BgHover)
									}
									bellBtn.Children(func() {
										ui.Icon(c, icons.Bell).Size(12, 12).TextColor(p.TextMuted)
									})
									if bellBtn.Clicked() {
										actionClicked = true
										cb.OnSetAgentUnread(a, true)
									}
								} else {
									ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.TextMuted)
								}
							default:
								uikit.AgentStatus(c, a.RolledUrgency, true, p)
							}
						})
						if closable && hovered && uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
							BoxSize: 20, GlyphSize: 11, Title: "Close " + title, Tooltip: "Close agent",
						}).Clicked() {
							actionClicked = true
							cb.OnCloseAgent(a)
						}
					})
				})

				if btn.Clicked() && !actionClicked && cb.OnJumpToAgent != nil {
					cb.OnJumpToAgent(a)
				}
			})
		}).FillWidth().Grow(1).MinHeight(0)
	})
}

func isAgentActive(a *state.AgentItem, activeMachineID string, cb Callbacks) bool {
	if a == nil || a.MachineID != activeMachineID {
		return false
	}
	if cb.ActiveTerminalHandle != "" && a.TerminalHandle == cb.ActiveTerminalHandle {
		return true
	}
	if cb.ActiveSessionID != "" && a.SessionID == cb.ActiveSessionID {
		return true
	}
	if cb.ActiveAgentID != "" && a.ID == cb.ActiveAgentID {
		return true
	}
	return false
}

// agentClosable reports whether a row's close button has a tab to close: the
// agent's terminal, or its chat in a known Space. Sub-agents run inside their
// parent's terminal, so closing one would close the parent.
func agentClosable(row flatAgentRow) bool {
	a := row.agent
	return row.depth == 0 && (a.TerminalHandle != "" || a.SessionID != "" && a.WorktreeID != "")
}

func cleanAgentTitle(s string) string {
	return orcarpc.NormalizeAgentTitle(s)
}

func formatElapsed(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		return ""
	}
	if d < time.Minute {
		return "<1m"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
