package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// panelConnectors is what the bot is connected to, from what orcad reports: Discord, GitHub and
// webhooks. Setting one up is the Connectors page of its Settings, one click away.
func (v *view) panelConnectors() {
	prefs := v.prefs()
	v.ensureConnectors()
	ui.ScrollView().Key("panel-connectors").Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(10, 10, 14, 10), style.Gap(8)).Children(func() {
			v.remade(func() string {
				if d := prefs.connectors; d != nil {
					return fmt.Sprint(d.loading, d.err, d.status)
				}
				return ""
			}, func() { v.connectorStates(prefs.connectors) })
		})
	})
}

func (v *view) connectorStates(page *connectorPage) {
	d := &v.s.Panel
	switch {
	case v.cb.LoadConnectors == nil:
		v.panelNote("Connectors need the local daemon.")
		return
	case page == nil || page.loading:
		v.panelNote("Checking connectors…")
		return
	case page.err != nil:
		v.panelNote(page.err.Error())
		v.action("panel-connectors-retry", "Retry", nil, func() { v.loadConnectors(page, true) })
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
		d.openPreferences(ui.Untrack(v.bot), "Connectors")
	}
	v.connectorState(icons.MessageSquare, "Discord", discordPanelState(discord.SignedIn, discord.Wakes, discord.Detail), discord.Wakes, manage)
	for _, srv := range servers {
		v.panelNote(fmt.Sprintf("%s · %s", firstNonEmptyString(srv.Place, srv.Instance), srv.State))
	}
	v.connectorState(icons.GitHub, "GitHub", githubPanelState(github.SignedIn, github.Wakes, github.Detail), github.Wakes, manage)
	hookText := "None yet"
	switch {
	case hooks == 1:
		hookText = "1 webhook"
	case hooks > 1:
		hookText = fmt.Sprintf("%d webhooks", hooks)
	}
	v.connectorState(icons.Webhook, "Webhooks", hookText, hooks > 0, manage)
	for _, entry := range page.status.Connectors {
		if entry.Kind == "webhooks" {
			v.panelNote(fmt.Sprintf("%s · %s", firstNonEmptyString(entry.Place, entry.Instance), entry.State))
		}
	}
	ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
		v.action("panel-connectors-manage", "Manage connectors", nil, manage)
		ui.Box().Style(style.Grow(1))
		v.panelIcon("Refresh connectors", icons.Refresh, func() { v.loadConnectors(page, true) })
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
// listening for the bot. A click opens the Connectors settings.
func (v *view) connectorState(icon *ui.SVG, name, state string, live bool, open func()) {
	p := v.p
	ui.ButtonBase().Key("panel-connector-"+name).Label(name).
		Style(fill, style.Direction(style.Horizontal), style.Padding(6, 8), style.Gap(8), style.Align(style.Center), style.Radius(8), style.Cursor(style.CursorPointer), v.hoverFill()).
		OnClick(func() { v.change(open) }).
		Children(func() {
			ui.Icon(icon).Style(square(15), style.TextColor(p.TextSecondary))
			ui.Column().Style(grow, style.Gap(2)).Children(func() {
				ui.Text(name).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
				ui.Text(state).Style(v.small(p.TextMuted))
			})
			dot := p.TextMuted.Alpha(.4)
			if live {
				dot = p.Success
			}
			ui.Box().Style(square(7), style.Radius(4), style.Background(dot))
		})
}
