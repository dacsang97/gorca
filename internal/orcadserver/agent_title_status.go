package orcadserver

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Terminal-title activity as Orca classifies it: an agent title reports a
// running turn, a prompt that needs the user, or rest. "" means the title says
// nothing about an agent.
const (
	titleStatusWorking    = "working"
	titleStatusPermission = "permission"
	titleStatusIdle       = "idle"
)

const (
	claudeIdleGlyph         = "✳" // ✳
	geminiWorkingGlyph      = "✦" // ✦
	geminiSilentWorkGlyph   = "⏲" // ⏲
	geminiIdleGlyph         = "◇" // ◇
	geminiPermissionGlyph   = "✋" // ✋
	dshWhaleGlyph           = "\U0001F40B"
	titleWrapperSeparator   = " | "
	cursorNativeTitleLower  = "cursor agent"
	openCodeNativeHeaderTag = "OC"
)

// Names that, as whole title tokens, mark a title as an agent's own frame.
var legacyTitleAgentNames = []string{
	"claude", "openclaude", "codex", "copilot", "cursor", "gemini", "antigravity",
	"opencode", "opencode2", "mimo", "openclaw", "aider", "grok", "devin", "zcode", "jcode",
}

var (
	piStateMarkerRe       = regexp.MustCompile(`(?:^|[\s|])(π|Pi|OMP)[ \t]+[:!>](?:\s|$)`)
	piStateTitleLeadRe    = regexp.MustCompile(`^(?:[^\x{2800}-\x{28ff}\x{25d0}-\x{25d3}]*\|)?\s*(?:[^\p{L}\p{N}\s|\x{2800}-\x{28ff}\x{25d0}-\x{25d3}]+\s+)?$`)
	geminiIdentityFrameRe = regexp.MustCompile(`^gemini(?: cli)?(?:\s+(?:ready|idle|done|working|thinking|running))?(?:\s*-\s*action required)?$`)
	cursorStatusTitleRe   = regexp.MustCompile(`\s-\s(\x{23F3} Working(?: [.\x{B7}]{3})?|\x{2328}\x{FE0F}? Running shell command|\x{1F9ED} Planning|\x{1F4CB} Queued|\x{2753} Waiting for you|\x{1F510} Waiting for confirmation|\x{2705} Ready)(?: \(.*\))?$`)
	cursorSpinnerTitleRe  = regexp.MustCompile(`^[\x{2800}-\x{28ff}] Cursor Agent$`)
)

var cursorStatusByEmoji = map[rune]string{
	0x23F3:  titleStatusWorking,
	0x2328:  titleStatusWorking,
	0x1F9ED: titleStatusWorking,
	0x1F4CB: titleStatusWorking,
	0x2753:  titleStatusPermission,
	0x1F510: titleStatusPermission,
	0x2705:  titleStatusIdle,
}

func isAgentNameBoundaryRune(r rune) bool {
	return r < utf8.RuneSelf && (r == '_' || r == '.' || r == '/' || r == '\\' || r == '-' ||
		(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
}

func isWordOrHyphenRune(r rune) bool {
	return r < utf8.RuneSelf && (r == '_' || r == '-' ||
		(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
}

// titleHasBoundedWord reports `word` (ASCII, matched case-insensitively) where the
// preceding rune is not a word/path rune and the following rune is rejected by
// `rightBlocked`. Path and hyphenated fragments therefore never match.
func titleHasBoundedWord(title, word string, rightBlocked func(rune) bool) bool {
	low := strings.ToLower(title)
	for from := 0; from <= len(low)-len(word); {
		i := strings.Index(low[from:], word)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(word)
		leftOK := start == 0
		if !leftOK {
			prev, _ := utf8.DecodeLastRuneInString(low[:start])
			leftOK = !isAgentNameBoundaryRune(prev)
		}
		rightOK := end == len(low)
		if !rightOK {
			next, _ := utf8.DecodeRuneInString(low[end:])
			rightOK = !rightBlocked(next)
		}
		if leftOK && rightOK {
			return true
		}
		from = start + 1
	}
	return false
}

// titleHasAgentName matches a whole agent-name token, allowing a Windows launcher
// suffix (`codex.exe`) and rejecting cwd paths and hyphenated names.
func titleHasAgentName(title, name string) bool {
	if titleHasBoundedWord(title, name, isAgentNameBoundaryRune) {
		return true
	}
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		if titleHasBoundedWord(title, name+ext, isAgentNameBoundaryRune) {
			return true
		}
	}
	return false
}

func titleHasAnyLegacyAgentName(title string) bool {
	for _, name := range legacyTitleAgentNames {
		if titleHasAgentName(title, name) {
			return true
		}
	}
	return false
}

func titleHasStrongKeyword(title string, words ...string) bool {
	for _, w := range words {
		if titleHasBoundedWord(title, w, isWordOrHyphenRune) {
			return true
		}
	}
	return false
}

func titleHasIdleKeyword(title string) bool {
	return titleHasStrongKeyword(title, "ready", "idle", "done")
}

func titleHasWorkingKeyword(title string) bool {
	return titleHasStrongKeyword(title, "working", "thinking", "running")
}

func titleHasPermissionKeyword(title string) bool {
	return titleHasStrongKeyword(title, "action required", "permission", "waiting")
}

// titleWrapperSegments returns the whole title followed by each wrapped remainder
// after a ` | ` multiplexer/ssh prefix, so `tmux | claude - action required` still
// exposes the agent frame.
func titleWrapperSegments(title string) []string {
	segments := []string{title}
	idx := strings.Index(title, titleWrapperSeparator)
	for idx >= 0 {
		wrapped := strings.TrimSpace(title[idx+len(titleWrapperSeparator):])
		dup := false
		for _, s := range segments {
			if s == wrapped {
				dup = true
				break
			}
		}
		if wrapped != "" && !dup {
			segments = append(segments, wrapped)
		}
		next := strings.Index(title[idx+len(titleWrapperSeparator):], titleWrapperSeparator)
		if next < 0 {
			break
		}
		idx += len(titleWrapperSeparator) + next
	}
	return segments
}

func titleContainsAgentSpinner(title string) bool {
	return strings.IndexFunc(title, func(r rune) bool {
		return isBrailleSpinnerRune(r) || isQuarterCircleSpinnerRune(r)
	}) >= 0
}

func hasGeminiStatusGlyph(title string) bool {
	return strings.Contains(title, geminiPermissionGlyph) ||
		strings.Contains(title, geminiWorkingGlyph) ||
		strings.Contains(title, geminiSilentWorkGlyph) ||
		strings.Contains(title, geminiIdleGlyph)
}

func isLeadingAgentTitleDecorationRune(r rune) bool {
	switch r {
	case 0x2733, 0x2726, 0x23F2, 0x25C7, 0x270B, 0x25B2:
		return true
	}
	return isBrailleSpinnerRune(r) || isQuarterCircleSpinnerRune(r)
}

// stripLeadingAgentTitleDecoration removes one leading status glyph run or a
// legacy ". " / "* " prefix, matching Orca's agent title decoration rule.
func stripLeadingAgentTitleDecoration(title string) string {
	if strings.HasPrefix(title, ". ") || strings.HasPrefix(title, "* ") {
		return strings.TrimLeft(title[2:], " \t")
	}
	rest := strings.TrimLeftFunc(title, isLeadingAgentTitleDecorationRune)
	if rest == title {
		return title
	}
	return strings.TrimLeft(rest, " \t\r\n")
}

func isGeminiTerminalTitle(title string) bool {
	if strings.Contains(title, dshWhaleGlyph) {
		return false
	}
	if hasGeminiStatusGlyph(title) {
		return true
	}
	// A decorated Claude task can mention Gemini; behind a glyph only a Gemini label frame claims identity.
	for _, seg := range titleWrapperSegments(title) {
		body := stripLeadingAgentTitleDecoration(seg)
		if body != strings.TrimLeft(seg, " \t") && !geminiIdentityFrameRe.MatchString(strings.ToLower(strings.TrimSpace(body))) {
			return false
		}
	}
	// agy model names carry Gemini tokens.
	if titleHasAgentName(title, "antigravity") || titleHasAgentName(title, "agy") {
		return false
	}
	return titleHasAgentName(title, "gemini")
}

func isCursorAgentTitle(title string) bool {
	trimmed := strings.TrimSpace(title)
	switch strings.ToLower(trimmed) {
	case cursorNativeTitleLower, "cursor ready", "cursor - action required":
		return true
	}
	return cursorSpinnerTitleRe.MatchString(trimmed)
}

func cursorTitleStatus(title string) string {
	m := cursorStatusTitleRe.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil {
		return ""
	}
	r, _ := utf8.DecodeRuneInString(m[1])
	return cursorStatusByEmoji[r]
}

// isOpenCodeNativeTitle matches OpenCode's `OC | <session>` envelope, optionally
// behind one status glyph or one wrapper label that does not start with a spinner.
func isOpenCodeNativeTitle(title string) bool {
	matchDirect := func(s string) bool {
		s = strings.TrimLeft(s, " \t")
		if r, sz := utf8.DecodeRuneInString(s); r == 0x25A3 || isBrailleSpinnerRune(r) {
			if !strings.HasPrefix(s[sz:], " ") {
				return false
			}
			s = s[sz+1:]
		}
		if !strings.HasPrefix(s, openCodeNativeHeaderTag+" |") {
			return false
		}
		rest := s[len(openCodeNativeHeaderTag)+2:]
		trimmed := strings.TrimLeft(rest, " \t")
		return len(trimmed) < len(rest) && trimmed != "" && !strings.HasPrefix(trimmed, " ")
	}
	if matchDirect(title) {
		return true
	}
	head, rest, ok := strings.Cut(strings.TrimLeft(title, " \t"), titleWrapperSeparator)
	if !ok || head == "" || strings.Contains(head, "|") {
		return false
	}
	if r, _ := utf8.DecodeRuneInString(head); r == 0x25A3 || isBrailleSpinnerRune(r) {
		return false
	}
	return matchDirect(rest)
}

func isPiTitle(trimmed string) bool {
	low := strings.ToLower(trimmed)
	return strings.HasPrefix(trimmed, "π") || strings.HasPrefix(low, "pi ") || low == "pi"
}

// titleAgentStatus ports Orca's detectAgentStatusFromTitle for the agents GOrca
// tracks. agy titles carry its conversation summary, so keywords inside them never
// mean a permission prompt; agy waits arrive only through hooks.
func titleAgentStatus(title string) string {
	if title == "" || orcarpc.IsClaudeManagementTitle(title) {
		return ""
	}
	if st := cursorTitleStatus(title); st != "" {
		return st
	}
	if strings.ToLower(strings.TrimSpace(title)) == cursorNativeTitleLower {
		return ""
	}
	if isOpenCodeNativeTitle(title) {
		if titleContainsAgentSpinner(title) {
			return titleStatusWorking
		}
		return titleStatusIdle
	}
	if !strings.Contains(title, dshWhaleGlyph) {
		switch {
		case strings.Contains(title, geminiPermissionGlyph):
			return titleStatusPermission
		case strings.Contains(title, geminiWorkingGlyph), strings.Contains(title, geminiSilentWorkGlyph):
			return titleStatusWorking
		case strings.Contains(title, geminiIdleGlyph):
			return titleStatusIdle
		}
	}
	if strings.HasPrefix(title, claudeIdleGlyph+" ") || title == claudeIdleGlyph {
		return titleStatusIdle
	}
	if titleContainsAgentSpinner(title) {
		return titleStatusWorking
	}
	if isPiTitle(title) {
		return titleStatusIdle
	}
	hasDroid := titleHasAgentName(title, "droid")
	hasLegacy := titleHasAnyLegacyAgentName(title)
	if !hasLegacy && !hasDroid && !titleHasAgentName(title, "hermes") && !titleHasAgentName(title, "agy") {
		return ""
	}
	for _, seg := range titleWrapperSegments(title) {
		if titleHasAgentName(seg, "agy") || titleHasAgentName(seg, "antigravity") {
			continue
		}
		if (titleHasAnyLegacyAgentName(seg) || titleHasAgentName(seg, "droid") || titleHasAgentName(seg, "hermes")) &&
			titleHasPermissionKeyword(seg) {
			return titleStatusPermission
		}
	}
	switch {
	case titleHasIdleKeyword(title):
		return titleStatusIdle
	case titleHasWorkingKeyword(title):
		return titleStatusWorking
	case strings.HasPrefix(title, ". "):
		return titleStatusWorking
	case strings.HasPrefix(title, "* "):
		return titleStatusIdle
	}
	// Droid hooks own completion; a name-only title cannot end a still-running tool.
	if hasDroid && !hasLegacy {
		return ""
	}
	return titleStatusIdle
}

// titleAgentIdentity ports Orca's getAgentLabel ladder: a Claude prefix outranks
// agent names in task text, then whole-token agent names, then Claude's generic
// spinner. Substrings inside paths or hyphenated words never identify an agent.
func titleAgentIdentity(title string) string {
	if title == "" || orcarpc.IsClaudeManagementTitle(title) {
		return ""
	}
	low := strings.ToLower(title)
	if isOpenCodeNativeTitle(title) {
		if strings.Contains(low, "opencode 2") || titleHasAgentName(title, "opencode2") {
			return "opencode2"
		}
		return "opencode"
	}
	if strings.HasPrefix(title, claudeIdleGlyph+" ") || title == claudeIdleGlyph ||
		strings.HasPrefix(title, ". ") || strings.HasPrefix(title, "* ") {
		return "claude"
	}
	// A wrapper and configured glyph can precede a native state marker;
	// ordinary task text and another agent's spinner cannot.
	if m := piStateMarkerRe.FindStringSubmatchIndex(title); m != nil && piStateTitleLeadRe.MatchString(title[:m[2]]) {
		if title[m[2]:m[3]] == "OMP" {
			return "omp"
		}
		return "pi"
	}
	if strings.HasPrefix(strings.ToUpper(title), "OMP") {
		return "omp"
	}
	if isPiTitle(title) {
		return "pi"
	}
	if strings.Contains(title, dshWhaleGlyph) {
		return "dsh"
	}
	if isGeminiTerminalTitle(title) {
		return "gemini"
	}
	for _, c := range []struct{ name, agent string }{
		{"codex", "codex"},
		{"openclaude", "openclaude"},
		{"copilot", "copilot"},
		{"grok", "grok"},
		{"devin", "devin"},
		{"jcode", "jcode"},
		{"antigravity", "antigravity"},
		{"agy", "antigravity"},
		{"opencode2", "opencode2"},
		{"opencode", "opencode"},
		{"aider", "aider"},
	} {
		if titleHasAgentName(title, c.name) {
			return c.agent
		}
	}
	if isCursorAgentTitle(title) {
		return "cursor"
	}
	if titleHasAgentName(title, "droid") {
		return "droid"
	}
	if titleHasAgentName(title, "hermes") {
		return "hermes"
	}
	if titleHasAgentName(title, "qoder") {
		return "qoder"
	}
	if titleHasAgentName(title, "zcode") {
		return "zcode"
	}
	if titleContainsAgentSpinner(title) {
		if isCursorAgentTitle(title) || strings.Contains(low, "openclaude") {
			return ""
		}
		return "claude"
	}
	trimmed := strings.TrimLeft(title, " \t")
	if strings.HasPrefix(strings.ToLower(trimmed), "claude") && titleHasAgentName(trimmed, "claude") {
		return "claude"
	}
	return ""
}

// titleStatusRowState maps title activity onto a pane agent state the way Orca's
// title-derived rows do: a permission title needs the user ("waiting") and any other
// title is at rest ("idle"). Only an observed turn end turns rest into "done".
func titleStatusRowState(status string) string {
	switch status {
	case titleStatusWorking:
		return "working"
	case titleStatusPermission:
		return "waiting"
	}
	return "idle"
}
