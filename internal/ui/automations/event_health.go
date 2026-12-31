package automations

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// EventHealth is a snapshot from the owning host's bots.connectors. Nil
// fields mean the host didn't say, not that a connector is disconnected.
type EventHealth struct {
	GitHubSignedIn, DiscordSignedIn, DiscordWakes *bool
	DiscordServers                                []string
	WebhooksSupported                             *bool
	Webhooks                                      map[string]string
}

type eventNotice struct{ warning, unknown string }

func eventWarning(row HostAutomationRow, machines []MachineInfo) string {
	return rowEventNotice(row, machines).warning
}

func rowEventNotice(row HostAutomationRow, machines []MachineInfo) eventNotice {
	a := &row.Automation
	if a.Bot == nil || len(a.On) == 0 || !a.Enabled || row.WaitClaimed {
		return eventNotice{}
	}
	h := findEventHealth(machines, row.MachineID, a.Bot.BotID)
	if h == nil {
		return eventNotice{}
	}
	var issues eventIssues
	for i := range a.On {
		issues.add(h.problem(&a.On[i]))
	}
	return issues.notice(len(a.On), func() string {
		if isWait(*a) {
			var once struct{ By int64 }
			if json.Unmarshal(a.Once, &once) == nil && once.By > 0 {
				return deadlineFallback
			}
			return "The wait can still run at expiry."
		}
		if !IsEventOnlyAutomation(*a) {
			return scheduleFallback
		}
		return ""
	})
}

const (
	scheduleFallback = "Scheduled runs are unaffected."
	deadlineFallback = "It can still run at the deadline."
)

func findEventHealth(machines []MachineInfo, machineID, botID string) *EventHealth {
	m := findMachineInfo(machines, machineID)
	if m.Online {
		for _, b := range m.Bots {
			if b.ID == botID && !b.Paused {
				return b.Events
			}
		}
	}
	return nil
}

type eventIssues struct {
	blocked           int
	problems, unknown []string
}

func (e *eventIssues) add(problem, unknown string) {
	if unknown != "" && !slices.Contains(e.unknown, unknown) {
		e.unknown = append(e.unknown, unknown)
	}
	if problem != "" {
		e.blocked++
		if !slices.Contains(e.problems, problem) {
			e.problems = append(e.problems, problem)
		}
	}
}

func (e *eventIssues) notice(count int, fallback func() string) eventNotice {
	var n eventNotice
	if len(e.unknown) > 0 {
		n.unknown = "Couldn’t verify event sources: " + strings.Join(e.unknown, ", ") + "."
	}
	if e.blocked > 0 {
		prefix := "Some events won’t start this automation. "
		if e.blocked == count {
			prefix = "Events won’t start this automation. "
		}
		n.warning = prefix + strings.Join(e.problems, " ")
		if text := fallback(); text != "" {
			n.warning += " " + text
		}
	}
	return n
}

// A rule is unavailable only on direct evidence. An unknown rule, a failed
// read and an older host's omitted services do not create attention items.
func (h *EventHealth) problem(t *orcarpc.AutomationEventTriggerWire) (problem, unknown string) {
	switch t.Source {
	case "github":
		if h.GitHubSignedIn == nil {
			return "", "GitHub"
		}
		if !*h.GitHubSignedIn {
			return "Sign in to GitHub on the bot’s host.", ""
		}
	case "discord":
		switch {
		case h.DiscordSignedIn == nil:
			return "", "Discord"
		case !*h.DiscordSignedIn:
			return "Connect Discord to this bot.", ""
		case h.DiscordWakes == nil:
			return "", "Discord"
		case !*h.DiscordWakes:
			return "Discord isn’t listening for messages.", ""
		case t.Event == "mentioned" && len(t.In) > 0 && len(h.DiscordServers) > 0:
			for _, server := range t.In {
				if slices.Contains(h.DiscordServers, server) {
					return "", ""
				}
			}
			return "Connect the selected Discord servers to this bot.", ""
		}
	case "webhook":
		if h.WebhooksSupported != nil && !*h.WebhooksSupported {
			return "This host doesn’t support webhooks.", ""
		}
		if t.ID == "" { // A new hook gets its ID and listener only on save.
			return "", ""
		}
		state, found := h.Webhooks[strings.TrimPrefix(t.ID, "wh-")]
		switch {
		case !found && (h.Webhooks == nil || h.WebhooksSupported == nil && len(h.Webhooks) == 0):
			return "", "Webhook"
		case !found, state == "orphaned":
			return "This webhook is missing from the bot’s connectors.", ""
		case state == "pending":
			return "The webhook has no active URL.", ""
		case state == "paused":
			return "The webhook is paused.", ""
		case state != "live":
			return "", "Webhook"
		}
	}
	return "", ""
}
