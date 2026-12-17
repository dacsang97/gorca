package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderSlackSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	key := "slack-token-" + b.ID
	connectorActionRow(c, p, func() {
		ui.Box(c).Width(280).Children(func() {
			draftInput(c, s, key, "Slack App Configuration Token (xoxe-)", "xoxe-…", p, uikit.InputProps{Size: theme.SizeSM})
		})
		if connectorButton(c, "slack-grant-"+b.ID, "Save token", p, true, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}) {
			tok := s.ConnectorDrafts[key]
			s.ConnectorDrafts[key] = ""
			callConnector(b, cb, "bots.slack.saveGrant", map[string]any{"refreshToken": tok})
		}
		if connectorButton(c, "slack-setup-"+b.ID, "Set up app", p, true, uikit.ButtonProps{Size: theme.SizeSM}) {
			team := e.Instance
			if team == "" {
				team = "team"
			}
			callConnector(b, cb, "bots.slack.setUpApp", map[string]any{"botId": b.ID, "teamId": team})
		}
		if connectorButton(c, "slack-forget-"+b.ID, "Forget workspace token", p, true, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}) {
			callConnector(b, cb, "bots.slack.forgetGrant", map[string]any{"teamId": e.Instance})
		}
	})
}
