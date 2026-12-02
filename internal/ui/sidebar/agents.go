package sidebar

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type flatAgentRow struct {
	isHeader  bool
	header    string
	headerUrg state.Urgency
	colorIdx  int
	agent     *state.AgentItem
	depth     int
	hasKids   bool
	expanded  bool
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

func buildAgentRows(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string, showIdle bool, sortMode string) (rows []flatAgentRow, blockedCount, idleCount int) {
	var filtered []*state.AgentItem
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
		filtered = append(filtered, a)
	}

	var appendTree func(items []*state.AgentItem, depth int)
	appendTree = func(items []*state.AgentItem, depth int) {
		for _, a := range items {
			if depth > 0 && hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
				continue
			}
			hasKids := len(a.Children) > 0
			expanded := !collapsed[a.ID]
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

	if sortMode == "grouped" {
		type spaceGroup struct {
			key      string
			label    string
			maxUrg   state.Urgency
			latestAt time.Time
			items    []*state.AgentItem
		}
		bySpace := make(map[string]*spaceGroup)
		var order []*spaceGroup
		for _, a := range filtered {
			k := a.WorktreeID
			if k == "" {
				k = a.WorktreeName
			}
			if k == "" {
				k = "_other"
			}
			g, ok := bySpace[k]
			if !ok {
				lbl := a.WorktreeName
				if lbl == "" {
					lbl = "Other"
				}
				g = &spaceGroup{key: k, label: lbl, maxUrg: a.RolledUrgency, latestAt: a.UpdatedAt}
				bySpace[k] = g
				order = append(order, g)
			}
			if a.RolledUrgency > g.maxUrg {
				g.maxUrg = a.RolledUrgency
			}
			if a.UpdatedAt.After(g.latestAt) {
				g.latestAt = a.UpdatedAt
			}
			g.items = append(g.items, a)
		}
		sort.SliceStable(order, func(i, j int) bool {
			if order[i].maxUrg != order[j].maxUrg {
				return order[i].maxUrg > order[j].maxUrg
			}
			if !order[i].latestAt.Equal(order[j].latestAt) {
				return order[i].latestAt.After(order[j].latestAt)
			}
			return strings.ToLower(order[i].label) < strings.ToLower(order[j].label)
		})
		for idx, g := range order {
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    fmt.Sprintf("%s · %d", g.label, len(g.items)),
				headerUrg: g.maxUrg,
				colorIdx:  idx,
			})
			appendTree(g.items, 0)
		}
		return rows, blockedCount, idleCount
	}

	// Priority mode: group into urgency sections (Needs you > Done > Working > Idle)
	var lastUrg state.Urgency = -1
	for _, a := range filtered {
		if a.RolledUrgency != lastUrg {
			lastUrg = a.RolledUrgency
			rows = append(rows, flatAgentRow{
				isHeader:  true,
				header:    urgencySectionTitle(a.RolledUrgency),
				headerUrg: a.RolledUrgency,
			})
		}
		appendTree([]*state.AgentItem{a}, 0)
	}
	return rows, blockedCount, idleCount
}

// flattenAgents is kept for backwards compatibility with unit tests.
func flattenAgents(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string, showIdle bool) (rows []flatAgentRow, blockedCount, idleCount int) {
	all, blocked, idle := buildAgentRows(roots, collapsed, hostFilter, showIdle, "priority")
	for _, r := range all {
		if !r.isHeader {
			rows = append(rows, r)
		}
	}
	return rows, blocked, idle
}

func renderAgentsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows, blockedCount, idleCount := buildAgentRows(snap.Agents, s.CollapsedParents, snap.HostFilter, s.ShowIdleAgents, s.AgentSortMode)
	totalAgents := 0
	for _, r := range rows {
		if !r.isHeader {
			totalAgents++
		}
	}

	ui.Column(c).Fill().MinHeight(0).Background(p.BgSidebar).Children(func() {
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Height(30).PaddingLeft(12).PaddingRight(8).Gap(5).Background(p.BgSidebar).Children(func() {
			title := "Agents"
			if totalAgents > 0 {
				title = fmt.Sprintf("Agents · %d", totalAgents)
			}
			ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(p.TextMuted).FillWidth()

			sortLabel := "Priority"
			if s.AgentSortMode == "grouped" {
				sortLabel = "By space"
			}
			sortBtn := ui.ButtonBase(c).PaddingX(5).PaddingY(2).Radius(4)
			if sortBtn.Hovered() {
				sortBtn.Background(p.BgHover)
			}
			sortBtn.Children(func() {
				ui.Text(c, sortLabel).FontSize(10).TextColor(p.TextSecondary)
			})
			if sortBtn.Clicked() {
				if s.AgentSortMode == "grouped" {
					s.AgentSortMode = "priority"
				} else {
					s.AgentSortMode = "grouped"
				}
			}

			if blockedCount > 0 {
				ui.Box(c).PaddingX(6).PaddingY(2).Radius(4).Background(p.DangerSoft).Children(func() {
					ui.Text(c, fmt.Sprintf("%d waiting", blockedCount)).
						FontSize(10).FontWeight(600).TextColor(p.UrgencyBlocked)
				})
			} else if idleCount > 0 {
				tog := ui.ButtonBase(c).PaddingX(5).PaddingY(2).Radius(4)
				if tog.Hovered() {
					tog.Background(p.BgHover)
				}
				lbl := fmt.Sprintf("Idle %d ▾", idleCount)
				if !s.ShowIdleAgents {
					lbl = fmt.Sprintf("Idle %d ▸", idleCount)
				}
				tog.Children(func() {
					ui.Text(c, lbl).FontSize(10).TextColor(p.TextMuted)
				})
				if tog.Clicked() {
					s.ShowIdleAgents = !s.ShowIdleAgents
				}
			}
		})

		if totalAgents == 0 {
			ui.Column(c).Fill().PaddingX(12).PaddingY(8).Gap(3).Children(func() {
				ui.Text(c, "No active agents").FontSize(12).TextColor(p.TextMuted)
				ui.Text(c, "Claude, Codex & ACP sessions appear here by urgency.").FontSize(11).TextColor(p.TextMuted)
			})
			return
		}

		s.AgentsList.Key = func(i int) any {
			if rows[i].isHeader {
				return "hdr:" + rows[i].header
			}
			return rows[i].agent.ID
		}
		s.AgentsList.KeepOffset = true

		ui.List(c, &s.AgentsList, len(rows), func(i int) {
			row := rows[i]
			if row.isHeader {
				ui.Row(c).FillWidth().PaddingLeft(12).PaddingRight(8).PaddingTop(6).PaddingBottom(2).Gap(6).Children(func() {
					if s.AgentSortMode == "grouped" {
						ui.Box(c).Width(7).Height(7).Radius(2).Background(theme.SpaceColor(row.colorIdx))
					} else {
						ui.Box(c).Width(6).Height(6).Radius(3).Background(p.UrgencyColor(row.headerUrg))
					}
					ui.Text(c, row.header).FontSize(10.5).FontWeight(600).TextColor(p.TextMuted).SingleLine()
				})
				return
			}
			a := row.agent
			indent := float32(8 + row.depth*14)
			rowEl := ui.Row(c).FillWidth().PaddingLeft(indent).PaddingRight(8).PaddingY(1)
			rowEl.Children(func() {
				inner := ui.Row(c).FillWidth().PaddingX(8).PaddingY(5).Radius(7).Gap(7)
				if inner.Hovered() {
					inner.Background(p.BgHover)
				}
				inner.Children(func() {
					if row.hasKids {
						glyph := "▾"
						if !row.expanded {
							glyph = "▸"
						}
						tog := ui.ButtonBase(c).PaddingX(2)
						tog.Children(func() {
							ui.Text(c, glyph).FontSize(10).TextColor(p.TextMuted)
						})
						if tog.Clicked() {
							s.CollapsedParents[a.ID] = !s.CollapsedParents[a.ID]
						}
					} else if row.depth > 0 {
						ui.Text(c, "└").FontSize(10).TextColor(p.TextMuted)
					}

					// Crisp brand vector logo (Claude, Codex, Gemini, Antigravity, OMP, OpenCode…)
					ui.Icon(c, icons.AgentSVG(a.Provider)).
						Size(13, 13).
						TextColor(icons.AgentBrandColor(a.Provider, p)).
						Shrink(0)

					ui.Column(c).FillWidth().Gap(1).Children(func() {
						title := cleanAgentTitle(a.Name)
						if title == "" {
							title = cleanAgentTitle(a.Provider)
						}
						if title == "" {
							title = a.ID
						}
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
						sub := a.WorktreeName
						if cleanedSummary := cleanAgentTitle(a.Summary); cleanedSummary != "" {
							if sub != "" {
								sub += " · " + cleanedSummary
							} else {
								sub = cleanedSummary
							}
						}
						if sub != "" {
							ui.Text(c, sub).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
						}
					})

					// Elapsed time + crisp status vector glyph matching Orca
					if age := formatElapsed(a.UpdatedAt); age != "" {
						ui.Text(c, age).FontSize(10).TextColor(p.TextMuted)
					}
					switch a.RolledUrgency {
					case state.UrgencyBlocked:
						ui.Row(c).PaddingX(5).PaddingY(2).Radius(4).Gap(3).Background(p.DangerSoft).Children(func() {
							ui.Icon(c, icons.StatusWaiting).Size(10, 10).TextColor(p.UrgencyBlocked).Shrink(0)
							ui.Text(c, "Waiting").FontSize(9.5).FontWeight(600).TextColor(p.UrgencyBlocked)
						})
					case state.UrgencyWorking:
						ui.Icon(c, icons.StatusWorking).Size(12, 12).TextColor(p.UrgencyWorking).Shrink(0)
					case state.UrgencyDone:
						ui.Icon(c, icons.StatusDone).Size(12, 12).TextColor(p.Success).Shrink(0)
					default:
						ui.Box(c).Width(7).Height(7).Radius(4).Border(1.5, p.UrgencyIdle)
					}
				})
			})
			if rowEl.Clicked() && cb.OnJumpToAgent != nil {
				cb.OnJumpToAgent(a)
			}
		}).FillWidth().Grow(1).MinHeight(0)
	})
}

func agentShortTag(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude", "claude-code":
		return "cc"
	case "codex":
		return "cx"
	case "antigravity", "agy":
		return "agy"
	case "omp", "oh-my-pi":
		return "omp"
	case "gemini":
		return "gm"
	case "cursor":
		return "cu"
	case "opencode":
		return "oc"
	case "pi":
		return "pi"
	case "":
		return "ag"
	default:
		if len(provider) >= 3 {
			return strings.ToLower(provider[:3])
		}
		return strings.ToLower(provider)
	}
}

// cleanAgentTitle removes non-printable, Nerd Font PUA, variation-selector, and emoji glyphs.
func cleanAgentTitle(s string) string {
	return theme.CleanDisplayText(s)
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
