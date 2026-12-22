package chatpane

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// answerDraft is the answer being given to one question of a question row.
type answerDraft struct {
	// picked are the options chosen; rev is touched as they change.
	picked []string
	rev    rx.Rev
	typed  *ui.Signal[string]
	// area holds a typed answer of several lines.
	area *ui.TextBuffer
}

func (a *answerDraft) text() string {
	if a.area != nil {
		a.area.Edits()
		return strings.TrimSpace(a.area.String())
	}
	return strings.TrimSpace(a.typed.Get())
}

func (a *answerDraft) has(option string) bool {
	a.rev.Track()
	return slices.Contains(a.picked, option)
}

func (a *answerDraft) answered() bool {
	a.rev.Track()
	return len(a.picked) > 0 || a.text() != ""
}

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
		initial := ""
		if q.FreeTextInput != nil {
			initial = q.FreeTextInput.InitialValue
		}
		a = &answerDraft{typed: ui.NewSignal(initial)}
		if q.FreeTextInput != nil && q.FreeTextInput.Multiline {
			a.area = ui.NewTextBuffer(initial)
		}
		d.answers[q.ID] = a
	}
	return a
}

// choose picks an option: one of a question takes the place of the last
// and of a typed answer, one of several adds to them or leaves them.
func (a *answerDraft) choose(id string, multi bool) {
	defer a.rev.Touch()
	if !multi {
		a.picked = []string{id}
		a.typed.Set("")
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

// numbered is a question by its place in its row.
type numbered struct {
	at int
	q  orcarpc.ChatQuestion
}

func (r item) renderQuestion() {
	s, p, cb := r.s, r.p, r.cb
	questions := rx.DeriveDeep(func() []numbered {
		var out []numbered
		for i, q := range questionsOf(r.body()) {
			out = append(out, numbered{i, q})
		}
		return out
	})
	answering, refusal := r.answering()
	busy := func() bool { return answering.Get() != "" }
	complete := ui.NewMemo(func() bool {
		for _, n := range questions.Get() {
			if !s.draftOf(r.id, &n.q).answered() {
				return false
			}
		}
		return true
	})
	title := func() string {
		asked := len(questions.Get())
		if text := r.body().Question; text != "" && asked != 1 {
			return text
		}
		if asked > 1 {
			return "Questions"
		}
		return "Question"
	}
	ui.Column().Style(style.Width(style.Fill), style.Padding(6, 0, 6, 0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(12), style.Radius(theme.RadiusLG), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.InfoBorder)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(9), style.Align(style.Start)).Children(func() {
				leadGlyph(icons.ChatQuestion, 16, 2, p.Info)
				ui.Text(title).Style(style.FontSize(theme.FontBase+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.LineHeight(1.35), style.TextColor(p.TextPrimary), style.MaxLines(3), style.Grow(1), style.MinWidth(0))
				r.dismissButton(busy, func() {})
			})
			ui.For(questions, func(n numbered) int { return n.at }, func(n numbered) {
				renderQuestionPart(n.q, s.draftOf(r.id, &n.q), busy, p)
			})
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				uikit.Button("Submit", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: func() bool { return !complete.Get() || busy() },
					Loading:  func() bool { return answering.Get() == answerSubmit },
				}).OnClick(func() {
					if cb.OnAnswer == nil {
						return
					}
					it := r.held()
					var answers []orcarpc.QuestionAnswer
					for _, q := range questionsOf(&it.Body) {
						a := s.draftOf(r.id, &q)
						answers = append(answers, orcarpc.QuestionAnswer{
							QuestionID: q.ID,
							OptionIDs:  append([]string{}, a.picked...),
							Other:      a.text(),
						})
					}
					s.beginAnswer(r.id, answerSubmit)
					cb.OnAnswer(s.SessionID, r.id, it.Revision, answers)
					s.Rev.Touch()
				})
				ui.Show(rx.Not(complete.Get), func() {
					ui.Text("Answer every question to submit.").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true))
				})
			})
			promptError(refusal, p)
		})
	})
}

func renderQuestionPart(q orcarpc.ChatQuestion, a *answerDraft, busy func() bool, p theme.Palette) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		if q.Header != "" {
			ui.Text(q.Header).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
		}
		if q.Question != "" {
			ui.Text(q.Question).Style(style.FontSize(theme.FontBase+0.5), style.LineHeight(1.4), style.TextColor(p.TextPrimary))
		}
		if q.MultiSelect && len(q.Options) > 0 {
			ui.Text("Choose any that apply").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true))
		}
		for i, o := range q.Options {
			choiceTile(o, i, func() bool { return a.has(o.ID) }, busy, p).OnClick(func() { a.choose(o.ID, q.MultiSelect) })
		}
		if !typedAnswer(&q) {
			return
		}
		hint := "Type your answer"
		if len(q.Options) > 0 {
			hint = "Or type your own answer"
		}
		// One answer to a single-choice question: typing replaces the pick.
		typed := func() {
			if !q.MultiSelect && a.text() != "" {
				a.picked = nil
				a.rev.Touch()
			}
		}
		if a.area != nil {
			uikit.TextAreaBuffer(a.area, p, uikit.TextAreaProps{Placeholder: hint, Label: hint, Height: 72, Disabled: busy}).OnChange(typed)
		} else {
			uikit.Input(a.typed, p, uikit.InputProps{Placeholder: hint, Label: hint, Disabled: busy}).OnChange(typed)
		}
	})
}

// choiceTile is the n-th offered answer: a tinted tile led by its letter,
// which a check and a ring replace once it is chosen.
func choiceTile(o orcarpc.ChatOption, n int, selected, disabled func() bool, p theme.Palette) ui.Element {
	lit := style.Background(p.FillSecondary)
	return ui.ButtonBase().Style(style.Width(style.Fill), style.Padding(theme.Space2, theme.Space3), style.Radius(theme.RadiusMD), style.Justify(style.Start), style.Cursor(style.CursorPointer),
		style.Background(p.FillTertiary), style.Hover(lit), style.Focused(lit), theme.ButtonTransition,
		// The ring is drawn inside, so that choosing moves nothing.
		style.Checked(style.Background(p.AccentSoft), style.Shadow(style.BoxShadow{Spread: 1.5, Color: p.Accent, Inset: true}))).
		Label(o.Label).Checked(selected).Disabled(disabled).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(theme.Space2), style.Align(style.Start)).Children(func() {
			ui.DynamicOn(selected, func(selected bool) {
				badge := ui.Row().Style(style.Width(theme.ControlXS), style.Height(theme.ControlXS), style.Radius(theme.RadiusSM), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center))
				if selected {
					badge.Style(style.Background(p.Accent)).Children(func() {
						ui.Icon(icons.Check).Style(style.Width(13), style.Height(13), style.TextColor(p.BgPanel))
					})
					return
				}
				badge.Style(style.Background(p.BgElevated), style.Shadow(style.BoxShadow{Spread: 1, Color: p.Border, Inset: true})).Children(func() {
					ui.Text(choiceLetter(n)).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(theme.ControlXS), style.Justify(style.Center), style.Gap(1)).Children(func() {
				ui.Text(o.Label).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.LineHeight(1.35), style.TextColor(p.TextPrimary))
				if o.Description != "" {
					ui.Text(o.Description).Style(style.FontSize(theme.FontSM), style.LineHeight(1.35), style.TextColor(p.TextMuted))
				}
			})
		})
	})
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
func (r item) renderAnswers() {
	p := r.p
	ui.DynamicOn(r.it.Get, func(it *orcarpc.ChatItem) {
		questions, res := questionsOf(&it.Body), it.Body.Resolution
		if promptState(&it.Body) != "resolved" {
			asked := questions[0].Question
			if len(questions) > 1 {
				asked = "Questions"
			}
			promptReceipt(icons.ChatQuestion, asked, "Dismissed", p.TextMuted, p)
			return
		}
		ui.Row().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 0), style.Gap(rowGap), style.Align(style.Start)).Children(func() {
			leadGlyph(icons.ChatQuestion, rowGlyph, 2, p.TextMuted)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(6)).Children(func() {
				for i := range questions {
					q := &questions[i]
					ui.Column().Style(style.Width(style.Fill), style.Gap(1)).Children(func() {
						asked := q.Question
						if asked == "" {
							asked = q.Header
						}
						ui.Text(asked).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
						ui.Text(answerText(q, res)).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary)).Selectable()
					})
				}
			})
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
