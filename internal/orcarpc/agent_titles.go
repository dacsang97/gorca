package orcarpc

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	defaultTerminalTitleRe = regexp.MustCompile(`^(?i)terminal(?:\s+\d+)?$`)
	statusWithContextRe    = regexp.MustCompile(`^(?i)(?:ready|idle|done)(?:\s+\([^)]*\))?$`)
	windowsDrivePathRe     = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	// `claude agents` (bare, quoted, or by path) opens Claude Code's agent manager, not a session.
	claudeManagementTitleRe = regexp.MustCompile(`(?i)^\s*(?:"(?:.*[\\/])?claude(?:\.(?:exe|cmd|bat|ps1))?"|'(?:.*[\\/])?claude(?:\.(?:exe|cmd|bat|ps1))?'|(?:.*[\\/])?claude(?:\.(?:exe|cmd|bat|ps1))?)\s+agents\s*$`)
)

// IsClaudeManagementTitle reports Claude Code's `claude agents` management screen title,
// which names neither a conversation nor an agent turn.
func IsClaudeManagementTitle(title string) bool {
	return claudeManagementTitleRe.MatchString(title)
}

var agentIdentityNamesLower = []string{
	"claude",
	"claude code",
	"codex",
	"gemini",
	"gemini cli",
	"opencode",
	"omp",
	"cursor",
	"aider",
	"pi",
	"amp",
	"droid",
	"devin",
	"goose",
	"cline",
	"roo",
	"windsurf",
	"antigravity",
	"agy",
	"jcode",
	"hermes",
	"zcode",
	"cursor agent",
}

var agentIdentitySuffixes = []string{
	" ready",
	" idle",
	" done",
	" working",
	" thinking",
	" running",
	" waiting",
	" permission required",
	" - action required",
}

// NormalizeAgentTitle strips animated CLI spinner glyphs, status prefixes, Nerd Font PUA
// codepoints, pictographs, and redundant whitespace. Pure-spinner inputs collapse to "".
func NormalizeAgentTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for {
		trimmed := s
		for _, pfx := range []string{"π ", "[ ! ] ", "[ . ] ", "[!] ", "[.] ", ". ", "* "} {
			if strings.HasPrefix(trimmed, pfx) {
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, pfx))
			}
		}
		r, sz := utf8.DecodeRuneInString(trimmed)
		if r != utf8.RuneError && isAgentTitleDecorationRune(r) {
			trimmed = strings.TrimSpace(trimmed[sz:])
		}
		if trimmed == s {
			break
		}
		s = trimmed
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		switch {
		case isAgentTitleDecorationRune(r):
			continue
		case r == '\uFE0E' || r == '\uFE0F' || r == '\u200D':
			continue
		case r >= 0xE000 && r <= 0xF8FF:
			continue
		case r >= 0xF0000 && r <= 0x10FFFF:
			continue
		case r >= 0x1F000 && r <= 0x1FAFF:
			continue
		case r >= 0x2600 && r <= 0x27BF:
			continue
		case unicode.IsSpace(r):
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		default:
			b.WriteRune(r)
			prevSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func isAgentTitleDecorationRune(r rune) bool {
	if r >= 0x2800 && r <= 0x28FF {
		return true
	}
	if r >= 0x25D0 && r <= 0x25D3 {
		return true
	}
	switch r {
	case '\u2722', '\u2733', '\u2736', '\u273B', '\u273D', '\u00B7':
		return true
	}
	return false
}

// PromptDerivedTitle derives a bounded single-line conversation title from an agent prompt,
// matching Gorca's session-tab prompt title formatting.
func PromptDerivedTitle(prompt string) string {
	if len(prompt) > 1024 {
		prompt = prompt[:1024]
	}
	prompt = strings.TrimSpace(prompt)
	if n := strings.IndexAny(prompt, "\n\r.!?;。！？；"); n >= 0 {
		prompt = prompt[:n]
	}
	title := NormalizeAgentTitle(prompt)
	if runes := []rune(title); len(runes) > 56 {
		title = strings.TrimSpace(string(runes[:55])) + "…"
	}
	return title
}

// ConversationTitleOrEmpty returns a normalized conversation name if `raw` actually names a
// conversation/task, or "" when `raw` is a generic placeholder ("Terminal", "Terminal 1", "Agent"),
// an agent identity/status label ("Claude Code", "Codex working", "Ready"), or a cwd path
// ("~/project", "/Users/...", "orca/workspaces"), matching upstream `getAgentRowConversationName`.
func ConversationTitleOrEmpty(raw, agentType string) string {
	stripped := NormalizeAgentTitle(raw)
	if stripped == "" {
		return ""
	}
	lower := strings.ToLower(stripped)
	if lower == "agent" || lower == "chat" || defaultTerminalTitleRe.MatchString(stripped) || statusWithContextRe.MatchString(stripped) {
		return ""
	}
	if isAgentIdentityStatusTitle(lower, strings.ToLower(strings.TrimSpace(agentType))) {
		return ""
	}
	if isAgentCLIInvocationTitle(stripped, strings.ToLower(strings.TrimSpace(agentType))) {
		return ""
	}
	if IsClaudeManagementTitle(stripped) || isCwdLikeTitle(stripped) {
		return ""
	}
	return stripped
}

func isAgentIdentityStatusTitle(titleLower, agentTypeLower string) bool {
	if agentTypeLower != "" && matchesIdentityStatus(titleLower, agentTypeLower) {
		return true
	}
	for _, identity := range agentIdentityNamesLower {
		if matchesIdentityStatus(titleLower, identity) {
			return true
		}
	}
	return false
}

func matchesIdentityStatus(titleLower, identityLower string) bool {
	if titleLower == identityLower {
		return true
	}
	for _, suffix := range agentIdentitySuffixes {
		if titleLower == identityLower+suffix {
			return true
		}
	}
	return false
}

func isCwdLikeTitle(title string) bool {
	if strings.HasPrefix(title, "~") || strings.HasPrefix(title, "/") || strings.HasPrefix(title, `\`) || windowsDrivePathRe.MatchString(title) {
		return true
	}
	return !strings.ContainsAny(title, " \t") && strings.ContainsAny(title, `/\`)
}

// isAgentCLIInvocationTitle reports shell command-line titles like
// "agy --dangerously-skip-permissions" or "/usr/local/bin/claude --resume".
// Those name the launched binary and flags, not a conversation.
func isAgentCLIInvocationTitle(title, agentTypeLower string) bool {
	fields := strings.Fields(title)
	if len(fields) < 2 {
		return false
	}
	flag := fields[1]
	if len(flag) < 2 || flag[0] != '-' {
		return false
	}
	cmd := strings.Trim(fields[0], `"'`)
	if idx := strings.LastIndexAny(cmd, `/\`); idx >= 0 {
		cmd = cmd[idx+1:]
	}
	cmd = strings.ToLower(cmd)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		cmd = strings.TrimSuffix(cmd, ext)
	}
	if cmd == "" {
		return false
	}
	if agentTypeLower != "" && cmd == agentTypeLower {
		return true
	}
	for _, identity := range agentIdentityNamesLower {
		if !strings.Contains(identity, " ") && cmd == identity {
			return true
		}
	}
	return false
}
