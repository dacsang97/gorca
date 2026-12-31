package bots

import (
	"fmt"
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
	ago := newClock()
	filter := ui.NewSignal(0)
	items := v.itemsByAutomation()
	automations := rx.DeriveDeep(func() []Automation {
		all := v.detail().Automations
		mode := filter.Get()
		if mode == 0 {
			return slices.Clone(all)
		}
		var shown []Automation
		for _, a := range all {
			if (mode == 1 && a.Scheduled) || (mode == 2 && !a.Wait && a.Events != "") ||
				(mode == 3 && a.Wait) || (mode == 4 && (!a.Enabled || v.bot().Paused)) {
				shown = append(shown, a)
			}
		}
		return shown
	})
	scrollPage(func() {
		ui.DynamicOn(name.Get, func(name string) {
			v.scheduledRoutines(ago)
			uikit.SectionGroup("Upcoming", "Schedules, events and one-time waits for "+name+".", v.p, func() {
				ui.Show(func() bool { return len(v.detail().Automations) > 0 || filter.Get() != 0 }, func() {
					ui.Box().Style(style.Padding(8, 12)).Children(func() {
						uikit.Segmented(filter, []string{"All", "Schedules", "Events", "Waits", "Paused"}, v.p,
							uikit.SegmentedProps{Size: theme.SizeSM, LabelPrefix: "Show ", OnChange: func(int) { v.change(func() { s.Confirm = "" }) }}).Key("upcoming-filter")
					})
				})
				ui.Show(func() bool { return len(automations.Get()) == 0 }, func() {
					ui.Text(func() string {
						if filter.Get() != 0 {
							return "No matching automations."
						}
						return "Add a task or ask " + name + " to wait for an event."
					}).Style(style.Padding(12, 16), v.small(v.p.TextMuted))
				})
				ui.ForStore(automations, func(a Automation) string { return a.ID }, func(row *ui.Store[Automation]) {
					theme.HDivider(v.p.BorderSubtle)
					ui.Column().Style(fill, style.Padding(12, 16), style.Gap(theme.Space1)).Children(func() {
						ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.DynamicOn(func() *ui.SVG { return row.Get().icon() }, func(icon *ui.SVG) {
								ui.Icon(icon).Style(square(15), style.TextColor(v.p.TextSecondary))
							})
							ui.Text(func() string { return row.Get().Name }).Style(grow, semibold, style.FontSize(theme.FontMD), style.TextColor(v.p.TextPrimary))
						})
						v.automationFacts(row.Get, ago)
						ui.Row().Style(fill, style.Wrap(true), style.Gap(theme.Space1)).Children(func() { v.automationActions(row.Get, items) })
					})
				})
				theme.HDivider(v.p.BorderSubtle)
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
		ui.Show(func() bool { return slices.ContainsFunc(automations.Get(), func(a Automation) bool { return !a.Wait }) }, func() {
			ui.Show(v.read(func() bool { return !s.BotIsDesktop(v.bot()) }), func() { v.panelNote(NoDesktopNote) })
			uikit.SectionGroup("Prechecks", "A precheck is a shell command that runs as you before an automation starts, outside any agent's permission mode. GOrca asks you to confirm it.", v.p, func() {
				type row struct{ id, name string }
				rows := rx.DeriveDeep(func() []row {
					var rows []row
					for _, a := range automations.Get() {
						if !a.Wait {
							rows = append(rows, row{a.ID, a.Name})
						}
					}
					return rows
				})
				ui.For(rows, func(r row) string { return r.id }, func(r row) { v.precheckRow(r.id, r.name) })
			})
		})
	})
}

func (v *view) scheduledRoutines(ago clock) {
	if v.cb.OnTidyUp == nil && v.cb.OnLookAround == nil {
		return
	}
	uikit.SectionGroup("Routines", "", v.p, func() {
		if v.cb.OnTidyUp != nil {
			uikit.SettingRow("Memory upkeep", func() string {
				b := v.bot()
				if !b.TidyUpOn {
					return "Off"
				}
				if b.Paused {
					return "Bot paused"
				}
				return choose(b.TidyEvery == "week", "Weekly", "Nightly") + " at " + b.TidyAt
			}, icons.Clock, v.p, func() {
				v.action("upkeep-settings", "Settings", nil, func() { v.s.ShowSettings(v.bot(), "Memory upkeep") })
				v.upkeepSwitch()()
			})
		}
		if v.cb.OnLookAround != nil {
			ui.Show(func() bool { return !v.bot().LookUnavailable || v.bot().LookAroundOn }, func() {
				uikit.SettingRow("Look around", func() string {
					ago.track()
					b := v.bot()
					if b.Paused && b.LookAroundOn {
						return "Bot paused"
					}
					return lookViewOf(b, v.detail().Look, len(v.detail().Suggestions), time.Now()).Detail
				}, icons.Search, v.p, func() {
					v.action("look-settings", "Settings", nil, func() { v.s.ShowSettings(v.bot(), "Look around") })
					v.lookSwitch()()
				})
			})
		}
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

func (a Automation) icon() *ui.SVG {
	if a.Wait {
		return icons.Clock
	}
	if !a.Scheduled && a.Events != "" {
		return icons.Zap
	}
	return icons.CalendarClock
}

func upcomingTime(ms int64, now time.Time) string {
	at := time.UnixMilli(ms).In(now.Location())
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case !at.Before(day) && at.Before(day.AddDate(0, 0, 1)):
		return "today at " + at.Format("15:04")
	case !at.Before(day) && at.Before(day.AddDate(0, 0, 2)):
		return "tomorrow at " + at.Format("15:04")
	case !at.Before(day) && at.Before(day.AddDate(0, 0, 7)):
		return at.Format("Mon at 15:04")
	case at.Year() != now.Year():
		return at.Format("2 Jan 2006, 15:04")
	default:
		return at.Format("Mon 2 Jan, 15:04")
	}
}

func (a Automation) detail(paused bool, now time.Time) string {
	var facts []string
	if !a.Enabled {
		facts = append(facts, "Paused")
	} else if paused {
		facts = append(facts, "Bot paused")
	}
	if a.Wait {
		deadline := "No deadline"
		if a.Deadline > 0 {
			deadline = "Until " + upcomingTime(a.Deadline, now)
		}
		facts = append(facts, "Wait", deadline)
	} else if a.Enabled && !paused && a.NextRunAt > 0 {
		next := "Due now"
		if a.NextRunAt > now.UnixMilli() {
			next = "Next " + upcomingTime(a.NextRunAt, now)
		}
		facts = append(facts, next)
	}
	if a.When != "" {
		facts = append(facts, a.When)
	}
	if a.Events != "" {
		facts = append(facts, a.Events)
	}
	if len(facts) == 0 {
		return "Active"
	}
	return strings.Join(facts, " · ")
}

func (v *view) automationFacts(get func() Automation, ago clock) {
	ui.Text(func() string {
		ago.track()
		return get().detail(v.bot().Paused, time.Now())
	}).Style(fill, v.small(v.p.TextSecondary), style.FontFeatures("tnum"))
	ui.Show(func() bool { return get().Outcome != "" || get().LastRunAt > 0 }, func() {
		ui.Row().Style(fill, style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.Text(func() string {
				ago.track()
				a := get()
				label := choose(a.Running, "Started", "Last run")
				if a.LastRunAt > 0 {
					label += " " + upcomingTime(a.LastRunAt, time.Now())
				}
				return label
			}).Style(v.small(v.p.TextMuted))
			ui.DynamicOn(func() uikit.Tone { return get().OutcomeTone }, func(tone uikit.Tone) {
				ui.Show(func() bool { return get().Outcome != "" }, func() {
					uikit.StatusBadge(func() string { return get().Outcome }, tone, v.p)
				})
			})
		})
	})
}

// Item links are owned by the bot. Never resolve a number against another bot's list.
func (v *view) itemsByAutomation() *ui.Memo[map[string][]int] {
	return rx.DeriveDeep(func() map[string][]int {
		var index map[string][]int
		for _, item := range v.detail().Items {
			for _, l := range item.Links {
				if l.Kind != "automation" || l.Ref == "" {
					continue
				}
				if index == nil {
					index = make(map[string][]int)
				}
				numbers := index[l.Ref]
				if len(numbers) == 0 || numbers[len(numbers)-1] != item.Number {
					index[l.Ref] = append(numbers, item.Number)
				}
			}
		}
		return index
	})
}

func (v *view) automationItems(id string, items *ui.Memo[map[string][]int]) {
	linked := rx.DeriveDeep(func() []int { return items.Get()[id] })
	ui.For(linked, func(n int) int { return n }, func(n int) {
		v.action(fmt.Sprintf("linked-%s-%d", id, n), fmt.Sprintf("Item #%d", n), nil, func() {
			if it := findItem(v.detail(), n); it != nil {
				d := &v.s.Panel
				d.home()
				d.Hidden, d.tab = false, panelHome
				v.openItemDetail(*it)
			}
		})
	})
}

// automationActions runs, pauses or deletes an automation, which deleting asks about first.
func (v *view) automationActions(a func() Automation, items *ui.Memo[map[string][]int]) {
	s, cb := v.s, v.cb
	id := ui.Untrack(a).ID
	busy := v.busy(id)
	ui.Show(v.read(func() bool { return s.Confirm == id }), func() {
		v.action("keep-"+id, func() string { return choose(a().Wait, "Keep waiting", "Cancel") }, busy, func() { s.Confirm = "" })
		v.action("delete-"+id, func() string { return choose(a().Wait, "Confirm cancel", "Confirm delete") }, busy, func() {
			cb.OnAutomation(v.bot(), a(), "delete")
			s.Confirm = ""
		})
	}, func() {
		if cb.OnManageAutomations != nil {
			v.action("history-"+id, "Details", nil, func() { cb.OnManageAutomations(v.bot(), id) })
		}
		if cb.OnOpenRun != nil {
			ui.Show(func() bool { return a().LastRunID != "" }, func() {
				v.action("open-run-"+id, "Open run", nil, func() { auto := a(); cb.OnOpenRun(v.bot(), auto, auto.LastRunID) })
			})
		}
		v.automationItems(id, items)
		ui.Show(func() bool { return a().Wait }, func() {
			v.action("remove-"+id, "Cancel wait…", busy, func() { s.Confirm = id })
		}, func() {
			if cb.OnEditAutomation != nil {
				v.action("edit-"+id, "Edit", busy, func() { cb.OnEditAutomation(v.bot(), a()) })
			}
			v.action("run-"+id, "Run now", func() bool { return busy() || v.bot().Paused || a().Running }, func() { cb.OnAutomation(v.bot(), a(), "runNow") })
			v.action("toggle-"+id, func() string { return choose(a().Enabled, "Pause", "Resume") }, busy, func() { cb.OnAutomation(v.bot(), a(), "update") })
			v.action("remove-"+id, "Delete…", busy, func() { s.Confirm = id })
		})
	})
}
