package uikit

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// MentionPick is an "@Name" the user picked: the runes of a draft it takes and whose it is.
type MentionPick struct {
	Start, End int
	ID, Name   string
}

// MentionPicks are the picks of a message being written. Its field holds readable names; the
// picks beside them follow its edits, and a name typed by hand has none.
type MentionPicks struct {
	picks []MentionPick
	// text is the draft the offsets belong to.
	text string
	// history holds the picks of earlier drafts, oldest first in order, for undo.
	history map[string][]MentionPick
	order   []string
	// undoing says the next edit is an undo or a redo.
	undoing bool
	// Rev is touched as picks come other than by an edit.
	Rev rx.Rev
}

const pickHistoryMax = 100

// Idle says there is nothing to follow edits for.
func (d *MentionPicks) Idle() bool { return len(d.picks) == 0 && len(d.history) == 0 }

// List are the picks as last synced, in order.
func (d *MentionPicks) List() []MentionPick { return d.picks }

// Key hears a key of the field before it takes it: the edit of an undo or redo brings picks back.
func (d *MentionPicks) Key(key ui.Key, mods ui.Modifiers) {
	if mods&(ui.Cmd|ui.Ctrl) != 0 && (key == ui.KeyZ || key == ui.KeyY) {
		d.undoing = true
	}
}

// Sync moves the picks with the edit that made text, the caret at rune caret after it (-1
// unknown). A pick the edit reaches into goes; one whose draft comes back whole returns.
func (d *MentionPicks) Sync(text string, caret int) {
	if d.Idle() || text == d.text {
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

func (d *MentionPicks) remember() {
	if len(d.picks) == 0 {
		return
	}
	if d.history == nil {
		d.history = map[string][]MentionPick{}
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

// Add records a pick just written into text, in place of any it was written over.
func (d *MentionPicks) Add(text string, pick MentionPick, caret int) {
	d.Sync(text, caret)
	d.text = text
	d.picks = slices.DeleteFunc(d.picks, func(p MentionPick) bool { return p.Start < pick.End && pick.Start < p.End })
	d.picks = append(d.picks, pick)
	slices.SortFunc(d.picks, func(a, b MentionPick) int { return a.Start - b.Start })
	d.remember()
	d.Rev.Touch()
}

// Set makes picks those of text, a draft put back.
func (d *MentionPicks) Set(text string, picks []MentionPick) {
	d.text, d.picks = text, picks
	d.remember()
	d.Rev.Touch()
}

// Reset forgets the draft that was sent.
func (d *MentionPicks) Reset() {
	d.picks, d.text, d.history, d.order = nil, "", nil, nil
}

// Ends reports whether a pick that still reads as a mention takes the runes [start, end) of text.
func (d *MentionPicks) Ends(text string, start, end int) bool {
	return slices.ContainsFunc(ReadingMentions(text, d.picks), func(p MentionSpan) bool { return p.Start == start && p.End == end })
}

// MentionSpan is a pick that still reads as a mention, with its bytes in the draft.
type MentionSpan struct {
	MentionPick
	from, to int
}

// ReadingMentions are the picks whose runes of text still read "@Name" with a mention's bounds.
func ReadingMentions(text string, picks []MentionPick) []MentionSpan {
	var out []MentionSpan
	at, runes := 0, 0
	for _, p := range picks {
		// A pick that does not fit the text is passed over, never read past: the ones after
		// it are found from the last that did.
		if p.Start < runes || p.End <= p.Start {
			continue
		}
		from, n := at, runes
		for n < p.Start && from < len(text) {
			_, size := utf8.DecodeRuneInString(text[from:])
			from += size
			n++
		}
		to := from
		for n < p.End && to < len(text) {
			_, size := utf8.DecodeRuneInString(text[to:])
			to += size
			n++
		}
		if n == p.End && text[from:to] == "@"+p.Name && orcarpc.MentionMayStart(text, from) && orcarpc.MentionMayEnd(text[to:]) {
			out = append(out, MentionSpan{p, from, to})
			at, runes = to, p.End
		}
	}
	return out
}

// LinkMentions is text with each pick made the link the chat's host reads.
func LinkMentions(text string, picks []MentionPick) string {
	spans := ReadingMentions(text, picks)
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

// ShiftMentions is a copy of picks moved on by runes.
func ShiftMentions(picks []MentionPick, by int) []MentionPick {
	out := slices.Clone(picks)
	for i := range out {
		out[i].Start += by
		out[i].End += by
	}
	return out
}

// Ranges marks text's picks in its field, muted for one that offered no longer lists as
// pickable; a nil offered knows of none.
func (d *MentionPicks) Ranges(text string, offered []MentionCandidate, p theme.Palette) []ui.TextRange {
	var out []ui.TextRange
	for _, pick := range ReadingMentions(text, d.picks) {
		r := MentionRange(pick.Start, pick.End, p)
		if offered != nil && !slices.ContainsFunc(offered, func(c MentionCandidate) bool { return c.ID == pick.ID && !c.Disabled }) {
			r.Color, r.Background = p.TextMuted, p.FillTertiary
		}
		out = append(out, r)
	}
	return out
}

// Hint says why a picked bot will get nothing, as Orca's chip does; "" when all can be asked.
func (d *MentionPicks) Hint(text string, offered []MentionCandidate) string {
	if offered == nil {
		return ""
	}
	for _, pick := range ReadingMentions(text, d.picks) {
		switch i := slices.IndexFunc(offered, func(c MentionCandidate) bool { return c.ID == pick.ID }); {
		case i < 0:
			return pick.Name + " no longer exists; this message won't reach it"
		case offered[i].Disabled:
			return pick.Name + " is paused"
		}
	}
	return ""
}
