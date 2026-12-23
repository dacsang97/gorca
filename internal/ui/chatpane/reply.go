package chatpane

import (
	"regexp"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep the quote in the message so any Orca client can read the reply.
const (
	ownHead   = "> Replying to my earlier message:"
	agentHead = "> Replying to the earlier message from "
)

type replyTarget struct{ id, agent, excerpt string }

func (r *replyTarget) message(text string) string {
	if r == nil {
		return text
	}
	head := ownHead
	if r.agent != "" {
		head = agentHead + r.agent + ":"
	}
	var out strings.Builder
	out.WriteString(head)
	for _, line := range strings.Split(r.excerpt, "\n") {
		out.WriteString("\n>")
		if strings.TrimSpace(line) != "" {
			out.WriteString(" " + line)
		}
	}
	if text != "" {
		out.WriteString("\n\n" + text)
	}
	return out.String()
}

func splitReply(text string) (*replyTarget, string) {
	if !strings.HasPrefix(text, "> Replying to ") {
		return nil, text
	}
	head, rest, _ := strings.Cut(text, "\n")
	head = strings.TrimSuffix(head, "\r")
	r := &replyTarget{}
	if head != ownHead {
		if !strings.HasPrefix(head, agentHead) || !strings.HasSuffix(head, ":") || len(head) <= len(agentHead)+1 {
			return nil, text
		}
		r.agent = head[len(agentHead) : len(head)-1]
	}
	if !strings.HasPrefix(rest, ">") {
		return nil, text
	}
	var lines []string
	for strings.HasPrefix(rest, ">") {
		line, tail, _ := strings.Cut(rest[1:], "\n")
		lines = append(lines, strings.TrimSuffix(strings.TrimPrefix(line, " "), "\r"))
		rest = tail
	}
	r.excerpt = strings.TrimSpace(orcarpc.PlainBotMentions(strings.Join(lines, "\n")))
	if r.excerpt == "" {
		return nil, text
	}
	return r, strings.TrimPrefix(strings.TrimPrefix(rest, "\r"), "\n")
}

var slashCommand = regexp.MustCompile(`^/[a-zA-Z0-9_:-]+(\s|$)`)

var markdownLead = regexp.MustCompile("^ {0,3}(#{1,6}\\s+|> ?|[-*+]\\s+)")

func replyExcerpt(text string) string {
	_, text = splitReply(orcarpc.PlainBotMentions(text))
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "~~~") || strings.HasPrefix(trimmed, "\x60\x60\x60") {
			continue
		}
		lines = append(lines, markdownLead.ReplaceAllString(line, ""))
	}
	words := strings.TrimSpace(strings.Join(lines, "\n"))
	if chars := []rune(words); len(chars) > 500 {
		return strings.TrimSpace(string(chars[:499])) + "…"
	}
	return words
}

func (s *SessionState) startReply(row int, mine bool) {
	it := s.tl.rows[row]
	text := it.Body.MessageText()
	if !mine {
		text = withoutVisualDirectiveLines(text)
	}
	r := &replyTarget{id: it.ItemID, excerpt: replyExcerpt(text)}
	if r.excerpt == "" {
		return
	}
	if !mine {
		agent := s.f.agentID
		for _, later := range s.tl.rows[row+1:] {
			if switchesAgent(&later.Body) {
				agent = later.Body.HarnessSwitch.FromAgent
				break
			}
		}
		r.agent = strings.Join(strings.Fields(s.agentLabel(agent)), " ")
	}
	s.reply = r
	s.FocusComposer()
}

func renderQuote(quote func() replyTarget, p theme.Palette, composing bool) {
	verb := "Replied to "
	if composing {
		verb = "Replying to "
	}
	ui.Icon(icons.ChatReply).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.NoShrink(true), style.TextColor(p.TextMuted))
	ui.Text(func() string {
		r := quote()
		author := "your message"
		if r.agent != "" {
			author = r.agent
		}
		return verb + author + " · " + firstLine(r.excerpt)
	}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1)).
		Tooltip(func() string { return quote().excerpt })
}

// renderReplyStrip is the message the next one answers, over the composer's field.
func (v *view) renderReplyStrip() {
	s, p := v.s, v.p
	type strip struct {
		shown bool
		reply replyTarget
	}
	now := follow(s, func() strip {
		if s.reply == nil {
			return strip{}
		}
		return strip{true, *s.reply}
	})
	ui.Show(func() bool { return now.Get().shown }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space1), style.Padding(0, theme.Space2, 0, theme.Space2), style.Radius(theme.RadiusMD), style.Background(p.FillTertiary)).Children(func() {
			ui.ButtonBase().Style(style.Grow(1), style.MinWidth(0), style.Height(theme.ControlMD), style.Gap(theme.Space2), style.Justify(style.Start), style.Cursor(style.CursorPointer)).
				Label("Show original message").Tooltip(func() string { return now.Get().reply.excerpt }).
				Children(func() { renderQuote(func() replyTarget { return now.Get().reply }, p, true) }).
				OnClick(func() {
					if s.reply != nil {
						s.scrollToRow(s.reply.id, style.Start)
					}
				})
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Cancel reply", Size: theme.SizeSM}).OnClick(func() {
				s.reply = nil
				s.FocusComposer()
			})
		})
	})
}
