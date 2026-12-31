package automations

import (
	"cmp"
	"slices"
)

type healthGroup uint8

const (
	needsAttention healthGroup = iota
	healthy
	paused
)

func (g healthGroup) title() string {
	switch g {
	case needsAttention:
		return "Needs attention"
	case paused:
		return "Paused"
	default:
		return "Active"
	}
}

// A failed trigger is not an execution block: manual runs and time-based
// triggers can still work while the bot is disconnected from an event source.
func executionBlock(row HostAutomationRow, machines []MachineInfo) string {
	if row.Selector.Kind == "orphan" {
		return "Target unavailable"
	}
	if row.WaitClaimed {
		return "Already triggered"
	}
	for _, m := range machines {
		if m.ID != row.MachineID {
			continue
		}
		if !m.Online {
			return "Host offline"
		}
		target := row.Automation.Bot
		if target == nil {
			return ""
		}
		for _, bot := range m.Bots {
			if bot.ID != target.BotID {
				continue
			}
			if bot.Paused {
				return "Bot paused"
			}
			if chat := target.Chat; chat != nil && !chat.HomeIfGone && bot.ChatsKnown {
				for _, ch := range bot.Chats {
					if ch.ID == chat.SessionID {
						return ""
					}
				}
				return "Chat unavailable"
			}
			return ""
		}
		break
	}
	return ""
}

func (v *view) automationBlocked(row HostAutomationRow) string {
	return executionBlock(row, v.machines.Get())
}

func (v *view) nextRunState(row HostAutomationRow) nextRunKind {
	if row.Automation.Enabled && v.automationBlocked(row) != "" {
		return nextRunBlocked
	}
	return nextRun(row)
}

func automationHealth(row HostAutomationRow, machines []MachineInfo) (healthGroup, string) {
	if !row.Automation.Enabled {
		return paused, ""
	}
	if row.WaitClaimed {
		return healthy, ""
	}
	if executionBlock(row, machines) != "" {
		return needsAttention, ""
	}
	if pendingSetupReview(row) {
		return needsAttention, "Review changed setup commands"
	}
	if reason := eventWarning(row, machines); reason != "" {
		return needsAttention, reason
	}
	if run := row.LatestRun; run != nil {
		switch {
		case run.Status == "skipped_needs_interactive_auth":
			return needsAttention, "Sign in to the agent on this host"
		case run.Status == "skipped_unavailable":
			return needsAttention, "Check the run target"
		case replyNeedsAttention(run):
			return needsAttention, "Check reply delivery"
		case matchesOutcomeFilter(run, "failed"):
			return needsAttention, ""
		}
	}
	return healthy, ""
}

// Keep the sorted snapshots intact. Only the small presentation records move
// when a group changes; keyboard traversal consumes this same order.
type catalogRow struct {
	row    *HostAutomationRow
	group  healthGroup
	count  int
	notice string
}

func catalogRows(rows []HostAutomationRow, machines []MachineInfo) []catalogRow {
	var counts [3]int
	out := make([]catalogRow, len(rows))
	for i := range rows {
		group, notice := automationHealth(rows[i], machines)
		counts[group]++
		out[i] = catalogRow{row: &rows[i], group: group, notice: notice}
	}
	slices.SortStableFunc(out, func(a, b catalogRow) int { return cmp.Compare(a.group, b.group) })
	start := 0
	for _, n := range counts {
		if n > 0 {
			out[start].count = n
			start += n
		}
	}
	return out
}
