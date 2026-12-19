package chatpane

import (
	"slices"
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
	ui.Column(c).FillWidth().PaddingY(6).Children(func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(10).Radius(theme.RadiusLG).
			Background(p.BgSurface).Border(1, p.WarningBorder).Children(func() {
			promptHeader(c, s, it, icons.ChatApproval, p.Warning, title, body.ToolName, busy, cb)
			if detail := strings.TrimSpace(body.Detail); detail != "" {
				ui.Scroll(c).FillWidth().MaxHeight(220).Radius(theme.RadiusSM).
					Background(p.FillQuaternary).Border(1, p.BorderSubtle).Children(func() {
					ui.Text(c, clip(detail)).Font("monospace").FontSize(theme.FontSM).LineHeight(1.45).
						TextColor(p.TextSecondary).Padding(8, 10).Selectable()
				})
			}
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				primary := false
				for _, o := range body.Options {
					variant := uikit.BtnDefault
					switch {
					case strings.HasPrefix(o.Intent, "reject"):
						variant = uikit.BtnGhost
					case !primary:
						variant, primary = uikit.BtnPrimary, true
					}
					if uikit.Button(c.Key(o.ID), o.Label, p, uikit.ButtonProps{
						Variant:  variant,
						Size:     theme.SizeSM,
						Disabled: busy && w.answering != o.ID,
						Loading:  w.answering == o.ID,
					}).Clicked() && cb.OnApprove != nil {
						s.beginAnswer(it.ItemID, o.ID)
						cb.OnApprove(s.SessionID, it.ItemID, it.Revision, o.ID)
					}
				}
			})
			promptError(c, w.answerErr, p)
		})
	})
}

// promptHeader is the title line of an open prompt, with its dismiss button.
func promptHeader(c *ui.Context, s *SessionState, it *orcarpc.ChatItem, glyph *ui.SVG, ink ui.Color, title, caption string, busy bool, cb Callbacks) {
	p := cb.Palette
	ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, glyph).Size(16, 16).MarginTop(2).TextColor(ink).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).LineHeight(1.35).
				TextColor(p.TextPrimary).MaxLines(3)
			if caption != "" {
				ui.Text(c, caption).Font("monospace").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine()
			}
		})
		if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
			Size:     theme.SizeSM,
			Title:    "Dismiss",
			Disabled: busy,
		}).Clicked() && cb.OnDismissPrompt != nil {
			s.beginAnswer(it.ItemID, answerDismiss)
			cb.OnDismissPrompt(s.SessionID, it.ItemID, it.Revision)
		}
	})
}

func promptError(c *ui.Context, reason string, p theme.Palette) {
	if reason != "" {
		ui.Text(c, reason).FontSize(theme.FontSM).TextColor(p.Danger)
	}
}

// promptReceipt is the line a settled prompt leaves: what was asked and
// what was chosen.
func promptReceipt(c *ui.Context, glyph *ui.SVG, asked, chosen string, ink ui.Color, p theme.Palette) {
	ui.Row(c).FillWidth().PaddingX(6).PaddingY(5).Gap(8).Children(func() {
		ui.Icon(c, glyph).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, asked).FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0)
		ui.Text(c, chosen).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).TextColor(ink).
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
			promptHeader(c, s, it, icons.ChatQuestion, p.Info, title, "", busy, cb)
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
		for _, o := range q.Options {
			if choiceRow(c.Key(o.ID), o, slices.Contains(a.picked, o.ID), q.MultiSelect, busy, p).Clicked() {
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

// choiceRow is one offered answer: a radio row, or a check row when
// several may be chosen.
func choiceRow(c *ui.Context, o orcarpc.ChatOption, selected, multi, disabled bool, p theme.Palette) ui.Element {
	row := ui.ButtonBase(c).FillWidth().MinHeight(34).Padding(7, 10).Radius(theme.RadiusMD).Justify(ui.Start).
		Label(o.Label).Checked(selected).Disabled(disabled).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	fill, edge := ui.Transparent, p.BorderSubtle
	switch {
	case selected:
		fill, edge = p.AccentSoft, p.Accent
	case row.Hovered() || row.Focused():
		fill, edge = p.FillTertiary, p.Border
	}
	row.Background(fill).Border(1, edge)
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Start).Children(func() {
			radius := theme.RadiusPill
			if multi {
				radius = theme.RadiusXS
			}
			mark := ui.Row(c).Size(15, 15).MarginTop(2).Radius(radius).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center)
			if selected {
				mark.Background(p.Accent).Children(func() {
					ui.Icon(c, icons.Check).Size(10, 10).TextColor(p.BgPanel)
				})
			} else {
				mark.Border(1.5, p.BorderStrong)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, o.Label).FontSize(theme.FontBase).LineHeight(1.35).TextColor(p.TextPrimary)
				if o.Description != "" {
					ui.Text(c, o.Description).FontSize(theme.FontSM).LineHeight(1.35).TextColor(p.TextMuted)
				}
			})
		})
	})
	return row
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
	ui.Row(c).FillWidth().PaddingX(6).PaddingY(5).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, icons.ChatQuestion).Size(13, 13).MarginTop(2).TextColor(p.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
			for i := range questions {
				q := &questions[i]
				ui.Column(c.Key(q.ID)).FillWidth().Gap(1).Children(func() {
					asked := q.Question
					if asked == "" {
						asked = q.Header
					}
					ui.Text(c, asked).FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted)
					ui.Text(c, answerText(q, res)).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).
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
