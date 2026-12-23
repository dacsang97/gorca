package chatpane

import (
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// mentionPicker gives the message field its "@" list and marks the mentions written in it.
// A group's post addresses members by name; another chat's message only those picked.
func (v *view) mentionPicker(field *ui.TextAreaElement) *uikit.MentionPicker {
	s, p := v.s, v.p
	s.caret = field.TextSelection
	picker := uikit.NewMentionPicker(uikit.MentionSource{
		Candidates: v.cb.Mentions,
		Text:       s.composer.String,
		Selection:  field.TextSelection,
		Composing:  field.Composing,
		Replace:    func(start, end int, text string) { field.ReplaceText(start, end, text) },
		// A group reads typed names; another chat only what was picked.
		Typed: func() bool { return s.mentions != nil },
		Done: func(start, caret int) bool {
			s.syncPicks()
			return s.picks.Ends(s.composer.String(), start, caret)
		},
		Picked: func(start int, c uikit.MentionCandidate) {
			if s.mentions != nil {
				return
			}
			_, caret := field.TextSelection()
			s.picks.Add(s.composer.String(), uikit.MentionPick{Start: start, End: start + 1 + utf8.RuneCountInString(c.Name), ID: c.ID, Name: c.Name}, caret)
		},
	})
	field.TextRanges(func() []ui.TextRange {
		s.shown.Track()
		s.composer.Edits()
		s.picks.Rev.Track()
		if s.mentions != nil {
			return draftMentionRanges(s.composer.String(), s.mentions, func(start, end int) ui.TextRange {
				return uikit.MentionRange(start, end, p)
			})
		}
		s.syncPicks()
		if len(s.picks.List()) == 0 {
			return nil
		}
		return s.picks.Ranges(s.composer.String(), v.cb.Mentions(), p)
	})
	picker.Follow(field.Element)
	ui.Watch(s.composer.Edits, func(_, _ uint64) {
		s.syncPicks()
		picker.Refresh()
	})
	picker.Render(field.Element, p)
	v.renderPickHint()
	return picker
}

// renderPickHint says under the field why a picked bot will get nothing. The message still sends.
func (v *view) renderPickHint() {
	s, p := v.s, v.p
	hint := ui.NewMemo(func() string {
		s.shown.Track()
		s.composer.Edits()
		s.picks.Rev.Track()
		s.syncPicks()
		if len(s.picks.List()) == 0 {
			return ""
		}
		return s.picks.Hint(s.composer.String(), v.cb.Mentions())
	})
	ui.Show(func() bool { return hint.Get() != "" }, func() {
		ui.Text(hint.Get).Style(style.PaddingX(6), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
	})
}

// syncPicks moves the picks with what the composer holds now.
func (s *SessionState) syncPicks() {
	if s.picks.Idle() {
		return
	}
	caret := -1
	if s.caret != nil {
		_, caret = s.caret()
	}
	s.picks.Sync(s.composer.String(), caret)
}

// draftMentionRanges marks the room's @Names in a post being written. The matcher counts bytes
// and the field runes.
func draftMentionRanges(text string, names []orcarpc.MentionName, mark func(start, end int) ui.TextRange) []ui.TextRange {
	var out []ui.TextRange
	at, runes := 0, 0
	for _, m := range orcarpc.FindMentions(text, names) {
		start := runes + utf8.RuneCountInString(text[at:m.Start])
		at, runes = m.End, start+utf8.RuneCountInString(text[m.Start:m.End])
		out = append(out, mark(start, runes))
	}
	return out
}

// linkSpans is a sent message's words with each picked bot marked, its link read as its name.
func linkSpans(text string, color style.Color) []ui.Span {
	var spans []ui.Span
	last := 0
	mark := style.Of(style.TextColor(color), style.FontWeight(style.Weight(theme.WeightSemibold)))
	for _, m := range orcarpc.BotMentions(text) {
		spans = append(spans, ui.Span{Text: text[last:m.Start]}, ui.Span{Text: m.Label(), Style: mark})
		last = m.End
	}
	return append(spans, ui.Span{Text: text[last:]})
}

// boldMention is a bot link in a reply's Markdown.
func boldMention(m orcarpc.BotMention) string { return "**" + mentionLabel.Replace(m.Label()) + "**" }
