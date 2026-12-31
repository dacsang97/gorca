package automations

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The public trigger summary doesn't carry the webhook-specific controls.
// The URL, revision and signing secret are owned entirely by the host.
type webhookFields struct {
	Where       []webhookCondition `json:"where"`
	Pick        []string           `json:"pick"`
	SubjectFrom string             `json:"subjectFrom"`
}

type webhookCondition struct {
	Path   string   `json:"path"`
	Op     string   `json:"op"`
	Values []string `json:"values,omitempty"`
}

type draftWebhook struct {
	pick, subjectFrom eventInput
	conditions        *ui.Signal[[]*draftCondition]
	saved             []*draftCondition
	serial            int
}

type draftCondition struct {
	id              string
	path, op, match eventInput
	saved           webhookCondition
}

func newDraftWebhook(fields webhookFields) *draftWebhook {
	h := &draftWebhook{
		pick:        eventValue(strings.Join(fields.Pick, ", ")),
		subjectFrom: eventValue(fields.SubjectFrom),
	}
	for _, w := range fields.Where {
		h.saved = append(h.saved, h.newCondition(w))
	}
	h.conditions = ui.NewSignalFunc(h.saved, nil)
	return h
}

func (h *draftWebhook) newCondition(w webhookCondition) *draftCondition {
	h.serial++
	return &draftCondition{
		id: strconv.Itoa(h.serial), saved: w,
		path: eventValue(w.Path), op: eventValue(w.Op), match: eventValue(strings.Join(w.Values, ", ")),
	}
}

func (h *draftWebhook) changed() bool {
	where := h.conditions.Get()
	if !slices.Equal(where, h.saved) {
		return true
	}
	for _, c := range where {
		if c.path.Get() != c.path.initial || c.op.Get() != c.op.initial || c.match.Get() != c.match.initial {
			return true
		}
	}
	return false
}

func (c *draftCondition) takesValue() bool {
	return c.op.Get() != "exists" && c.op.Get() != "!exists"
}

func (c *draftCondition) value() webhookCondition {
	w := webhookCondition{Path: strings.TrimSpace(c.path.Get()), Op: c.op.Get()}
	if c.takesValue() {
		switch {
		case w.Op == c.saved.Op && c.match.Get() == c.match.initial:
			w.Values = c.saved.Values
		case w.Op == "in":
			w.Values = eventList(c.match.Get())
		default:
			w.Values = []string{c.match.Get()}
		}
	}
	return w
}

var webhookOperators = []string{"=", "!=", "in", "contains", "exists", "!exists"}

func (v *view) webhookSettings(e *draftEvent) {
	h, p, d := e.hook, v.p, &v.s.Editor
	if e.saved == nil {
		v.editorHint("Saving creates a webhook for this bot. Manage its URL and signing in Connectors.")
	} else {
		v.editorHint("Editing filters keeps the webhook URL and signing settings.")
	}
	v.eventField(e, "contains", "Body contains", e.contains, "Any text")
	v.eventField(e, "pick", "Fields to send to the bot", h.pick, "action, issue.title, issue.url")
	fieldRow(func() {
		share(func() { v.eventField(e, "subject-from", "Subject path", h.subjectFrom, "issue.id") })
		share(func() { v.eventField(e, "subject", "Matches", e.subject, "Any value") })
	})
	ui.Show(func() bool { return len(h.conditions.Get()) > 0 }, func() {
		v.editorHint("All conditions must match. Use dotted JSON paths.")
	})
	ui.For(h.conditions.Get, func(c *draftCondition) string { return c.id }, func(c *draftCondition) {
		key := e.key + "-where-" + c.id
		fieldRow(func() {
			share(func() { v.input(key+"-path", c.path.Signal, theme.SizeSM, "JSON path", "issue.state") })
			fixed(92, func() {
				v.valueSelect(key+"-op", c.op.Signal, webhookOperators, func(op string) string { return op })
			})
			v.removeRuleButton(key+"-remove", "Remove condition", func() {
				where := h.conditions.Peek()
				i := slices.Index(where, c)
				h.conditions.Set(append(where[:i:i], where[i+1:]...))
			})
		})
		ui.Show(c.takesValue, func() {
			ui.DynamicOn(func() bool { return c.op.Get() == "in" }, func(list bool) {
				hint := "Value"
				if list {
					hint = "Comma-separated values"
				}
				v.input(key+"-value", c.match.Signal, theme.SizeSM, "Condition value", hint)
			})
		})
	})
	uikit.Button("Add condition", p, uikit.ButtonProps{
		Icon: icons.Plus, Size: theme.SizeSM, Variant: uikit.BtnGhost,
		Disabled: func() bool { return d.Submitting.Get() || len(h.conditions.Get()) >= 10 },
	}).Key(e.key + "-where-add").Style(style.Width(style.Fill)).OnClick(func() {
		h.conditions.Set(append(h.conditions.Peek(), h.newCondition(webhookCondition{Op: "="})))
	})
}
