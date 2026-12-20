package orcarpc

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	terminalFileLocation = regexp.MustCompile(`(?::(\d+)(?::(\d+))?:?|\((\d+)(?:,\s*(\d+))?\)|#L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?)$`)
	terminalFileExt      = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9_+]*$`)
	terminalRSpecID      = regexp.MustCompile(`\.rb\[\d+(?:[:,]\d+)*\]$`)
	terminalScriptHost   = regexp.MustCompile(`(?i)\.(?:vb[es]|jse?|ws[cf])\(\d+, \d+\) \S`)
	terminalNimLocation  = regexp.MustCompile(`(?i)\.nim(?:s|ble)?\(\d+(?:, \d+)?\) +\S`)
)

// SplitTerminalFileLocation separates a terminal file path from its optional
// one-based line and column. RSpec example IDs identify examples, not lines.
func SplitTerminalFileLocation(raw string) (path string, line, column int) {
	path = strings.TrimSpace(raw)
	if strings.HasSuffix(path, "]") {
		if match := terminalRSpecID.FindStringIndex(path); match != nil {
			return path[:match[0]+len(".rb")], 0, 0
		}
	}
	location := path
	// Qt Test prints Loc: [path(line)]. Accept both the diagnostic and
	// the bracketed link text without treating arbitrary brackets as a suffix.
	enclosed := strings.TrimPrefix(path, "Loc: ")
	bracketed := strings.HasPrefix(enclosed, "[") && strings.HasSuffix(enclosed, ")]")
	if bracketed {
		location = enclosed[1 : len(enclosed)-1]
	} else if match := terminalScriptHost.FindStringIndex(path); match != nil {
		// cscript appends an arbitrary diagnostic source after the location.
		location = path[:match[0]+strings.IndexByte(path[match[0]:match[1]], ')')+1]
	} else if match := terminalNimLocation.FindStringIndex(path); match != nil {
		// Nim appends the procedure name or generic instantiation message.
		location = path[:match[0]+strings.IndexByte(path[match[0]:match[1]], ')')+1]
	}
	loc := terminalFileLocation.FindStringSubmatchIndex(location)
	if loc == nil || loc[0] == 0 {
		return path, 0, 0
	}
	prefix := location[:loc[0]]
	for i := 2; i < len(loc); i += 4 {
		if loc[i] < 0 {
			continue
		}
		if bracketed && i != 6 {
			break
		}
		if i == 2 && (strings.EqualFold(prefix, "file") || strings.EqualFold(prefix, "http") || strings.EqualFold(prefix, "https")) {
			break
		}
		// Catch2 prints path(line) alone. Require an extension for a bare
		// number so a directory such as Photos(3) remains a literal path.
		if i == 6 && loc[i+2] < 0 && !terminalFileExt.MatchString(prefix) {
			break
		}
		line, err := strconv.Atoi(location[loc[i]:loc[i+1]])
		if err != nil || line < 1 {
			break
		}
		if loc[i+2] >= 0 {
			column, err = strconv.Atoi(location[loc[i+2]:loc[i+3]])
			if err != nil {
				return path, 0, 0
			}
		}
		return prefix, line, column
	}
	return path, 0, 0
}
