package sidebar

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type flatAgentRow struct {
	agent    *state.AgentItem
	depth    int
	hasKids  bool
	expanded bool
}

func flattenAgents(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string) []flatAgentRow {
	var out []flatAgentRow
	var walk func(items []*state.AgentItem, depth int)
	walk = func(items []*state.AgentItem, depth int) {
		for _, a := range items {
			if hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
				continue
			}
			hasKids := len(a.Children) > 0
			expanded := !collapsed[a.ID]
			out = append(out, flatAgentRow{
				agent:    a,
				depth:    depth,
				hasKids:  hasKids,
				expanded: expanded,
			})
			if hasKids && expanded {
				walk(a.Children, depth+1)
			}
		}
	}
	walk(roots, 0)
	return out
}

func renderAgentsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows := flattenAgents(snap.Agents, s.CollapsedParents, snap.HostFilter)

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		ui.Row(c).FillWidth().Height(32).PaddingX(10).Background(p.BgSidebar).Children(func() {
			ui.Text(c, fmt.Sprintf("AGENTS · %d", len(rows))).
				FontSize(11).FontWeight(700).TextColor(p.TextMuted).FillWidth()
		})
		theme.HDivider(c, p.BorderSubtle)

		if len(rows) == 0 {
			ui.Column(c).Fill().Padding(14).Gap(4).Children(func() {
				ui.Text(c, "No active agents").FontSize(12).FontWeight(500).TextColor(p.TextSecondary)
				ui.Text(c, "Claude, Codex, ACP chats, and orchestrator workers will appear here ordered by urgency.").
					FontSize(11).TextColor(p.TextMuted)
			})
			return
		}

		s.AgentsList.Key = func(i int) any { return rows[i].agent.ID }
		s.AgentsList.KeepOffset = true

		ui.List(c, &s.AgentsList, len(rows), func(i int) {
			row := rows[i]
			a := row.agent
			indent := float32(8 + row.depth*14)
			rowEl := ui.Row(c).FillWidth().PaddingLeft(indent).PaddingRight(8).PaddingY(2)
			rowEl.Children(func() {
				inner := ui.Row(c).FillWidth().PaddingX(8).PaddingY(6).Radius(6).Gap(7)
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
							ui.Text(c, glyph).FontSize(11).TextColor(p.TextMuted)
						})
						if tog.Clicked() {
							s.CollapsedParents[a.ID] = !s.CollapsedParents[a.ID]
						}
					}
					ui.Box(c).Width(7).Height(7).Radius(4).Background(p.UrgencyColor(a.RolledUrgency))
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						title := a.Name
						if title == "" {
							title = a.Provider
						}
						if title == "" {
							title = a.ID
						}
						ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.TextPrimary).SingleLine()
						sub := a.Summary
						if sub == "" {
							sub = strings.TrimSpace(a.WorktreeName + " · " + a.RolledUrgency.String())
						}
						ui.Text(c, sub).FontSize(10).TextColor(p.TextMuted).SingleLine()
					})
					badgeBg := p.BgBadge
					switch a.RolledUrgency {
					case state.UrgencyBlocked:
						badgeBg = p.DangerSoft
					case state.UrgencyDone:
						badgeBg = p.SuccessSoft
					case state.UrgencyWorking:
						badgeBg = p.WarningSoft
					}
					ui.Box(c).PaddingX(5).PaddingY(2).Radius(4).Background(badgeBg).Children(func() {
						ui.Text(c, strings.ToUpper(a.RolledUrgency.String())).
							FontSize(9).FontWeight(700).TextColor(p.UrgencyColor(a.RolledUrgency))
					})
				})
			})
			if rowEl.Clicked() && cb.OnJumpToAgent != nil {
				cb.OnJumpToAgent(a)
			}
		}).Fill()
	})
}
