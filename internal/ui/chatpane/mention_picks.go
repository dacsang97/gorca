package chatpane

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
)

// mentionPick is an "@Name" the user picked: the runes of the draft it takes and whose it is.
type mentionPick struct {
	Start, End int
	ID, Name   string
}

// draftPicks are the picks of the message being written. The field holds readable names; the
// picks beside them follow its edits, and a name typed by hand has none.
type draftPicks struct {
	picks []mentionPick
	// text is the draft the offsets belong to.
	text string
	// history holds the picks of earlier drafts, oldest first in order, for undo.
	history map[string][]mentionPick
	order   []string
	// undoing says the next edit is an undo or a redo.
	undoing bool
	// rev is touched as picks come other than by an edit.
	rev rx.Rev
}

const pickHistoryMax = 100

// idle says there is nothing to follow edits for.
func (d *draftPicks) idle() bool { return len(d.picks) == 0 && len(d.history) == 0 }

// sync moves the picks with the edit that made text, the caret at rune caret after it (-1
// unknown). A pick the edit reaches into goes; one whose draft comes back whole returns.
func (d *draftPicks) sync(text string, caret int) {
	if d.idle() || text == d.text {
		return
	}
	old := d.text
	undo := d.undoing
	d.text, d.undoing = text, false

	// What follows the caret was not typed: that tells equal names side by side apart.
	after := len(text)
	if caret >= 0 {
		at := 0
		for n := 0; n < caret && at < len(text); n++ {
			_, size := utf8.DecodeRuneInString(text[at:])
			at += size
		}
		after = len(text) - at
	}
	suffix := 0
	for suffix < min(after, len(old), len(text)) && old[len(old)-1-suffix] == text[len(text)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(old[len(old)-suffix]) {
		suffix--
	}
	prefix := 0
	for prefix < min(len(old), len(text))-suffix && old[prefix] == text[prefix] {
		prefix++
	}
	for prefix > 0 && (prefix < len(old) && !utf8.RuneStart(old[prefix]) || prefix < len(text) && !utf8.RuneStart(text[prefix])) {
		prefix--
	}
	from := utf8.RuneCountInString(old[:prefix])
	removed := utf8.RuneCountInString(old[prefix : len(old)-suffix])
	inserted := utf8.RuneCountInString(text[prefix : len(text)-suffix])

	// A draft typed back a letter at a time is hand-typed; an undo or a paste brings its picks.
	if kept, ok := d.history[text]; ok && (undo || inserted > 1) {
		d.picks = slices.Clone(kept)
		return
	}
	next := d.picks[:0]
	for _, p := range d.picks {
		switch {
		case p.End <= from:
		case p.Start >= from+removed:
			p.Start += inserted - removed
			p.End += inserted - removed
		default:
			continue
		}
		next = append(next, p)
	}
	d.picks = next
	d.remember()
}

func (d *draftPicks) remember() {
	if len(d.picks) == 0 {
		return
	}
	if d.history == nil {
		d.history = map[string][]mentionPick{}
	}
	if _, ok := d.history[d.text]; !ok {
		if len(d.order) == pickHistoryMax {
			delete(d.history, d.order[0])
			d.order = d.order[1:]
		}
		d.order = append(d.order, d.text)
	}
	d.history[d.text] = slices.Clone(d.picks)
}

// add records a pick just written into text.
func (d *draftPicks) add(text string, pick mentionPick, caret int) {
	d.sync(text, caret)
	d.text = text
	d.picks = append(d.picks, pick)
	slices.SortFunc(d.picks, func(a, b mentionPick) int { return a.Start - b.Start })
	d.remember()
	d.rev.Touch()
}

// set makes picks those of text, a draft put back.
func (d *draftPicks) set(text string, picks []mentionPick) {
	d.text, d.picks = text, picks
	d.remember()
	d.rev.Touch()
}

// reset forgets the draft that was sent.
func (d *draftPicks) reset() {
	d.picks, d.text, d.history, d.order = nil, "", nil, nil
}

// pickSpan is a pick that still reads as a mention, with its bytes in the draft.
type pickSpan struct {
	mentionPick
	from, to int
}

// readingPicks are the picks whose runes of text still read "@Name" with a mention's bounds.
func readingPicks(text string, picks []mentionPick) []pickSpan {
	var out []pickSpan
	at, runes := 0, 0
	seek := func(to int) bool {
		for runes < to && at < len(text) {
			_, size := utf8.DecodeRuneInString(text[at:])
			at += size
			runes++
		}
		return runes == to
	}
	for _, p := range picks {
		if !seek(p.Start) {
			break
		}
		from := at
		if !seek(p.End) {
			break
		}
		if text[from:at] == "@"+p.Name && orcarpc.MentionMayStart(text, from) && orcarpc.MentionMayEnd(text[at:]) {
			out = append(out, pickSpan{p, from, at})
		}
	}
	return out
}

// linkPicks is text with each pick made the link the chat's host reads.
func linkPicks(text string, picks []mentionPick) string {
	spans := readingPicks(text, picks)
	if len(spans) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, p := range spans {
		out.WriteString(text[last:p.from])
		out.WriteString(orcarpc.BotMentionLink(p.Name, p.ID))
		last = p.to
	}
	out.WriteString(text[last:])
	return out.String()
}

// shiftPicks is a copy of picks moved on by runes.
func shiftPicks(picks []mentionPick, by int) []mentionPick {
	out := slices.Clone(picks)
	for i := range out {
		out[i].Start += by
		out[i].End += by
	}
	return out
}

// syncPicks moves the picks with what the composer holds now.
func (s *SessionState) syncPicks() {
	if s.picks.idle() {
		return
	}
	caret := -1
	if s.caret != nil {
		_, caret = s.caret()
	}
	s.picks.sync(s.composer.String(), caret)
}
