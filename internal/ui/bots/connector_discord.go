package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderDiscordSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	key := "discord-token-" + b.ID
	connectorActionRow(c, p, func() {
		ui.Box(c).Width(280).Children(func() {
			draftInput(c, s, key, "Discord bot token", "Bot token from the Developer Portal", p, uikit.InputProps{Size: theme.SizeSM})
		})
		if connectorButton(c, "discord-connect-"+b.ID, "Connect", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			tok := s.ConnectorDrafts[key]
			s.ConnectorDrafts[key] = ""
			callConnector(b, cb, "bots.discord.connectToken", map[string]any{"botId": b.ID, "token": tok})
		}
		if connectorButton(c, "discord-install-"+b.ID, "Add to Discord", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.discord.install", map[string]any{"botId": b.ID})
		}
	})
}
