package chatpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
		case body.Kind == "message" && body.Role == "user":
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

// renderFirstScreen shows who the new bot is and its setup, step by step: created, its agent
// starting, its first message; once the turn fails, why and Try again.
func renderFirstScreen(c *ui.Context, s *SessionState, fs firstScreen, cb Callbacks) {
	p := cb.Palette
	agent := s.agentLabel(s.f.agentID)
	ui.Column(c.Key("bot-first-screen")).Fill().Padding(20, 16).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Column(c).Width(384).MaxWidth(384).Gap(16).Children(func() {
			ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if cb.BotPicture != nil {
					face := ui.Image(c, cb.BotPicture).Size(56, 56)
					if !fs.failed {
						face.Opacity(0.85)
					}
				}
				ui.Text(c, cb.BotName).FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).
					TextColor(p.TextPrimary).TextAlign(ui.Center)
				sub := "Your new bot · runs your " + agent
				if fs.failed {
					sub = "Couldn’t finish setting up"
				}
				ui.Text(c, sub).FontSize(theme.FontSM).TextColor(p.TextMuted).TextAlign(ui.Center).Role(ui.RoleStatus)
			})
			start, reply := "running", "pending"
			switch {
			case fs.started && fs.failed:
				start, reply = "done", "failed"
			case fs.started:
				start, reply = "done", "running"
			case fs.failed:
				start = "failed"
			}
			ui.Column(c).FillWidth().Radius(theme.RadiusLG).Border(1, p.BorderSubtle).Background(p.BgSurface).
				Padding(8, 12).Children(func() {
				setupStep(c, "Create bot", "done", "", p)
				setupStep(c, "Start "+agent, start, problemFor(start, fs.problem), p)
				setupStep(c, "First message", reply, problemFor(reply, fs.problem), p)
				if fs.failed && cb.OnRetryKickoff != nil {
					theme.HDivider(c, p.BorderSubtle)
					ui.Row(c).FillWidth().Justify(ui.End).PaddingTop(8).Children(func() {
						if uikit.Button(c.Key("retry-kickoff"), "Try again", p, uikit.ButtonProps{Icon: icons.RotateCcw}).Clicked() {
							cb.OnRetryKickoff(s.SessionID)
						}
					})
				}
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

func setupStep(c *ui.Context, label, state, detail string, p theme.Palette) {
	ui.Column(c).FillWidth().Gap(2).PaddingY(4).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ink := p.TextPrimary
			switch state {
			case "running":
				uikit.Spinner(c, 14, p.TextMuted)
			case "done":
				ui.Icon(c, icons.Check).Size(14, 14).TextColor(p.Success)
			case "failed":
				ink = p.Danger
				ui.Icon(c, icons.CircleX).Size(14, 14).TextColor(p.Danger)
			default:
				ink = p.TextMuted
				ui.Box(c).Size(12, 12).Margin(1).Radius(6).Border(1.5, p.TextMuted)
			}
			ui.Text(c, label).FontSize(theme.FontBase).TextColor(ink).Grow(1).MinWidth(0)
		})
		if detail != "" {
			ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).PaddingLeft(22)
		}
	})
}
