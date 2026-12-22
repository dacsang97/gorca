package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// renderPanelConnectors is what the bot is connected to, from what orcad reports: Discord, GitHub
// and webhooks. Setting one up is the Connectors page of its Settings, one click away.
func renderPanelConnectors(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, d := cb.Palette, &s.Panel
	prefs := &d.prefs
	ensureConnectors(prefs, b, cb)
	page := prefs.connectors
	ui.Scroll(c.Key("panel-connectors")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 10, 14, 10).Gap(8).Children(func() {
			switch {
			case cb.LoadConnectors == nil:
				panelNote(c, "Connectors need the local daemon.", p)
				return
			case page == nil || page.loading:
				panelNote(c, "Checking connectors…", p)
				return
			case page.err != nil:
				panelNote(c, page.err.Error(), p)
				if action(c, "panel-connectors-retry", "Retry", p, false) {
					readConnectors(prefs, b, cb, true)
				}
				return
			}
			var discord, github struct {
				Source, Detail  string
				SignedIn, Wakes bool
			}
			for _, sv := range page.status.Services {
				switch sv.Source {
				case "discord":
					discord = sv
				case "github":
					github = sv
				}
			}
			var servers []connectorSummary
			hooks := 0
			for _, entry := range page.status.Connectors {
				switch entry.Kind {
				case "discord":
					servers = append(servers, entry)
				case "webhooks":
					hooks++
				}
			}
			manage := func() {
				d.tab = panelHome
				d.openPreferences(b, "Connectors")
			}
			if connectorState(c, p, icons.MessageSquare, "Discord", discordPanelState(discord.SignedIn, discord.Wakes, discord.Detail), discord.Wakes) {
				manage()
			}
			for _, srv := range servers {
				panelNote(c, fmt.Sprintf("%s · %s", firstNonEmptyString(srv.Place, srv.Instance), srv.State), p)
			}
			if connectorState(c, p, icons.GitHub, "GitHub", githubPanelState(github.SignedIn, github.Wakes, github.Detail), github.Wakes) {
				manage()
			}
			hookText := "None yet"
			switch {
			case hooks == 1:
				hookText = "1 webhook"
			case hooks > 1:
				hookText = fmt.Sprintf("%d webhooks", hooks)
			}
			if connectorState(c, p, icons.Webhook, "Webhooks", hookText, hooks > 0) {
				manage()
			}
			for _, entry := range page.status.Connectors {
				if entry.Kind == "webhooks" {
					panelNote(c, fmt.Sprintf("%s · %s", firstNonEmptyString(entry.Place, entry.Instance), entry.State), p)
				}
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if action(c, "panel-connectors-manage", "Manage connectors", p, false) {
					manage()
				}
				ui.Box(c).Grow(1)
				if panelIcon(c, "Refresh connectors", icons.Refresh, p) {
					readConnectors(prefs, b, cb, true)
				}
			})
		})
	})
}

func discordPanelState(signedIn, listening bool, detail string) string {
	switch {
	case !signedIn:
		return "Not connected"
	case listening:
		return "Listening"
	}
	if _, rest, ok := strings.Cut(detail, ";"); ok {
		return strings.TrimSpace(rest)
	}
	return "Connected"
}

func githubPanelState(signedIn, watching bool, detail string) string {
	switch {
	case !signedIn:
		return "Not signed in to GitHub CLI"
	case watching:
		who, _, _ := strings.Cut(detail, ";")
		return "Watching · " + who
	}
	who, _, _ := strings.Cut(detail, ";")
	return "Signed in " + who
}

// connectorState is one connector's line: its name, how it is, and a dot that is lit while it is
// listening for the bot. It reports a click, which opens the Connectors settings.
func connectorState(c *ui.Context, p theme.Palette, icon *ui.SVG, name, state string, live bool) bool {
	row := ui.ButtonBase(c.Key("panel-connector-"+name)).Row().Label(name).FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center).Radius(8).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Icon(c, icon).Size(15, 15).Shrink(0).TextColor(p.TextSecondary)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, state).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		})
		dot := p.TextMuted.Alpha(.4)
		if live {
			dot = p.Success
		}
		ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(dot)
	})
	return row.Clicked()
}
