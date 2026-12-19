package chatpane

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Callbacks are what the pane asks of its host. Each one returns at once:
// the work runs elsewhere and reports through the SessionState.
type Callbacks struct {
	Palette theme.Palette
	// Offline says the desktop has no connection to the chat's host.
	Offline bool

	// OnSend sends the message under messageID and ends with SendFailed,
	// when it never asked the host, or SendReplied.
	OnSend         func(sessionID, messageID, text string, attachments []PendingAttachment)
	OnStop         func(sessionID string)
	OnDeleteQueued func(sessionID, messageID string)
	OnSetOption    func(sessionID, key, value string)
	// OnLoadOlder reads the rows before OldestCursor and ends with OlderLoaded.
	OnLoadOlder func(sessionID string)
	// OnLoadRow reads a row whose output came shortened (RowLoaded).
	OnLoadRow func(sessionID, itemID string)
	// OnApprove, OnAnswer and OnDismissPrompt answer an open prompt (PromptAnswered).
	OnApprove       func(sessionID, itemID string, revision int, optionID string)
	OnAnswer        func(sessionID, itemID string, revision int, answers []orcarpc.QuestionAnswer)
	OnDismissPrompt func(sessionID, itemID string, revision int)
}

// contentWidth bounds the column of the timeline and the composer, so
// prose stays readable in a wide pane.
const contentWidth = 820

// timeline is the journal's rows as the pane draws them.
type timeline struct {
	// rows are the rows of the list, top to bottom.
	rows []*orcarpc.ChatItem
	// children are the rows drawn inside a tool row, by its ItemID.
	children map[string][]*orcarpc.ChatItem
	byID     map[string]*orcarpc.ChatItem
	// asking says an approval or a question waits for the user.
	asking bool
}

// buildTimeline arranges journal rows for drawing: a row that came out of
// a tool goes under that tool, and a turn's row goes after the rows of its
// turn, where its timer and its outcome read as the turn's last line.
func buildTimeline(rows []*orcarpc.ChatItem) timeline {
	t := timeline{
		rows:     make([]*orcarpc.ChatItem, 0, len(rows)),
		children: make(map[string][]*orcarpc.ChatItem),
		byID:     make(map[string]*orcarpc.ChatItem, len(rows)),
	}
	for _, it := range rows {
		t.byID[it.ItemID] = it
		if kind := it.Body.Kind; (kind == "approval" || kind == "question") && promptState(&it.Body) == "pending" {
			t.asking = true
		}
	}
	var turn *orcarpc.ChatItem
	flush := func() {
		if turn != nil {
			t.rows = append(t.rows, turn)
			turn = nil
		}
	}
	for _, it := range rows {
		if parent := t.byID[it.ParentItemID]; parent != nil && parent.Body.Kind == "tool-call" {
			t.children[parent.ItemID] = append(t.children[parent.ItemID], it)
			continue
		}
		if it.Body.Kind == "turn" {
			flush()
			turn = it
			continue
		}
		if blank(it) {
			continue
		}
		if turn != nil {
			// A running turn keeps rows that name no turn above its line.
			if scope := it.TurnItemID(); scope != turn.ItemID && (scope != "" || turn.Body.State != "running") {
				flush()
			}
		}
		t.rows = append(t.rows, it)
	}
	flush()
	return t
}

// blank reports rows that would draw nothing.
func blank(it *orcarpc.ChatItem) bool {
	body := &it.Body
	switch body.Kind {
	case "message":
		if body.Role == "reasoning" || body.State == "running" {
			return false
		}
		return strings.TrimSpace(body.MessageText()) == "" && len(pictures(body.Blocks)) == 0
	case "status":
		return strings.TrimSpace(body.Text) == ""
	case "tool-call", "diff", "approval", "question":
		return false
	}
	return true
}

// Render draws the chat pane of s: the timeline over the composer.
func Render(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s == nil {
		ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
			uikit.EmptyState(c, icons.MessageSquare, "No chat open", "Start a chat from the New Tab menu.", "", p, nil)
		})
		return
	}
	s.sync(cb.Offline)

	root := ui.Column(c).Fill().Background(p.BgPanel)
	if s.f.working && cb.OnStop != nil && root.Shortcut(0, ui.KeyEscape) {
		cb.OnStop(s.SessionID)
	}
	root.Children(func() {
		renderTimeline(c, s, cb)
		renderComposer(c, s, cb)
	})
}

func renderTimeline(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	rows := s.tl.rows
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		switch {
		case len(rows) == 0 && s.f.ended:
			uikit.EmptyState(c, icons.MessageSquare, "This chat is no longer on the host", endedReason(&s.f), "", p, nil)
			return
		case len(rows) == 0 && s.f.link == linkOpening && !cb.Offline:
			uikit.EmptyState(c, icons.LoaderCircle, "Loading conversation…", "", "", p, nil)
			return
		case len(rows) == 0:
			renderEmptyChat(c, s, p)
			return
		}
		s.list.Key = func(i int) any { return rows[i].ItemID }
		ui.List(c, &s.list, len(rows), func(i int) {
			// One centered column holds every row, so prose and cards share an edge.
			ui.Row(c).FillWidth().PaddingX(16).Justify(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(contentWidth).Children(func() {
					renderItem(c, s, rows[i], cb)
				})
			})
		}).Fill().PaddingY(10)

		first, last := s.list.Visible()
		shown := last >= first
		renderOlder(c, s, shown && first == 0, cb)
		if shown && !s.list.AtEnd() {
			jump := uikit.ActionIcon(c.Key("jump"), icons.ArrowDown, p, uikit.ActionIconProps{
				Variant: uikit.IconOutlined,
				Title:   "Jump to latest",
			}).Absolute().Bottom(12).Right(20).Background(p.BgElevated)
			p.Elevate(jump, theme.ElevationTooltip)
			if jump.Clicked() {
				s.list.ScrollToEnd()
			}
		}
	})
}

// renderOlder reads the rows before those held once the list shows its
// first row, and says so over the top of the list. The rows come in above
// the list's place, which stays where it is.
func renderOlder(c *ui.Context, s *SessionState, atTop bool, cb Callbacks) {
	p := cb.Palette
	f := &s.f
	if !f.hasOlder || cb.OnLoadOlder == nil || cb.Offline || f.link != linkLive {
		return
	}
	if !f.loadingOlder && f.olderErr == "" {
		if atTop {
			s.loadOlder(cb)
		}
		return
	}
	ui.Row(c).Absolute().Top(8).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		pill := ui.Row(c).Height(26).PaddingX(10).Gap(7).Radius(theme.RadiusPill).Background(p.BgElevated)
		p.Elevate(pill, theme.ElevationTooltip)
		pill.Children(func() {
			if f.loadingOlder {
				uikit.Spinner(c, 11, p.TextMuted)
				ui.Text(c, "Loading earlier messages…").FontSize(theme.FontXS + 0.5).TextColor(p.TextSecondary).SingleLine()
				return
			}
			ui.Text(c, "Couldn't load earlier messages").FontSize(theme.FontXS + 0.5).TextColor(p.Danger).SingleLine().
				Tooltip(f.olderErr)
			if uikit.Button(c, "Retry", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.loadOlder(cb)
			}
		})
	})
}

func renderEmptyChat(c *ui.Context, s *SessionState, p theme.Palette) {
	name := agentName(s)
	if a := s.f.agent; a != nil && !a.Runnable() {
		uikit.EmptyState(c, icons.TriangleAlert, name+" can't run on this host", unavailableReason(a), "", p, nil)
		return
	}
	ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Column(c).MaxWidth(360).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(44, 44).Radius(theme.RadiusLG).Background(p.FillTertiary).Border(1, p.BorderSubtle).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				icons.RenderAgent(c, s.AgentID, 22, p.TextSecondary)
			})
			ui.Text(c, "Start a chat with "+name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).TextAlign(ui.Center).Balance()
			ui.Text(c, "Ask "+name+" to inspect code, explain output, or make a change.").
				FontSize(theme.FontBase).TextColor(p.TextMuted).TextAlign(ui.Center).Pretty()
		})
	})
}

// endedReason is what to do about a chat the host ended, after the host's
// own reason when it gave one.
func endedReason(f *frame) string {
	const advice = "Start a new chat to continue."
	if reason := strings.TrimRight(strings.TrimSpace(f.endReason), "."); reason != "" {
		return reason + ". " + advice
	}
	return advice
}

func agentName(s *SessionState) string {
	if a := s.f.agent; a != nil {
		return a.Label()
	}
	if s.AgentID == "" {
		return "the agent"
	}
	return strings.ToUpper(s.AgentID[:1]) + s.AgentID[1:]
}

func unavailableReason(a *orcarpc.RegisteredAgent) string {
	if a.Unavailable != nil && a.Unavailable.Message != "" {
		return a.Unavailable.Message
	}
	return a.Label() + " is not available on this host."
}

func renderItem(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, cb Callbacks) {
	p := cb.Palette
	body := &it.Body
	switch body.Kind {
	case "message":
		switch body.Role {
		case "user":
			renderUser(c, body, p)
		case "assistant":
			renderAssistant(c, s, it, p)
		case "reasoning":
			renderReasoning(c, s, it, p)
		default:
			renderNotice(c, "", body.MessageText(), p)
		}
	case "tool-call":
		renderTool(c, s, it, cb)
	case "diff":
		ui.Column(c).FillWidth().PaddingY(2).Children(func() {
			renderDiff(c, s, it, false, cb)
		})
	case "status":
		if body.Presentation == "plan-document" {
			renderPlan(c, s.derive(it).plan, p)
		} else {
			renderNotice(c, body.Tone, body.Text, p)
		}
	case "approval":
		renderApproval(c, s, it, cb)
	case "question":
		renderQuestion(c, s, it, cb)
	case "turn":
		renderTurn(c, s, body, p)
	}
}

// pictures are the files a message carries, by path.
func pictures(blocks []orcarpc.ChatBlock) []string {
	var out []string
	for _, b := range blocks {
		if b.Type != "image-ref" {
			continue
		}
		if b.Path != "" {
			out = append(out, b.Path)
		} else if b.URL != "" {
			out = append(out, b.URL)
		}
	}
	return out
}

func renderUser(c *ui.Context, body *orcarpc.ChatBody, p theme.Palette) {
	ui.Row(c).FillWidth().PaddingTop(14).PaddingBottom(6).Justify(ui.End).Children(func() {
		ui.Column(c).MaxWidthPercent(86).Padding(9, 13).Gap(7).Radius(theme.RadiusLG).
			Background(p.FillTertiary).Border(1, p.BorderSubtle).Children(func() {
			if pics := pictures(body.Blocks); len(pics) > 0 {
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for i, pic := range pics {
						uikit.Tag(c.Key(i), path.Base(strings.ReplaceAll(pic, `\`, "/")), p, uikit.TagProps{
							Icon: icons.ChatPicture, Outlined: true,
						})
					}
				})
			}
			if text := body.MessageText(); text != "" {
				ui.Text(c, text).FontSize(theme.FontMD).LineHeight(1.45).TextColor(p.TextPrimary).Selectable()
			}
		})
	})
}

func renderAssistant(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, p theme.Palette) {
	body := &it.Body
	live := body.State == "running" && s.f.working
	ui.Column(c).FillWidth().PaddingY(6).Gap(8).Children(func() {
		// Stream and View take the same place, so the parse carries on
		// when the reply completes.
		if live {
			markdown.Stream(c, body.MessageText(), &s.MDOpts).FillWidth()
			pulse(c, p)
		} else {
			markdown.View(c, body.MessageText(), &s.MDOpts).FillWidth()
		}
	})
}

// pulse is the mark under a reply still being written.
func pulse(c *ui.Context, p theme.Palette) {
	dot := ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Background(p.TextMuted).Label("Writing")
	if uikit.AnimationsActive() && !c.Preferences().ReduceMotion {
		dot.Opacity(0.3 + 0.7*dot.Loop("chat-writing", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut)))
	}
}

// foldHeader is the one-line button that opens and closes a row's detail.
func foldHeader(c *ui.Context, label string, p theme.Palette) ui.Element {
	hdr := ui.ButtonBase(c).FillWidth().MinHeight(26).PaddingX(6).Radius(theme.RadiusSM).
		Label(label).Cursor(ui.CursorPointer).Justify(ui.Start).Transition(theme.ButtonTransition)
	if hdr.Hovered() || hdr.Focused() {
		hdr.Background(p.FillTertiary)
	}
	return hdr
}

func chevron(c *ui.Context, open bool, p theme.Palette) {
	glyph := icons.ChevronRight
	if open {
		glyph = icons.ChevronDown
	}
	ui.Icon(c, glyph).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
}

func renderReasoning(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, p theme.Palette) {
	body := &it.Body
	live := body.State == "running" && s.f.working
	label := "Thought"
	if live {
		label = "Thinking…"
	}
	text := strings.TrimSpace(body.MessageText())
	open := text != "" && s.open(it.ItemID, false)
	ui.Column(c).FillWidth().PaddingY(1).Children(func() {
		hdr := foldHeader(c, label, p)
		hdr.Children(func() {
			ui.Row(c).FillWidth().Gap(7).Children(func() {
				glyph := ui.Icon(c, icons.ChatThinking).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				if live && uikit.AnimationsActive() && !c.Preferences().ReduceMotion {
					glyph.Opacity(0.4 + 0.6*glyph.Loop("chat-thinking", 1400*time.Millisecond, ui.Bounce(ui.EaseInOut)))
				}
				ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).SingleLine()
				if text != "" {
					chevron(c, open, p)
				}
			})
		})
		if hdr.Clicked() && text != "" {
			s.toggle(it.ItemID, false)
		}
		if open {
			ui.Row(c).FillWidth().PaddingLeft(12).PaddingY(4).Gap(11).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(2).Shrink(0).Radius(1).Background(p.BorderSubtle)
				ui.Column(c).Grow(1).MinWidth(0).Opacity(0.72).Children(func() {
					if live {
						markdown.Stream(c, text, &s.MDOpts).FillWidth()
					} else {
						markdown.View(c, text, &s.MDOpts).FillWidth()
					}
				})
			})
		}
	})
}

// renderNotice draws a status row: a quiet line, or a banner for a warning
// or an error.
func renderNotice(c *ui.Context, tone, text string, p theme.Palette) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	glyph, ink, fill, edge := icons.Info, p.TextMuted, ui.Transparent, ui.Transparent
	switch tone {
	case "error":
		glyph, ink, fill, edge = icons.CircleX, p.Danger, theme.Mix(p.BgPanel, p.Danger, 0.08), p.DangerBorder
	case "warning":
		glyph, ink, fill, edge = icons.TriangleAlert, p.Warning, theme.Mix(p.BgPanel, p.Warning, 0.08), p.WarningBorder
	}
	ui.Column(c).FillWidth().PaddingY(4).Children(func() {
		row := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start)
		if edge.A > 0 {
			row.Padding(8, 11).Radius(theme.RadiusMD).Background(fill).Border(1, edge)
		} else {
			row.PaddingX(6)
		}
		row.Children(func() {
			ui.Icon(c, glyph).Size(14, 14).MarginTop(2).TextColor(ink).Shrink(0)
			txt := ui.Text(c, text).FontSize(theme.FontSM + 0.5).LineHeight(1.45).Grow(1).MinWidth(0).Selectable()
			if edge.A > 0 {
				txt.TextColor(p.TextPrimary)
			} else {
				txt.TextColor(p.TextMuted)
			}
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

func renderPlan(c *ui.Context, tasks []planTask, p theme.Palette) {
	done := 0
	for _, t := range tasks {
		if t.state == 'x' {
			done++
		}
	}
	ui.Column(c).FillWidth().PaddingY(5).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(7).Radius(theme.RadiusMD).
			Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
			ui.Row(c).FillWidth().Gap(7).Children(func() {
				ui.Icon(c, icons.ChatPlan).Size(14, 14).TextColor(p.TextSecondary).Shrink(0)
				ui.Text(c, "Plan").FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
					TextColor(p.TextPrimary).SingleLine().Grow(1)
				ui.Text(c, fmt.Sprintf("%d/%d", done, len(tasks))).FontSize(theme.FontXS + 0.5).
					FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
			for i, t := range tasks {
				ui.Row(c.Key(i)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
					glyph, ink := icons.ChatTaskOpen, p.TextMuted
					switch t.state {
					case 'x':
						glyph, ink = icons.CircleCheck, p.Success
					case '~':
						glyph, ink = icons.ChatTaskNow, p.Accent
					}
					ui.Icon(c, glyph).Size(14, 14).MarginTop(2).TextColor(ink).Shrink(0)
					txt := ui.Text(c, t.text).FontSize(theme.FontBase).LineHeight(1.4).Grow(1).MinWidth(0)
					switch t.state {
					case 'x':
						txt.TextColor(p.TextMuted).Strikethrough()
					case '~':
						txt.TextColor(p.TextPrimary).FontWeight(theme.WeightMedium)
					default:
						txt.TextColor(p.TextSecondary)
					}
				})
			}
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

func renderTurn(c *ui.Context, s *SessionState, body *orcarpc.ChatBody, p theme.Palette) {
	glyph, ink, label := icons.Check, p.TextMuted, "Worked"
	spinning := false
	length, timed := turnLength(body)
	switch {
	case body.State == "running" && s.f.working && s.tl.asking:
		glyph, label = icons.Clock, "Waiting for your answer"
	case body.State == "running" && s.f.working:
		spinning, label = true, "Working…"
		if body.StartedAt > 0 {
			elapsed := max(c.Now().Sub(time.UnixMilli(body.StartedAt)), 0)
			label += " " + formatDuration(elapsed)
			// Only a running turn in view keeps frames coming, one a second.
			c.After(time.Second - elapsed%time.Second)
		}
	case body.State == "running" && s.f.link != linkLive:
		glyph, label = icons.Clock, "Waiting for the connection…"
	case body.State == "running":
		// The host works on nothing, so this turn was cut short.
		glyph, label = icons.StopSquare, "Interrupted"
	case body.Outcome == "failure":
		glyph, ink, label = icons.CircleX, p.Danger, "Failed"
		if timed {
			label += " after " + formatDuration(length)
		}
	case body.Outcome == "cancellation" || body.State == "interrupted":
		glyph, label = icons.StopSquare, "Stopped"
		if timed {
			label += " after " + formatDuration(length)
		}
	case timed:
		label += " for " + formatDuration(length)
	}
	ui.Row(c).FillWidth().PaddingX(6).PaddingTop(8).PaddingBottom(10).Gap(8).Children(func() {
		if spinning {
			uikit.Spinner(c, 13, p.UrgencyWorking)
		} else {
			ui.Icon(c, glyph).Size(13, 13).TextColor(ink).Shrink(0)
		}
		ui.Text(c, label).FontSize(theme.FontSM).FontFeatures("tnum").TextColor(ink).SingleLine().Shrink(0)
		if body.State != "running" {
			ui.Box(c).Height(1).Grow(1).Background(p.Split)
		}
	})
}
