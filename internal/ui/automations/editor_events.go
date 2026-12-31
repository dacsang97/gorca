package automations

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

// The daemon replaces the entire list when `on` is present. Keep the original
// JSON, including webhook revision and filters not represented by the summary,
// and overlay only controls the user changed. Never post a summary as a hook.
type draftEvent struct {
	key, source                       string
	saved                             json.RawMessage
	readOnly                          bool
	open                              *ui.Signal[bool]
	kind, in, contains                eventInput
	subject, from, except, label, run eventInput
	hook                              *draftWebhook
}

type eventInput struct {
	*ui.Signal[string]
	initial string
}

func eventValue(text string) eventInput {
	return eventInput{ui.NewSignal(text), text}
}

func (d *EditorDraft) loadEvents(on []orcarpc.AutomationEventTriggerWire) {
	if len(on) == 0 {
		return
	}
	events := make([]*draftEvent, len(on))
	for i, rule := range on {
		events[i] = d.newEvent(rule, true)
	}
	if len(events) == 1 && !events[0].readOnly {
		events[0].open.Set(true)
	}
	d.events.Set(events)
}

func (d *EditorDraft) newEvent(t orcarpc.AutomationEventTriggerWire, saved bool) *draftEvent {
	d.eventSerial++
	e := &draftEvent{
		key: "ed-event-" + strconv.Itoa(d.eventSerial), source: t.Source,
		kind: eventValue(t.Event), contains: eventValue(t.TextContains), open: ui.NewSignal(!saved),
	}
	if saved {
		e.saved = t.Raw
		if len(e.saved) == 0 {
			e.saved, _ = json.Marshal(t)
		}
	}
	switch t.Source {
	case "github":
		e.readOnly = !slices.Contains(githubEvents, t.Event)
		e.in = eventValue(strings.Join(t.In, ", "))
		e.subject = eventValue(t.Subject)
		e.label = eventValue(t.Label)
		e.run = eventValue(t.Run)
		from := strings.Join(t.From, ", ")
		if t.FromOwner {
			if from != "" {
				from += ", "
			}
			from += "me"
		}
		e.from, e.except = eventValue(from), eventValue(strings.Join(t.ExceptFrom, ", "))
	case "discord":
		e.readOnly = t.Event != "mentioned" && t.Event != "dm"
		e.in = eventValue(strings.Join(t.In, ", "))
	case "webhook":
		e.subject = eventValue(t.Subject)
		var filters webhookFields
		e.readOnly = t.Event != "call" || (saved && json.Unmarshal(t.Raw, &filters) != nil)
		e.hook = newDraftWebhook(filters)
	default:
		e.readOnly = true
	}
	return e
}

func (d *EditorDraft) addEvent(source, kind string) {
	e := d.newEvent(orcarpc.AutomationEventTriggerWire{Source: source, Event: kind}, false)
	// The first match wins on Discord. Adding a rule must not take priority
	// over an existing rule.
	d.events.Set(append(d.events.Peek(), e))
	d.ValidationErr.Set("")
}

func (d *EditorDraft) removeEvent(e *draftEvent) {
	events := d.events.Peek()
	i := slices.Index(events, e)
	d.events.Set(append(events[:i:i], events[i+1:]...))
	d.ValidationErr.Set("")
}

func (d *EditorDraft) canReplyToEvent() bool {
	if d.isBot() {
		for _, e := range d.events.Get() {
			if e.source == "discord" || (e.source == "github" && e.kind.Get() != "workflow_finished") {
				return true
			}
		}
	}
	return false
}

func (d *EditorDraft) eventSummary() string {
	events := d.events.Get()
	switch len(events) {
	case 0:
		return "Add an event or choose a schedule"
	case 1:
		return events[0].title()
	default:
		return fmt.Sprintf("%d event rules", len(events))
	}
}

func (e *draftEvent) title() string {
	return draftEventTitle(e.source, e.kind.Get())
}

func draftEventTitle(source, kind string) string {
	if source == "github" && kind == "workflow_finished" {
		return "When a workflow finishes"
	}
	return eventKindLabel(orcarpc.AutomationEventTriggerWire{Source: source, Event: kind})
}

func eventList(text string) []string {
	values := strings.Split(text, ",")
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	return values
}

// A changed event kind can hide a now-incompatible filter. Leave its text in
// the form for undo, but do not submit it under the new event kind.
func (e *draftEvent) payload() (json.RawMessage, bool) {
	if e.readOnly {
		return e.saved, false
	}
	var fields map[string]json.RawMessage
	put := func(key string, value any) {
		if fields == nil {
			fields = make(map[string]json.RawMessage)
			if e.saved != nil {
				_ = json.Unmarshal(e.saved, &fields)
			}
		}
		if value == nil {
			delete(fields, key)
		} else {
			fields[key], _ = json.Marshal(value)
		}
	}
	kind := e.kind.Get()
	if e.saved == nil {
		put("source", e.source)
	}
	if e.saved == nil || kind != e.kind.initial {
		put("event", kind)
	}
	filter := func(key string, input eventInput, active bool) {
		value := ""
		if active {
			value = input.Get()
		}
		if value == input.initial || (!active && kind == e.kind.initial) {
			return
		}
		if key == "from" {
			// The parser normalizes "me" into fromOwner.
			put("fromOwner", nil)
		}
		if value == "" {
			put(key, nil)
			return
		}
		switch key {
		case "in", "from", "exceptFrom", "pick":
			put(key, eventList(value))
		default:
			put(key, value)
		}
	}
	filter("textContains", e.contains, true)
	switch e.source {
	case "github":
		filter("in", e.in, !githubNeedsPR(kind))
		filter("subject", e.subject, kind != "workflow_finished")
		filter("label", e.label, kind == "labeled")
		filter("run", e.run, kind == "workflow_finished")
		filter("from", e.from, githubHasAuthor(kind))
		filter("exceptFrom", e.except, githubHasAuthor(kind) || e.except.initial != "")
	case "discord":
		filter("in", e.in, kind == "mentioned")
	case "webhook":
		filter("subject", e.subject, true)
		filter("subjectFrom", e.hook.subjectFrom, true)
		filter("pick", e.hook.pick, true)
		if e.hook.changed() {
			where := e.hook.conditions.Get()
			if len(where) == 0 {
				put("where", nil)
			} else {
				filters := make([]webhookCondition, len(where))
				for i, c := range where {
					filters[i] = c.value()
				}
				put("where", filters)
			}
		}
	}
	if fields == nil {
		return e.saved, false
	}
	raw, _ := json.Marshal(fields)
	return raw, true
}

func (e *draftEvent) problem() string {
	raw, changed := e.payload()
	if !changed {
		return ""
	}
	return e.validate(raw)
}

func (e *draftEvent) validate(raw json.RawMessage) string {
	switch e.source {
	case "webhook":
		if e.subject.Get() != "" && e.hook.subjectFrom.Get() == "" {
			return "Set a subject path to match a subject value."
		}
	case "github":
		kind := e.kind.Get()
		if githubNeedsPR(kind) && e.subject.Get() == "" {
			return "Enter a pull request, such as owner/repo#42."
		}
		if e.in.Get() == "" && e.subject.Get() == "" && kind != "mentioned" && kind != "review_requested" && kind != "workflow_finished" {
			return "Enter a repository, issue or pull request."
		}
	}
	return validateEventRules([]json.RawMessage{raw})
}

func validateEventRules(rules []json.RawMessage) string {
	raw, _ := json.Marshal(rules)
	return orcadserver.ValidateAutomationOn(raw)
}

func (d *EditorDraft) writeEvents(payload map[string]any) string {
	if d.fixedTrigger() {
		return ""
	}
	events := d.events.Get()
	count := 0
	if d.original != nil {
		count = len(d.original.On)
	}
	// An empty (non-nil) list is an explicit clear, not an omitted patch.
	rules := make([]json.RawMessage, len(events))
	changed := len(events) != count
	locked := false
	for i, e := range events {
		raw, edited := e.payload()
		if edited {
			if problem := e.validate(raw); problem != "" {
				return fmt.Sprintf("Event %d: %s", i+1, problem)
			}
		}
		rules[i] = raw
		changed = changed || edited
		locked = locked || e.readOnly
	}
	if !changed {
		return ""
	}
	if locked {
		return "This host has an event this editor can’t safely rewrite. Edit it in chat or remove it before changing events."
	}
	if problem := validateEventRules(rules); problem != "" {
		return problem
	}
	payload["on"] = rules
	return ""
}
