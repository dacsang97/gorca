package chatpane

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// dangerWash and warningWash fill the banners of errors and warnings.
var (
	dangerWash = style.LightDark(
		theme.Mix(theme.Light.BgPanel, theme.Light.Danger, 0.08), theme.Mix(theme.Dark.BgPanel, theme.Dark.Danger, 0.08))
	warningWash = style.LightDark(
		theme.Mix(theme.Light.BgPanel, theme.Light.Warning, 0.08), theme.Mix(theme.Dark.BgPanel, theme.Dark.Warning, 0.08))
)

// leadGlyph is the icon before text that may wrap, moved down to sit on its
// first line. An icon centers itself in its row unless told where to be.
func leadGlyph(glyph *ui.SVG, size, down float32, ink style.Color) ui.Element {
	return ui.Icon(glyph).Style(style.Width(size), style.Height(size), style.Margin(down, 0, 0, 0), style.AlignSelf(style.Start), style.TextColor(ink), style.NoShrink(true))
}

// renderNotice shows a status row: a quiet line, or a banner for a warning
// or an error.
func renderNotice(tone, text func() string, p theme.Palette) {
	said := ui.NewMemo(func() string { return strings.TrimSpace(text()) })
	ui.Show(func() bool { return said.Get() != "" }, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 0)).Children(func() {
			ui.DynamicOn(tone, func(tone string) {
				glyph, ink, banner := icons.Info, p.TextMuted, true
				var fill, edge style.Color
				switch tone {
				case "error":
					glyph, ink, fill, edge = icons.CircleX, p.Danger, dangerWash, p.DangerBorder
				case "warning":
					glyph, ink, fill, edge = icons.TriangleAlert, p.Warning, warningWash, p.WarningBorder
				default:
					banner = false
				}
				row := ui.Row().Style(style.Width(style.Fill), style.Align(style.Start))
				words := style.Of(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
				if banner {
					row.Style(style.Gap(8), style.Padding(8, 11), style.Radius(theme.RadiusMD), style.Background(fill), style.BorderWidth(1), style.BorderColor(edge))
					words = style.Of(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary))
				} else {
					row.Style(style.Gap(rowGap))
				}
				row.Children(func() {
					leadGlyph(glyph, rowGlyph, 2, ink)
					ui.Text(said).Style(style.LineHeight(1.45), style.Grow(1), style.MinWidth(0), words).Selectable()
				})
			})
		})
	})
}

// switchesAgent reports the status row that marks where the chat changed agents.
func switchesAgent(body *orcarpc.ChatBody) bool {
	return body.Presentation == "harness-switched" && body.HarnessSwitch != nil
}

// renderSwitch shows the divider where the chat changed agents: the agent
// it left, faintly, then the one it runs since, and when.
func (r item) renderSwitch() {
	s, p := r.s, r.p
	side := func(agent, model string, ink style.Color, weight int) {
		name := follow(s, func() string {
			if model != "" {
				return model
			}
			return s.agentLabel(agent)
		})
		ui.Row().Style(style.Gap(theme.Space1), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
			icons.RenderAgent(agent, 12, ink)
			ui.Text(name).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(weight)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"))
		})
	}
	hairline := func() {
		ui.Box().Style(style.Grow(1), style.Basis(0), style.MinWidth(theme.Space3), style.Height(1), style.Background(p.BorderSubtle))
	}
	ui.DynamicOn(func() orcarpc.ChatHarnessSwitch {
		if sw := r.body().HarnessSwitch; sw != nil {
			return *sw
		}
		return orcarpc.ChatHarnessSwitch{}
	}, func(sw orcarpc.ChatHarnessSwitch) {
		label := follow(s, func() string {
			return "Switched from " + s.agentLabel(sw.FromAgent) + " to " + s.agentLabel(sw.ToAgent)
		})
		ui.Row().Style(style.Width(style.Fill), style.Padding(theme.Space2, 0, theme.Space2, 0), style.Gap(theme.Space3), style.Align(style.Center)).
			Role(ui.RoleSeparator).Label(label).Children(func() {
			hairline()
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
				side(sw.FromAgent, sw.FromModel, p.TextMuted, theme.WeightRegular)
				ui.Icon(icons.ArrowRight).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted), style.Opacity(0.6), style.NoShrink(true))
				side(sw.ToAgent, sw.ToModel, p.TextPrimary, theme.WeightMedium)
				r.renderCame("· ")
			})
			hairline()
		})
	})
}

// planTask is one line of a plan document.
type planTask struct {
	text string
	// state is 'x' for done, '~' for under way and ' ' for open.
	state byte
}

// parsePlan reads the checklist a plan row carries: `- [x]`, `- [~]` and
// `- [ ]` lines. A line without a box is an open task.
func parsePlan(doc string) []planTask {
	var tasks []planTask
	for line := range strings.SplitSeq(doc, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		task := planTask{text: line, state: ' '}
		rest := strings.TrimLeft(line, "-* ")
		if len(rest) >= 3 && rest[0] == '[' && rest[2] == ']' {
			switch rest[1] {
			case 'x', 'X':
				task.state = 'x'
			case '~':
				task.state = '~'
			}
			task.text = strings.TrimSpace(rest[3:])
		}
		tasks = append(tasks, task)
	}
	return tasks
}

// renderPlan shows the agent's tasks as a list in the chat's own column.
func (r item) renderPlan() {
	p := r.p
	tasks := func() []planTask { return r.s.derive(r.it.Get()).plan }
	ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 0), style.Gap(theme.Space1)).Children(func() {
		ui.Row().Style(style.MinHeight(theme.ControlXS), style.Gap(rowGap)).Children(func() {
			ui.Icon(icons.ChatPlan).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text("Tasks").Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary), style.SingleLine(true))
			ui.Text(func() string {
				all, done := tasks(), 0
				for _, t := range all {
					if t.state == 'x' {
						done++
					}
				}
				return fmt.Sprintf("%d/%d", done, len(all))
			}).Style(style.FontSize(theme.FontSM), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
		})
		eachIndexed(tasks, func(_ int, t planTask) {
			ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap), style.Align(style.Start)).Children(func() {
				glyph, ink, words := icons.ChatTaskOpen, p.TextMuted, style.TextColor(p.TextSecondary)
				switch t.state {
				case 'x':
					glyph = icons.CircleCheck
					words = style.Of(style.TextColor(p.TextMuted), style.Strikethrough(true))
				case '~':
					glyph, ink = icons.ChatTaskNow, p.TextPrimary
					words = style.Of(style.TextColor(p.TextPrimary), style.FontWeight(style.Weight(theme.WeightMedium)))
				}
				leadGlyph(glyph, rowGlyph, 2, ink)
				ui.Text(t.text).Style(style.FontSize(theme.FontBase), style.LineHeight(1.4), style.Grow(1), style.MinWidth(0), words)
			})
		})
	})
}

// formatDuration writes a turn's length as "12s", "1m 05s" or "1h 02m 05s".
func formatDuration(d time.Duration) string {
	sec := max(int(d/time.Second), 0)
	h, m, s := sec/3600, sec%3600/60, sec%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh %02dm %02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm %02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// turnLength is how long a finished turn took, if the row says.
func turnLength(body *orcarpc.ChatBody) (time.Duration, bool) {
	switch {
	case body.DurationMs > 0:
		return time.Duration(body.DurationMs) * time.Millisecond, true
	case body.StartedAt > 0 && body.CompletedAt >= body.StartedAt:
		return time.Duration(body.CompletedAt-body.StartedAt) * time.Millisecond, true
	}
	return 0, false
}

// turnLine is a turn's last line. A turn under way says what it waits on,
// with how long it has run; a settled one says how it ended, faintly.
type turnLine struct {
	glyph          *ui.SVG
	label          string
	live, spinning bool
	// since is when a turn that runs started, 0 when nothing tells.
	since int64
}

func (s *SessionState) turnLine(body *orcarpc.ChatBody) turnLine {
	length, timed := turnLength(body)
	after := func(label string) turnLine {
		if timed {
			label += " after " + formatDuration(length)
		}
		return turnLine{label: label}
	}
	switch {
	case body.State == "running" && s.f.working && s.tl.asking:
		return turnLine{glyph: icons.Clock, label: "Waiting for your answer", live: true}
	case body.State == "running" && s.f.working:
		return turnLine{label: "Working…", live: true, spinning: true, since: max(body.StartedAt, 0)}
	case body.State == "running" && s.f.link != linkLive:
		return turnLine{glyph: icons.Clock, label: "Waiting for the connection…", live: true}
	case body.State == "running":
		// The host works on nothing, so this turn was cut short.
		return turnLine{label: "Interrupted"}
	case body.Outcome == "failure":
		return after("Failed")
	case body.Outcome == "cancellation" || body.State == "interrupted":
		return after("Interrupted")
	case timed:
		return turnLine{label: "Worked for " + formatDuration(length)}
	}
	return turnLine{label: "Worked"}
}

func (r item) renderTurn() {
	s, p := r.s, r.p
	line := follow(s, func() turnLine { return s.turnLine(r.body()) })
	foldable := follow(s, func() bool { return s.tl.foldable[r.id] })
	open := follow(s, func() bool { return foldable.Get() && s.open(r.id, false) })
	label := func() string { return line.Get().label }
	tip := follow(s, func() string {
		if !foldable.Get() {
			return ""
		}
		if open.Get() {
			return "Hide turn details"
		}
		if sum := s.tl.foldCounts[r.id].summary(); sum != "" {
			return "Show " + sum
		}
		return "Show turn details"
	})
	bot := func() bool { return r.bot.Get() != "" }
	ui.Column().Style(style.Width(style.Fill), style.Padding(theme.Space1, 0, theme.Space2, 0),
		style.When(bot, style.Padding(9, 0, 9, 0))).Children(func() {
		ui.DynamicOn(foldable.Get, func(folds bool) {
			if !folds {
				ui.Row().Style(style.MinHeight(theme.ControlXS), style.Gap(rowGap)).Children(func() {
					ui.Show(func() bool { return line.Get().spinning }, func() { uikit.Spinner(rowGlyph, p.UrgencyWorking) })
					ui.DynamicOn(func() *ui.SVG { return line.Get().glyph }, func(glyph *ui.SVG) {
						if glyph != nil {
							ui.Icon(glyph).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
						}
					})
					ui.Text(label).Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true),
						style.When(func() bool { return line.Get().live }, style.TextColor(p.TextPrimary)))
					ui.DynamicOn(func() int64 { return line.Get().since }, func(since int64) {
						if since > 0 {
							renderElapsed(time.UnixMilli(since), p)
						}
					})
				})
				return
			}
			btn := rowLine(func() string {
				if open.Get() {
					return label() + ", hide details"
				}
				return label() + ", show details"
			}, true).Tooltip(tip.Get).OnClick(r.toggle)
			btn.Children(func() {
				ui.Row().Style(style.Gap(theme.Space1), style.Align(style.Center)).Children(func() {
					ui.Text(label).Style(style.FontSize(theme.FontBase), style.When(bot, style.FontSize(theme.FontMD)), style.FontFeatures("tnum"), style.SingleLine(true), style.NoShrink(true), rowInk(p.TextMuted, p.TextPrimary))
					chevron(open, p)
				})
			})
		})
	})
}

// renderElapsed counts the seconds since a turn started, for as long as it shows.
func renderElapsed(since time.Time, p theme.Palette) {
	c := ui.Current()
	ran := func() time.Duration { return max(c.Now().Sub(since), 0) }
	text := ui.NewSignal(formatDuration(ran()))
	var cancel, next func()
	next = func() {
		cancel = c.After(time.Second-ran()%time.Second, func() {
			text.Set(formatDuration(ran()))
			next()
		})
	}
	next()
	ui.OnCleanup(func() { cancel() })
	ui.Text(text).Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
}
