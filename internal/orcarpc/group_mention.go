package orcarpc

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MentionName is a room member a text may address as @Name.
type MentionName struct{ ID, Name string }

// Mention is one @Name in a text: its bytes (the @ included) and the members of that name.
type Mention struct {
	Start, End int
	IDs        []string
	// Everyone marks "@everyone", which addresses the whole room and has no IDs; with IDs a
	// member is named exactly "everyone" too, and the address is ambiguous.
	Everyone bool
}

const everyone = "everyone"

// FindMentions finds every @Name of a member and every @everyone in text, in order (Orca's
// botGroupMentions). The longest name wins, so "@Sage Bot" never names "Sage"; case and Unicode
// composition don't matter.
// Code, block quotes, quoted strings and quoted room history are data and name no one. Who a
// bot's own reply leaves out (itself) is the caller's to filter.
func FindMentions(text string, members []MentionName) []Mention {
	if !strings.Contains(text, "@") {
		return nil
	}
	names := make([]string, len(members))
	runes := make([]int, len(members))
	for i, m := range members {
		names[i] = norm.NFC.String(m.Name)
		runes[i] = utf8.RuneCountInString(names[i])
	}
	masked := maskUnaddressed(text)
	var out []Mention
	end := -1 // where the last mention ended
	for at := 0; ; at++ {
		i := strings.IndexByte(masked[at:], '@')
		if i < 0 {
			return out
		}
		at += i
		if at < end || !mentionMayStart(masked, at, end) {
			continue
		}
		var found Mention
		if length := namePrefix(masked[at+1:], everyone, len(everyone)); length > 0 && mentionMayEnd(masked[at+1+length:]) {
			found = Mention{Start: at, End: at + 1 + length, Everyone: true}
		}
		for n, name := range names {
			length := namePrefix(masked[at+1:], name, runes[n])
			if length == 0 {
				continue
			}
			switch stop := at + 1 + length; {
			case !mentionMayEnd(masked[stop:]) || stop < found.End:
			case stop > found.End:
				found = Mention{Start: at, End: stop, IDs: []string{members[n].ID}}
			default:
				found.IDs = append(found.IDs, members[n].ID)
			}
		}
		if found.End > 0 {
			out = append(out, found)
			end = found.End
		}
	}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

// MentionMayStart reports whether the @ at byte at of a text being typed may open a mention.
func MentionMayStart(text string, at int) bool { return mentionMayStart(text, at, -1) }

// mentionMayStart reports whether the @ at byte at opens a mention: not inside a word, an address
// or a handle. After "/", "=" or "#" only when that mark follows another mention ("@A/@B").
func mentionMayStart(text string, at, lastEnd int) bool {
	if at == 0 {
		return true
	}
	before, width := utf8.DecodeLastRuneInString(text[:at])
	switch before {
	case '/', '=', '#':
		return at-width == lastEnd
	case '_', '.', '@':
		return false
	}
	return !isWordRune(before)
}

// MentionMayEnd reports whether a mention's name may end before rest.
func MentionMayEnd(rest string) bool { return mentionMayEnd(rest) }

// mentionMayEnd reports whether a name may end before rest: punctuation may follow it, more of a
// word or handle ("Bob_x", "Bob.com", "Bob-2") may not.
func mentionMayEnd(rest string) bool {
	r, width := utf8.DecodeRuneInString(rest)
	switch {
	case width == 0:
		return true
	case r == '_' || isWordRune(r):
		return false
	case r == '.' || r == '-':
		next, n := utf8.DecodeRuneInString(rest[width:])
		return n == 0 || !isWordRune(next)
	}
	return true
}

// namePrefix is how many bytes of text spell name (NFC, runes long), 0 when it starts otherwise.
func namePrefix(text, name string, runes int) int {
	if runes == 0 || text == "" {
		return 0
	}
	var it norm.Iter
	it.InitString(norm.NFC, text)
	var buf [128]byte
	got := buf[:0]
	for !it.Done() && utf8.RuneCount(got) < runes {
		got = append(got, it.Next()...)
	}
	if !strings.EqualFold(string(got), name) {
		return 0
	}
	return it.Pos()
}

// maskUnaddressed blanks, byte for byte, the parts of markdown that address no one: fenced,
// indented and inline code, block quotes, quoted strings and quoted room history.
func maskUnaddressed(text string) string {
	out := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	// span blanks every open…close pair; an open one that never closes runs to the end.
	span := func(open, closing string) {
		for at := 0; ; {
			i := strings.Index(string(out[at:]), open)
			if i < 0 {
				return
			}
			from := at + i
			to := len(out)
			if j := strings.Index(string(out[from+len(open):]), closing); j >= 0 {
				to = from + len(open) + j + len(closing)
			}
			blank(from, to)
			at = to
		}
	}
	fence, afterBlank, inIndented, inList := "", true, false, false
	for from := 0; from < len(out); {
		to := len(out)
		if i := strings.IndexByte(text[from:], '\n'); i >= 0 {
			to = from + i + 1
		}
		line := text[from:to]
		trimmed := strings.TrimLeft(line, " \t")
		indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		switch {
		case fence != "":
			blank(from, to)
			if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
				fence = ""
			}
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			blank(from, to)
		case strings.TrimSpace(line) == "":
		case indented && !inList && (afterBlank || inIndented):
			blank(from, to)
		case strings.HasPrefix(trimmed, ">"):
			blank(from, to)
		}
		inIndented = indented && !inList && (afterBlank || inIndented)
		afterBlank = strings.TrimSpace(line) == ""
		if !afterBlank && !indented {
			inList = isListItem(trimmed)
		}
		from = to
	}

	span("<quoted_room_history>", "</quoted_room_history>")

	// Inline code: a run of backticks closes at the next run as long, within its paragraph.
	for at := 0; at < len(out); {
		if out[at] != '`' {
			at++
			continue
		}
		n := backticks(out[at:])
		next := at + n
		for i := at + n; i < len(out); {
			if out[i] == '\n' && i+1 < len(out) && out[i+1] == '\n' {
				break
			}
			if m := backticks(out[i:]); m == n {
				next = i + m
				blank(at, next)
				break
			} else {
				i += max(m, 1)
			}
		}
		at = next
	}

	// Quoted strings: straight ones within a line, curly ones as they pair.
	open := -1
	for i, c := range out {
		switch {
		case c == '\n':
			open = -1
		case c != '"':
		case open < 0:
			open = i
		default:
			blank(open, i+1)
			open = -1
		}
	}
	for at := 0; ; {
		i := strings.Index(string(out[at:]), "\u201c")
		if i < 0 {
			break
		}
		from := at + i
		j := strings.Index(string(out[from:]), "\u201d")
		if j < 0 {
			break
		}
		at = from + j + len("\u201d")
		blank(from, at)
	}
	return string(out)
}

func backticks(b []byte) int {
	n := 0
	for n < len(b) && b[n] == '`' {
		n++
	}
	return n
}

func isListItem(line string) bool {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ ") {
		return true
	}
	rest := strings.TrimLeft(line, "0123456789")
	return len(rest) < len(line) && (strings.HasPrefix(rest, ". ") || strings.HasPrefix(rest, ") "))
}
