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
	BotName, BotPurpose string
	BotPicture          *ui.Bitmap
	Palette             theme.Palette
	// Offline says the desktop has no connection to the chat's host.
	Offline bool
	// Context is what the line under the composer's options shows.
	Context Context

	// OnSend sends the message under messageID and ends with SendFailed,
	// when it never asked the host, or SendReplied.
	OnSend         func(sessionID, messageID, text string, attachments []PendingAttachment)
	OnStop         func(sessionID string)
	OnDeleteQueued func(sessionID, messageID string)
	OnSetOption    func(sessionID, key, value string)
	// Agents are the agents the chat's host knows how to run a chat with,
	// in the order the picker lists them. It is read while the picker shows.
	Agents func() []orcarpc.RegisteredAgent
	// AgentModels is what the host lists for an agent the chat does not
	// run. The picker first asks when it browses the agent.
	AgentModels func(agent string) AgentModels
	// OnPickTarget stages the agent the chat switches to with its next
	// message, with its picks, and ends with TargetPicked. A nil target
	// drops the staged pick.
	OnPickTarget func(sessionID string, target *orcarpc.ChatTarget)
	// OnLoadOlder reads the rows before OldestCursor and ends with OlderLoaded.
	OnLoadOlder func(sessionID string)
	// OnLoadRow reads a row whose output came shortened (RowLoaded).
	OnLoadRow func(sessionID, itemID string)
	// OnApprove, OnAnswer and OnDismissPrompt answer an open prompt (PromptAnswered).
	OnApprove       func(sessionID, itemID string, revision int, optionID string)
	OnAnswer        func(sessionID, itemID string, revision int, answers []orcarpc.QuestionAnswer)
	OnDismissPrompt func(sessionID, itemID string, revision int)
	// OnRetryKickoff sends a bot's kickoff again after its first turn ended without a word.
	OnRetryKickoff func(sessionID string)
	// OnPickFiles opens the system's file picker for the chat; what is chosen comes back
	// through AttachPicked. Nil hides the composer's Attach file.
	OnPickFiles func(sessionID string)
	// RenderFork draws the Fork action under a bot's finished reply, when the host offers it.
	RenderFork func(c *ui.Context, sessionID string, it *orcarpc.ChatItem, p theme.Palette)
	// RenderBarStart draws the host's own control after Attach, in place of the agent's modes:
	// a bot chat's permission, a group's reply mode.
	RenderBarStart func(c *ui.Context, p theme.Palette, enabled bool)
	// Placeholder, when set, is what the empty composer says.
	Placeholder string
	// Member, when set, is whose model the composer shows and changes in place of the pane's
	// own: a group's, for the one member that would answer.
	Member *MemberPicker

	// bareModel draws the picker for one agent: no agent mark and no rail of agents.
	bareModel bool
}

// MemberPicker is a group member's chat, as far as choosing its model goes.
type MemberPicker struct {
	Chat        *SessionState
	OnSetOption func(sessionID, key, value string)
}

// contentWidth bounds the column of the timeline and the composer, so
// prose stays readable in a wide pane.
const contentWidth = 820

// The quiet rows share a column: a glyph, then text. What a row opens
// starts under its text.
const (
	rowGlyph  float32 = 14
	rowGap    float32 = 6
	rowIndent         = rowGlyph + rowGap
)

const (
	// listPadY is the room above the first row and below the last.
	listPadY = 10
	// jumpAfter is how far from its end the chat scrolls before it offers
	// the way back.
	jumpAfter = 48
)

// fadeAnim and turnAnim time what a row shows and hides and a chevron
// turning, as the buttons time their colors.
var (
	fadeAnim = ui.Animation{Duration: theme.ButtonTransition.Duration, Ease: theme.ButtonTransition.Ease, NonMotion: true}
	turnAnim = ui.Animation{Duration: theme.ButtonTransition.Duration, Ease: theme.ButtonTransition.Ease}
)

// timeline is the journal's rows as the pane draws them.
type timeline struct {
	prompts []int
	// rows are the rows of the list, top to bottom.
	rows []*orcarpc.ChatItem
	// children are the rows drawn inside a tool row, by its ItemID.
	children map[string][]*orcarpc.ChatItem
	byID     map[string]*orcarpc.ChatItem
	// asking says an approval or a question waits for the user.
	asking bool
	// closes marks, by row, the reply that ends the agent's answer to a
	// message: the one that takes the answer's actions.
	closes []bool
	// latest is the row of the reply no message came after, or -1.
	latest int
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
		if it.Body.Kind == "message" && it.Body.Role == "user" && !botCreated(&it.Body) {
			t.prompts = append(t.prompts, len(t.rows))
		}
		t.rows = append(t.rows, it)
	}
	flush()

	t.closes, t.latest = make([]bool, len(t.rows)), -1
	answered, last := false, true
	for i := len(t.rows) - 1; i >= 0; i-- {
		body := &t.rows[i].Body
		switch {
		case body.Kind != "message":
		case body.Role == "user":
			answered, last = false, false
		case body.Role == "assistant" && !answered && strings.TrimSpace(body.MessageText()) != "":
			t.closes[i], answered = true, true
			if last {
				t.latest = i
			}
		}
	}
	return t
}

// botCreatedNotice stands in for the runtime's first turn to a new bot, in the chat and in lists.
const botCreatedNotice = "Getting set up"

// botCreated reports the runtime's own first turn to a new bot.
func botCreated(body *orcarpc.ChatBody) bool {
	return body.Kind == "message" && body.Role == "user" && body.Origin == "bot-created"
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
		return strings.TrimSpace(body.Text) == "" && !switchesAgent(body)
	case "tool-call", "diff", "approval", "question":
		return false
	}
	return true
}

// Render draws the chat pane of s: the timeline over the composer.
func Render(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s == nil {
		ui.Column(c).Fill().Background(p.ChatCanvas).Children(func() {
			uikit.EmptyState(c, icons.MessageSquare, "No chat open", "Start a chat from the New Tab menu.", "", p, nil)
		})
		return
	}
	s.sync(cb.Offline)

	root := ui.Column(c).Fill().Background(p.ChatCanvas)
	s.bounds = root.LayoutBounds()
	if len(s.tl.rows) > 0 && root.Shortcut(ui.Cmd, ui.KeyF) {
		s.outline.open, s.outline.focus = true, true
	}
	if s.outline.open && root.Shortcut(0, ui.KeyEscape) {
		s.closeOutline()
	} else if s.f.working && cb.OnStop != nil && root.Shortcut(0, ui.KeyEscape) {
		cb.OnStop(s.SessionID)
	}
	// A prompt takes the keys from this pane or from no one, never from
	// another pane being typed in.
	s.focusFree = root.FocusWithin() || !c.Root().FocusWithin()
	dropping := false
	if s.f.takesFiles {
		s.attachPaths(root.DroppedFiles())
		dropping = root.FileDragOver()
	}
	root.Children(func() {
		renderTimeline(c, s, cb)
		renderComposer(c, s, cb)
		if dropping {
			renderDropTarget(c, p)
		}
	})
}

func renderTimeline(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	rows := s.tl.rows
	viewport := ui.Column(c).FillWidth().Grow(1).MinHeight(0)
	viewport.Children(func() {
		switch {
		case len(rows) == 0 && s.f.ended:
			uikit.EmptyState(c, icons.MessageSquare, "This chat is no longer on the host", endedReason(&s.f), "", p, nil)
			return
		case len(rows) == 0 && s.f.link == linkOpening && !cb.Offline:
			uikit.EmptyState(c, icons.LoaderCircle, "Loading conversation…", "", "", p, nil)
			return
		case len(rows) == 0:
			renderEmptyChat(c, s, cb)
			return
		}
		if cb.BotName != "" {
			if fs, ok := kickoffScreen(rows, s.f.working); ok {
				renderFirstScreen(c, s, fs, cb)
				return
			}
		}
		s.list.Key = func(i int) any { return rows[i].ItemID }
		nearEnd := false
		gutter := float32(16)
		if len(s.tl.prompts) > 1 {
			gutter = theme.ControlXS + theme.Space2
		}
		ui.List(c, &s.list, len(rows), func(i int) {
			// One centered column holds every row, so prose and cards share an edge.
			ui.Row(c).FillWidth().PaddingX(gutter).Justify(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(contentWidth).Children(func() {
					renderItem(c, s, rows[i], i, cb)
				})
				if i == len(rows)-1 {
					// The list tells whether it shows its very end; a mark
					// under its last row tells whether the end is near.
					nearEnd = ui.Box(c).Absolute().Right(0).Bottom(0).Left(0).Height(1).
						InViewMargin(0, 0, jumpAfter-listPadY, 0)
				}
			})
		}).Fill().PaddingY(listPadY)

		first, last := s.list.Visible()
		shown := last >= first
		renderOlder(c, s, shown && first == 0, cb)
		renderJump(c, s, shown && !s.list.AtEnd() && !nearEnd, p)
		s.renderRail(c, first, int(viewport.LayoutBounds().H), p)
		s.renderOutline(c, cb)
	})
}

// renderJump offers the way back to the end of a chat scrolled far from
// it. The button stays built, so that it fades rather than pops.
func renderJump(c *ui.Context, s *SessionState, far bool, p theme.Palette) {
	ui.Row(c).Absolute().Right(0).Bottom(theme.Space3).Left(0).Justify(ui.Center).PassThrough().Children(func() {
		jump := uikit.ActionIcon(c.Key("jump"), icons.ArrowDown, p, uikit.ActionIconProps{
			Variant: uikit.IconOutlined,
			BoxSize: theme.ControlMD,
			Title:   "Jump to latest",
		}).Radius(theme.RadiusPill).Background(p.BgElevated).IgnoreInput(!far)
		p.Elevate(jump, theme.ElevationTooltip)
		target := float32(0)
		if far {
			target = 1
		}
		if shown := jump.AnimateTo("shown", target, fadeAnim); shown > 0 {
			jump.Opacity(shown)
		} else {
			jump.Invisible()
		}
		if jump.Clicked() {
			s.list.ScrollToEnd()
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

func renderEmptyChat(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	// The chat's first message goes to the agent it is about to switch to.
	agent := s.nextAgent()
	name := s.agentLabel(agent)
	if a := s.f.next; a != nil && !a.Runnable() {
		uikit.EmptyState(c, icons.TriangleAlert, name+" can't run on this host", unavailableReason(a), "", p, nil)
		return
	}
	ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Column(c).MaxWidth(360).Gap(10).AlignItems(ui.Center).Children(func() {
			detail := "Ask " + name + " to inspect code, explain output, or make a change."
			if cb.BotName != "" {
				name = cb.BotName
				detail = cb.BotPurpose
				if detail == "" {
					detail = "Tell " + name + " what to work on. You can change its instructions and memory in Settings."
				}
			}
			if cb.BotPicture != nil {
				ui.Image(c, cb.BotPicture).Size(80, 80)
			} else {
				ui.Row(c).Size(44, 44).Radius(theme.RadiusLG).Background(p.FillTertiary).Border(1, p.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					icons.RenderAgent(c, agent, 22, p.TextSecondary)
				})
			}
			ui.Text(c, "Start a chat with "+name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).TextAlign(ui.Center).Balance()
			ui.Text(c, detail).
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

// nextAgent is the agent the chat's next message goes to.
func (s *SessionState) nextAgent() string {
	if t := s.f.staged; t != nil {
		return t.Agent
	}
	return s.f.agentID
}

func unavailableReason(a *orcarpc.RegisteredAgent) string {
	if a.Unavailable != nil && a.Unavailable.Message != "" {
		return a.Unavailable.Message
	}
	return a.Label() + " is not available on this host."
}

// renderItem draws a row: row is its place in the list, -1 for a row
// drawn inside another.
func renderItem(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, row int, cb Callbacks) {
	p := cb.Palette
	body := &it.Body
	switch body.Kind {
	case "message":
		switch body.Role {
		case "user":
			if botCreated(body) {
				// The runtime's own first turn to a new bot: the owner never typed it.
				renderNotice(c, "", botCreatedNotice, p)
				return
			}
			renderUser(c, s, it, row, p)
		case "assistant":
			renderAssistant(c, s, it, row, cb)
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
		switch {
		case body.Presentation == "plan-document":
			renderPlan(c, s.derive(it).plan, p)
		case switchesAgent(body):
			renderSwitch(c, s, it, p)
		default:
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

// A user's message that may be long, by its length or its lines, folds to
// userFoldHeight once it is measured taller, fading out over userFoldFade.
const (
	userFoldBytes  = 600
	userFoldLines  = 8
	userFoldHeight = 176
	userFoldFade   = 28
)

func renderUser(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, row int, p theme.Palette) {
	body := &it.Body
	line := ui.Column(c).FillWidth().PaddingTop(14).Gap(2).AlignItems(ui.End)
	if row < 0 {
		line.PaddingBottom(6)
	}
	shown := row >= 0 && (line.Hovered() || line.FocusWithin())
	line.Children(func() {
		ui.Column(c).MaxWidthPercent(80).Padding(9, 13).Gap(7).Radius(theme.RadiusLG).
			Background(p.ChatUser).Border(1, p.ChatUserBorder).Children(func() {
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
				quote, words := splitReply(text)
				if quote != nil {
					ui.Row(c).MinWidth(0).Gap(theme.Space1).AlignItems(ui.Center).Children(func() { renderQuote(c, quote, p, false) })
				}
				if words != "" {
					renderUserText(c, s, it, row, words, p)
				}
			}
		})
		if row >= 0 {
			renderMessageActions(c, s, it, row, true, shown, Callbacks{Palette: p})
		}
	})
}

// renderUserText draws a user's words. A long message shows its start
// over the button that shows the rest.
func renderUserText(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, row int, text string, p theme.Palette) {
	spans := s.mentionSpans(text, p.Accent)
	words := func() ui.Element {
		var t ui.Element
		if spans != nil {
			t = ui.RichText(c, spans...)
		} else {
			t = ui.Text(c, text)
		}
		return t.FontSize(theme.FontMD).LineHeight(1.45).TextColor(p.ChatText).Shrink(0).Selectable()
	}
	if len(text) <= userFoldBytes && strings.Count(text, "\n") < userFoldLines {
		words()
		return
	}
	open := s.open(it.ItemID, false)
	tall := true
	clip := ui.Column(c)
	clip.Children(func() {
		// Laid out whole under the clip, the text tells by its height
		// whether there is more of it. A message not yet laid out is taken
		// to fold, as most this long do.
		if h := words().LayoutBounds().H; h > 0 {
			tall = h > userFoldHeight
		}
	})
	if !tall {
		return
	}
	label := "Show less"
	if !open {
		label = "Show full message"
		clip.MaxHeight(userFoldHeight).Clip().MaskLinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
			{Color: p.TextPrimary, At: 0},
			{Color: p.TextPrimary, At: 1 - float32(userFoldFade)/userFoldHeight},
			{Color: ui.Transparent, At: 1},
		}})
	}
	fold := uikit.Button(c, label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).AlignSelf(ui.End)
	if fold.Clicked() {
		s.toggle(it.ItemID, false)
		if open && row >= 0 {
			// Folded from its end, the message would leave the view.
			s.list.ScrollIntoView(row)
		}
	}
}

func renderAssistant(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, row int, cb Callbacks) {
	body := &it.Body
	// A reply the agent may still add to takes no actions yet.
	acts := row >= 0 && s.tl.closes[row] && (row != s.tl.latest || !s.f.working)
	line := ui.Column(c).FillWidth().PaddingY(6).Gap(8)
	shown := acts && (row == s.tl.latest || line.Hovered() || line.FocusWithin())
	line.Children(func() {
		// Stream and View take the same place, so the parse carries on
		// when the reply completes.
		if body.State == "running" && s.f.working {
			markdown.Stream(c, body.MessageText(), s.mdOpts(cb.Palette)).FillWidth()
		} else {
			markdown.View(c, body.MessageText(), s.mdOpts(cb.Palette)).FillWidth()
		}
		if acts {
			renderMessageActions(c, s, it, row, false, shown, cb)
		}
	})
}

// copiedFor is how long a copied message says so.
const copiedFor = 1500 * time.Millisecond

// renderMessageActions is the line under a message: copy it, bring it to
// the top of the chat, and when it came. A line not shown keeps its room,
// so that showing it moves nothing. mine puts it under a user's bubble. A
// bot's reply goes as Orca's: Copy, Reply, Fork when offered, Scroll this
// message to top, then the time.
func renderMessageActions(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, row int, mine, shown bool, cb Callbacks) {
	p := cb.Palette
	bot := !mine && cb.BotName != ""
	// The glyph of the outer button sits on the edge of the message.
	const inset = -5
	line := ui.Row(c).Height(theme.ControlXS).Gap(theme.Space1)
	if mine {
		line.MarginRight(inset)
	} else {
		line.MarginLeft(inset)
	}
	target := float32(0)
	if shown {
		target = 1
	}
	line.Opacity(line.AnimateTo("shown", target, fadeAnim))
	line.Children(func() {
		came := func() {
			if it.ObservedAt <= 0 {
				return
			}
			at := time.UnixMilli(it.ObservedAt).In(c.Now().Location())
			ui.Text(c, messageTime(at, c.Now())).FontSize(theme.FontXS).FontFeatures("tnum").
				TextColor(p.TextMuted).SingleLine().Shrink(0).Tooltip(at.Format("Monday, January 2, 2006, 3:04:05 PM"))
		}
		if mine {
			came()
		}
		// A message of pictures alone has no words to copy. An agent's visual
		// lines mean nothing outside the chat: copy and quote leave them out.
		text := it.Body.MessageText()
		if !mine {
			text = withoutVisualDirectiveLines(text)
		}
		reply := func() {
			if text != "" && it.ItemID != "" && s.f.canSend && uikit.ActionIcon(c.Key("reply"), icons.ChatReply, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Reply to message", Tooltip: "Reply"}).Clicked() {
				s.startReply(row, mine)
				if bot && s.reply != nil {
					s.reply.agent = cb.BotName
				}
			}
		}
		copyText := func() {
			if text == "" {
				return
			}
			glyph, title := icons.Copy, "Copy message"
			if s.copied == it.ItemID && c.Now().Before(s.copiedUntil) {
				glyph, title = icons.Check, "Copied"
				c.After(s.copiedUntil.Sub(c.Now()))
			}
			if uikit.ActionIcon(c.Key("copy"), glyph, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: title}).Clicked() {
				id, until := it.ItemID, c.Now().Add(copiedFor)
				c.WriteClipboardThen(text, func(err error) {
					if err == nil {
						s.copied, s.copiedUntil = id, until
					}
				})
			}
		}
		if bot {
			copyText()
			reply()
			if cb.RenderFork != nil {
				cb.RenderFork(c, s.SessionID, it, p)
			}
		} else {
			reply()
			copyText()
		}
		if mine {
			return
		}
		if uikit.ActionIcon(c.Key("top"), icons.ArrowUp, p, uikit.ActionIconProps{
			Size: theme.SizeSM, Title: "Scroll this message to top",
		}).Clicked() {
			s.list.ScrollTo(row, ui.Start)
		}
		came()
	})
}

// messageTime writes when a message came, as far as tells it from now: the
// time today, "Yesterday" before it, the date further back.
func messageTime(at, now time.Time) string {
	clock := at.Format("3:04 PM")
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !at.Before(today):
		return clock
	case !at.Before(today.AddDate(0, 0, -1)):
		return "Yesterday " + clock
	case at.Year() == y:
		return at.Format("Jan 2, ") + clock
	}
	return at.Format("Jan 2, 2006, ") + clock
}

// rowLine is the one line of a quiet row, and whether it is lit: hovering
// it brightens its text rather than filling it. One that folds is the
// button showing and hiding what the row holds.
func rowLine(c *ui.Context, label string, folds bool) (line ui.Element, lit bool) {
	if !folds {
		line = ui.Row(c).FillWidth().MinHeight(theme.ControlXS).Label(label)
		return line, line.Hovered()
	}
	line = ui.ButtonBase(c).FillWidth().MinHeight(theme.ControlXS).Radius(theme.RadiusSM).
		Label(label).Cursor(ui.CursorPointer).Justify(ui.Start)
	return line, line.Hovered() || line.Focused()
}

// rowInk is the color of a row's text: rest, or lit while its line is.
func rowInk(line ui.Element, key string, lit bool, rest, bright ui.Color) ui.Color {
	if lit {
		rest = bright
	}
	return line.AnimateColor(key, rest, fadeAnim)
}

// chevron marks a fold, turning down while it is open.
func chevron(c *ui.Context, open bool, p theme.Palette) ui.Element {
	mark := ui.Icon(c, icons.ChevronRight).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
	turned := float32(0)
	if open {
		turned = 90
	}
	return mark.Rotate(mark.AnimateTo("open", turned, turnAnim))
}

// reasoningMaxHeight bounds the thinking a row shows before it scrolls.
const reasoningMaxHeight = 320

// thoughtLabel heads a reasoning row with how long the thinking took,
// where the row tells both its ends.
func thoughtLabel(it *orcarpc.ChatItem) string {
	body := &it.Body
	if body.State != "completed" || it.ObservedAt <= 0 || body.CompletedAt < it.ObservedAt {
		return "Thought"
	}
	took := time.Duration(body.CompletedAt-it.ObservedAt) * time.Millisecond
	return "Thought for " + formatDuration(max(took, time.Second))
}

func renderReasoning(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, p theme.Palette) {
	body := &it.Body
	live := body.State == "running" && s.f.working
	label := "Thinking…"
	if !live {
		label = thoughtLabel(it)
	}
	text := strings.TrimSpace(body.MessageText())
	open := text != "" && s.open(it.ItemID, false)
	ui.Column(c).FillWidth().PaddingY(1).Children(func() {
		line, lit := rowLine(c, label, text != "")
		line.Children(func() {
			ui.Row(c).FillWidth().Gap(rowGap).Children(func() {
				ui.Icon(c, icons.ChatThinking).Size(rowGlyph, rowGlyph).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, label).FontSize(theme.FontBase).FontFeatures("tnum").SingleLine().
					TextColor(rowInk(line, "ink", lit, p.TextMuted, p.TextSecondary))
				if text != "" {
					// The mark keeps its room, so that showing it moves nothing.
					shown := float32(0)
					if lit || open {
						shown = 1
					}
					chevron(c, open, p).Opacity(line.AnimateTo("mark", shown, fadeAnim))
				}
			})
		})
		if text != "" && line.Clicked() {
			s.toggle(it.ItemID, false)
		}
		if open {
			ui.Scroll(c).FillWidth().MaxHeight(reasoningMaxHeight).MarginTop(theme.Space1).Children(func() {
				ui.Column(c).FillWidth().PaddingLeft(rowIndent).Opacity(0.72).Children(func() {
					if live {
						markdown.Stream(c, text, s.mdOpts(p)).FillWidth()
					} else {
						markdown.View(c, text, s.mdOpts(p)).FillWidth()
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
			row.Gap(rowGap)
		}
		row.Children(func() {
			ui.Icon(c, glyph).Size(rowGlyph, rowGlyph).MarginTop(2).TextColor(ink).Shrink(0)
			txt := ui.Text(c, text).LineHeight(1.45).Grow(1).MinWidth(0).Selectable()
			if edge.A > 0 {
				txt.FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary)
			} else {
				txt.FontSize(theme.FontBase).TextColor(p.TextMuted)
			}
		})
	})
}

// switchesAgent reports the status row that marks where the chat changed agents.
func switchesAgent(body *orcarpc.ChatBody) bool {
	return body.Presentation == "harness-switched" && body.HarnessSwitch != nil
}

// renderSwitch draws the divider where the chat changed agents: the agent
// it left, faintly, then the one it runs since, and when.
func renderSwitch(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, p theme.Palette) {
	sw := it.Body.HarnessSwitch
	side := func(agent, model string, ink ui.Color, weight int) {
		if model == "" {
			model = s.agentLabel(agent)
		}
		ui.Row(c).Gap(theme.Space1).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			icons.RenderAgent(c, agent, 12, ink)
			ui.Text(c, model).FontSize(theme.FontSM).FontWeight(weight).TextColor(ink).SingleLine().
				Shrink(1).MinWidth(0).Ellipsis("…")
		})
	}
	hairline := func() {
		ui.Box(c).Grow(1).Basis(0).MinWidth(theme.Space3).Height(1).Background(p.BorderSubtle)
	}
	label := "Switched from " + s.agentLabel(sw.FromAgent) + " to " + s.agentLabel(sw.ToAgent)
	ui.Row(c).FillWidth().PaddingY(theme.Space2).Gap(theme.Space3).AlignItems(ui.Center).
		Role(ui.RoleSeparator).Label(label).Children(func() {
		hairline()
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			side(sw.FromAgent, sw.FromModel, p.TextMuted, theme.WeightRegular)
			ui.Icon(c, icons.ArrowRight).Size(12, 12).TextColor(p.TextMuted).Opacity(0.6).Shrink(0)
			side(sw.ToAgent, sw.ToModel, p.TextPrimary, theme.WeightMedium)
			if it.ObservedAt > 0 {
				at := time.UnixMilli(it.ObservedAt).In(c.Now().Location())
				ui.Text(c, "· "+messageTime(at, c.Now())).FontSize(theme.FontSM).FontFeatures("tnum").
					TextColor(p.TextMuted).SingleLine().Shrink(0).
					Tooltip(at.Format("Monday, January 2, 2006, 3:04:05 PM"))
			}
		})
		hairline()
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

// renderPlan draws the agent's tasks as a list in the chat's own column.
func renderPlan(c *ui.Context, tasks []planTask, p theme.Palette) {
	done := 0
	for _, t := range tasks {
		if t.state == 'x' {
			done++
		}
	}
	ui.Column(c).FillWidth().PaddingY(4).Gap(theme.Space1).Children(func() {
		ui.Row(c).MinHeight(theme.ControlXS).Gap(rowGap).Children(func() {
			ui.Icon(c, icons.ChatPlan).Size(rowGlyph, rowGlyph).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, "Tasks").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
				TextColor(p.TextSecondary).SingleLine()
			ui.Text(c, fmt.Sprintf("%d/%d", done, len(tasks))).FontSize(theme.FontSM).
				FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		})
		for i, t := range tasks {
			ui.Row(c.Key(i)).FillWidth().Gap(rowGap).AlignItems(ui.Start).Children(func() {
				glyph, ink := icons.ChatTaskOpen, p.TextMuted
				switch t.state {
				case 'x':
					glyph = icons.CircleCheck
				case '~':
					glyph, ink = icons.ChatTaskNow, p.TextPrimary
				}
				ui.Icon(c, glyph).Size(rowGlyph, rowGlyph).MarginTop(2).TextColor(ink).Shrink(0)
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

// renderTurn is a turn's last line. A turn under way says what it waits
// on, with how long it has run; a settled one says how it ended, faintly.
func renderTurn(c *ui.Context, s *SessionState, body *orcarpc.ChatBody, p theme.Palette) {
	var glyph *ui.SVG
	label, elapsed := "Worked", ""
	live, spinning := false, false
	length, timed := turnLength(body)
	switch {
	case body.State == "running" && s.f.working && s.tl.asking:
		glyph, label, live = icons.Clock, "Waiting for your answer", true
	case body.State == "running" && s.f.working:
		label, live, spinning = "Working…", true, true
		if body.StartedAt > 0 {
			ran := max(c.Now().Sub(time.UnixMilli(body.StartedAt)), 0)
			elapsed = formatDuration(ran)
			// Only a running turn in view keeps frames coming, one a second.
			c.After(time.Second - ran%time.Second)
		}
	case body.State == "running" && s.f.link != linkLive:
		glyph, label, live = icons.Clock, "Waiting for the connection…", true
	case body.State == "running":
		// The host works on nothing, so this turn was cut short.
		label = "Interrupted"
	case body.Outcome == "failure":
		label = "Failed"
		if timed {
			label += " after " + formatDuration(length)
		}
	case body.Outcome == "cancellation" || body.State == "interrupted":
		label = "Interrupted"
		if timed {
			label += " after " + formatDuration(length)
		}
	case timed:
		label += " for " + formatDuration(length)
	}
	ui.Column(c).FillWidth().PaddingTop(theme.Space1).PaddingBottom(theme.Space2).Children(func() {
		ui.Row(c).MinHeight(theme.ControlXS).Gap(rowGap).Children(func() {
			switch {
			case spinning:
				uikit.Spinner(c, rowGlyph, p.UrgencyWorking)
			case glyph != nil:
				ui.Icon(c, glyph).Size(rowGlyph, rowGlyph).TextColor(p.TextMuted).Shrink(0)
			}
			ink := p.TextMuted
			if live {
				ink = p.TextPrimary
			}
			ui.Text(c, label).FontSize(theme.FontBase).FontFeatures("tnum").TextColor(ink).SingleLine().Shrink(0)
			if elapsed != "" {
				ui.Text(c, elapsed).FontSize(theme.FontBase).FontFeatures("tnum").TextColor(p.TextMuted).
					SingleLine().Shrink(0)
			}
		})
	})
}
