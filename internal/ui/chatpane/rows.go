package chatpane

import (
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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

// fadeTransition and turnTransition time what a row shows and hides and a
// chevron turning, as the buttons time their colors.
var (
	rowAnimation   = ui.Animation{Duration: 150 * time.Millisecond, Ease: theme.SoftEase}
	fadeTransition = ui.Animate(&ui.Transition{Animation: rowAnimation, Opacity: true})
	turnTransition = ui.Animate(&ui.Transition{Animation: rowAnimation, Opacity: true, Pose: true})
)

// renderRows makes the list of the timeline, with what floats over it. It
// opens where the last pane of the chat left it.
func (v *view) renderRows(viewport ui.Element) {
	s := v.s
	gutter := func() float32 {
		if len(v.prompts.Get()) > 1 {
			return theme.ControlXS + theme.Space2
		}
		if v.post == nil && v.bot.Get() != "" {
			return 26
		}
		return 16
	}
	// top is the first row while it is in view.
	top := ui.NewSignal("")
	list := ui.List(v.ids, func(id string) string { return id }, func(id string, r ui.ListRow) {
		// One centered column holds every row, so prose and cards share an edge.
		row := ui.Row().Style(style.Width(style.Fill), style.PaddingX(gutter), style.Justify(style.Center))
		seen := row.InView(ui.InViewOptions{})
		ui.Watch(func() bool { return r.Index() == 0 && seen.Get() }, func(shown, _ bool) {
			if shown {
				top.Set(id)
			} else if top.Peek() == id {
				top.Set("")
			}
		})
		row.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(contentWidth),
				style.When(func() bool { return v.post == nil && v.bot.Get() != "" }, style.PaddingRight(26))).Children(func() {
				if v.post != nil {
					v.post(id)
					return
				}
				v.renderTimelineItem(id)
			})
		})
	}).FollowEnd().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(listPadY, 0, listPadY, 0))

	// The pane this one takes over from may still show.
	s.keepPlace()
	_, held := s.tl.at[s.topRow]
	resume := !s.atEnd && held
	// Rows that came above since put the row being read elsewhere: the place
	// kept, which counts rows, is not its own any more.
	moved := resume && s.tl.at[s.topRow] != s.topIndex
	if !resume || moved {
		s.place = ui.NewScrollState()
	}
	place := s.place
	list.TrackScroll(place)
	if resume {
		list.HoldPlace()
	}
	if moved {
		list.ScrollTo(s.tl.at[s.topRow], style.Start)
	}
	s.list = list
	v.afterSync(s.revealItem)
	ui.OnCleanup(func() {
		if s.list == list {
			s.keepPlace()
		}
	})

	// first is the first row in view, as of the last frame.
	size := list.Size()
	first := ui.NewMemo(func() int {
		place.Y()
		place.MaxY()
		size.Get()
		at, _ := list.Visible()
		return at
	})
	atTop := func() bool {
		ids := v.ids.Get()
		return len(ids) > 0 && top.Get() == ids[0]
	}
	v.renderOlder(atTop)
	if v.older != nil {
		v.older(list, atTop)
	}
	v.renderJump(func() bool { return !list.AtEnd() && place.MaxY()-place.Y() > jumpAfter })
	v.renderRail(first, viewport.Size())
	v.renderOutline()
}

// keepPlace notes where the list shown is scrolled and lets go of it.
func (s *SessionState) keepPlace() {
	list := s.list
	if list == nil {
		return
	}
	first, last := list.Visible()
	s.list, s.topRow = nil, ""
	// A list never laid out is at its end, where it opens.
	s.atEnd = ui.Untrack(list.AtEnd) || first >= last || first >= len(s.tl.ids)
	if !s.atEnd {
		s.topRow, s.topIndex = s.tl.ids[first], first
	}
}

// RevealItem brings a row to the top of the chat, once a pane shows the chat and has the row.
func (s *SessionState) RevealItem(id string) {
	s.reveal = id
	s.Rev.Touch()
}

func (s *SessionState) revealItem() {
	it := s.tl.byID[s.reveal]
	if it == nil || s.list == nil {
		return
	}
	id := it.ItemID
	if parent := s.tl.byID[it.ParentItemID]; parent != nil && parent.Body.Kind == "tool-call" {
		id = it.ParentItemID // shown inside its tool's row
	}
	if run := s.tl.activity[id]; run != nil && !s.open(run.key, false) {
		s.toggle(run.key, false)
		return // Scroll after the list contains the requested member.
	}
	s.reveal = ""
	s.scrollToRow(id, style.Start)
}

// scrollToRow brings row id of the list to where align says.
func (s *SessionState) scrollToRow(id string, align style.Alignment) {
	if at, ok := s.tl.at[id]; ok && s.list != nil {
		s.list.ScrollTo(at, align)
	}
}

// fadeInPlace fades an element in as it shows and out as it goes.
var fadeInPlace = style.Of(fadeTransition, style.Enter(style.Opacity(0)), style.Exit(style.Opacity(0)))

// renderJump offers the way back to the end of a chat scrolled far from it.
func (v *view) renderJump(far func() bool) {
	s, p := v.s, v.p
	ui.Row().Style(style.Position(style.Absolute), style.Right(0), style.Bottom(theme.Space3), style.Left(0), style.Justify(style.Center)).PassThrough(true).Children(func() {
		ui.Show(far, func() {
			// The fade is the wrapper's: the button times its own colors.
			ui.Row().Style(fadeInPlace).Children(func() {
				uikit.ActionIcon(icons.ArrowDown, p, uikit.ActionIconProps{
					Variant: uikit.IconOutlined,
					BoxSize: theme.ControlMD,
					Title:   "Jump to latest",
				}).Style(style.Radius(theme.RadiusPill), style.Background(p.BgElevated), p.Elevate(theme.ElevationTooltip)).
					OnClick(func() { s.list.ScrollToEnd() })
			})
		})
	})
}

// renderOlder reads the rows before those held once the list shows its
// first row, and says so over the top of the list. The rows come in above
// the list's place, which stays where it is.
func (v *view) renderOlder(atTop func() bool) {
	s, p, cb := v.s, v.p, v.cb
	if cb.OnLoadOlder == nil {
		return
	}
	type older struct {
		more, loading bool
		err           string
	}
	state := follow(s, func() older {
		f := &s.f
		if !f.hasOlder || f.offline || f.link != linkLive {
			return older{}
		}
		return older{more: true, loading: f.loadingOlder, err: f.olderErr}
	})
	ui.Watch(func() bool {
		o := state.Get()
		return o.more && !o.loading && o.err == "" && atTop()
	}, func(due, _ bool) {
		if due {
			s.loadOlder(cb)
		}
	})
	type pill struct{ shown, loading bool }
	ui.DynamicOn(func() pill {
		o := state.Get()
		return pill{o.loading || o.err != "", o.loading}
	}, func(now pill) {
		if !now.shown {
			return
		}
		ui.Row().Style(style.Position(style.Absolute), style.Top(8), style.Left(0), style.Right(0), style.Justify(style.Center)).PassThrough(true).Children(func() {
			ui.Row().Style(style.Height(26), style.Padding(0, 10, 0, 10), style.Gap(7), style.Radius(theme.RadiusPill), style.Background(p.BgElevated), p.Elevate(theme.ElevationTooltip)).Children(func() {
				if now.loading {
					uikit.Spinner(11, p.TextMuted)
					ui.Text("Loading earlier messages…").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextSecondary), style.SingleLine(true))
					return
				}
				ui.Text("Couldn't load earlier messages").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.Danger), style.SingleLine(true)).
					Tooltip(func() string { return state.Get().err })
				uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(func() { s.loadOlder(cb) })
			})
		})
	})
}

// item is a row being shown: it follows the row's object, which the journal
// replaces every time the row changes.
type item struct {
	*view
	id string
	// nested says the row shows inside a tool's.
	nested bool
	it     *ui.Memo[*orcarpc.ChatItem]
}

// row is row id as the journal holds it. A row on its way out still
// shows what it last held.
func (v *view) row(id string, nested bool) item {
	last := &orcarpc.ChatItem{ItemID: id}
	return item{view: v, id: id, nested: nested, it: follow(v.s, func() *orcarpc.ChatItem {
		if it := v.s.tl.byID[id]; it != nil {
			last = it
		}
		return last
	})}
}

// body is what the row holds now.
func (r item) body() *orcarpc.ChatBody { return &r.it.Get().Body }

// held is the row outside of what follows it, as in a handler.
func (r item) held() *orcarpc.ChatItem { return ui.Untrack(r.it.Get) }

// toggle flips the fold of the row.
func (r item) toggle() { r.s.toggle(r.id, false) }

// textMemo is a memo of a text read from the row.
func (r item) textMemo(fn func(it *orcarpc.ChatItem) string) *ui.Memo[string] {
	return ui.NewMemo(func() string { return fn(r.it.Get()) })
}

// rowKind is what a row is made as.
type rowKind int

const (
	rowNone rowKind = iota
	rowUser
	rowBotCreated
	rowAgentMail
	rowBotRequest
	rowBotReply
	rowBotCreateOffer
	rowAutomationResult
	rowAutomationRun
	rowAssistant
	rowReasoning
	rowNotice
	rowTool
	rowDiff
	rowPlan
	rowSwitch
	rowApproval
	rowApprovalReceipt
	rowQuestion
	rowAnswers
	rowTurn
)

func kindOf(body *orcarpc.ChatBody) rowKind {
	settled := func() bool { return promptState(body) != "pending" }
	switch body.Kind {
	case "message":
		switch body.Role {
		case "user":
			if botCreated(body) {
				return rowBotCreated
			}
			if body.AutomationRun != nil {
				return rowAutomationRun
			}
			if orcarpc.IsAgentMailBody(body) {
				return rowAgentMail
			}
			return rowUser
		case "assistant":
			return rowAssistant
		case "reasoning":
			return rowReasoning
		}
		return rowNotice
	case "automation-run-not-started":
		if body.ChatRunNotStarted != nil && body.Run != nil {
			return rowAutomationRun
		}
	case "tool-call":
		return rowTool
	case "diff":
		return rowDiff
	case "status":
		switch {
		case body.Presentation == "plan-document":
			return rowPlan
		case body.Presentation == "bot-request" && body.BotRequest != nil:
			return rowBotRequest
		case body.Presentation == "bot-reply" && body.BotReplyCard != nil:
			return rowBotReply
		case body.BotCreateOfferOf() != nil:
			return rowBotCreateOffer
		case body.Presentation == "automation-result" && body.AutomationResult != nil:
			return rowAutomationResult
		case switchesAgent(body):
			return rowSwitch
		}
		return rowNotice
	case "approval":
		if settled() {
			return rowApprovalReceipt
		}
		return rowApproval
	case "question":
		if settled() {
			return rowAnswers
		}
		return rowQuestion
	case "turn":
		return rowTurn
	}
	return rowNone
}

// renderItem makes row id, nested inside a tool's or on its own.
func (v *view) renderItem(id string, nested bool) {
	r := v.row(id, nested)
	ui.DynamicOn(func() rowKind { return kindOf(r.body()) }, func(kind rowKind) {
		switch kind {
		case rowUser:
			r.renderUser()
		case rowBotCreated:
			// The runtime's own first turn to a new bot: the owner never typed it.
			renderNotice(func() string { return "" }, func() string { return botCreatedNotice }, v.p)
		case rowAgentMail:
			r.renderAgentMail()
		case rowBotRequest:
			r.renderBotRequest()
		case rowBotReply:
			r.renderBotReplyCard()
		case rowBotCreateOffer:
			r.renderBotCreateOffer()
		case rowAutomationResult:
			r.renderAutomationResult()
		case rowAutomationRun:
			r.renderAutomationRun()
		case rowAssistant:
			r.renderAssistant()
		case rowReasoning:
			r.renderReasoning()
		case rowNotice:
			renderNotice(func() string {
				if body := r.body(); body.Kind == "status" {
					return body.Tone
				}
				return ""
			}, func() string {
				if body := r.body(); body.Kind == "status" {
					return body.Text
				}
				return r.body().MessageText()
			}, v.p)
		case rowTool:
			r.renderTool()
		case rowDiff:
			ui.Column().Style(style.Width(style.Fill), style.Padding(2, 0, 2, 0),
				style.When(func() bool { return !nested && v.bot.Get() != "" }, style.Padding(12, 0, 8, 0))).Children(func() { r.renderDiff(false) })
		case rowPlan:
			r.renderPlan()
		case rowSwitch:
			r.renderSwitch()
		case rowApproval:
			r.renderApproval()
		case rowApprovalReceipt:
			r.renderApprovalReceipt()
		case rowQuestion:
			r.renderQuestion()
		case rowAnswers:
			r.renderAnswers()
		case rowTurn:
			r.renderTurn()
		}
	})
}

// rowLine is the one line of a quiet row. The texts in it brighten
// (rowInk) while it is hovered or has the focus, rather than it filling.
// One that folds is the button showing and hiding what the row holds.
func rowLine(label func() string, folds bool) ui.Element {
	if !folds {
		return ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlXS)).Label(label).Group()
	}
	return ui.ButtonBase().Style(style.Width(style.Fill), style.MinHeight(theme.ControlXS), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), style.Justify(style.Start)).Label(label).Group()
}

// rowInk is the color of a row's text: rest, or bright while its line is lit.
func rowInk(rest, bright style.Color) style.Attr {
	return style.Of(style.TextColor(rest), style.GroupHover(style.TextColor(bright)), style.GroupFocusWithin(style.TextColor(bright)), theme.ButtonTransition)
}

// chevron marks a fold, turning down while it is open.
func chevron(open *ui.Memo[bool], p theme.Palette) ui.Element {
	return ui.Icon(icons.ChevronRight).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted), style.NoShrink(true),
		style.When(open, style.Rotate(90)), turnTransition)
}

// indexed is an element of a short list kept by its place.
type indexed[T comparable] struct {
	at int
	of T
}

// eachIndexed makes a part per element of list, remade when it changes.
func eachIndexed[T comparable](list func() []T, part func(i int, of T)) {
	items := ui.NewMemoFunc(func() []indexed[T] {
		of := list()
		out := make([]indexed[T], len(of))
		for i, x := range of {
			out[i] = indexed[T]{i, x}
		}
		return out
	}, slices.Equal)
	ui.For(items, func(x indexed[T]) int { return x.at }, func(x indexed[T]) { part(x.at, x.of) })
}
