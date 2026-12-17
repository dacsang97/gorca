package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderLinearSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	key := "linear-key-" + b.ID
	connectorActionRow(c, p, func() {
		ui.Box(c).Width(260).Children(func() {
			draftInput(c, s, key, "Linear API key", "lin_api_…", p, uikit.InputProps{Size: theme.SizeSM})
		})
		if connectorButton(c, "linear-connect-"+b.ID, "Connect", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			apiKey := s.ConnectorDrafts[key]
			s.ConnectorDrafts[key] = ""
			callConnector(b, cb, "bots.linear.connect", map[string]any{"botId": b.ID, "apiKey": apiKey})
		}
		if e.Instance != "" && connectorButton(c, "linear-unlink-"+b.ID, "Unlink", p, true, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.linear.unlink", map[string]any{"botId": b.ID, "workspaceId": e.Instance})
		}
	})
}
