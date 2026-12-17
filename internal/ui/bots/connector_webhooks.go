package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderWebhooksSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	connectorActionRow(c, p, func() {
		ui.Text(c, "Webhooks are managed on this bot's Approvals tab (URL, signing secret, call log).").FontSize(theme.FontXS).TextColor(p.TextMuted)
		if connectorButton(c, "webhooks-check-"+b.ID, "Check webhooks", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "webhooks.list", map[string]any{"botId": b.ID})
		}
	})
}
