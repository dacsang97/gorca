package chatpane

import (
	"regexp"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
	r.excerpt = strings.TrimSpace(strings.Join(lines, "\n"))
	if r.excerpt == "" {
		return nil, text
	}
	return r, strings.TrimPrefix(strings.TrimPrefix(rest, "\r"), "\n")
}

var slashCommand = regexp.MustCompile(`^/[a-zA-Z0-9_:-]+(\s|$)`)

var markdownLead = regexp.MustCompile("^ {0,3}(#{1,6}\\s+|> ?|[-*+]\\s+)")

func replyExcerpt(text string) string {
	_, text = splitReply(text)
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

func renderQuote(c *ui.Context, r *replyTarget, p theme.Palette, composing bool) {
	author := "your message"
	if r.agent != "" {
		author = r.agent
	}
	verb := "Replied to "
	if composing {
		verb = "Replying to "
	}
	ui.Icon(c, icons.ChatReply).Size(rowGlyph, rowGlyph).Shrink(0).TextColor(p.TextMuted)
	ui.Text(c, verb+author+" · "+firstLine(r.excerpt)).FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Tooltip(r.excerpt)
}

func renderReplyStrip(c *ui.Context, s *SessionState, p theme.Palette) {
	r := s.reply
	ui.Row(c.Key("reply-strip")).FillWidth().AlignItems(ui.Center).Gap(theme.Space1).PaddingX(theme.Space2).Radius(theme.RadiusMD).Background(p.FillTertiary).Children(func() {
		jump := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(theme.ControlMD).Gap(theme.Space2).Justify(ui.Start).Label("Show original message").Cursor(ui.CursorPointer).Tooltip(r.excerpt)
		jump.Children(func() { renderQuote(c, r, p, true) })
		if jump.Clicked() {
			for i, it := range s.tl.rows {
				if it.ItemID == r.id {
					s.list.ScrollTo(i, ui.Start)
					break
				}
			}
		}
		if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{Title: "Cancel reply", Size: theme.SizeSM}).Clicked() {
			s.reply = nil
			s.FocusComposer()
		}
	})
}
