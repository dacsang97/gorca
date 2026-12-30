package chatpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// firstScreen is a new bot's Home while Orca's kickoff turn runs: from the kickoff until the bot
// says something or the owner writes.
type firstScreen struct {
	// failed: the turn ended without the bot's words. started: the agent answered at all (words,
	// a tool, reasoning), so it is up. problem is the latest warning or error line in the turn.
	failed, started bool
	problem         string
}

// kickoffScreen reads the latest kickoff in rows (Try again sends another), or reports there is no
// first screen to show.
func kickoffScreen(rows []*orcarpc.ChatItem, working bool) (firstScreen, bool) {
	at := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if botCreated(&rows[i].Body) {
			at = i
			break
		}
	}
	if at < 0 {
		return firstScreen{}, false
	}
	var fs firstScreen
	for _, it := range rows[at+1:] {
		body := &it.Body
		switch {
		case body.Kind == "automation-run-not-started", body.Kind == "message" && body.Role == "user":
			return firstScreen{}, false
		case body.Kind == "message" && body.Role == "assistant":
			if hasWords(body) {
				return firstScreen{}, false
			}
			fs.started = true
		case body.Kind == "status" && (body.Tone == "error" || body.Tone == "warning"):
			fs.problem = strings.TrimSpace(body.Text)
		case body.Kind == "status" || body.Kind == "turn":
		default:
			fs.started = true
		}
	}
	fs.failed = !working
	return fs, true
}

func hasWords(body *orcarpc.ChatBody) bool {
	for _, b := range body.Blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			return true
		}
	}
	return strings.TrimSpace(body.Text) != ""
}

// setup is how far each step of a new bot is.
func (fs firstScreen) setup() (start, reply string) {
	switch {
	case fs.started && fs.failed:
		return "done", "failed"
	case fs.started:
		return "done", "running"
	case fs.failed:
		return "failed", "pending"
	}
	return "running", "pending"
}

// renderFirstScreen shows who the new bot is and its setup, step by step: created, its agent
// starting, its first message; once the turn fails, why and Try again.
func (v *view) renderFirstScreen(screen *ui.Memo[firstScreen]) {
	s, p := v.s, v.p
	agent := follow(s, func() string { return s.agentLabel(s.f.agentID) })
	failed := ui.NewMemo(func() bool { return screen.Get().failed })
	picture := v.picture()
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20, 16), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		ui.Column().Style(style.Width(384), style.MaxWidth(384), style.Gap(16)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(picture.Get, func(pic *ui.Bitmap) {
					if pic != nil {
						ui.Image(pic).Style(style.Width(56), style.Height(56), style.Opacity(0.85), style.When(failed, style.Opacity(1)))
					}
				})
				ui.Text(v.bot).Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.TextAlign(style.Center))
				ui.Text(func() string {
					if failed.Get() {
						return "Couldn’t finish setting up"
					}
					return "Your new bot · runs your " + agent.Get()
				}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.TextAlign(style.Center)).Role(ui.RoleStatus)
			})
			ui.Column().Style(style.Width(style.Fill), style.Radius(theme.RadiusLG), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Background(p.BgSurface), style.Padding(8, 12)).Children(func() {
				start := ui.NewMemo(func() string { at, _ := screen.Get().setup(); return at })
				reply := ui.NewMemo(func() string { _, at := screen.Get().setup(); return at })
				problem := func(state *ui.Memo[string]) func() string {
					return func() string { return problemFor(state.Get(), screen.Get().problem) }
				}
				setupStep(func() string { return "Create bot" }, func() string { return "done" }, func() string { return "" }, p)
				setupStep(func() string { return "Start " + agent.Get() }, start.Get, problem(start), p)
				setupStep(func() string { return "First message" }, reply.Get, problem(reply), p)
				if v.cb.OnRetryKickoff == nil {
					return
				}
				ui.Show(failed, func() {
					theme.HDivider(p.BorderSubtle)
					ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Padding(8, 0, 0, 0)).Children(func() {
						uikit.Button("Try again", p, uikit.ButtonProps{Icon: icons.RotateCcw}).OnClick(func() { v.cb.OnRetryKickoff(s.SessionID) })
					})
				})
			})
		})
	})
}

// problemFor puts the turn's latest problem line under the step it holds up.
func problemFor(state, problem string) string {
	if state == "failed" || state == "running" {
		return problem
	}
	return ""
}

func setupStep(label, state, detail func() string, p theme.Palette) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(2), style.Padding(4, 0, 4, 0)).Children(func() {
		ui.DynamicOn(state, func(state string) {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
				ink := p.TextPrimary
				switch state {
				case "running":
					uikit.Spinner(14, p.TextMuted)
				case "done":
					ui.Icon(icons.Check).Style(style.Width(14), style.Height(14), style.TextColor(p.Success))
				case "failed":
					ink = p.Danger
					ui.Icon(icons.CircleX).Style(style.Width(14), style.Height(14), style.TextColor(p.Danger))
				default:
					ink = p.TextMuted
					ui.Box().Style(style.Width(12), style.Height(12), style.Margin(1), style.Radius(6), style.BorderWidth(1.5), style.BorderColor(p.TextMuted))
				}
				ui.Text(label).Style(style.FontSize(theme.FontBase), style.TextColor(ink), style.Grow(1), style.MinWidth(0))
			})
		})
		ui.Show(func() bool { return detail() != "" }, func() {
			ui.Text(detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Padding(0, 0, 0, 22))
		})
	})
}
