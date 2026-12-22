package chatpane

import (
	"regexp"
	"strings"
)

// Orca's visual and webhook lines (::orca-visual{file="chart.html" title="…"},
// ::orca-webhook{hook="wh_…"}): a whole line, up to three spaces in. They show as a card in the
// chat and mean nothing pasted elsewhere.
var (
	visualDirectiveLine  = regexp.MustCompile(`^ {0,3}::orca-visual\{([^\n]*)\}[ \t]*\r?$`)
	webhookDirectiveLine = regexp.MustCompile(`^ {0,3}::orca-webhook\{([^\n]*)\}[ \t]*\r?$`)
	directiveFile        = regexp.MustCompile(`(?:^|\s)file="([\p{L}\p{N}][\p{L}\p{M}\p{N}._-]*\.html)"`)
	directiveHook        = regexp.MustCompile(`(?:^|\s)hook="(wh_[A-Za-z0-9_-]+)"`)
)

// isVisualDirectiveLine says the line is a visual or webhook line Orca draws as a card.
func isVisualDirectiveLine(line string) bool {
	if m := visualDirectiveLine.FindStringSubmatch(line); m != nil {
		f := directiveFile.FindStringSubmatch(m[1])
		return f != nil && len(f[1]) <= 128 && !strings.Contains(f[1], "..")
	}
	if m := webhookDirectiveLine.FindStringSubmatch(line); m != nil {
		return directiveHook.MatchString(m[1])
	}
	return false
}

// withoutVisualDirectiveLines is text less its visual lines outside code, as Orca copies and
// quotes a reply: a removed line takes one blank neighbour with it so the gap closes.
func withoutVisualDirectiveLines(text string) string {
	if !strings.Contains(text, "::orca-visual{") && !strings.Contains(text, "::orca-webhook{") {
		return text
	}
	fence := ""
	skipBlank := false
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		bare := strings.TrimSuffix(line, "\r")
		blank := strings.TrimSpace(bare) == ""
		if skipBlank && blank {
			skipBlank = false
			continue
		}
		skipBlank = false
		trimmed := strings.TrimLeft(bare, " ")
		if marker := fenceMarker(trimmed); marker != "" && len(bare)-len(trimmed) <= 3 {
			switch {
			case fence == "":
				fence = marker
			case strings.HasPrefix(marker, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, marker[:1])) == "":
				fence = ""
			}
			kept = append(kept, line)
			continue
		}
		if fence == "" && isVisualDirectiveLine(line) {
			skipBlank = len(kept) == 0 || strings.TrimSpace(strings.TrimSuffix(kept[len(kept)-1], "\r")) == ""
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// fenceMarker is the run of ``` or ~~~ a code fence line opens with, "" otherwise.
func fenceMarker(line string) string {
	for _, ch := range []byte{'`', '~'} {
		n := 0
		for n < len(line) && line[n] == ch {
			n++
		}
		if n >= 3 {
			return line[:n]
		}
	}
	return ""
}
