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
	`(?:^|[^A-Za-z0-9_])whsec_[A-Za-z0-9+/=_-]{8,}`,
}, "|"))

// Orca's line checks: a secret word, then a value ("password: x", "API key is x", "Bearer x"),
// matched with camelCase and snake_case split into words; and key shapes no word names.
var (
	secretLine  = regexp.MustCompile(`(?i)\b(passwords?|passwd|passcodes?|pins?|api ?keys?|secrets?|tokens?|private ?keys?|cookies?|credentials?|authorization)\b.*?(:|=|\bis\b)\s*\S|\bbearer\s+\S`)
	secretShape = regexp.MustCompile(`\b(sk-[\w-]{8,}|sk-ant-[\w-]{8,}|xox[abprse]-[\w-]{8,}|xapp-[\w-]{8,}|gh[opsu]_\w{8,}|github_pat_\w{8,}|AKIA[0-9A-Z]{12,}|AIza[\w-]{20,}|tvly-[\w-]{8,}|eyJ[\w-]{10,}\.[\w-]{10,}\.[\w-]{5,})`)
	urlQuery    = regexp.MustCompile("(?i)\\b([a-z][a-z0-9+.-]*://)(?:[^\\s/@\"'`<>]+@)?([^\\s?#\"'`<>]*)\\?[^\\s#\"'`<>]*")
	// "password hunter2", "PASSWORD s3cret" (netrc and the like): a password word, then a value
	// that is not a plain word.
	passwordWord = regexp.MustCompile(`(?i)\b(password|passwd|passphrase)\b[ \t]+(\S+)`)
	plainWord    = regexp.MustCompile(`^[A-Za-z][a-z]*[.,;:!?]?$`)
	netrcLine    = regexp.MustCompile(`(?i)\bmachine\s+\S+.*\b(password|login)\s+\S+`)
	// A YAML key or TOML table named like a secret, whose value is the block below it.
	secretKeyName = regexp.MustCompile(`(?i)(secret|token|password|passwd|passphrase|credential|private[_ -]?key|api[_ -]?key|auth)`)
	yamlBlockKey  = regexp.MustCompile(`^(\s*)(?:-\s+)?["']?([A-Za-z0-9_.-]+)["']?\s*:\s*(?:[|>][-+0-9]*\s*)?(?:#.*)?$`)
	tomlTable     = regexp.MustCompile(`^\s*\[\[?\s*([^\]]+?)\s*\]\]?\s*(?:#.*)?$`)
	keyStart      = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----`)
	keyEnd        = regexp.MustCompile(`-----END [A-Z0-9 ]+-----`)
	camel         = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// LeftOut replaces a line that looked like it held a secret.
const LeftOut = "[line left out: it looked like it held a secret]"

func words(line string) string {
	return strings.NewReplacer("_", " ", "-", " ").Replace(camel.ReplaceAllString(line, "$1 $2"))
}

// LooksSecret reports whether one line looks like it holds a secret.
func LooksSecret(line string) bool {
	if secretLine.MatchString(words(line)) || secretShape.MatchString(line) || Shape.MatchString(line) || netrcLine.MatchString(line) {
		return true
	}
	for _, m := range passwordWord.FindAllStringSubmatch(line, -1) {
		if !plainWord.MatchString(m[2]) {
			return true
		}
	}
	return false
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// Redact is text with each line that looks like it holds a secret replaced by LeftOut, and how
// many were. URLs lose their query and sign-in part; a key block (BEGIN ... END) is left out
// whole, to the end if it never ends.
func Redact(text string) (string, int) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	left := 0
	inBlock := false
	yamlIndent := -1 // inside a YAML block under a secret-named key: lines indented past this go
	inTOML := false  // inside a TOML table named like a secret: lines up to the next table go
	for _, raw := range lines {
		if yamlIndent >= 0 {
			if strings.TrimSpace(raw) == "" || indentOf(raw) > yamlIndent {
				if strings.TrimSpace(raw) != "" {
					left++
				}
				continue
			}
			yamlIndent = -1
		}
		if m := tomlTable.FindStringSubmatch(raw); m != nil {
			inTOML = secretKeyName.MatchString(m[1])
			if inTOML {
				left++
				out = append(out, LeftOut)
				continue
			}
		} else if inTOML {
			if strings.TrimSpace(raw) != "" {
				left++
			}
			continue
		}
		if m := yamlBlockKey.FindStringSubmatch(raw); m != nil && secretKeyName.MatchString(m[2]) {
			left++
			out = append(out, LeftOut)
			yamlIndent = len(m[1])
			continue
		}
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
	neverReadName   = regexp.MustCompile(`(?i)^(\.env.*|auth\.json|(openclaw|clawdbot|moltbot)\.json|config\.ya?ml|auth-profiles.*|.*\.(pem|key|p12|keychain|keychain-db|sqlite|db|db-wal|db-shm)|.*(secret|token|credential|password).*|[._]netrc|\.npmrc|\.pypirc|\.pgpass|\.git-credentials|.*_history)$`)
	neverReadFolder = regexp.MustCompile(`(?i)^(credentials|devices|identity|sessions|vault|mcp-tokens|logs|sandboxes|codex-home|\.git|node_modules|\.ssh|\.gnupg|\.aws|\.kube|\.azure|gcloud)$`)
)

// ImportReadRefusal is why an import may not read path, or "" when it may.
func ImportReadRefusal(path string) string {
	parts := strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return ""
	}
	name := parts[len(parts)-1]
	joined := "/" + strings.ToLower(strings.Join(parts, "/"))
	if strings.Contains(joined+"/", "/.config/gh/") || strings.HasSuffix(joined, "/.docker/config.json") {
		return "it may hold keys or logins"
	}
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
