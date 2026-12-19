package chatpane

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// promptState is "pending", "resolved" or "cancelled". A prompt that does
// not say still waits.
func promptState(body *orcarpc.ChatBody) string {
	if body.Resolution == nil || body.Resolution.State == "" {
		return "pending"
	}
	return body.Resolution.State
}

func optionLabel(options []orcarpc.ChatOption, id string) string {
	for _, o := range options {
		if o.ID == id {
			return o.Label
		}
	}
	return ""
}

func approvalTitle(body *orcarpc.ChatBody) string {
	switch {
	case body.Title != "":
		return body.Title
	case body.ToolName != "":
		return "Allow " + body.ToolName + "?"
	}
	return "Allow this?"
}

func renderApproval(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, cb Callbacks) {
	p := cb.Palette
	body := &it.Body
	title := approvalTitle(body)
	if state := promptState(body); state != "pending" {
		chosen, ink := "Dismissed", p.TextMuted
		if state == "resolved" {
			chosen = "Answered"
			for _, o := range body.Options {
				if o.ID != body.Resolution.SelectedOptionID {
					continue
				}
				chosen, ink = o.Label, p.Success
				if strings.HasPrefix(o.Intent, "reject") {
					ink = p.Danger
				}
			}
		}
		promptReceipt(c, icons.Shield, title, chosen, ink, p)
		return
	}

	w := s.f.work[it.ItemID]
	busy := w.answering != ""
	// The answer Enter gives is the first option that allows.
	primary := slices.IndexFunc(body.Options, func(o orcarpc.ChatOption) bool {
		return !strings.HasPrefix(o.Intent, "reject")
	})
	answer := func(o *orcarpc.ChatOption) {
		if cb.OnApprove != nil {
			s.beginAnswer(it.ItemID, o.ID)
			cb.OnApprove(s.SessionID, it.ItemID, it.Revision, o.ID)
		}
	}
	// The card takes the focus from a click on it without being a stop of
	// Tab: Enter and Escape answer wherever in it the focus is.
	card := ui.Column(c).FillWidth().PaddingY(4).Gap(rowGap).TabStop(false).FocusRing(false).Label(title)
	switch within := card.FocusWithin(); {
	case within:
		s.promptFocus = it.ItemID
	case s.promptFocus == it.ItemID:
		s.promptFocus = ""
	}
	if !busy {
		if primary >= 0 && card.Shortcut(0, ui.KeyEnter) {
			answer(&body.Options[primary])
		}
		if card.Shortcut(0, ui.KeyEscape) {
			s.dismissPrompt(it, cb)
		}
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(rowGap).AlignItems(ui.Start).Children(func() {
			ui.Icon(c, icons.ChatApproval).Size(rowGlyph, rowGlyph).MarginTop(5).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).LineHeight(1.5).
				TextColor(p.TextPrimary).MaxLines(2).Grow(1).MinWidth(0).PaddingY(2)
			dismissButton(c, s, it, busy, cb)
		})
		ui.Column(c).FillWidth().PaddingLeft(rowIndent).Gap(rowGap).Children(func() {
			if body.ToolName != "" {
				ui.Text(c, body.ToolName).Font("monospace").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
			}
			if detail := strings.TrimSpace(body.Detail); detail != "" {
				ui.Scroll(c).FillWidth().MaxHeight(220).Radius(theme.RadiusSM).
					Background(p.FillQuaternary).Border(1, p.BorderSubtle).Children(func() {
					ui.Text(c, clip(detail)).Font("monospace").FontSize(theme.FontSM).LineHeight(1.45).
						TextColor(p.TextSecondary).Padding(8, 10).Selectable()
				})
			}
			ui.Row(c).FillWidth().PaddingTop(2).Gap(rowGap).Wrap().Children(func() {
				option := func(i int) {
					o := &body.Options[i]
					variant := uikit.BtnFilled
					switch {
					case i == primary:
						variant = uikit.BtnPrimary
					case strings.HasPrefix(o.Intent, "reject"):
						variant = uikit.BtnGhost
					}
					btn := uikit.Button(c.Key(o.ID), o.Label, p, uikit.ButtonProps{
						Variant:  variant,
						Size:     theme.SizeSM,
						Disabled: busy && w.answering != o.ID,
						Loading:  w.answering == o.ID,
					})
					if i == primary {
						// Keys typed into a message being written must not
						// press an answer.
						if s.focusFree && !s.drafting() {
							btn.AutoFocus()
						}
						// Given the focus rather than tabbed to, it gets no
						// ring of its own to say that Enter presses it.
						if btn.Focused() && !btn.FocusVisible() {
							btn.Shadow(0, 0, 0, 2, p.AccentSoft)
						}
					}
					if btn.Clicked() {
						answer(o)
					}
				}
				if primary >= 0 {
					option(primary)
				}
				for i := range body.Options {
					if i != primary {
						option(i)
					}
				}
			})
			promptError(c, w.answerErr, p)
		})
	})
}

// dismissButton closes an open prompt without an answer.
func dismissButton(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, busy bool, cb Callbacks) {
	if uikit.ActionIcon(c, icons.Close, cb.Palette, uikit.ActionIconProps{
		Size:     theme.SizeSM,
		Title:    "Dismiss",
		Disabled: busy,
	}).Clicked() {
		s.dismissPrompt(it, cb)
	}
}

func (s *SessionState) dismissPrompt(it *orcarpc.ChatItem, cb Callbacks) {
	if cb.OnDismissPrompt != nil {
		s.beginAnswer(it.ItemID, answerDismiss)
		cb.OnDismissPrompt(s.SessionID, it.ItemID, it.Revision)
	}
}

func promptError(c *ui.Context, reason string, p theme.Palette) {
	if reason != "" {
		ui.Text(c, reason).FontSize(theme.FontSM).TextColor(p.Danger)
	}
}

// promptReceipt is the line a settled prompt leaves: what was asked and
// what was chosen.
func promptReceipt(c *ui.Context, glyph *ui.SVG, asked, chosen string, ink ui.Color, p theme.Palette) {
	ui.Row(c).FillWidth().MinHeight(theme.ControlXS).PaddingY(1).Gap(rowGap).Children(func() {
		ui.Icon(c, glyph).Size(rowGlyph, rowGlyph).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, asked).FontSize(theme.FontBase).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0)
		ui.Text(c, chosen).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(ink).
			SingleLine().Shrink(0)
	})
}

func (s *SessionState) beginAnswer(itemID, answering string) {
	s.setWork(itemID, func(w *rowWork) { w.answering, w.answerErr = answering, "" })
	w := s.f.work[itemID]
	w.answering, w.answerErr = answering, ""
	s.f.work[itemID] = w
}

// answerDraft is the answer being given to one question of a question row.
type answerDraft struct {
	picked []string
	typed  string
	// area holds a typed answer of several lines.
	area *ui.TextBuffer
}

func (a *answerDraft) text() string {
	if a.area != nil {
		return strings.TrimSpace(a.area.String())
	}
	return strings.TrimSpace(a.typed)
}

func (a *answerDraft) answered() bool { return len(a.picked) > 0 || a.text() != "" }

// questionDraft holds the answers to a question row until they are sent.
type questionDraft struct {
	answers map[string]*answerDraft
}

// questionsOf are the questions a row asks. A row of the older form asks
// one, in its Question and Options.
func questionsOf(body *orcarpc.ChatBody) []orcarpc.ChatQuestion {
	if len(body.Questions) > 0 {
		return body.Questions
	}
	return []orcarpc.ChatQuestion{{ID: "q1", Question: body.Question, Options: body.Options}}
}

// typedAnswer reports whether q takes a typed answer.
func typedAnswer(q *orcarpc.ChatQuestion) bool {
	return q.FreeTextQuestionID != "" || len(q.Options) == 0
}

func (s *SessionState) draftOf(itemID string, q *orcarpc.ChatQuestion) *answerDraft {
	d := s.drafts[itemID]
	if d == nil {
		d = &questionDraft{answers: make(map[string]*answerDraft)}
		s.drafts[itemID] = d
	}
	a := d.answers[q.ID]
	if a == nil {
		a = &answerDraft{}
		if in := q.FreeTextInput; in != nil {
			a.typed = in.InitialValue
			if in.Multiline {
				a.area = ui.NewTextBuffer(in.InitialValue)
			}
		}
		d.answers[q.ID] = a
	}
	return a
}

// choose picks an option: one of a question takes the place of the last
// and of a typed answer, one of several adds to them or leaves them.
func (a *answerDraft) choose(id string, multi bool) {
	if !multi {
		a.picked = []string{id}
		a.typed = ""
		if a.area != nil {
			a.area.Set("")
		}
		return
	}
	if i := slices.Index(a.picked, id); i >= 0 {
		a.picked = slices.Delete(a.picked, i, i+1)
	} else {
		a.picked = append(a.picked, id)
	}
}

func renderQuestion(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, cb Callbacks) {
	p := cb.Palette
	body := &it.Body
	questions := questionsOf(body)
	if state := promptState(body); state != "pending" {
		renderAnswers(c, questions, body.Resolution, state, p)
		return
	}

	w := s.f.work[it.ItemID]
	busy := w.answering != ""
	title := body.Question
	if title == "" || len(questions) == 1 {
		title = "Question"
		if len(questions) > 1 {
			title = "Questions"
		}
	}
	ui.Column(c).FillWidth().PaddingY(6).Children(func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(12).Radius(theme.RadiusLG).
			Background(p.BgSurface).Border(1, p.InfoBorder).Children(func() {
			ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, icons.ChatQuestion).Size(16, 16).MarginTop(2).TextColor(p.Info).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).LineHeight(1.35).
					TextColor(p.TextPrimary).MaxLines(3).Grow(1).MinWidth(0)
				dismissButton(c, s, it, busy, cb)
			})
			complete := true
			for i := range questions {
				q := &questions[i]
				a := s.draftOf(it.ItemID, q)
				renderQuestionPart(c.Key(q.ID), q, a, busy, p)
				complete = complete && a.answered()
			}
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				if uikit.Button(c, "Submit", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: !complete || busy,
					Loading:  w.answering == answerSubmit,
				}).Clicked() && cb.OnAnswer != nil {
					answers := make([]orcarpc.QuestionAnswer, 0, len(questions))
					for i := range questions {
						a := s.draftOf(it.ItemID, &questions[i])
						answers = append(answers, orcarpc.QuestionAnswer{
							QuestionID: questions[i].ID,
							OptionIDs:  append([]string{}, a.picked...),
							Other:      a.text(),
						})
					}
					s.beginAnswer(it.ItemID, answerSubmit)
					cb.OnAnswer(s.SessionID, it.ItemID, it.Revision, answers)
				}
				if !complete {
					ui.Text(c, "Answer every question to submit.").FontSize(theme.FontXS + 0.5).
						TextColor(p.TextMuted).SingleLine()
				}
			})
			promptError(c, w.answerErr, p)
		})
	})
}

func renderQuestionPart(c *ui.Context, q *orcarpc.ChatQuestion, a *answerDraft, busy bool, p theme.Palette) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		if q.Header != "" {
			ui.Text(c, q.Header).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
		}
		if q.Question != "" {
			ui.Text(c, q.Question).FontSize(theme.FontBase + 0.5).LineHeight(1.4).TextColor(p.TextPrimary)
		}
		if q.MultiSelect && len(q.Options) > 0 {
			ui.Text(c, "Choose any that apply").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine()
		}
		for i, o := range q.Options {
			if choiceTile(c.Key(o.ID), o, i, slices.Contains(a.picked, o.ID), busy, p).Clicked() {
				a.choose(o.ID, q.MultiSelect)
			}
		}
		if !typedAnswer(q) {
			return
		}
		hint := "Type your answer"
		if len(q.Options) > 0 {
			hint = "Or type your own answer"
		}
		var field ui.Element
		if a.area != nil {
			field = uikit.TextAreaBuffer(c.Key("typed"), a.area, p, uikit.TextAreaProps{
				Placeholder: hint, Label: hint, Height: 72, Disabled: busy,
			})
		} else {
			field = uikit.Input(c.Key("typed"), &a.typed, p, uikit.InputProps{Placeholder: hint, Label: hint, Disabled: busy})
		}
		// One answer to a single-choice question: typing replaces the pick.
		if field.Changed() && !q.MultiSelect && a.text() != "" {
			a.picked = nil
		}
	})
}

// choiceTile is the n-th offered answer: a tinted tile led by its letter,
// which a check and a ring replace once it is chosen.
func choiceTile(c *ui.Context, o orcarpc.ChatOption, n int, selected, disabled bool, p theme.Palette) ui.Element {
	tile := ui.ButtonBase(c).FillWidth().Padding(theme.Space2, theme.Space3).Radius(theme.RadiusMD).Justify(ui.Start).
		Label(o.Label).Checked(selected).Disabled(disabled).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	switch {
	case selected:
		// The ring is drawn inside, so that choosing moves nothing.
		tile.Background(p.AccentSoft).InsetShadow(0, 0, 0, 1.5, p.Accent)
	case tile.Hovered() || tile.Focused():
		tile.Background(p.FillSecondary)
	default:
		tile.Background(p.FillTertiary)
	}
	tile.Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space2).AlignItems(ui.Start).Children(func() {
			badge := ui.Row(c).Size(theme.ControlXS, theme.ControlXS).Radius(theme.RadiusSM).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center)
			if selected {
				badge.Background(p.Accent).Children(func() {
					ui.Icon(c, icons.Check).Size(13, 13).TextColor(p.BgPanel)
				})
			} else {
				badge.Background(p.BgElevated).InsetShadow(0, 0, 0, 1, p.Border).Children(func() {
					ui.Text(c, choiceLetter(n)).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
						TextColor(p.TextSecondary).SingleLine()
				})
			}
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(theme.ControlXS).Justify(ui.Center).Gap(1).Children(func() {
				ui.Text(c, o.Label).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).LineHeight(1.35).
					TextColor(p.TextPrimary)
				if o.Description != "" {
					ui.Text(c, o.Description).FontSize(theme.FontSM).LineHeight(1.35).TextColor(p.TextMuted)
				}
			})
		})
	})
	return tile
}

// choiceLetter marks the n-th answer: A to Z, then its number.
func choiceLetter(n int) string {
	if n < 26 {
		return string(rune('A' + n))
	}
	return strconv.Itoa(n + 1)
}

// renderAnswers is what a settled question row leaves: each question with
// the answer it got.
func renderAnswers(c *ui.Context, questions []orcarpc.ChatQuestion, res *orcarpc.ChatResolution, state string, p theme.Palette) {
	if state != "resolved" {
		asked := questions[0].Question
		if len(questions) > 1 {
			asked = "Questions"
		}
		promptReceipt(c, icons.ChatQuestion, asked, "Dismissed", p.TextMuted, p)
		return
	}
	ui.Row(c).FillWidth().PaddingY(4).Gap(rowGap).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, icons.ChatQuestion).Size(rowGlyph, rowGlyph).MarginTop(2).TextColor(p.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
			for i := range questions {
				q := &questions[i]
				ui.Column(c.Key(q.ID)).FillWidth().Gap(1).Children(func() {
					asked := q.Question
					if asked == "" {
						asked = q.Header
					}
					ui.Text(c, asked).FontSize(theme.FontBase).TextColor(p.TextMuted)
					ui.Text(c, answerText(q, res)).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).
						TextColor(p.TextSecondary).Selectable()
				})
			}
		})
	})
}

// answerText is the answer q got, as the labels chosen and the text typed.
func answerText(q *orcarpc.ChatQuestion, res *orcarpc.ChatResolution) string {
	var parts []string
	for _, a := range res.Answers {
		if a.QuestionID != q.ID {
			continue
		}
		for _, id := range a.OptionIDs {
			if label := optionLabel(q.Options, id); label != "" {
				parts = append(parts, label)
			}
		}
		if a.Other != "" {
			parts = append(parts, a.Other)
		}
	}
	if len(parts) == 0 {
		if label := optionLabel(q.Options, res.SelectedOptionID); label != "" {
			return label
		}
		return "Answered"
	}
	return strings.Join(parts, ", ")
}
