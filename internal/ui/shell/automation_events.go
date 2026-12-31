package shell

import "github.com/dacsang97/gorca/internal/ui/automations"

func (a *App) loadAutomationEventHealth(machineID, botID string, done func(automations.EventHealth)) {
	epoch := a.autoProfileEpoch.Load()
	go func() {
		// Unlike a connector settings toggle, an omitted field from an older
		// host must not turn into a warning on every automation it owns.
		var status struct {
			Services []struct {
				Source          string
				SignedIn, Wakes *bool
			}
			Connectors []struct{ Kind, Instance, State string }
			Available  []struct{ Kind string }
		}
		var health automations.EventHealth
		if a.botsCallFor(machineID, botsCallTimeout, "bots.connectors", map[string]any{"botId": botID}, &status) == nil {
			for _, svc := range status.Services {
				switch svc.Source {
				case "github":
					// GitHub's wakes means an enabled rule already exists, not
					// whether a new rule can use this host's gh account.
					health.GitHubSignedIn = svc.SignedIn
				case "discord":
					health.DiscordSignedIn, health.DiscordWakes = svc.SignedIn, svc.Wakes
				}
			}
			if status.Available != nil {
				supported := false
				for _, option := range status.Available {
					if option.Kind == "webhooks" {
						supported = true
						break
					}
				}
				health.WebhooksSupported = &supported
			}
			if status.Connectors != nil {
				health.Webhooks = make(map[string]string)
			}
			for _, c := range status.Connectors {
				switch c.Kind {
				case "webhooks":
					health.Webhooks[c.Instance] = c.State
				case "discord":
					health.DiscordServers = append(health.DiscordServers, c.Instance)
				}
			}
		}
		a.postUI(func() {
			if machineID == "" && epoch != a.autoProfileEpoch.Load() || !a.automationHostKnown(machineID) || !a.botOn(machineID, botID) {
				health = automations.EventHealth{}
			}
			done(health)
		})
	}()
}
