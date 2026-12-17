package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderTelegramSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	key := "tg-token-" + b.ID
	connectorActionRow(c, p, func() {
		ui.Box(c).Width(260).Children(func() {
			draftInput(c, s, key, "BotFather token", "<numbers>:<secret>", p, uikit.InputProps{Size: theme.SizeSM})
		})
		if connectorButton(c, "tg-connect-"+b.ID, "Connect", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			tok := s.ConnectorDrafts[key]
			s.ConnectorDrafts[key] = ""
			callConnector(b, cb, "bots.telegram.connectToken", map[string]any{"botId": b.ID, "token": tok})
		}
		if e.Instance != "" {
			if connectorButton(c, "tg-check-"+b.ID, "Check privacy", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
				callConnector(b, cb, "bots.telegram.checkPrivacy", map[string]any{"botId": b.ID, "telegramBotId": e.Instance})
			}
			if connectorButton(c, "tg-retry-"+b.ID, "Retry", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
				callConnector(b, cb, "bots.telegram.retry", map[string]any{"botId": b.ID, "telegramBotId": e.Instance})
			}
		}
		if connectorButton(c, "tg-pair-"+b.ID, "Connect with BotFather", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.telegram.startPairing", map[string]any{"botId": b.ID})
		}
	})
}
