package orcarpc

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// BotQuietMarker is the standalone token a bot outputs when a turn needs no visible reply.
const BotQuietMarker = "NO_REPLY"

// isQuietMarkerToken checks whether a single trimmed token (no internal whitespace) is NO_REPLY
// with optional Markdown dressing (`**NO_REPLY**`, “ `NO_REPLY`! “) or up to 16 glued non-space,
// non-underscore trailing runes (`NO_REPLYgm`, `NO_REPLY志`), matching Orca's isQuietBotResult.
// Identifiers such as `NO_REPLY_TOKEN` return false.
func isQuietMarkerToken(tok string) bool {
	if tok == "" {
		return false
	}
	// Strip leading markdown dressing: `, *, _
	s := strings.TrimLeft(tok, "`*_")
	if !strings.HasPrefix(s, BotQuietMarker) {
		return false
	}
	tail := s[len(BotQuietMarker):]
	if tail == "" {
		return true
	}
	// Pure markdown/punctuation tail: [`*_.!]*
	allDressing := true
	for _, r := range tail {
		if !strings.ContainsRune("`*_.!", r) {
			allDressing = false
			break
		}
	}
	if allDressing {
		return true
	}
	// Otherwise: first rune must not be whitespace or '_', and total tail <= 16 runes with no whitespace.
	first, _ := utf8.DecodeRuneInString(tail)
	if first == '_' || unicode.IsSpace(first) {
		return false
	}
	count := 0
	for _, r := range tail {
		if unicode.IsSpace(r) {
			return false
		}
		count++
		if count > 16 {
			return false
		}
	}
	return true
}

// IsQuietBotResult reports whether message consists solely of one or more standalone NO_REPLY
// marker lines (with optional Markdown dressing or short model-glued tails), matching Orca's
// isQuietBotResult.
func IsQuietBotResult(message string) bool {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" || !strings.Contains(trimmed, BotQuietMarker) {
		return false
	}
	sawLine := false
	for line := range strings.SplitSeq(trimmed, "\n") {
		w := strings.TrimSpace(line)
		if w == "" {
			continue
		}
		if !isQuietMarkerToken(w) {
			return false
		}
		sawLine = true
	}
	return sawLine
}

// StripQuietBotMarker removes leading or trailing NO_REPLY marker lines (and sentence-ending
// glued markers like `Done.NO_REPLY` or `Done. **NO_REPLY**`) from mixed prose replies, matching
// Orca's stripQuietBotMarker. Code blocks and identifiers like `NO_REPLY_TOKEN` are preserved.
func StripQuietBotMarker(message string) string {
	if !strings.Contains(message, BotQuietMarker) {
		return message
	}
	cleaned := stripBotEdges(message, false)
	if cleaned == "" || IsQuietBotResult(cleaned) {
		return message
	}
	return cleaned
}

// StreamingBotResultText projects the accumulated bot reply, not an individual delta.
// A possible marker on the unfinished line stays hidden until it diverges. Settle
// with QuietBotResultText so a final literal prefix such as "NO" is not lost.
func StreamingBotResultText(message string) string {
	end := strings.TrimRightFunc(message, unicode.IsSpace)
	if end == "" {
		return ""
	}
	if !strings.Contains(message[len(end):], "\n") {
		// Only the last few bytes can be an unfinished marker. Avoid scanning
		// the transcript for Markdown on each ordinary prose delta.
		suffix := end[max(0, len(end)-len(BotQuietMarker)+1):]
		if n := strings.LastIndexByte(suffix, 'N'); n >= 0 && strings.HasPrefix(BotQuietMarker, suffix[n:]) {
			return stripBotEdges(message, true)
		}
		if strings.ContainsRune("`*_", rune(end[len(end)-1])) {
			before := strings.TrimRight(end, "`*_")
			if strings.TrimSpace(before) == "" {
				return ""
			}
			if strings.HasSuffix(strings.TrimRight(before, " \t"), "\n") && len(end)-len(before) < 3 {
				return stripBotEdges(message, true)
			}
		}
	}
	return QuietBotResultText(message)
}

// Strip only whole marker lines and bare inline prefixes. A leading code
// sample like "`NO_REPLY` is broken" is prose, not an instruction.
func withoutLeadingBotMarker(message string) string {
	stripped := false
	for rest := message; rest != ""; {
		line, next, _ := strings.Cut(rest, "\n")
		words := strings.TrimSpace(line)
		switch {
		case words == "":
			// Drop blank lines only if they surround a leading marker.
		case isQuietMarkerToken(words):
			stripped = true
		default:
			if i := strings.IndexAny(words, " \t"); i > 0 && strings.HasPrefix(words, BotQuietMarker) && isQuietMarkerToken(words[:i]) {
				after := strings.TrimLeftFunc(rest, unicode.IsSpace)[i:]
				if !isQuietMarkerToken(strings.TrimSpace(words[i:])) {
					return strings.TrimLeft(after, " \t")
				}
			}
			if stripped {
				return rest
			}
			return message
		}
		rest = next
	}
	return ""
}

// Track the last prose line instead of splitting and rejoining the transcript.
// All returned text is a slice of the input, including after stacked markers.
func stripBotEdges(message string, streaming bool) string {
	message = withoutLeadingBotMarker(message)
	if streaming && strings.HasPrefix(BotQuietMarker, strings.TrimLeft(strings.TrimSpace(message), "`*_")) {
		return ""
	}
	var fenceChar byte
	var fenceLen, lastStart, keep int
	var lastCode bool
	canIndent := true
	for start := 0; start < len(message); {
		line, rest, more := strings.Cut(message[start:], "\n")
		next := len(message) - len(rest)
		trimmed := strings.TrimRightFunc(line, unicode.IsSpace)
		words := strings.TrimLeftFunc(trimmed, unicode.IsSpace)
		if words == "" {
			canIndent = true
			start = next
			continue
		}
		indent := trimmed[:len(trimmed)-len(words)]
		code := fenceLen > 0 || canIndent && (len(indent) >= 4 || strings.ContainsRune(indent, '\t'))
		canIndent = code
		if len(words) >= 3 && (words[0] == '`' || words[0] == '~') {
			ch := words[0]
			n := 1
			for n < len(words) && words[n] == ch {
				n++
			}
			if n >= 3 && !code && (ch != '`' || !strings.ContainsRune(words[n:], '`')) {
				fenceChar, fenceLen = ch, n
			} else if ch == fenceChar && n >= fenceLen && n == len(words) {
				fenceLen = 0
			}
		}
		growing := streaming && !more
		if code || !(isQuietMarkerToken(words) || growing && strings.HasPrefix(BotQuietMarker, strings.TrimLeft(words, "`*_"))) {
			lastStart, keep, lastCode = start, start+len(trimmed), code
		}
		start = next
	}
	if keep == 0 {
		return ""
	}
	if !lastCode {
		line := message[lastStart:keep]
		if cut, ok := cutTrailingInlineMarker(line, streaming && !strings.Contains(message[keep:], "\n")); ok {
			return message[:lastStart+len(cut)]
		}
	}
	if strings.TrimSpace(message[keep:]) == "" {
		return message
	}
	return message[:keep]
}

func cutTrailingInlineMarker(trimmed string, growing bool) (string, bool) {
	idx := strings.LastIndex(trimmed, BotQuietMarker)
	if growing {
		idx = strings.LastIndexByte(trimmed, 'N')
	}
	if idx <= 0 {
		return "", false
	}
	// Back up over leading markdown dressing (`*_).
	tokStart := idx
	for tokStart > 0 && strings.ContainsRune("`*_", rune(trimmed[tokStart-1])) {
		tokStart--
	}
	tok := trimmed[tokStart:]
	if !isQuietMarkerToken(tok) && !(growing && strings.HasPrefix(BotQuietMarker, trimmed[idx:])) {
		return "", false
	}
	before := trimmed[:tokStart]
	prefix := strings.TrimRight(before, " \t")
	lastRune, size := utf8.DecodeLastRuneInString(prefix)
	if !strings.ContainsRune(".!?。！？", lastRune) {
		return "", false
	}
	// An inline code span closes only on a run of the same width.
	open := 0
	for rest := before; ; {
		_, ticks, found := strings.Cut(rest, "`")
		if !found {
			break
		}
		rest = strings.TrimLeft(ticks, "`")
		width := len(ticks) - len(rest) + 1
		if open == 0 {
			open = width
		} else if open == width {
			open = 0
		}
	}
	if open != 0 {
		return "", false
	}
	if lastRune > unicode.MaxASCII {
		for _, r := range tok {
			if unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana) {
				return "", false
			}
		}
	}
	if prefix != before {
		return prefix, true
	}
	// A glued file extension or closing delimiter belongs to the example.
	if len(trimmed)-idx > len(BotQuietMarker) {
		tail := strings.TrimRight(trimmed[idx+len(BotQuietMarker):], "`*_.!")
		if strings.ContainsAny(tail, "./\\:()[]\"") {
			return "", false
		}
	}
	// Reject path/member access like `foo.NO_REPLY`, `a.b.NO_REPLY`, `obj?.NO_REPLY`, `.NO_REPLY`.
	withoutPunct := before[:len(before)-size]
	if lastRune == '.' {
		withoutPunct = strings.TrimRight(withoutPunct, ".")
	}
	prevRune, _ := utf8.DecodeLastRuneInString(withoutPunct)
	if prevRune == '?' || prevRune == '!' || prevRune == '/' || withoutPunct == "" {
		return "", false
	}
	// Check token preceding `.`: if it looks like an identifier/filename/URL (`src/foo.`, `foo_bar.`, `getBot().`, `"foo.`), reject unless it's a normal word in a sentence or closed inline code `` `foo`. ``.
	if lastRune == '.' {
		wordStart := len(withoutPunct)
		for wordStart > 0 {
			r, sz := utf8.DecodeLastRuneInString(withoutPunct[:wordStart])
			if unicode.IsSpace(r) {
				break
			}
			wordStart -= sz
		}
		word := withoutPunct[wordStart:]
		if strings.ContainsAny(word, "/_():.\\[]\"") {
			return "", false
		}
		first, _ := utf8.DecodeRuneInString(word)
		if wordStart == 0 && !unicode.IsUpper(first) {
			return "", false
		}
	}
	return before, true
}

// QuietBotResultText returns the visible prose of a bot reply ("" when the reply is a quiet marker).
func QuietBotResultText(message string) string {
	if IsQuietBotResult(message) {
		return ""
	}
	return StripQuietBotMarker(message)
}
