package orcarpc

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// GroupReplyParts is what a bot group turn said: its reply, then its answer to another member's
// request unless the reply already says it (Orca's botGroupTurnReplyParts).
func GroupReplyParts(reply, answer string) []string {
	var parts []string
	if reply != "" {
		parts = append(parts, reply)
	}
	if said := strings.TrimSpace(answer); said != "" && !saysWholeWords(reply, said) {
		parts = append(parts, answer)
	}
	return parts
}

// saysWholeWords reports whether words holds said as whole words: an answer of "42" is not said
// by "142 files".
func saysWholeWords(words, said string) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	for at := 0; ; {
		i := strings.Index(words[at:], said)
		if i < 0 {
			return false
		}
		start := at + i
		before, _ := utf8.DecodeLastRuneInString(words[:start])
		after, _ := utf8.DecodeRuneInString(words[start+len(said):])
		if !word(before) && !word(after) {
			return true
		}
		at = start + 1
	}
}
