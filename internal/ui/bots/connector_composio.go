package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderComposioSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	key := "composio-key-" + b.ID
	connectorActionRow(c, p, func() {
		ui.Box(c).Width(260).Children(func() {
			draftInput(c, s, key, "Composio API key", "Paste your key", p, uikit.InputProps{Size: theme.SizeSM})
		})
		if connectorButton(c, "composio-save-"+b.ID, "Save key", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			k := s.ConnectorDrafts[key]
			s.ConnectorDrafts[key] = ""
			callConnector(b, cb, "bots.composio.setKey", map[string]any{"key": k, "botId": b.ID})
		}
		if connectorButton(c, "composio-remove-"+b.ID, "Remove key", p, true, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.composio.removeKey", map[string]any{"alsoEvents": false})
		}
	})
}
