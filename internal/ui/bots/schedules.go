package bots

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

func renderSchedules(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	page(c, func() {
		uikit.SectionGroup(c, "Automations", "Tasks that run for "+b.Name+" on this computer.", p, func() {
			for _, a := range s.Detail(b.ID).Automations {
				uikit.SettingRow(c, a.Name, automationDetail(a), nil, p, func() {
					automationActions(c, s, b, a, p, cb)
				})
			}
			if s.Schedule.BotID != b.ID {
				if action(c, "add-task", "+ Schedule a task", p, false) {
					s.Schedule = Schedule{BotID: b.ID, At: "09:00"}
				}
				return
			}
			draft := &s.Schedule
			uikit.Input(c.Key("schedule-name"), &draft.Name, p, uikit.InputProps{Label: "Task name", Placeholder: "Task name", AutoFocus: true})
			uikit.Input(c.Key("schedule-prompt"), &draft.Prompt, p, uikit.InputProps{Label: "Instructions", Placeholder: "What should " + b.Name + " do in its home chat?"})
			uikit.SettingRow(c, "Local time", "Use 24-hour time, for example 09:00.", nil, p, func() {
				uikit.Segmented(c.Key("repeat"), &draft.Repeat, []string{"Daily", "Weekdays"}, p, uikit.SegmentedProps{Size: theme.SizeSM})
				uikit.Input(c.Key("at"), &draft.At, p, uikit.InputProps{Label: "Local time", Width: 88, Invalid: draft.rule() == ""})
			})
			ui.Row(c).Gap(8).Children(func() {
				disabled := s.Busy["schedule"] || strings.TrimSpace(draft.Name) == "" || strings.TrimSpace(draft.Prompt) == "" || draft.rule() == ""
				if uikit.Button(c.Key("schedule"), "Schedule", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Disabled: disabled}).Clicked() && !disabled {
					cb.OnSchedule(b, draft.Name, draft.Prompt, draft.rule())
				}
				if action(c, "cancel-task", "Cancel", p, s.Busy["schedule"]) {
					s.Schedule = Schedule{}
				}
			})
		})
		d := s.Detail(b.ID)
		if len(d.Automations) == 0 {
			return
		}
		noDesktop := !s.IsDesktop
		if noDesktop {
			panelNote(c, NoDesktopNote, p)
		}
		uikit.SectionGroup(c, "Prechecks", "A precheck is a shell command that runs as you before an automation starts, outside any agent's permission mode. GOrca asks you to confirm it.", p, func() {
			for _, a := range d.Automations {
				a := a
				draft, ok := s.PrecheckDrafts[a.ID]
				if !ok {
					draft = a.Precheck
				}
				uikit.SettingRow(c, a.Name, "", nil, p, func() {
					ui.Box(c).Width(280).Children(func() {
						uikit.Input(c.Key("precheck-"+a.ID), &draft, p, uikit.InputProps{Placeholder: "No precheck", Label: "Precheck for " + a.Name})
					})
					s.PrecheckDrafts[a.ID] = draft
					key := "precheck-set-" + a.ID
					if uikit.Button(c.Key(key), "Set", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.Busy[key], Disabled: draft == a.Precheck || noDesktop}).Clicked() && !noDesktop && cb.OnSetPrecheck != nil {
						s.Busy[key] = true
						cb.OnSetPrecheck(b, a, draft)
					}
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

func automationActions(c *ui.Context, s *State, b Bot, a Automation, p theme.Palette, cb Callbacks) {
	busy := s.Busy[a.ID]
	if s.Confirm == a.ID {
		if action(c, "keep-"+a.ID, "Cancel", p, busy) {
			s.Confirm = ""
		}
		if action(c, "delete-"+a.ID, "Confirm delete", p, busy) {
			cb.OnAutomation(a, "delete")
			s.Confirm = ""
		}
		return
	}
	if action(c, "run-"+a.ID, "Run now", p, busy || b.Paused) {
		cb.OnAutomation(a, "runNow")
	}
	toggle := "Resume"
	if a.Enabled {
		toggle = "Pause"
	}
	if action(c, "toggle-"+a.ID, toggle, p, busy) {
		cb.OnAutomation(a, "update")
	}
	if action(c, "remove-"+a.ID, "Delete…", p, busy) {
		s.Confirm = a.ID
	}
}
