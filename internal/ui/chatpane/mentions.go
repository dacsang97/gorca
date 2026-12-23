package chatpane

import (
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// mentionPicker gives the message field its "@" list and marks the mentions written in it.
func (v *view) mentionPicker(field *ui.TextAreaElement) *uikit.MentionPicker {
	s, p := v.s, v.p
	picker := uikit.NewMentionPicker(uikit.MentionSource{
		Candidates: v.cb.Mentions,
		Text:       s.composer.String,
		Selection:  field.TextSelection,
		Composing:  field.Composing,
		Replace:    func(start, end int, text string) { field.ReplaceText(start, end, text) },
	})
	field.TextRanges(func() []ui.TextRange {
		s.shown.Track()
		s.composer.Edits()
		return draftMentionRanges(s.composer.String(), s.mentions, func(start, end int) ui.TextRange {
			return uikit.MentionRange(start, end, p)
		})
	})
	// The caret moves without an edit: a press or a navigation key reads it again.
	field.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp {
			picker.Refresh()
		}
	})
	field.OnKeyUp(func(ev ui.KeyEvent) bool {
		switch ev.Key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd:
			picker.Refresh()
		}
		return false
	})
	field.OnFocus(func(on bool) {
		if !on {
			picker.Close()
		}
	})
	ui.Watch(s.composer.Edits, func(_, _ uint64) { picker.Refresh() })
	picker.Render(field.Element, p)
	return picker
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
