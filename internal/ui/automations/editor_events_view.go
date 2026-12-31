package automations

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only offer events heard by the local poller, not the reserved event names.
var githubEvents = []string{
	"issue_opened", "issue_closed", "pr_opened", "pr_pushed", "pr_ready", "pr_merged", "pr_closed", "pr_conflicted",
	"comment", "review_comment", "review", "review_requested", "mentioned", "assigned", "labeled",
	"ci_failed", "ci_passed", "ci_finished", "workflow_finished",
}

func githubNeedsPR(kind string) bool {
	switch kind {
	case "ci_failed", "ci_passed", "ci_finished", "pr_conflicted", "pr_pushed", "pr_ready", "review", "review_comment":
		return true
	}
	return false
}

func githubHasAuthor(kind string) bool {
	switch kind {
	case "ci_failed", "ci_passed", "ci_finished", "pr_conflicted", "pr_merged", "pr_closed", "workflow_finished":
		return false
	}
	return true
}

// Follow just the draft controls that affect connector readiness. A saved
// webhook retains its identity; a new or replacement hook has none yet.
func (d *EditorDraft) eventNotice(machines []MachineInfo) eventNotice {
	if d.fixedTrigger() {
		return rowEventNotice(HostAutomationRow{MachineID: d.MachineID.Get(), Automation: *d.original}, machines)
	}
	h := findEventHealth(machines, d.MachineID.Get(), d.BotID.Get())
	if h == nil {
		return eventNotice{}
	}
	events := d.events.Get()
	var issues eventIssues
	for _, e := range events {
		t := orcarpc.AutomationEventTriggerWire{Source: e.source}
		switch e.source {
		case "discord":
			t.Event = e.kind.Get()
			if t.Event == "mentioned" && e.in.Get() != "" {
				t.In = eventList(e.in.Get())
			}
		case "webhook":
			if e.saved != nil && d.original != nil {
				for _, saved := range d.original.On {
					if saved.Source == "webhook" {
						t.ID = saved.ID
						break
					}
				}
			}
		}
		issues.add(h.problem(&t))
	}
	return issues.notice(len(events), func() string {
		switch d.Preset.Get() {
		case "events":
			return ""
		case "once":
			return deadlineFallback
		default:
			return scheduleFallback
		}
	})
}

func (v *view) eventSettings() {
	d, p := &v.s.Editor, v.p
	ui.Show(func() bool { return !d.hasEvents() && d.Preset.Get() == "events" }, func() {
		v.editorHint("Add an event to start this automation.")
	})
	ui.Show(func() bool { return len(d.events.Get()) > 1 }, func() {
		v.editorHint("Any matching event starts a run.")
	})
	ui.For(d.events.Get, func(e *draftEvent) string { return e.key }, v.eventCard)
	ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Wrap(true)).Children(func() {
		add := func(name, source, event string) {
			uikit.Button(name, p, uikit.ButtonProps{
				Label: "Add " + name + " event", Icon: icons.Plus, Size: theme.SizeSM,
				Disabled: func() bool {
					events := d.events.Get()
					if source == "webhook" {
						for _, e := range events {
							if e.source == source {
								return true
							}
						}
					}
					return d.Submitting.Get() || len(events) >= 20
				},
			}).Key("ed-add-" + source).Style(style.Grow(1)).OnClick(func() { d.addEvent(source, event) })
		}
		add("GitHub", "github", "issue_opened")
		add("Discord", "discord", "mentioned")
		add("Webhook", "webhook", "call")
	})
	v.botEventActions()
}

func (v *view) removeRuleButton(key, title string, remove func()) {
	uikit.ActionIcon(icons.Trash, v.p, uikit.ActionIconProps{
		BoxSize: 26, GlyphSize: 14, Danger: true, Title: title, Disabled: v.s.Editor.Submitting.Get,
	}).Key(key).OnClick(remove)
}

func (v *view) eventCard(e *draftEvent) {
	d, p := &v.s.Editor, v.p
	name := map[string]string{"github": "GitHub", "discord": "Discord", "webhook": "Webhook"}[e.source]
	if name == "" {
		name = firstNonEmptyStr(e.source, "Saved event")
	}
	confirm := ui.NewSignal(false)
	ui.Column().Style(v.card, style.Padding(8), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4)).Children(func() {
			ui.ButtonBase().Key(e.key+"-toggle").Label("Edit "+name+" event").Disabled(e.readOnly).OnClick(func() { e.open.Set(!e.open.Peek()) }).
				Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Radius(theme.RadiusXS), style.Align(style.Center),
					style.Cursor(style.CursorPointer), style.Hover(style.Background(p.FillTertiary)), style.Focused(style.Background(p.FillTertiary))).
				Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
						ui.Icon(func() *ui.SVG {
							if e.open.Get() {
								return icons.ChevronDown
							}
							return icons.ChevronRight
						}).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted))
						ui.Text(name).Style(v.column, style.TextColor(p.TextPrimary), style.NoShrink(true))
						ui.Text(e.title).Style(v.note, style.Grow(1), style.MinWidth(0), ellipsis)
					})
				})
			v.removeRuleButton(e.key+"-remove", "Remove "+name+" event", func() {
				if e.source == "webhook" && e.saved != nil {
					confirm.Set(true)
					return
				}
				d.removeEvent(e)
			})
		})
		ui.Show(confirm.Get, func() {
			v.editorHint("Saving without this webhook deletes its URL, signing secret and call history.")
			fieldRow(func() {
				uikit.Button("Keep", p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(func() { confirm.Set(false) })
				uikit.Button("Remove webhook", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnDanger, Disabled: d.Submitting.Get}).OnClick(func() { d.removeEvent(e) })
			})
		})
		if e.readOnly {
			v.editorHint("This saved rule can’t be edited here. Other settings can still be saved.")
			return
		}
		ui.Show(e.open.Get, func() {
			switch e.source {
			case "github":
				v.githubSettings(e)
			case "discord":
				v.discordSettings(e)
			case "webhook":
				v.webhookSettings(e)
			}
		}, func() {
			ui.DynamicOn(e.scope, func(scope string) {
				if scope != "" {
					ui.Text(scope).Style(v.value, style.Width(style.Fill), ellipsis)
				}
			})
		})
		ui.DynamicOn(e.problem, func(text string) {
			if text != "" {
				ui.Text(text).Style(style.Width(style.Fill), style.FontSize(theme.FontXS+0.5), style.TextColor(p.Danger))
			}
		})
	})
}

func (e *draftEvent) scope() string {
	switch e.source {
	case "github":
		if e.kind.Get() == "workflow_finished" {
			return firstNonEmptyStr(e.run.Get(), e.in.Get())
		}
		if githubNeedsPR(e.kind.Get()) || e.subject.Get() != "" {
			return e.subject.Get()
		}
		return e.in.Get()
	case "discord":
		if e.kind.Get() == "mentioned" && e.in.Get() != "" {
			return e.in.Get()
		}
	}
	return e.contains.Get()
}

func (v *view) eventField(e *draftEvent, key, name string, input eventInput, hint string) {
	v.field(name, func() { v.input(e.key+"-"+key, input.Signal, theme.SizeSM, name, hint) })
}

func (v *view) githubSettings(e *draftEvent) {
	v.field("GitHub event", func() {
		v.valueSelect(e.key+"-kind", e.kind.Signal, githubEvents, func(kind string) string {
			return draftEventTitle("github", kind)
		})
	})
	ui.DynamicOn(e.kind.Get, func(kind string) {
		if githubNeedsPR(kind) {
			v.eventField(e, "subject", "Pull request", e.subject, "owner/repo#42 or URL")
		} else {
			v.eventField(e, "in", "Repositories", e.in, "owner/repo, owner/other")
			switch kind {
			case "workflow_finished":
				v.eventField(e, "run", "Workflow run", e.run, "Run URL or ID")
				v.editorHint("Use a run URL, or enter a repository to follow all its runs.")
			default:
				v.eventField(e, "subject", "Issue or pull request", e.subject, "owner/repo#42 or URL")
				if kind == "mentioned" || kind == "review_requested" {
					v.editorHint("Leave both blank for all matching notifications.")
				}
			}
		}
		if kind == "labeled" {
			v.eventField(e, "label", "Label", e.label, "Any label")
		}
		if githubHasAuthor(kind) {
			fieldRow(func() {
				share(func() { v.eventField(e, "from", "From", e.from, "@name, @other") })
				share(func() { v.eventField(e, "except", "Except", e.except, "@name") })
			})
			if kind == "pr_opened" {
				v.editorHint("Include “me” in From for pull requests you open.")
			}
		} else if e.except.initial != "" {
			v.eventField(e, "except", "Except", e.except, "@name")
		}
	})
	v.eventField(e, "contains", "Text contains", e.contains, "Any text")
}

func (v *view) discordSettings(e *draftEvent) {
	v.field("Discord event", func() {
		uikit.Select(e.kind.Signal, choices(
			uikit.Option[string]{Value: "mentioned", Label: "Mention or reply in a server"},
			uikit.Option[string]{Value: "dm", Label: "Direct message"},
		), v.p, uikit.SelectProps[string]{Size: theme.SizeSM, Block: true, Disabled: v.s.Editor.Submitting.Get}).Key(e.key + "-kind")
	})
	ui.Show(func() bool { return e.kind.Get() == "mentioned" }, func() {
		v.eventField(e, "in", "Server IDs", e.in, "All servers")
		v.editorHint("Separate multiple server IDs with commas.")
	})
	v.eventField(e, "contains", "Message contains", e.contains, "Any text")
	v.editorHint("Only messages from people on the bot’s Who can ask list can start a run.")
}
