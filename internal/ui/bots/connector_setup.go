package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderConnectorSetup draws the service-specific setup controls inside a connector card.
func renderConnectorSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	switch e.Kind {
	case "telegram":
		renderTelegramSetup(c, s, b, e, p, cb)
	case "slack":
		renderSlackSetup(c, s, b, e, p, cb)
	case "discord":
		renderDiscordSetup(c, s, b, e, p, cb)
	case "linear":
		renderLinearSetup(c, s, b, e, p, cb)
	case "github":
		renderGitHubSetup(c, s, b, e, p, cb)
	case "google":
		renderGoogleSetup(c, s, b, e, p, cb)
	case "composio":
		renderComposioSetup(c, s, b, e, p, cb)
	case "webhooks":
		renderWebhooksSetup(c, s, b, e, p, cb)
	}
}

func callConnector(b Bot, cb Callbacks, method string, params map[string]any) {
	if cb.OnConnectorCall != nil {
		cb.OnConnectorCall(b, method, params)
	}
}

func connectorActionRow(c *ui.Context, p theme.Palette, children func()) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(children)
}

func connectorButton(c *ui.Context, key, label string, p theme.Palette, clicked bool, props uikit.ButtonProps) bool {
	if props.Size == 0 {
		props.Size = theme.SizeSM
	}
	return uikit.Button(c.Key(key), label, p, props).Clicked() && clicked
}
