package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderGitHubSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	connectorActionRow(c, p, func() {
		if connectorButton(c, "github-link-"+b.ID, "Link GitHub (gh)", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.connect.redeem", map[string]any{"botId": b.ID, "source": "github", "result": "gh"})
		}
		if connectorButton(c, "github-state-"+b.ID, "Check GitHub", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.github.state", map[string]any{"botId": b.ID})
		}
		if e.State != "not_connected" && connectorButton(c, "github-unlink-"+b.ID, "Unlink", p, true, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.github.unlink", map[string]any{"botId": b.ID})
		}
	})
}
