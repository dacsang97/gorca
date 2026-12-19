package bots

import (
	"fmt"
	"net/url"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderConnectorSetup draws the service-specific setup controls inside a connector card.
func renderConnectorSetup(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	switch e.Kind {
	case "discord":
		renderDiscordSetup(c, s, b, e, p, cb)
	case "github":
		renderGitHubSetup(c, s, b, e, p, cb)
	case "webhooks":
		renderWebhooksSetup(c, s, b, e, p, cb)
	}
}

type connectorBotKey struct{ host, id string }

// ConnectorOpenKey scopes pending add forms to the bot and computer that opened them.
func ConnectorOpenKey(b Bot, kind string) string { return "open:" + b.HostID + ":" + b.ID + ":" + kind }

type connectorSetupProgress struct {
	busy bool
	err  string
}

// Setup callbacks always return on the UI thread. While a step is in flight its controls
// are disabled, so closing a flow cannot strand an unknown server-side ID.
func connectorStep[T any](b Bot, cb Callbacks, step *connectorSetupProgress, method string, params map[string]any, apply func(T)) {
	if step.busy || cb.OnConnectorStep == nil {
		return
	}
	var result T
	step.busy, step.err = true, ""
	cb.OnConnectorStep(b, method, params, &result, func(err error) {
		step.busy = false
		if err != nil {
			step.err = err.Error()
			return
		}
		apply(result)
	})
}

func connectorStepError(c *ui.Context, step connectorSetupProgress, p theme.Palette) {
	if step.err != "" {
		ui.Text(c, step.err).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
	}
}

func trustedSetupURL(raw, host, path string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == host && u.Path == path &&
		u.User == nil && u.Opaque == "" && u.Fragment == ""
}

func setupNote(c *ui.Context, text string, p theme.Palette) {
	ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
}

func setupProtocolError(service string) string {
	return fmt.Sprintf("%s returned an incomplete setup response. Try again.", service)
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
