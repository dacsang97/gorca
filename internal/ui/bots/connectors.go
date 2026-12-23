package bots

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

func (d *connectorPage) resetForm() { d.kind, d.name, d.prompt, d.repo = "", "", "", "" }

// ready tells whether the form has all a new connector needs.
func (d *connectorPage) ready() bool {
	return d.trigger() != "" && strings.TrimSpace(d.name) != "" && strings.TrimSpace(d.prompt) != ""
}

// hooks are the page's webhooks.
func (d *connectorPage) hooks() []connectorSummary {
	return slices.DeleteFunc(slices.Clone(d.status.Connectors), func(hook connectorSummary) bool { return hook.Kind != "webhooks" })
}

// githubStatus is this computer's GitHub login, if the host tells of one.
type githubStatus struct {
	known, signedIn, wakes bool
	detail                 string
}

func (d *connectorPage) githubStatus() githubStatus {
	for _, gh := range d.status.Services {
		if gh.Source == "github" {
			return githubStatus{true, gh.SignedIn, gh.Wakes, gh.Detail}
		}
	}
	return githubStatus{}
}

// loadConnectors reads the connectors of the bot into d.
func (v *view) loadConnectors(d *connectorPage, refresh bool) {
	v.change(func() { d.loading = true })
	v.cb.LoadConnectors(v.bot(), refresh, func(status ConnectorStatus, err error) {
		v.change(func() {
			d.status, d.err, d.loading = status, err, false
			// A form cannot outlast the login it is for.
			if gh := d.githubStatus(); err == nil && gh.known && !gh.signedIn && d.kind == "GitHub" {
				d.resetForm()
			}
		})
	})
}

// ensureConnectors reads the bot's connectors the first time the view wants them.
func (v *view) ensureConnectors() {
	prefs := v.prefs()
	ui.Watch(v.read(func() bool { return prefs.connectors == nil }), func(missing, _ bool) {
		if missing && v.cb.LoadConnectors != nil {
			d := &connectorPage{webhooks: true}
			prefs.connectors = d
			v.loadConnectors(d, false)
		}
	})
}

// connectorsCountLabel counts the bot's connectors; blank until the read lands, so a slow or
// failed one never claims there are none.
func connectorsCountLabel(d *connectorPage) string {
	if d == nil || d.loading || d.err != nil {
		return ""
	}
	return countLabel(len(d.status.Connectors), "None")
}

func (v *view) connectors() {
	prefs := v.prefs()
	if v.cb.LoadConnectors == nil {
		v.note("Connectors require a local daemon.")
		return
	}
	v.ensureConnectors()
	type shown struct {
		page    *connectorPage
		loading bool
		problem string
	}
	ui.DynamicOn(v.read(func() shown {
		d := prefs.connectors
		switch {
		case d == nil || d.loading:
			return shown{loading: true}
		case d.err != nil:
			return shown{page: d, problem: d.err.Error()}
		}
		return shown{page: d}
	}), func(at shown) {
		switch {
		case at.loading:
			v.note("Checking connectors…")
		case at.problem != "":
			v.note(at.problem)
			v.action("retry-connectors", "Retry", nil, func() { v.loadConnectors(at.page, true) })
		default:
			v.connectorPage(at.page)
		}
	})
}

func (v *view) connectorPage(d *connectorPage) {
	s, p, cb := v.s, v.p, v.cb
	busy := v.busy("connector-" + v.botID)
	hooks := rx.DeriveDeep(d.hooks, &s.Rev)
	v.inset("", func() {
		v.discordConnector(d)
		ui.Show(v.read(func() bool { return d.githubStatus().known }), func() { v.githubConnector(d) })
		open := v.read(func() bool { return d.webhooks })
		v.connectorRow(icons.Webhook, "Webhooks", func() string {
			switch n := len(hooks.Get()); n {
			case 0:
				return "Receive requests from other apps"
			case 1:
				return "1 hook configured"
			default:
				return fmt.Sprintf("%d hooks configured", n)
			}
		}, nil, open, func() {
			if d.webhooks = !d.webhooks; !d.webhooks {
				s.ClearKeys()
			}
		})
		ui.Show(open, func() {
			ui.Column().Style(fill, style.Padding(0, 12, 8, 12), style.Gap(6)).Children(func() {
				ui.Show(func() bool { return len(hooks.Get()) == 0 }, func() { v.note("Add a webhook to start an automation with an HTTP POST.") })
				ui.ForStore(hooks, func(hook connectorSummary) string { return hook.Instance }, func(hook *ui.Store[connectorSummary]) {
					v.hook(d, hook.Peek().Instance, hook.Get, func() bool { return len(hooks.Get()) == 1 })
				})
				theme.HDivider(p.BorderSubtle)
				v.addConnector(d, "Webhooks", "Add webhook")
				v.webhookListener(d)
			})
		})
	})
	ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
		if cb.OnTab != nil {
			uikit.Button("Manage automations", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.CalendarClock, Variant: uikit.BtnGhost, Disabled: busy}).
				Key("connector-tasks").OnClick(func() { v.change(func() { cb.OnTab(TabSchedules) }) })
		}
		ui.Box().Style(style.Grow(1))
		v.panelIcon("Refresh", icons.Refresh, func() {
			if !busy() {
				v.loadConnectors(d, true)
			}
		})
	})
}

func (v *view) githubConnector(d *connectorPage) {
	status := rx.Derive(d.githubStatus, &v.s.Rev).Get
	signedIn := func() bool { return status().signedIn }
	open := v.read(func() bool { return d.github })
	v.connectorRow(icons.GitHub, "GitHub", func() string {
		if !signedIn() {
			return "Sign in with GitHub CLI"
		}
		who, _, _ := strings.Cut(status().detail, ";")
		return "Signed in " + who + "."
	}, signedIn, open, func() { d.github = !d.github })
	ui.Show(open, func() {
		ui.Column().Style(fill, style.Padding(0, 12, 12, 12), style.Gap(8)).Children(func() {
			ui.Show(signedIn, func() {
				v.note(func() string {
					return choose(status().wakes, "Watching GitHub events", "No active GitHub automations")
				})
				v.addConnector(d, "GitHub", "Watch pull requests")
			}, func() { v.note("Run gh auth login on this computer, then refresh.") })
		})
	})
	theme.HDivider(v.p.BorderSubtle)
}

// addConnector is the button starting a connector of a kind, or its form once started.
func (v *view) addConnector(d *connectorPage, kind, label string) {
	busy := v.busy("connector-" + v.botID)
	ui.Show(v.read(func() bool { return d.kind == kind }), func() { v.connectorForm(d, busy) }, func() {
		if v.cb.OnAddConnector == nil {
			return
		}
		ui.Row().Style(fill).Children(func() {
			uikit.Button(label, v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.Plus, Size: theme.SizeSM, Disabled: func() bool { return busy() || d.kind != "" }}).
				Key("add-" + kind).OnClick(func() { v.change(func() { d.kind = kind }) })
		})
	})
}

func (v *view) connectorForm(d *connectorPage, busy func() bool) {
	input := func(key, label string, value *string) {
		v.input(func() string { return *value }, func(text string) { *value = text }, uikit.InputProps{Label: label, Placeholder: label}).Key(key)
	}
	if d.kind == "GitHub" {
		v.note("Run when someone else opens a pull request.")
		input("connector-repo", "owner/repository", &d.repo)
	}
	input("connector-name", "Task name", &d.name)
	input("connector-prompt", "Instructions", &d.prompt)
	ui.Row().Style(style.Gap(6)).Children(func() {
		v.action("create-connector", "Create", func() bool { return busy() || !d.ready() }, func() {
			v.cb.OnAddConnector(v.bot(), strings.TrimSpace(d.name), strings.TrimSpace(d.prompt), d.trigger(), func() {
				d.resetForm()
				v.loadConnectors(d, false)
			})
		})
		v.action("cancel-connector", "Cancel", busy, d.resetForm)
	})
}

// hook is one webhook. The only one starts open.
func (v *view) hook(d *connectorPage, id string, hook func() connectorSummary, only func() bool) {
	s, p := v.s, v.p
	open := v.read(func() bool {
		if open, ok := d.expanded[id]; ok {
			return open
		}
		return only()
	})
	name := func() string { h := hook(); return choose(h.Place == "", id, h.Place) }
	state := func() string { return hook().State }
	theme.HDivider(p.BorderSubtle)
	ui.ButtonBase().Key("hook-"+id).Label(name).
		Style(fill, style.Direction(style.Horizontal), style.Align(style.Center), style.MinHeight(34), style.Gap(6), style.Cursor(style.CursorPointer), v.hoverFill()).
		OnClick(func() {
			v.change(func() {
				show := !open()
				setFlag(&d.expanded, id, show)
				if !show {
					s.ClearKeys()
				}
			})
		}).
		Children(func() {
			ui.Text(name).Style(grow, style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine).Tooltip(name)
			ui.Show(rx.Not(open), func() { ui.Text(state).Style(v.small(p.TextSecondary)) })
			ui.Icon(upDown(open)).Style(square(14), style.TextColor(p.TextMuted))
		})
	ui.Show(func() bool { return open() && id != "" }, func() {
		v.localHook(id, state)
		if v.cb.RenderCloudWebhook != nil {
			v.cb.RenderCloudWebhook(id)
		}
	})
}

func (v *view) localHook(id string, state func() string) {
	s := v.s
	WebhookEndpoint(v.p, "Local", state, func() {
		ask := func(key, label string, run func(Bot, Hook)) {
			key += "-" + id
			v.action(key, label, v.read(func() bool { return !s.IsDesktop || s.Busy[key] }), func() {
				if run != nil {
					s.Busy[key] = true
					run(v.bot(), Hook{HookID: id})
				}
			})
		}
		ask("reveal", "Show key", v.cb.OnRevealKey)
		ask("newkey", "New key", v.cb.OnNewKey)
	})
	key := v.read(func() string {
		if key := s.NewKeys[id]; key != "" {
			return "New key: " + key
		}
		if key := s.Revealed[id]; key != "" {
			return "Key: " + key
		}
		return ""
	})
	ui.Show(func() bool { return key() != "" }, func() { v.note(key) })
}

func (v *view) webhookListener(d *connectorPage) {
	s := v.s
	listener := func() Listener { return v.detail().Listener }
	open := v.read(func() bool { return d.listener })
	v.styleGhost(ui.ButtonBase().Label("Local listener"), ghost{icon: rx.Const(icons.Server), trailing: upDown(open), text: rx.Const("Local listener"), block: true}).
		Key("listener-settings").OnClick(func() {
		v.change(func() { d.listener, s.ListenerDraft = !d.listener, listener().Bind })
	})
	ui.Show(open, func() {
		ui.Show(v.read(func() bool { return !s.IsDesktop }), func() { v.note(NoDesktopNote) })
		optional := func(text func() string) { ui.Show(func() bool { return text() != "" }, func() { v.note(text) }) }
		optional(func() string { return listener().Error })
		optional(func() string { return listener().URL })
		v.note("Listener address")
		v.input(func() string { return s.ListenerDraft }, func(text string) { s.ListenerDraft = text }, uikit.InputProps{Placeholder: "127.0.0.1:8787", Label: "Listener address"}).Key("listener-bind")
		v.action("listener-set", "Move listener", func() bool {
			return !s.IsDesktop || s.Busy["listener"] || s.ListenerDraft == listener().Bind || strings.TrimSpace(s.ListenerDraft) == ""
		}, func() {
			if v.cb.OnSetListener != nil {
				s.Busy["listener"] = true
				v.cb.OnSetListener(s.ListenerDraft)
			}
		})
	})
}
