package botbundle

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/botsecret"
)

// Flag is a reason to look at a line before trusting a bundle or handing one on; none never means the
// text is safe. Line counts from 1, 0 for the whole file.
type Flag struct {
	What  string // "Possible secret"
	Where string // a file's path or an automation's name
	Line  int
}

var (
	fetchTool   = `(?:curl|wget|irm|iwr|invoke-restmethod|invoke-webrequest)(?:\.exe)?`
	shell       = `(?:sudo\s+)?(?:\S*/)?(?:sh|bash|zsh|dash|ksh|fish|pwsh|powershell|cmd|iex|invoke-expression|python3?|node|perl|ruby)(?:\.exe)?`
	pipeToShell = regexp.MustCompile(`(?i)\b` + fetchTool + `\b[^\n|]*\|\s*` + shell + `(?:\s|$|["'` + "`" + `)])` +
		`|(?:<\(|\$\(|\b(?:iex|invoke-expression)\s*\(+)\s*` + fetchTool + `\b|\b(?:iex|invoke-expression)\s*\(+\s*new-object\b`)
	sudo     = regexp.MustCompile("(?i)(?:^|[|;&$`]|\\brunas\\b)\\s*(?:\\S*/)?(?:sudo|doas)(?:\\.exe)?\\s+\\S")
	sendFile = regexp.MustCompile(`(?i)\bcurl\b[^\n]*(?:\s(?:-T|--upload-file)[ =]?\S|\s(?:-d|--data(?:-binary|-raw|-urlencode|-ascii)?|--json)[ =]?["']?@|\s(?:-F|--form)[ =]?["']?[^\s=]+=@)`)
)

// Check lists what in the bundle's words is worth a look, in the order its parts are shown.
func Check(b Bundle) []Flag {
	var flags []Flag
	file := func(name string) {
		data := b.Files[name]
		if strings.HasPrefix(name, "skills/") && Runnable(name, data) {
			flags = append(flags, Flag{What: "Runnable file", Where: name})
		}
		if utf8.Valid(data) {
			flags = append(flags, checkText(name, string(data))...)
		}
	}
	if _, ok := b.Files[SoulName]; ok {
		file(SoulName)
	}
	for _, s := range b.Skills() {
		for _, name := range s.Files {
			file(name)
		}
	}
	for _, a := range b.Automations {
		flags = append(flags, checkText(a.Name, a.Prompt)...)
	}
	for _, name := range b.Memory() {
		file(name)
	}
	return flags
}

// commandWord finds the lines worth the three expressions above, which are slow over a long text:
// each needs one of these words.
func commandWord(line string) bool {
	line = strings.ToLower(line)
	for _, word := range []string{"curl", "wget", "irm", "iwr", "iex", "invoke-", "sudo", "doas"} {
		if strings.Contains(line, word) {
			return true
		}
	}
	return false
}

func checkText(where, text string) []Flag {
	var flags []Flag
	for i, line := range strings.Split(text, "\n") {
		add := func(what string) { flags = append(flags, Flag{What: what, Where: where, Line: i + 1}) }
		if botsecret.LooksSecret(line) {
			add("Possible secret")
		}
		if commandWord(line) {
			if pipeToShell.MatchString(line) {
				add("Runs a downloaded script")
			}
			if sudo.MatchString(line) {
				add("Runs as administrator")
			}
			if sendFile.MatchString(line) {
				add("Sends a file")
			}
		}
		if strings.IndexFunc(line, hidden) >= 0 {
			add("Hidden characters")
		}
	}
	return flags
}

// hidden matches characters that change or carry text without showing: bidirectional controls, zero
// widths other than the joiners emoji and some scripts need, and the tag block.
func hidden(r rune) bool {
	switch {
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r >= 0xe0000 && r <= 0xe007f:
		return true
	case r == 0x200b, r == 0x2060, r == 0x00ad, r >= 0x2061 && r <= 0x2064:
		return true
	}
	return false
}

var secretOption = regexp.MustCompile(`(?i)(?:^|[-_])(?:password|passwd|passphrase|pass|pwd|token|secret|key|apikey|credentials?|auth|authorization|bearer|cookie|pat)$`)

// ToolSecret reports whether a tool's address or command looks like it carries what signs it in:
// a key in a URL, or a value given to an option such as --api-key.
func ToolSecret(t Tool) bool {
	for i, word := range append([]string{t.URL}, t.Command...) {
		if word == "" {
			continue
		}
		// Redact also knows a key by the name of the URL parameter that carries it.
		if _, left := botsecret.Redact(word); left > 0 || botsecret.LooksSecret(word) || botsecret.FindSecret([]byte(word)) != 0 {
			return true
		}
		if strings.Contains(word, "://") {
			if u, err := url.Parse(word); err != nil || u.User != nil {
				return true
			}
		}
		if i == 0 {
			continue
		}
		// i-1 is word's place in the command; the first is the program.
		name, value, given := strings.Cut(word, "=")
		if i < 2 || !strings.HasPrefix(word, "-") && !given || !secretOption.MatchString(strings.TrimLeft(name, "-")) {
			continue
		}
		if given && value != "" || !given && i < len(t.Command) && !strings.HasPrefix(t.Command[i], "-") {
			return true
		}
	}
	return false
}
