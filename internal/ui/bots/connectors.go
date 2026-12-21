package bots

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type ConnectorStatus struct {
	Services []struct {
		Source, Detail  string
		SignedIn, Wakes bool
	}
	Connectors []connectorSummary
}

type connectorSummary struct{ Kind, Instance, Place, State string }

type connectorPage struct {
	listener, github, webhooks bool
	discord                    discordPage
	expanded                   map[string]bool
	status                     ConnectorStatus
	loading                    bool
	err                        error
	kind, name, prompt, repo   string
}

var connectorRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func (d *connectorPage) trigger() string {
	switch d.kind {
	case "GitHub":
		if repo := strings.TrimSpace(d.repo); connectorRepo.MatchString(repo) {
			return "github.pr_opened in=" + repo
		}
	case "Webhooks":
		return "webhook.call"
	}
	return ""
}

// ensureConnectors reads the bot's connectors the first time they are wanted.
func ensureConnectors(prefs *botPreferences, b Bot, cb Callbacks) {
	if prefs.connectors == nil {
		readConnectors(prefs, b, cb, false)
	}
}

// readConnectors reads them again; refresh also re-checks the GitHub login.
func readConnectors(prefs *botPreferences, b Bot, cb Callbacks, refresh bool) {
	if cb.LoadConnectors == nil {
		return
	}
	d := prefs.connectors
	if d == nil {
		d = &connectorPage{webhooks: true}
		prefs.connectors = d
	}
	d.loading = true
	cb.LoadConnectors(b, refresh, func(status ConnectorStatus, err error) { d.status, d.err, d.loading = status, err, false })
}

// connectorsCountLabel counts the bot's connectors; blank until the read lands, so a slow or
// failed one never claims there are none.
func connectorsCountLabel(d *connectorPage) string {
	if d == nil || d.loading || d.err != nil {
		return ""
	}
	return countLabel(len(d.status.Connectors), "None")
}

func renderConnectors(c *ui.Context, s *State, b Bot, cb Callbacks, note func(string)) {
	p := cb.Palette
	if cb.OnCloudSettings != nil {
		account := cb.CloudEmail
		if account == "" {
			account = "Sign in"
		}
		inset(c, p, "", func() {
			if connectorRow(c, p, icons.Cloud, "Orca Cloud", account, cb.CloudEmail != "", nil) {
				cb.OnCloudSettings()
			}
		})
	}
	if cb.LoadConnectors == nil {
		note("Connectors require a local daemon.")
		return
	}
	prefs := &s.Panel.prefs
	ensureConnectors(prefs, b, cb)
	d := prefs.connectors
	load := func(refresh bool) { readConnectors(prefs, b, cb, refresh) }
	if d.loading {
		note("Checking connectors…")
		return
	}
	busy := s.Busy["connector-"+b.ID]
	if d.err != nil {
		note(d.err.Error())
		if action(c, "retry-connectors", "Retry", p, false) {
			load(true)
		}
		return
	}
	add := func(kind, label string) {
		if d.kind == kind {
			d.form(c, b, cb, busy, func() { load(false) }, note)
		} else if cb.OnAddConnector != nil {
			ui.Row(c).FillWidth().Children(func() {
				if uikit.Button(c.Key("add-"+kind), label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.Plus, Size: theme.SizeSM, Disabled: busy || d.kind != ""}).Clicked() && !busy && d.kind == "" {
					d.kind = kind
				}
			})
		}
	}
	count := 0
	for _, hook := range d.status.Connectors {
		if hook.Kind == "webhooks" {
			count++
		}
	}
	caption := "Receive requests from other apps"
	if count == 1 {
		caption = "1 hook configured"
	} else if count > 1 {
		caption = fmt.Sprintf("%d hooks configured", count)
	}
	inset(c, p, "", func() {
		d.renderDiscord(c, s, b, cb, note, load)
		for _, gh := range d.status.Services {
			if gh.Source != "github" {
				continue
			}
			detail := "Sign in with GitHub CLI"
			if gh.SignedIn {
				who, _, _ := strings.Cut(gh.Detail, ";")
				detail = "Signed in " + who + "."
			} else if d.kind == "GitHub" {
				d.resetForm()
			}
			connectorRow(c, p, icons.GitHub, "GitHub", detail, gh.SignedIn, &d.github)
			if d.github {
				ui.Column(c).FillWidth().Padding(0, 12, 12, 12).Gap(8).Children(func() {
					if !gh.SignedIn {
						note("Run gh auth login on this computer, then refresh.")
						return
					}
					if gh.Wakes {
						note("Watching GitHub events")
					} else {
						note("No active GitHub automations")
					}
					add("GitHub", "Watch pull requests")
				})
			}
			theme.HDivider(c, p.BorderSubtle)
		}
		if connectorRow(c, p, icons.Webhook, "Webhooks", caption, false, &d.webhooks) && !d.webhooks {
			s.ClearKeys()
		}
		if !d.webhooks {
			return
		}
		ui.Column(c).FillWidth().Padding(0, 12, 8, 12).Gap(6).Children(func() {
			if count == 0 {
				note("Add a webhook to start an automation with an HTTP POST.")
			}
			for _, hook := range d.status.Connectors {
				if hook.Kind != "webhooks" {
					continue
				}
				d.renderHook(c, s, b, cb, hook, count == 1, note)
			}
			theme.HDivider(c, p.BorderSubtle)
			add("Webhooks", "Add webhook")
			renderWebhookListener(c, s, b, cb, note)
		})
	})
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		if cb.OnTab != nil && uikit.Button(c.Key("connector-tasks"), "Manage automations", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.CalendarClock, Variant: uikit.BtnGhost, Disabled: busy}).Clicked() && !busy {
			cb.OnTab(TabSchedules)
		}
		ui.Box(c).Grow(1)
		if panelIcon(c, "Refresh", icons.Refresh, p) && !busy {
			load(true)
		}
	})
}

func (d *connectorPage) renderHook(c *ui.Context, s *State, b Bot, cb Callbacks, hook connectorSummary, onlyHook bool, note func(string)) {
	id, name, state := hook.Instance, hook.Place, hook.State
	if name == "" {
		name = id
	}
	p := cb.Palette
	open, ok := d.expanded[id]
	if !ok {
		open = onlyHook
	}
	theme.HDivider(c, p.BorderSubtle)
	row := ui.ButtonBase(c.Key("hook-" + id)).Label(name).Row().AlignItems(ui.Center).FillWidth().MinHeight(34).Gap(6).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Text(c, name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(name)
		arrow := icons.ChevronDown
		if open {
			arrow = icons.ChevronUp
		} else {
			ui.Text(c, state).FontSize(theme.FontSM).TextColor(p.TextSecondary)
		}
		ui.Icon(c, arrow).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
	})
	if row.Clicked() {
		if d.expanded == nil {
			d.expanded = make(map[string]bool)
		}
		open = !open
		d.expanded[id] = open
		if !open {
			s.ClearKeys()
		}
	}
	if open && id != "" {
		renderLocalHook(c, s, b, cb, id, state, note)
		if cb.RenderCloudWebhook != nil {
			cb.RenderCloudWebhook(c, id)
		}
	}
}

func (d *connectorPage) resetForm() { d.kind, d.name, d.prompt, d.repo = "", "", "", "" }

func (d *connectorPage) form(c *ui.Context, b Bot, cb Callbacks, busy bool, load func(), note func(string)) {
	p := cb.Palette
	input := func(key, label string, value *string) {
		uikit.Input(c.Key(key), value, p, uikit.InputProps{Label: label, Placeholder: label})
	}
	if d.kind == "GitHub" {
		note("Run when someone else opens a pull request.")
		input("connector-repo", "owner/repository", &d.repo)
	}
	input("connector-name", "Task name", &d.name)
	input("connector-prompt", "Instructions", &d.prompt)
	trigger := d.trigger()
	name, prompt := strings.TrimSpace(d.name), strings.TrimSpace(d.prompt)
	ui.Row(c).Gap(6).Children(func() {
		if action(c, "create-connector", "Create", p, busy || trigger == "" || name == "" || prompt == "") {
			cb.OnAddConnector(b, name, prompt, trigger, func() { d.resetForm(); load() })
		}
		if action(c, "cancel-connector", "Cancel", p, busy) {
			d.resetForm()
		}
	})
}

func renderLocalHook(c *ui.Context, s *State, b Bot, cb Callbacks, id, state string, note func(string)) {
	p := cb.Palette
	h := Hook{HookID: id}
	WebhookEndpoint(c, p, "Local", state, func() {
		if action(c, "reveal-"+id, "Show key", p, !s.IsDesktop || s.Busy["reveal-"+id]) && cb.OnRevealKey != nil {
			s.Busy["reveal-"+id] = true
			cb.OnRevealKey(b, h)
		}
		if action(c, "newkey-"+id, "New key", p, !s.IsDesktop || s.Busy["newkey-"+id]) && cb.OnNewKey != nil {
			s.Busy["newkey-"+id] = true
			cb.OnNewKey(b, h)
		}
	})
	if key := s.NewKeys[id]; key != "" {
		note("New key: " + key)
	} else if key := s.Revealed[id]; key != "" {
		note("Key: " + key)
	}
}

func renderWebhookListener(c *ui.Context, s *State, b Bot, cb Callbacks, note func(string)) {
	p := cb.Palette
	d := s.Panel.prefs.connectors
	l := s.Detail(b.ID).Listener
	arrow := icons.ChevronDown
	if d.listener {
		arrow = icons.ChevronUp
	}
	if uikit.Button(c.Key("listener-settings"), "Local listener", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.Server, TrailingIcon: arrow, Block: true, AlignStart: true, Size: theme.SizeSM}).Clicked() {
		d.listener = !d.listener
		s.ListenerDraft = l.Bind
	}
	if !d.listener {
		return
	}
	if !s.IsDesktop {
		note(NoDesktopNote)
	}
	if l.Error != "" {
		note(l.Error)
	}
	if l.URL != "" {
		note(l.URL)
	}
	note("Listener address")
	uikit.Input(c.Key("listener-bind"), &s.ListenerDraft, p, uikit.InputProps{Placeholder: "127.0.0.1:8787", Label: "Listener address"})
	if action(c, "listener-set", "Move listener", p, !s.IsDesktop || s.Busy["listener"] || s.ListenerDraft == l.Bind || strings.TrimSpace(s.ListenerDraft) == "") && cb.OnSetListener != nil {
		s.Busy["listener"] = true
		cb.OnSetListener(s.ListenerDraft)
	}
}
