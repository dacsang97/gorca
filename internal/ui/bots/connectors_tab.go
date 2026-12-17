package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// connectorCatalog lists every connector the Add dialog offers, in display order.
var connectorCatalog = []struct {
	Kind, Title, Detail string
}{
	{"telegram", "Telegram", "DM or mention the bot in a group or forum topic"},
	{"slack", "Slack", "Mention the bot in a channel or send it a DM (Socket Mode)"},
	{"discord", "Discord", "Mention the bot in a channel or send it a DM (gateway)"},
	{"github", "GitHub", "Mention the bot on an issue or pull request through gh"},
	{"linear", "Linear", "Mention the bot or add its label on an issue (API key)"},
	{"google", "Google", "Gmail, Calendar, Drive, Docs and Sheets as you (own Cloud app)"},
	{"webhooks", "Webhooks", "A URL that starts an automation when called"},
	{"composio", "Composio", "Other apps through your own Composio key"},
}

func connectorTitle(kind string) string {
	for _, c := range connectorCatalog {
		if c.Kind == kind {
			return c.Title
		}
	}
	return strings.Title(kind)
}

func connectorHowToAsk(b Bot, kind, place string) string {
	handle := strings.ToLower(strings.Fields(b.Name + " bot")[0])
	switch kind {
	case "telegram":
		if strings.HasPrefix(place, "@") {
			return "Send @" + strings.TrimPrefix(place, "@") + " a direct message, or add it to a group and mention it"
		}
		return "Send the bot a direct message, or add it to a group and mention it"
	case "slack":
		return "Mention @" + strings.ReplaceAll(strings.ToLower(b.Name), " ", "-") + " in a channel, or send it a direct message"
	case "discord":
		return "Mention @" + b.Name + " in a channel, or send it a direct message"
	case "github":
		return "Mention @orca-bots " + handle + " on an issue or pull request"
	case "linear":
		return "Mention @Orca " + handle + " on an issue, or add the label bot:" + handle
	case "google":
		return "Not a place to ask; it can start automations on new mail and upcoming events"
	case "webhooks":
		return "Call the bot's webhook URL to start an automation"
	case "composio":
		return "Ask the bot in chat to use one of your connected apps"
	}
	return "Ask the bot in chat"
}

// ParseConnectorEntries reads one bot's connector list from a bots.connectors answer.
func ParseConnectorEntries(v map[string]any, b Bot) []ConnectorEntry {
	raw, _ := v["connectors"].([]any)
	out := make([]ConnectorEntry, 0, len(raw))
	for _, r := range raw {
		m, _ := r.(map[string]any)
		if m == nil {
			continue
		}
		e := ConnectorEntry{}
		e.Kind, _ = m["kind"].(string)
		e.Title, _ = m["title"].(string)
		e.Instance, _ = m["instance"].(string)
		e.Place, _ = m["place"].(string)
		e.State, _ = m["state"].(string)
		e.Detail, _ = m["detail"].(string)
		e.LastError, _ = m["lastError"].(string)
		e.HowToAsk, _ = m["howToAsk"].(string)
		if on, ok := m["on"].(bool); ok {
			e.On = on
		} else {
			e.On = e.State != "off"
		}
		if e.Title == "" {
			e.Title = connectorTitle(e.Kind)
		}
		if e.HowToAsk == "" {
			e.HowToAsk = connectorHowToAsk(b, e.Kind, e.Place)
		}
		out = append(out, e)
	}
	return out
}

func renderConnectorsTab(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	if !d.TabLoaded(TabConnectors) && len(d.Connectors) == 0 && cb.OnRefresh != nil && !s.Loading {
		// The shell loads lazily; nothing is written on render.
	}
	addKey := "add-connector-" + b.ID
	page(c, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Connectors").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
			ui.Box(c).Grow(1)
			if uikit.Button(c.Key(addKey), "Add connector", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() && cb.OnConnectorAddOpen != nil {
				cb.OnConnectorAddOpen(b, true)
			}
		})
		if len(d.Connectors) == 0 {
			uikit.EmptyState(c, icons.Sparkles, "No connectors yet", "Add Telegram, Slack, Discord, GitHub, Linear, Google, webhooks or Composio so people can reach "+b.Name+" or events can start it.", "Add connector", p, func() {
				if cb.OnConnectorAddOpen != nil {
					cb.OnConnectorAddOpen(b, true)
				}
			})
		}
		for _, e := range d.Connectors {
			e := e
			renderConnectorCard(c, s, b, e, p, cb)
		}
		// A setup form opened from Add for a service with no card yet.
		for _, svc := range connectorCatalog {
			if s.ConnectorDrafts["open:"+svc.Kind] == "" {
				continue
			}
			found := false
			for _, e := range d.Connectors {
				if e.Kind == svc.Kind {
					found = true
				}
			}
			if !found {
				renderConnectorCard(c, s, b, ConnectorEntry{Kind: svc.Kind, Title: svc.Title, HowToAsk: connectorHowToAsk(b, svc.Kind, ""), On: false, State: "not_connected"}, p, cb)
			}
		}
		if s.AddConnectorOpen {
			open := true
			uikit.Modal(c, &open, p, uikit.ModalProps{Title: "Add a connector", Subtitle: "Pick a service to connect " + b.Name + ".", NoFooter: true, Width: 480}, func() {
				for _, svc := range connectorCatalog {
					svc := svc
					uikit.SettingRow(c, svc.Title, svc.Detail, nil, p, func() {
						if uikit.Button(c.Key("pick-connector-"+svc.Kind), "Add", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnConnectorCall != nil {
							if cb.OnConnectorAddOpen != nil {
								cb.OnConnectorAddOpen(b, false)
							}
							cb.OnConnectorCall(b, "connectors.setup", map[string]any{"kind": svc.Kind})
						}
					})
				}
			})
			if !open && cb.OnConnectorAddOpen != nil {
				cb.OnConnectorAddOpen(b, false)
			}
		}
	})
}
