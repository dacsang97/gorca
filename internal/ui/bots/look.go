package bots

// Look around in the bot's panel and settings: what it is doing (off, looking, failed, not
// available for this agent), when it last looked and when it will next, and what to do about it.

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

// Kinds of what Look around shows for a bot.
const (
	lookUnavailable = "unavailable" // its agent cannot look
	lookUnread      = "unread"      // orcad's answer could not be read
	lookOff         = "off"
	lookRunning     = "running"
	lookFailed      = "failed"
	lookIdle        = "idle"
)

// lookView is the line (and the note under it) Look around shows for a bot.
type lookView struct {
	Kind, Detail, Note string
}

func agentLabel(agent string) string {
	if i := slices.Index(agents, agent); i >= 0 {
		return agentNames[i]
	}
	return agent
}

// lookWhen says when, for a time of the same day by its clock, else with the day.
func lookWhen(ms int64, now time.Time) string {
	t := time.UnixMilli(ms).In(now.Location())
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan, 15:04")
}

func lookDuration(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Second:
		return "under a second"
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	}
	return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
}

// lookViewOf decides what Look around shows: suggestions is how many are listed.
func lookViewOf(b Bot, l LookState, suggestions int, now time.Time) lookView {
	switch {
	case b.LookUnavailable:
		why := b.LookWhy
		if why == "" {
			why = "Look around isn’t available for this agent yet."
		}
		return lookView{lookUnavailable, "Not available for " + agentLabel(b.Agent), why}
	case !b.LookAroundOn:
		note := l.Error
		if note == "" && b.LookNeedsTurningOn {
			note = "Saved as on in another profile or backup. Turn it on here to start."
		}
		return lookView{Kind: lookOff, Detail: "Off", Note: note}
	case l.Failed && !l.Read:
		return lookView{lookUnread, "Couldn’t load", "Look around’s status could not be read. It tries again soon."}
	case l.Running:
		return lookView{Kind: lookRunning, Detail: "Looking around…"}
	case l.Error != "":
		return lookView{lookFailed, "Last look failed", l.Error}
	}
	v := lookView{Kind: lookIdle, Note: l.Notice}
	if l.NextAt > 0 {
		v.Detail = "Next look " + lookWhen(l.NextAt, now)
	}
	if suggestions == 0 && l.Notice == "" {
		if l.LastLookedAt == 0 {
			v.Note = "First look: " + choose(l.NextAt > 0, lookWhen(l.NextAt, now), "when its next slot comes") + "."
		} else {
			v.Note = "Nothing to suggest. Last looked " + lookWhen(l.LastLookedAt, now) + "."
		}
	}
	return v
}

// lookModel is lookViewOf for the open bot, kept up to date.
func (v *view) lookModel() func() lookView {
	return rx.Derive(func() lookView {
		return lookViewOf(v.bot(), v.detail().Look, len(v.detail().Suggestions), time.Now())
	}).Get
}

// lookRunning is whether the bot's look is under way: its buttons wait for it.
func (v *view) lookRunningNow() bool {
	return v.detail().Look.Running
}

// lookSection is the bot's Look around and Up next in the panel.
func (v *view) lookSection(suggestions *ui.Memo[[]Suggestion]) {
	p, d, cb := v.p, &v.s.Panel, v.cb
	model := v.lookModel()
	theme.HDivider(p.BorderSubtle)
	v.panelSection("Up next", func() int { return len(suggestions.Get()) }, func() {
		ui.Show(func() bool {
			return model().Kind == lookIdle || model().Kind == lookFailed || model().Kind == lookRunning
		}, func() {
			v.lookNowIcon()
		})
	}, func() {
		ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
			ui.Column().Style(grow).Children(func() {
				v.panelRow("look-around", func() string { return "Look around" }, func() string { return model().Detail }, icons.Search, v.openPreferences("Look around"))
			})
			ui.Show(func() bool { return model().Kind == lookRunning }, func() { uikit.Spinner(12, p.TextMuted) })
			ui.Show(func() bool { return model().Kind == lookOff && cb.OnLookAround != nil }, func() {
				v.action("look-turn-on", "Turn on", nil, func() { cb.OnLookAround(v.bot(), true) })
			})
			ui.Show(func() bool { return model().Kind == lookUnavailable && v.bot().LookAroundOn && cb.OnLookAround != nil }, func() {
				v.action("look-turn-off", "Turn off", nil, func() { cb.OnLookAround(v.bot(), false) })
			})
			ui.Show(func() bool { return model().Kind == lookFailed && cb.OnLookNow != nil }, func() {
				v.action("look-retry", "Look now", nil, func() { cb.OnLookNow(v.bot()) })
			})
		})
		ui.Show(func() bool { return model().Note != "" }, func() { v.panelNote(func() string { return model().Note }) })
		ui.ForStore(suggestions, func(x Suggestion) string { return x.ID }, func(x *ui.Store[Suggestion]) {
			id := x.Peek().ID
			v.panelRow("suggestion-"+id, func() string { return x.Get().Title }, func() string { return x.Get().Why }, icons.Sparkles, func() { d.suggestion = id })
		})
	})
}

// lookNowWaits: Look now waits while a look is under way, while the bot is paused (a paused bot
// does not look) and while the call is out. The panel and Settings share it.
func (v *view) lookNowWaits() bool {
	return v.bot().Paused || v.lookRunningNow() || v.busy("look-now")()
}

// lookNowIcon asks for a look at once.
func (v *view) lookNowIcon() {
	cb := v.cb
	ui.Show(func() bool { return cb.OnLookNow != nil }, func() {
		title := func() string {
			if v.lookRunningNow() {
				return "Looking around"
			}
			return "Look around now"
		}
		uikit.ActionIcon(icons.Refresh, v.p, uikit.ActionIconProps{TitleFunc: title, Tooltip: "Look around now", BoxSize: theme.ControlSM, GlyphSize: 15, Disabled: v.lookNowWaits}).
			Key("look-around-now").OnClick(func() {
			if !v.lookNowWaits() {
				v.change(func() { cb.OnLookNow(v.bot()) })
			}
		})
	})
}

// lookInfoLines are what the Look around page says of the bot's last look.
func lookInfoLines(b Bot, l LookState, suggestions int, now time.Time) []string {
	if !b.LookAroundOn || b.LookUnavailable {
		return nil
	}
	var lines []string
	switch {
	case l.Running:
		lines = append(lines, "Looking around now.")
	case l.LastLookedAt > 0:
		line := "Last looked " + lookWhen(l.LastLookedAt, now)
		if l.TookMs > 0 {
			line += ", took " + lookDuration(l.TookMs)
		}
		lines = append(lines, line+fmt.Sprintf(" · %d %s listed.", suggestions, choose(suggestions == 1, "suggestion", "suggestions")))
	default:
		lines = append(lines, "No look yet.")
	}
	if l.NextAt > 0 && !l.Running {
		lines = append(lines, "Next look "+lookWhen(l.NextAt, now)+".")
	}
	if l.Notice != "" && !l.Running {
		lines = append(lines, l.Notice)
	}
	return lines
}

// lookHours says when a frequency looks, in Orca's words.
func lookHours(id string) string {
	switch id {
	case "every-4h":
		return "Every 4 hours, 8 AM to 8 PM"
	case "every-2h":
		return "Every 2 hours, 8 AM to 8 PM"
	case "twice-daily":
		return "Twice a day, 8 AM and 1 PM"
	case "mornings":
		return "Every morning at 8 AM"
	}
	return ""
}

// lookPageText joins lines for one note.
func lookPageText(lines []string) string { return strings.Join(lines, " ") }
