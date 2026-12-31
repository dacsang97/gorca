package shell

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// Query only the bot whose event rules the user is inspecting.
func (a *App) checkAutomationEvents(row automations.HostAutomationRow, done func(string)) {
	go func() {
		var status bots.ConnectorStatus
		err := a.botsCallFor(row.MachineID, botsCallTimeout, "bots.connectors", map[string]any{"botId": row.Automation.Bot.BotID}, &status)
		var problems []string
		if err != nil {
			problems = append(problems, "Couldn’t check event sources on "+row.MachineName+".")
		} else {
			for _, rule := range row.Automation.On {
				var issue string
				switch rule.Source {
				case "github", "discord":
					issue = "This host did not report a " + rule.Source + " connection."
					for _, service := range status.Services {
						if service.Source != rule.Source {
							continue
						}
						issue = ""
						if !service.SignedIn {
							issue = "Connect Discord to receive messages."
							if rule.Source == "github" {
								issue = "Sign in to GitHub on the bot’s host."
							}
						} else if !service.Wakes && rule.Source == "discord" {
							issue = "Discord isn’t listening for messages."
						}
					}
				case "webhook":
					issue = "This webhook is missing from the bot’s connectors."
					for _, hook := range status.Connectors {
						if hook.Kind == "webhooks" && hook.Instance == strings.TrimPrefix(rule.ID, "wh-") {
							issue = ""
							if hook.State != "live" {
								issue = "Webhook: " + strings.ReplaceAll(hook.State, "_", " ") + "."
							}
							break
						}
					}
				}
				if issue != "" && !slices.Contains(problems, issue) {
					problems = append(problems, issue)
				}
			}
		}
		if len(problems) != 0 && err == nil && !automations.IsEventOnlyAutomation(row.Automation) {
			problems = append(problems, "Scheduled runs are unaffected.")
		}
		a.postUI(func() { done(strings.Join(problems, " ")) })
	}()
}
