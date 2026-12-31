package bots

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type Schedule struct {
	BotID, Name, Prompt, At string
	Repeat                  int
}

func (s Schedule) rule() string {
	t, err := time.Parse("15:04", strings.TrimSpace(s.At))
	if err != nil {
		return ""
	}
	frequency := "DAILY"
	if s.Repeat == 1 {
		frequency = "WEEKLY;BYDAY=MO,TU,WE,TH,FR"
	}
	return fmt.Sprintf("FREQ=%s;BYHOUR=%d;BYMINUTE=%d", frequency, t.Hour(), t.Minute())
}

func (s Schedule) ready() bool {
	return strings.TrimSpace(s.Name) != "" && strings.TrimSpace(s.Prompt) != "" && s.rule() != ""
}

// draftSchedule starts a task for the bot, unless one is being written.
func (v *view) draftSchedule() {
	if v.s.Schedule.BotID != v.botID {
		v.s.Schedule = Schedule{BotID: v.botID, At: "09:00"}
	}
}

// schedules is the page of the bot's automations and their prechecks.
func (v *view) schedules() {
	s := v.s
	name := rx.Derive(func() string { return v.bot().Name })
	automations := rx.DeriveDeep(func() []Automation { return slices.Clone(v.detail().Automations) })
	scrollPage(func() {
		ui.DynamicOn(name.Get, func(name string) {
			uikit.SectionGroup("Automations", "Schedules and event triggers for "+name+".", v.p, func() {
				ui.ForStore(automations, func(a Automation) string { return a.ID }, func(row *ui.Store[Automation]) {
					ui.DynamicOn(row.Get, func(a Automation) {
						uikit.SettingRow(a.Name, automationDetail(a), nil, v.p, func() { v.automationActions(row.Get) })
					})
				})
				ui.Show(v.read(func() bool { return s.Schedule.BotID == v.botID }), func() { v.scheduleForm(name) }, func() {
					ui.Row().Style(style.Wrap(true), style.Gap(theme.Space1)).Children(func() {
						v.action("add-task", "+ Schedule a task", nil, v.draftSchedule)
						if v.cb.OnNewAutomation != nil {
							v.action("bot-new-auto", "Advanced schedule…", nil, func() { v.cb.OnNewAutomation(v.bot()) })
						}
						if v.cb.OnManageAutomations != nil {
							v.action("bot-all-autos", "View in Automations", nil, func() { v.cb.OnManageAutomations(v.bot(), "") })
						}
					})
				})
			})
		})
		ui.Show(func() bool { return len(automations.Get()) > 0 }, func() {
			ui.Show(v.read(func() bool { return !s.BotIsDesktop(v.bot()) }), func() { v.panelNote(NoDesktopNote) })
			uikit.SectionGroup("Prechecks", "A precheck is a shell command that runs as you before an automation starts, outside any agent's permission mode. GOrca asks you to confirm it.", v.p, func() {
				type row struct{ id, name string }
				rows := rx.DeriveDeep(func() []row {
					var rows []row
					for _, a := range automations.Get() {
						rows = append(rows, row{a.ID, a.Name})
					}
					return rows
				})
				ui.For(rows, func(r row) string { return r.id }, func(r row) { v.precheckRow(r.id, r.name) })
			})
		})
	})
}

func (v *view) scheduleForm(bot string) {
	draft := &v.s.Schedule
	busy := v.busy("schedule")
	text := func(label, hint string, value *string, focus bool) {
		v.input(func() string { return *value }, func(x string) { *value = x }, uikit.InputProps{Label: label, Placeholder: hint, AutoFocus: focus})
	}
	text("Task name", "Task name", &draft.Name, true)
	text("Instructions", "What should "+bot+" do in its home chat?", &draft.Prompt, false)
	uikit.SettingRow("Local time", "Use 24-hour time, for example 09:00.", nil, v.p, func() {
		repeat, changed := control(v, func() int { return draft.Repeat }, func(i int) { draft.Repeat = i })
		uikit.Segmented(repeat, []string{"Daily", "Weekdays"}, v.p, uikit.SegmentedProps{Size: theme.SizeSM, OnChange: changed}).Key("repeat")
		v.input(func() string { return draft.At }, func(at string) { draft.At = at }, uikit.InputProps{
			Label: "Local time", Width: 88, Invalid: v.read(func() bool { return draft.rule() == "" }),
		}).Key("at")
	})
	ui.Row().Style(style.Gap(8)).Children(func() {
		uikit.Button("Schedule", v.p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Disabled: func() bool { return busy() || !draft.ready() }}).
			Key("schedule").OnClick(func() {
			v.change(func() { v.cb.OnSchedule(v.bot(), draft.Name, draft.Prompt, draft.rule()) })
		})
		v.action("cancel-task", "Cancel", busy, func() { *draft = Schedule{} })
	})
}

// automation follows one of the bot's automations. One that is gone keeps its last look.
func (v *view) automation(id string) func() Automation {
	last := Automation{ID: id}
	return rx.Derive(func() Automation {
		if a := findAutomation(v.detail(), id); a != nil {
			last = *a
		}
		return last
	}).Get
}

func (v *view) precheckRow(id, name string) {
	s, automation := v.s, v.automation(id)
	draft := v.read(func() string {
		if draft, ok := s.PrecheckDrafts[id]; ok {
			return draft
		}
		return automation().Precheck
	})
	uikit.SettingRow(name, "", nil, v.p, func() {
		ui.Box().Style(style.Width(280)).Children(func() {
			v.input(draft, func(text string) { s.PrecheckDrafts[id] = text }, uikit.InputProps{Placeholder: "No precheck", Label: "Precheck for " + name}).Key("precheck-" + id)
		})
		key := "precheck-set-" + id
		uikit.Button("Set", v.p, uikit.ButtonProps{Size: theme.SizeSM, Loading: v.busy(key), Disabled: v.read(func() bool { return !s.BotIsDesktop(v.bot()) || draft() == automation().Precheck })}).
			Key(key).OnClick(func() {
			if v.cb.OnSetPrecheck != nil {
				v.change(func() {
					s.Busy[key] = true
					v.cb.OnSetPrecheck(v.bot(), automation(), draft())
				})
			}
		})
	})
}

func automationDetail(a Automation) string {
	detail := "Paused"
	if a.Enabled {
		detail = "Active"
		if a.NextRunAt > 0 {
			detail = "Next run · " + time.UnixMilli(a.NextRunAt).Format("Mon 2 Jan, 15:04")
		}
	}
	return detail
}

// automationActions runs, pauses or deletes an automation, which deleting asks about first.
func (v *view) automationActions(a func() Automation) {
	s, cb := v.s, v.cb
	id := ui.Untrack(a).ID
	busy := v.busy(id)
	ui.Show(v.read(func() bool { return s.Confirm == id }), func() {
		v.action("keep-"+id, "Cancel", busy, func() { s.Confirm = "" })
		v.action("delete-"+id, "Confirm delete", busy, func() {
			cb.OnAutomation(v.bot(), a(), "delete")
			s.Confirm = ""
		})
	}, func() {
		if cb.OnManageAutomations != nil {
			v.action("history-"+id, "Details", nil, func() { cb.OnManageAutomations(v.bot(), id) })
		}
		v.action("run-"+id, "Run now", func() bool { return busy() || v.bot().Paused }, func() { cb.OnAutomation(v.bot(), a(), "runNow") })
		v.action("toggle-"+id, func() string { return choose(a().Enabled, "Pause", "Resume") }, busy, func() { cb.OnAutomation(v.bot(), a(), "update") })
		v.action("remove-"+id, "Delete…", busy, func() { s.Confirm = id })
	})
}
