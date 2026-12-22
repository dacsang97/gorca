package chatpane

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

// answering is the option of the row's prompt on its way to the host, and
// why the last one was refused.
func (r item) answering() (option *ui.Memo[string], refusal *ui.Memo[string]) {
	s := r.s
	return follow(s, func() string { return s.f.work[r.id].answering }), follow(s, func() string { return s.f.work[r.id].answerErr })
}

// approvalOption is an answer to an approval, as its button shows it.
type approvalOption struct {
	id, label string
	variant   uikit.ButtonVariant
	primary   bool
}

// approvalOptions are the answers the row offers, the one Enter gives
// first: that is the first option that allows.
func approvalOptions(body *orcarpc.ChatBody) []approvalOption {
	var out []approvalOption
	primary := slices.IndexFunc(body.Options, func(o orcarpc.ChatOption) bool { return !strings.HasPrefix(o.Intent, "reject") })
	for i, o := range body.Options {
		option := approvalOption{id: o.ID, label: o.Label, variant: uikit.BtnFilled}
		switch {
		case i == primary:
			option.variant, option.primary = uikit.BtnPrimary, true
			out = slices.Insert(out, 0, option)
			continue
		case strings.HasPrefix(o.Intent, "reject"):
			option.variant = uikit.BtnGhost
		}
		out = append(out, option)
	}
	return out
}

func (r item) renderApproval() {
	s, p, cb := r.s, r.p, r.cb
	title := r.textMemo(func(it *orcarpc.ChatItem) string { return approvalTitle(&it.Body) })
	answering, refusal := r.answering()
	busy := func() bool { return answering.Get() != "" }
	// The buttons lose the focus as they turn off: the card holds it until
	// the host answers.
	var card ui.Element
	keepFocus := func() {
		if s.promptFocus == r.id {
			card.Focus()
		}
	}
	answer := func(option string) {
		if cb.OnApprove != nil {
			keepFocus()
			s.beginAnswer(r.id, option)
			cb.OnApprove(s.SessionID, r.id, r.held().Revision, option)
			s.Rev.Touch()
		}
	}
	// The card takes the focus from a click on it without being a stop of
	// Tab: Enter and Escape answer wherever in it the focus is.
	card = ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 4, 0), style.Gap(rowGap)).TabStop(false).FocusRing(false).Label(title)
	card.OnKey(func(ev ui.KeyEvent) bool {
		if ev.Mods != 0 || ui.Untrack(busy) {
			return false
		}
		switch ev.Key {
		case ui.KeyEnter:
			if options := approvalOptions(&r.held().Body); len(options) > 0 && options[0].primary {
				answer(options[0].id)
				return true
			}
		case ui.KeyEscape:
			keepFocus()
			r.dismiss()
			return true
		}
		return false
	})
	ui.Watch(card.FocusWithin, func(within, _ bool) {
		switch {
		case within:
			s.promptFocus = r.id
		case s.promptFocus == r.id:
			s.promptFocus = ""
		}
	})
	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap), style.Align(style.Start)).Children(func() {
			leadGlyph(icons.ChatApproval, rowGlyph, 5, p.TextMuted)
			ui.Text(title).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.LineHeight(1.5), style.TextColor(p.TextPrimary), style.MaxLines(2), style.Grow(1), style.MinWidth(0), style.Padding(2, 0, 2, 0))
			r.dismissButton(busy, keepFocus)
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 0, 0, rowIndent), style.Gap(rowGap)).Children(func() {
			name := r.textMemo(func(it *orcarpc.ChatItem) string { return it.Body.ToolName })
			ui.Show(func() bool { return name.Get() != "" }, func() {
				ui.Text(name).Style(style.Font("monospace"), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.SingleLine(true))
			})
			detail := r.textMemo(func(it *orcarpc.ChatItem) string { return clip(strings.TrimSpace(it.Body.Detail)) })
			ui.Show(func() bool { return detail.Get() != "" }, func() {
				ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(220), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
					ui.Text(detail).Style(style.Font("monospace"), style.FontSize(theme.FontSM), style.LineHeight(1.45), style.TextColor(p.TextSecondary), style.Padding(8, 10)).Selectable()
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.Padding(2, 0, 0, 0), style.Gap(rowGap), style.Wrap(true)).Children(func() {
				eachIndexed(func() []approvalOption { return approvalOptions(r.body()) }, func(_ int, o approvalOption) {
					btn := uikit.Button(o.label, p, uikit.ButtonProps{
						Variant:  o.variant,
						Size:     theme.SizeSM,
						Disabled: func() bool { return busy() && answering.Get() != o.id },
						Loading:  func() bool { return answering.Get() == o.id },
					}).OnClick(func() { answer(o.id) })
					if !o.primary {
						return
					}
					// Given the focus rather than tabbed to, it gets no ring
					// of its own to say that Enter presses it.
					btn.Style(style.Focused(style.Shadow(style.BoxShadow{Spread: 2, Color: p.AccentSoft})), style.FocusVisible(style.Shadow(style.BoxShadow{})))
					// Keys typed into a message being written must not press
					// an answer.
					if ui.Untrack(func() bool { return r.focusFree() && !s.drafting() }) {
						btn.AutoFocus()
					}
				})
			})
			promptError(refusal, p)
		})
	})
}

// focusFree reports whether the keyboard focus is in the pane or nowhere,
// where an approval that appears may take it: never from another pane being
// typed in.
func (v *view) focusFree() bool { return v.root.FocusWithin() || !v.c.Root().FocusWithin() }

func (r item) renderApprovalReceipt() {
	p := r.p
	ui.DynamicOn(r.it.Get, func(it *orcarpc.ChatItem) {
		body := &it.Body
		chosen, ink := "Dismissed", p.TextMuted
		if promptState(body) == "resolved" {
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
		promptReceipt(icons.Shield, approvalTitle(body), chosen, ink, p)
	})
}

// dismissButton closes an open prompt without an answer.
// before runs first.
func (r item) dismissButton(busy func() bool, before func()) {
	uikit.ActionIcon(icons.Close, r.p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Dismiss", Disabled: busy}).OnClick(func() {
		before()
		r.dismiss()
	})
}

func (r item) dismiss() {
	if s := r.s; r.cb.OnDismissPrompt != nil {
		s.beginAnswer(r.id, answerDismiss)
		r.cb.OnDismissPrompt(s.SessionID, r.id, r.held().Revision)
		s.Rev.Touch()
	}
}

func promptError(reason *ui.Memo[string], p theme.Palette) {
	ui.Show(func() bool { return reason.Get() != "" }, func() {
		ui.Text(reason).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger))
	})
}

// promptReceipt is the line a settled prompt leaves: what was asked and
// what was chosen.
func promptReceipt(glyph *ui.SVG, asked, chosen string, ink style.Color, p theme.Palette) {
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlXS), style.Padding(1, 0, 1, 0), style.Gap(rowGap)).Children(func() {
		ui.Icon(glyph).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.Text(asked).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
		ui.Text(chosen).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(ink), style.SingleLine(true), style.NoShrink(true))
	})
}

func (s *SessionState) beginAnswer(itemID, answering string) {
	s.setWork(itemID, func(w *rowWork) { w.answering, w.answerErr = answering, "" })
	w := s.f.work[itemID]
	w.answering, w.answerErr = answering, ""
	s.f.work[itemID] = w
}
