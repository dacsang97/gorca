// Package botsecret is the one place that tells what in a bot's text looks like a secret: key
// shapes, lines that name a secret and give it a value, key blocks, and the files and folders other
// bot apps keep keys, logins and chat history in. orcad and the CLI both use it.
package botsecret

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// Shape matches key material and well-known token shapes inside text. Each needs a non-word
// character (or the start) before it, so kebab-case words that happen to contain "sk-" or "xox"
// ("task-management-skill") are not secrets.
var Shape = regexp.MustCompile(strings.Join([]string{
	`(?:^|[^A-Za-z0-9_-])sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}`,
	`(?:^|[^A-Za-z0-9_])(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`,
	`(?:^|[^A-Za-z0-9_])gh[pousr]_[A-Za-z0-9]{30,}`,
	`(?:^|[^A-Za-z0-9_])github_pat_[A-Za-z0-9_]{30,}`,
	`(?:^|[^A-Za-z0-9_-])xox[abprs]-[A-Za-z0-9-]{10,}`,
	`(?:^|[^A-Za-z0-9_-])xapp-[0-9]-[A-Za-z0-9-]{10,}`,
	`(?:^|[^A-Za-z0-9])(?:AKIA|ASIA)[0-9A-Z]{16}(?:[^A-Za-z0-9]|$)`,
	`(?:^|[^A-Za-z0-9_])AIza[0-9A-Za-z_\-]{35}`,
	`(?:^|[^A-Za-z0-9_-])eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`,
	`(?im)(?:^|[^A-Za-z0-9_])(?:password|passwd|api[_-]?key|secret[_-]?key)\s*[:=]\s*\S{6,}`,
	`-----BEGIN [A-Z ]*PRIVATE KEY`,
}, "|"))

// Orca's line checks: a secret word, then a value ("password: x", "API key is x", "Bearer x"),
// matched with camelCase and snake_case split into words; and key shapes no word names.
var (
	secretLine  = regexp.MustCompile(`(?i)\b(passwords?|passwd|passcodes?|pins?|api ?keys?|secrets?|tokens?|private ?keys?|cookies?|credentials?|authorization)\b.*?(:|=|\bis\b)\s*\S|\bbearer\s+\S`)
	secretShape = regexp.MustCompile(`\b(sk-[\w-]{8,}|sk-ant-[\w-]{8,}|xox[abprse]-[\w-]{8,}|xapp-[\w-]{8,}|gh[opsu]_\w{8,}|github_pat_\w{8,}|AKIA[0-9A-Z]{12,}|AIza[\w-]{20,}|tvly-[\w-]{8,}|eyJ[\w-]{10,}\.[\w-]{10,}\.[\w-]{5,})`)
	urlQuery    = regexp.MustCompile("(?i)\\b([a-z][a-z0-9+.-]*://)(?:[^\\s/@\"'`<>]+@)?([^\\s?#\"'`<>]*)\\?[^\\s#\"'`<>]*")
	keyStart    = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----`)
	keyEnd      = regexp.MustCompile(`-----END [A-Z0-9 ]+-----`)
	camel       = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// LeftOut replaces a line that looked like it held a secret.
const LeftOut = "[line left out: it looked like it held a secret]"

func words(line string) string {
	return strings.NewReplacer("_", " ", "-", " ").Replace(camel.ReplaceAllString(line, "$1 $2"))
}

// LooksSecret reports whether one line looks like it holds a secret.
func LooksSecret(line string) bool {
	return secretLine.MatchString(words(line)) || secretShape.MatchString(line) || Shape.MatchString(line)
}

// Redact is text with each line that looks like it holds a secret replaced by LeftOut, and how
// many were. URLs lose their query and sign-in part; a key block (BEGIN ... END) is left out
// whole, to the end if it never ends.
func Redact(text string) (string, int) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	left := 0
	inBlock := false
	for _, raw := range lines {
		if !inBlock && keyStart.MatchString(raw) {
			left++
			out = append(out, LeftOut)
			inBlock = !keyEnd.MatchString(keyStart.ReplaceAllString(raw, ""))
			continue
		}
		if inBlock {
			inBlock = !keyEnd.MatchString(raw)
			continue
		}
		line := urlQuery.ReplaceAllString(raw, "$1$2?…")
		if LooksSecret(line) || hasSecretParam(raw) {
			left++
			out = append(out, LeftOut)
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), left
}

var secretParamWords = map[string]bool{"key": true, "apikey": true, "token": true, "secret": true, "password": true, "passwd": true, "pwd": true, "sig": true, "signature": true, "auth": true, "credential": true, "credentials": true}

// hasSecretParam: a URL query parameter whose name says it carries a key (api_key=, accessToken=).
func hasSecretParam(line string) bool {
	for _, w := range strings.Fields(line) {
		i := strings.Index(w, "://")
		if i <= 0 {
			continue
		}
		q := strings.Index(w[i:], "?")
		if q < 0 {
			continue
		}
		vals, _ := url.ParseQuery(strings.SplitN(w[i+q+1:], "#", 2)[0])
		for name, vs := range vals {
			for _, part := range strings.Fields(strings.ToLower(strings.ReplaceAll(words(name), ".", " "))) {
				if secretParamWords[part] && len(vs) > 0 && vs[0] != "" {
					return true
				}
			}
		}
	}
	return false
}

// Files and folders that hold keys, logins or chat history in OpenClaw, Hermes and OpenBot.
var (
	neverReadName   = regexp.MustCompile(`(?i)^(\.env.*|auth\.json|(openclaw|clawdbot|moltbot)\.json|config\.ya?ml|auth-profiles.*|.*\.(pem|key|p12|keychain|keychain-db|sqlite|db|db-wal|db-shm)|.*(secret|token|credential|password).*)$`)
	neverReadFolder = regexp.MustCompile(`(?i)^(credentials|devices|identity|sessions|vault|mcp-tokens|logs|sandboxes|codex-home|\.git|node_modules|\.ssh|\.gnupg|\.aws)$`)
)

// ImportReadRefusal is why an import may not read path, or "" when it may.
func ImportReadRefusal(path string) string {
	parts := strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return ""
	}
	name := parts[len(parts)-1]
	for _, p := range parts {
		if neverReadFolder.MatchString(p) {
			return "it is in a folder that holds keys, logins or chat history"
		}
	}
	if neverReadName.MatchString(name) {
		return "it may hold keys or logins; read only the filtered commands for it"
	}
	return ""
}
