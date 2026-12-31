package shell

import (
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func (a *App) copyAutomationWebhookURL(row automations.HostAutomationRow, cloud bool) {
	id := row.WebhookID()
	if id == "" {
		return
	}
	if a.CopyText == nil {
		a.PostToast("Clipboard unavailable.")
		return
	}
	a.autoHookCopySeq++
	seq, epoch := a.autoHookCopySeq, a.autoProfileEpoch.Load()
	botID := row.Automation.Bot.BotID
	current := func() bool {
		if a.currentSection() != apprail.SectionAutomations || seq != a.autoHookCopySeq || epoch != a.autoProfileEpoch.Load() || !a.automationHostKnown(row.MachineID) {
			return false
		}
		fresh := a.Automations.FindRow(row.Key())
		return fresh != nil && fresh.WebhookID() == id && fresh.Automation.Bot.BotID == botID
	}
	if !current() {
		return
	}
	if cloud {
		if row.MachineID != "" || a.cloud == nil || a.cloudHookView(id).mode != "live" {
			a.PostToast("Cloud URL unavailable. Check the bot’s connectors.")
			return
		}
		if a.cloud.busy {
			a.PostToast("Wait for the current Cloud action.")
			return
		}
		a.sendCloudHookAction(a.cloud, id, "copy-url")
		a.touch()
		return
	}
	// Resolve the current address on demand. Never request the signing key.
	go func() {
		var out struct{ Hooks []bots.Hook }
		err := a.botsCallFor(row.MachineID, botsCallTimeout, "webhooks.list", map[string]any{"botId": botID}, &out)
		a.postUI(func() {
			if !current() {
				return
			}
			if err == nil {
				for _, h := range out.Hooks {
					if h.AutomationID == row.Automation.ID && h.HookID == id && h.URL != "" {
						a.CopyText(h.URL)
						a.PostToast("Copied host webhook URL")
						return
					}
				}
			}
			a.PostToast("Host URL unavailable. Check the bot’s webhook in Connectors.")
		})
	}()
}
