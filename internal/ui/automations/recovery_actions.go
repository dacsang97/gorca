package automations

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (row HostAutomationRow) WebhookID() string {
	if row.Automation.Bot != nil {
		for _, trigger := range row.Automation.On {
			if trigger.Source == "webhook" {
				return strings.TrimPrefix(trigger.ID, "wh-")
			}
		}
	}
	return ""
}

func (v *view) hasCloudHook(row HostAutomationRow) bool {
	return row.MachineID == "" && v.cb.CloudWebhookAvailable != nil && v.cb.CloudWebhookAvailable(row.WebhookID())
}

func (v *view) webhookMenu(m *ui.Menu, row HostAutomationRow) {
	if v.cb.OnCopyWebhookURL == nil || row.WebhookID() == "" {
		return
	}
	m.Item("Copy host URL").OnClick(func() { v.cb.OnCopyWebhookURL(row, false) })
	if v.hasCloudHook(row) {
		m.Item("Copy cloud URL").OnClick(func() { v.cb.OnCopyWebhookURL(row, true) })
	}
}

func (v *view) unavailableRunNotice(row func() HostAutomationRow) {
	latest := latestRun(row)
	ui.DynamicOn(func() string { return latest().Status }, func(status string) {
		var title, detail string
		switch status {
		case "skipped_needs_interactive_auth":
			title, detail = "Sign-in required", "Sign in to the agent on the automation’s host, then run it again."
		case "skipped_unavailable":
			title, detail = "Last run couldn’t start", "Check the destination and agent on this host before trying again."
		default:
			return
		}
		uikit.Alert(title, v.p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: func() string {
			if err := latest().Error; err != nil && strings.TrimSpace(*err) != "" {
				return strings.TrimSpace(*err)
			}
			return detail
		}, Actions: func() {
			ui.Show(func() bool { return latest().ID != "" }, func() {
				uikit.Button("Inspect run", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() { v.openRun(latest().ID) })
			})
		}})
	})
}
