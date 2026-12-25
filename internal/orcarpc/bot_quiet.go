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
	if !strings.Contains(message, BotQuietMarker) || IsQuietBotResult(message) {
		return message
	}
	lines := strings.Split(message, "\n")

	// 1. Strip leading marker-only lines (when not inside a fence).
	start := 0
	for start < len(lines) {
		w := strings.TrimSpace(lines[start])
		if w == "" {
			if start > 0 {
				start++
				continue
			}
			break
		}
		if isQuietMarkerToken(w) {
			start++
			for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
				start++
			}
			continue
		}
		break
	}
	if start == 0 && len(lines) > 0 {
		// Check inline leading marker on first line: `NO_REPLYgm Checked it.`
		first := strings.TrimLeft(lines[0], " \t")
		if idx := strings.IndexAny(first, " \t"); idx > 0 && isQuietMarkerToken(first[:idx]) {
			rest := strings.TrimLeft(first[idx:], " \t")
			if rest != "" && !isQuietMarkerToken(rest) {
				lines[0] = rest
			}
		}
	}
	lines = lines[start:]
	if len(lines) == 0 {
		return message
	}

	// Track markdown fences to avoid stripping inside fenced code blocks.
	inFence := make([]bool, len(lines))
	var fenceChar byte
	fenceLen := 0
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if fenceLen == 0 {
				if ch != '`' || !strings.ContainsRune(trimmed[n:], '`') {
					fenceChar, fenceLen = ch, n
					inFence[i] = true
					continue
				}
			} else if ch == fenceChar && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
				inFence[i] = true
				fenceChar, fenceLen = 0, 0
				continue
			}
		}
		inFence[i] = fenceLen > 0
	}

	// 2. Strip trailing marker-only lines.
	end := len(lines)
	strippedLines := false
	for end > 0 {
		if inFence[end-1] {
			break
		}
		w := strings.TrimSpace(lines[end-1])
		if w == "" {
			if strippedLines {
				end--
				continue
			}
			// Peek past trailing blank lines only if preceded by a marker.
			k := end - 1
			for k > 0 && strings.TrimSpace(lines[k-1]) == "" {
				k--
			}
			if k > 0 && !inFence[k-1] && isQuietMarkerToken(strings.TrimSpace(lines[k-1])) {
				end = k - 1
				strippedLines = true
				continue
			}
			break
		}
		if isQuietMarkerToken(w) {
			end--
			strippedLines = true
			continue
		}
		break
	}
	lines = lines[:end]
	if len(lines) == 0 {
		return message
	}

	// 3. Check trailing inline marker on the last remaining line (e.g. `Done. **NO_REPLY**` or `Done.NO_REPLY`).
	lastIdx := len(lines) - 1
	if !inFence[lastIdx] && !isIndentedCode(lines, lastIdx) {
		if cut, ok := cutTrailingInlineMarker(lines[lastIdx]); ok {
			lines[lastIdx] = cut
		}
	}

	cleaned := strings.TrimRight(strings.Join(lines, "\n"), " \t\r\n")
	if strings.TrimSpace(cleaned) != "" && !IsQuietBotResult(cleaned) {
		return cleaned
	}
	return message
}

func isIndentedCode(lines []string, idx int) bool {
	hasIndent := func(s string) bool {
		col := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case ' ':
				col++
			case '\t':
				col += 4 - col%4
			default:
				return false
			}
			if col >= 4 {
				return true
			}
		}
		return false
	}
	if !hasIndent(lines[idx]) {
		return false
	}
	for i := idx - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			return true
		}
		if !hasIndent(lines[i]) {
			return false
		}
	}
	return true
}

func cutTrailingInlineMarker(line string) (string, bool) {
	trimmed := strings.TrimRight(line, " \t\r")
	idx := strings.LastIndex(trimmed, BotQuietMarker)
	if idx <= 0 {
		return "", false
	}
	// Back up over leading markdown dressing (`*_).
	tokStart := idx
	for tokStart > 0 && strings.ContainsRune("`*_", rune(trimmed[tokStart-1])) {
		tokStart--
	}
	tok := trimmed[tokStart:]
	if !isQuietMarkerToken(tok) {
		return "", false
	}
	before := trimmed[:tokStart]
	// Don't cut inside open inline backticks.
	if strings.Count(before, "`")%2 == 1 {
		return "", false
	}
	// Separated by whitespace after sentence punctuation (`Done. NO_REPLY`)
	if strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t") {
		prefix := strings.TrimRight(before, " \t")
		if prefix == "" {
			return "", false
		}
		lastRune, _ := utf8.DecodeLastRuneInString(prefix)
		if strings.ContainsRune(".!?\"')`*_]", lastRune) {
			return prefix, true
		}
		return "", false
	}
	// Glued directly after sentence-ending punctuation (`Done.NO_REPLY`, `Done!NO_REPLY`, `Done.**NO_REPLY**`)
	lastRune, _ := utf8.DecodeLastRuneInString(before)
	if !strings.ContainsRune(".!?", lastRune) {
		return "", false
	}
	// Reject path/member access like `foo.NO_REPLY`, `a.b.NO_REPLY`, `obj?.NO_REPLY`, `.NO_REPLY`.
	withoutPunct := before[:len(before)-utf8.RuneLen(lastRune)]
	if withoutPunct == "" {
		return "", false
	}
	prevRune, _ := utf8.DecodeLastRuneInString(withoutPunct)
	if prevRune == '?' || prevRune == '!' || prevRune == '/' || prevRune == '.' {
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
		if strings.ContainsAny(word, "/_():") || strings.Count(word, ".") > 0 {
			return "", false
		}
		if wordStart == 0 && !unicode.IsUpper([]rune(word)[0]) {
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
