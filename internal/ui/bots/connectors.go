package bots

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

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

type webhookCallsState struct {
	checking, confirmSample bool
	outcome                 string
	loading                 bool
	loaded                  bool
	showAll                 bool
	gen                     int
	calls                   []HookCall
	err                     error
}

type connectorPage struct {
	github, webhooks         bool
	discord                  discordPage
	expanded                 map[string]bool
	calls                    map[string]*webhookCallsState
	status                   ConnectorStatus
	loading                  bool
	stale                    bool
	err                      error
	kind, name, prompt, repo string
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
func (v *view) loadConnectors(d *connectorPage, refresh bool, after ...func()) {
	v.change(func() { d.loading = true })
	v.cb.LoadConnectors(v.bot(), refresh, func(status ConnectorStatus, err error) {
		v.change(func() {
			d.status, d.err, d.loading = status, err, false
			// A form cannot outlast the login it is for.
			if gh := d.githubStatus(); err == nil && gh.known && !gh.signedIn && d.kind == "GitHub" {
				d.resetForm()
			}
			for _, fn := range after {
				fn()
			}
		})
	})
}

// ensureConnectors reads the bot's connectors the first time the view wants them, or after a change.
func (v *view) ensureConnectors() {
	prefs := v.prefs()
	ui.Watch(v.read(func() bool { return prefs.connectors == nil || prefs.connectors.stale }), func(due, _ bool) {
		if due && v.cb.LoadConnectors != nil {
			d := prefs.connectors
			if d == nil {
				d = &connectorPage{webhooks: true}
				prefs.connectors = d
			}
			d.stale = false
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
			return v.webhooksCaption(hooks.Get())
		}, func() bool { return len(hooks.Get()) > 0 }, open, func() {
			if d.webhooks = !d.webhooks; !d.webhooks {
				s.ClearKeys()
			}
		})
		ui.Show(open, func() {
			ui.Column().Style(fill, style.Padding(0, 12, 8, 12), style.Gap(8)).Children(func() {
				if v.cb.RenderCloudWebhooksNotice != nil {
					v.cb.RenderCloudWebhooksNotice()
				}
				ui.Show(func() bool { return len(hooks.Get()) == 0 }, func() {
					v.note("Add a webhook to start an automation with an HTTP POST.")
				}, func() {
					v.note("Any tool or script can POST to a hook’s URL. Each hook starts one automation, and its results go wherever that automation sends them.")
				})
				ui.ForStore(hooks, func(hook connectorSummary) string { return hook.Instance }, func(hook *ui.Store[connectorSummary]) {
					v.hook(d, hook.Peek().Instance, hook.Get, func() bool { return len(hooks.Get()) == 1 })
				})
				theme.HDivider(p.BorderSubtle)
				v.addConnector(d, "Webhooks", "Add webhook")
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
			prevHooks := map[string]bool{}
			for _, h := range d.hooks() {
				prevHooks[h.Instance] = true
			}
			wasWebhook := d.kind == "Webhooks"
			v.cb.OnAddConnector(v.bot(), strings.TrimSpace(d.name), strings.TrimSpace(d.prompt), d.trigger(), func() {
				d.resetForm()
				v.loadConnectors(d, false, func() {
					if d.err == nil && wasWebhook {
						for _, h := range d.hooks() {
							if !prevHooks[h.Instance] {
								setFlag(&d.expanded, h.Instance, true)
							}
						}
					}
				})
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
		ui.Column().Style(fill, style.Padding(0, 0, 8, 0), style.Gap(6)).Children(func() {
			if v.cb.RenderCloudWebhook != nil && ui.Untrack(v.bot).MachineID == "" {
				v.cb.RenderCloudWebhook(id)
			}
			v.hostWebhook(id)
			v.hookMetaAndCalls(d, id, hook)
		})
	})
}

const shownWebhookCalls = 5

func (v *view) hostWebhook(id string) {
	if v.cb.CopyWebhookValue == nil {
		return
	}
	type endpoint struct {
		url, state, note string
		generation       int
	}
	ui.DynamicOn(v.read(func() endpoint {
		h, ok := v.hookSummaryOf(id)
		if !ok {
			return endpoint{}
		}
		listener := v.detail().Listener
		if listener.URL == "" || h.URL != strings.TrimRight(listener.URL, "/")+"/hooks/"+id {
			if h.URL == "" {
				return endpoint{note: h.ListenerError}
			}
			return endpoint{}
		}
		return endpoint{h.URL, h.State, h.ListenerNote, h.KeyGeneration}
	}), func(h endpoint) {
		if h.url != "" {
			visible := true
			ui.OnCleanup(func() { visible = false })
			busy := ui.NewSignal(false)
			copyValue := func(key bool) {
				busy.Set(true)
				v.cb.CopyWebhookValue(v.bot(), id, h.url, key, func() bool { return visible }, func() {
					if visible {
						busy.Set(false)
					}
				})
			}
			WebhookEndpoint(v.p, "On host", h.state, func() {
				v.action("copy-url-"+id, "Copy URL", busy.Get, func() { copyValue(false) })
				v.action("copy-signing-key-"+id, "Copy signing key", busy.Get, func() { copyValue(true) })
			})
		}
		if h.note != "" {
			v.note(h.note)
		}
	})
}

func (v *view) hookSummaryOf(id string) (Hook, bool) {
	for _, h := range v.detail().Hooks {
		if h.HookID == id {
			return h, true
		}
	}
	return Hook{}, false
}

func (v *view) webhooksCaption(list []connectorSummary) string {
	n := len(list)
	if n == 0 {
		return "Receive requests through Orca Cloud"
	}
	count := "1 hook"
	if n > 1 {
		count = fmt.Sprintf("%d hooks", n)
	}
	var lastAt int64
	for _, h := range v.detail().Hooks {
		if h.LastCall != nil && h.LastCall.At > lastAt {
			lastAt = h.LastCall.At
		}
	}
	if lastAt > 0 {
		return count + " · last call " + webhookRelativeTime(lastAt, time.Now())
	}
	return count + " · no calls yet"
}

func (v *view) ensureWebhookCalls(d *connectorPage, hookID string, refresh bool) {
	if v.cb.LoadWebhookCalls == nil || hookID == "" {
		return
	}
	if d.calls == nil {
		d.calls = map[string]*webhookCallsState{}
	}
	cs := d.calls[hookID]
	if cs == nil {
		cs = &webhookCallsState{}
		d.calls[hookID] = cs
	}
	if cs.loading || (cs.loaded && !refresh) {
		return
	}
	cs.loading = true
	bot := ui.Untrack(v.bot)
	v.cb.LoadWebhookCalls(bot, hookID, func(calls []HookCall, err error) {
		v.change(func() {
			cs.loading = false
			cs.loaded = true
			cs.calls = calls
			cs.err = err
			cs.gen++
		})
	})
}

func (v *view) hookField(label, value string) {
	p := v.p
	ui.Row().Style(fill, style.MinHeight(22), style.Align(style.Start), style.Gap(8)).Children(func() {
		ui.Text(label).Style(style.Width(68), style.NoShrink(true), v.small(p.TextMuted))
		ui.Text(value).Style(grow, style.MinWidth(0), v.small(p.TextSecondary))
	})
}

func (v *view) hookMetaAndCalls(d *connectorPage, id string, summary func() connectorSummary) {
	p := v.p
	type hookMetaView struct {
		ok       bool
		checks   string
		starts   string
		onlyWhen string
	}
	ui.DynamicOn(v.read(func() hookMetaView {
		h, ok := v.hookSummaryOf(id)
		if !ok {
			return hookMetaView{}
		}
		checks := "X-Orca-Signature (HMAC-SHA256)"
		if h.Adapter != nil && strings.TrimSpace(*h.Adapter) != "" {
			checks = *h.Adapter
		}
		starts := firstNonEmptyString(h.AutomationName, summary().Place, id)
		if h.ResultsTo != "" {
			starts += " → " + webhookResultsLabel(h.ResultsTo)
		}
		return hookMetaView{ok: true, checks: checks, starts: starts, onlyWhen: webhookFiltersLabel(h.Filters)}
	}), func(m hookMetaView) {
		if !m.ok {
			return
		}
		ui.Column().Style(fill, style.Gap(2), style.Padding(2, 0, 2, 0)).Children(func() {
			v.hookField("Checks", m.checks)
			v.hookField("Starts", m.starts)
			v.hookField("Only when", m.onlyWhen)
		})
	})
	if v.cb.LoadWebhookCalls == nil {
		return
	}
	ui.Watch(v.read(func() bool {
		cs := d.calls[id]
		return cs == nil || (!cs.loaded && !cs.loading)
	}), func(due, _ bool) {
		if due {
			v.ensureWebhookCalls(d, id, false)
		}
	})
	if v.cb.CheckWebhook != nil {
		v.webhookChecks(d, id)
	}
	type callsKey struct {
		loading bool
		loaded  bool
		showAll bool
		gen     int
		errText string
		count   int
	}
	ui.DynamicOn(v.read(func() callsKey {
		cs := d.calls[id]
		if cs == nil || cs.loading || !cs.loaded {
			return callsKey{loading: true}
		}
		errText := ""
		if cs.err != nil {
			errText = cs.err.Error()
		}
		return callsKey{
			loaded:  true,
			showAll: cs.showAll,
			gen:     cs.gen,
			errText: errText,
			count:   len(cs.calls),
		}
	}), func(key callsKey) {
		var shown []HookCall
		hidden := 0
		if cs := d.calls[id]; cs != nil && key.loaded && key.errText == "" {
			shown = cs.calls
			if !key.showAll && len(shown) > shownWebhookCalls {
				hidden = len(shown) - shownWebhookCalls
				shown = shown[:shownWebhookCalls]
			}
		}
		ui.Column().Style(fill, style.Padding(4, 0, 0, 0), style.Gap(4)).Children(func() {
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
				title := "Recent calls"
				if key.loaded && key.errText == "" && key.count > 0 {
					title = fmt.Sprintf("Recent calls (%d)", key.count)
				}
				ui.Text(title).Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextMuted))
				ui.Box().Style(grow)
				if hidden > 0 || (key.showAll && key.count > shownWebhookCalls) {
					label := "Show all"
					if key.showAll {
						label = "Show fewer"
					}
					uikit.Button(label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
						Key("hook-calls-toggle-" + id).OnClick(func() {
						v.change(func() {
							if cs := d.calls[id]; cs != nil {
								cs.showAll = !cs.showAll
							}
						})
					})
				}
				v.panelIcon("Refresh calls", icons.Refresh, func() {
					v.ensureWebhookCalls(d, id, true)
				})
			})
			switch {
			case key.loading:
				v.note("Loading calls…")
			case key.errText != "":
				v.note(key.errText)
			case key.count == 0:
				v.note("No calls yet.")
			default:
				now := time.Now()
				for _, c := range shown {
					label, detail := webhookCallSummary(c)
					when := c.ReceivedAt
					if c.Kind != "call" {
						when = c.Minute
					}
					ui.Row().Style(fill, style.MinHeight(22), style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(webhookRelativeTime(when, now)).Style(style.Width(64), style.NoShrink(true), v.small(p.TextMuted))
						ui.Text(label).Style(style.NoShrink(true), v.small(p.TextPrimary))
						if detail != "" {
							ui.Text(detail).Style(grow, style.MinWidth(0), oneLine, v.small(p.TextSecondary)).Tooltip(detail)
						}
						if c.RunID != "" && v.cb.OnOpenRun != nil {
							v.action("hook-run-"+c.CallID, "Open run", nil, func() {
								if h, ok := v.hookSummaryOf(id); ok {
									v.cb.OnOpenRun(v.bot(), Automation{ID: h.AutomationID}, c.RunID)
								}
							})
						}
					})
				}
			}
		})
	})
}

func (v *view) webhookChecks(d *connectorPage, id string) {
	type checkView struct {
		busy, confirm         bool
		outcome, automationID string
	}
	ui.DynamicOn(v.read(func() checkView {
		cs := d.calls[id]
		h, _ := v.hookSummaryOf(id)
		if cs == nil {
			return checkView{busy: true}
		}
		return checkView{cs.loading || cs.checking, cs.confirmSample, cs.outcome, h.AutomationID}
	}), func(state checkView) {
		busy := func() bool { return state.busy }
		cs := d.calls[id]
		check := func(sample bool) {
			bot := v.bot()
			v.change(func() { cs.checking, cs.confirmSample, cs.outcome = true, false, "" })
			v.cb.CheckWebhook(bot, id, sample, func(out string, err error) {
				if err != nil {
					out = err.Error()
				}
				v.change(func() { cs.checking, cs.outcome = false, out })
				if sample && v.prefs().connectors == d && v.bot().ID == bot.ID && v.bot().MachineID == bot.MachineID {
					v.ensureWebhookCalls(d, id, true)
				}
			})
		}
		if state.confirm {
			v.note("A sample bypasses filters and starts a real bot run. It can consume a one-time wait.")
		}
		ui.Row().Style(fill, style.Wrap(true), style.Gap(6)).Children(func() {
			if state.confirm {
				v.action("hook-confirm-"+id, "Run sample", busy, func() { check(true) })
				v.action("hook-cancel-"+id, "Cancel", nil, func() { v.change(func() { cs.confirmSample = false }) })
				return
			}
			v.action("hook-check-"+id, "Check filters", busy, func() { check(false) })
			v.action("hook-sample-"+id, "Test on host…", busy, func() { v.change(func() { cs.confirmSample = true }) })
			if state.automationID != "" && v.cb.OnEditAutomation != nil {
				v.action("hook-edit-"+id, "Edit automation", nil, func() { v.cb.OnEditAutomation(v.bot(), Automation{ID: state.automationID}) })
			}
		})
		if state.outcome != "" {
			v.note(state.outcome)
		}
	})
}

func webhookResultsLabel(resultsTo string) string {
	switch resultsTo {
	case "none", "thread":
		return "run history only"
	case "chat":
		return "Home Chat"
	default:
		return resultsTo
	}
}

func webhookFiltersLabel(filters map[string]any) string {
	if len(filters) == 0 {
		return "Every call"
	}
	var parts []string
	if w, ok := filters["where"].(map[string]any); ok && len(w) > 0 {
		keys := make([]string, 0, len(w))
		for k := range w {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s = %v", k, w[k]))
		}
	}
	if s, ok := filters["textContains"].(string); ok && strings.TrimSpace(s) != "" {
		parts = append(parts, "contains "+strings.TrimSpace(s))
	}
	if len(parts) == 0 {
		return "Filtered"
	}
	return strings.Join(parts, " · ")
}

func webhookCallSummary(c HookCall) (label, detail string) {
	if c.Kind != "call" {
		if c.Count > 1 {
			return "Blocked", fmt.Sprintf("%s (%d×)", c.Kind, c.Count)
		}
		return "Blocked", c.Kind
	}
	switch c.State {
	case "started":
		label = "Started"
	case "filtered":
		label = "Skipped"
	case "duplicate":
		label = "Duplicate"
	case "paused":
		label = "Paused"
	default:
		if c.State == "" {
			label = "Received"
		} else {
			label = strings.ToUpper(c.State[:1]) + c.State[1:]
		}
	}
	var details []string
	if c.Sample {
		details = append(details, "sample")
	}
	if strings.TrimSpace(c.Reason) != "" {
		details = append(details, strings.TrimSpace(c.Reason))
	}
	if strings.TrimSpace(c.RunID) != "" && len(details) == 0 {
		details = append(details, c.RunID)
	}
	return label, strings.Join(details, " · ")
}

func webhookRelativeTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return "—"
	}
	d := max(now.Sub(time.UnixMilli(ms)), 0)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
}
