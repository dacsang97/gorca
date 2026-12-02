package sidebar

import (
	"fmt"
	"strings"
	"time"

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

func flattenAgents(roots []*state.AgentItem, collapsed map[string]bool, hostFilter string, showIdle bool) (rows []flatAgentRow, blockedCount, idleCount int) {
	var walk func(items []*state.AgentItem, depth int)
	walk = func(items []*state.AgentItem, depth int) {
		for _, a := range items {
			if hostFilter != "" && a.HostKind != "" && a.HostKind != hostFilter {
				continue
			}
			if a.RolledUrgency == state.UrgencyBlocked {
				blockedCount++
			}
			if depth == 0 && a.RolledUrgency == state.UrgencyIdle {
				idleCount++
				if !showIdle {
					continue
				}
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
				walk(a.Children, depth+1)
			}
		}
	}
	walk(roots, 0)
	return rows, blockedCount, idleCount
}

func renderAgentsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	rows, blockedCount, idleCount := flattenAgents(snap.Agents, s.CollapsedParents, snap.HostFilter, s.ShowIdleAgents)
	totalVisible := len(rows)

	ui.Column(c).Fill().Background(p.BgSidebar).Children(func() {
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Height(30).PaddingLeft(12).PaddingRight(8).Gap(6).Background(p.BgSidebar).Children(func() {
			title := "Agents"
			if totalVisible > 0 {
				title = fmt.Sprintf("Agents · %d", totalVisible)
			}
			ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(p.TextMuted).FillWidth()

			if blockedCount > 0 {
				ui.Box(c).PaddingX(6).PaddingY(2).Radius(4).Background(p.DangerSoft).Children(func() {
					ui.Text(c, fmt.Sprintf("%d needs you", blockedCount)).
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

		if len(rows) == 0 {
			ui.Column(c).Fill().PaddingX(12).PaddingY(8).Gap(3).Children(func() {
				ui.Text(c, "No active agents").FontSize(12).TextColor(p.TextMuted)
				ui.Text(c, "Claude, Codex & ACP sessions appear here by urgency.").FontSize(11).TextColor(p.TextMuted)
			})
			return
		}

		s.AgentsList.Key = func(i int) any { return rows[i].agent.ID }
		s.AgentsList.KeepOffset = true

		ui.List(c, &s.AgentsList, len(rows), func(i int) {
			row := rows[i]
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

					// Compact agent badge (cc, cx, acp...)
					ui.Text(c, agentShortTag(a.Provider)).FontSize(10).FontWeight(700).TextColor(p.TextMuted)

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

					// Elapsed time + Herdr status mark
					if age := formatElapsed(a.UpdatedAt); age != "" {
						ui.Text(c, age).FontSize(10).TextColor(p.TextMuted)
					}
					switch a.RolledUrgency {
					case state.UrgencyBlocked:
						ui.Box(c).PaddingX(5).PaddingY(2).Radius(4).Background(p.DangerSoft).Children(func() {
							ui.Text(c, "Needs you").FontSize(9.5).FontWeight(600).TextColor(p.UrgencyBlocked)
						})
					case state.UrgencyWorking:
						ui.Box(c).Width(7).Height(7).Radius(4).Background(p.UrgencyWorking)
					case state.UrgencyDone:
						ui.Box(c).Width(7).Height(7).Radius(4).Background(p.UrgencyDone)
					default:
						ui.Box(c).Width(7).Height(7).Radius(4).Border(1.5, p.UrgencyIdle)
					}
				})
			})
			if rowEl.Clicked() && cb.OnJumpToAgent != nil {
				cb.OnJumpToAgent(a)
			}
		}).Fill()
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

// cleanAgentTitle removes non-printable / variation-selector / emoji glyphs that render as missing tofu boxes.
func cleanAgentTitle(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		// Strip pictographs / dingbats / variation selectors / braille spinners
		if (r >= 0x2600 && r <= 0x28FF) || (r >= 0xFE00 && r <= 0xFE0F) || r >= 0x1F000 {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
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
