package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderGoogleSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	connectorActionRow(c, p, func() {
		if connectorButton(c, "google-setup-"+b.ID, "Start Google setup", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.googleSetup.start", map[string]any{"botId": b.ID, "from": "add-connector"})
		}
		if e.On {
			if connectorButton(c, "google-off-"+b.ID, "Turn off for this bot", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
				callConnector(b, cb, "google.bot.set", map[string]any{"botId": b.ID, "on": false})
			}
		} else if connectorButton(c, "google-on-"+b.ID, "Turn on for this bot", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "google.bot.set", map[string]any{"botId": b.ID, "on": true})
		}
		if connectorButton(c, "google-status-"+b.ID, "Check sign-in", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "google.status", map[string]any{})
		}
	})
}
