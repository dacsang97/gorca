// Package botsecret is the one place that tells what in a bot's text looks like a secret: key
// shapes, lines that name a secret and give it a value, key blocks, and the files and folders other
// bot apps keep keys, logins and chat history in. orcad and the CLI both use it.
package botsecret

import (
	"bytes"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Shape matches key material and well-known token shapes inside text. Each needs a non-word
// character (or the start) before it, so kebab-case words that happen to contain "sk-" or "xox"
// ("task-management-skill") are not secrets.
var Shape = regexp.MustCompile(shapes)

// shapeHere is Shape at the start of the text only.
var shapeHere = regexp.MustCompile(`\A(?:` + shapes + `)`)

var shapes = strings.Join([]string{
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
	`(?:^|[^A-Za-z0-9_])(?:whsec_|orcawh_)[A-Za-z0-9+/=_-]{8,}`,
}, "|")

// shapeLeads is what each of shapes begins with, after the character before it, in lower case.
var shapeLeads = []string{
	"sk-", "sk_", "rk_", "gh", "github_pat_", "xox", "xapp-", "akia", "asia", "aiza", "eyj",
	"passw", "api", "secret", keyBlockLead, "whsec_", "orcawh_",
}

const keyBlockLead = "-----begin "

// findShape is Shape.FindIndex(data), but tries Shape only where one of shapeLeads stands: over a
// long text the expression alone takes seconds a megabyte.
func findShape(data []byte) []int {
	// Without regard to case, s and k are also these two letters.
	if bytes.Contains(data, []byte("\u017f")) || bytes.Contains(data, []byte("\u212a")) {
		return Shape.FindIndex(data)
	}
	for i := range data {
		lead := leadAt(data[i:])
		if lead == "" {
			continue
		}
		start := i
		if i > 0 && lead != keyBlockLead {
			_, n := utf8.DecodeLastRune(data[:i])
			start -= n // the shape takes the character before it
		}
		if loc := shapeHere.FindIndex(data[start:]); loc != nil {
			return []int{start, start + loc[1]}
		}
	}
	return nil
}

func leadAt(data []byte) string {
	switch data[0] | 0x20 {
	case 's', 'r', 'g', 'x', 'a', 'e', 'p', 'w', 'o', '-':
	default:
		return ""
	}
	for _, lead := range shapeLeads {
		if len(data) >= len(lead) && data[0]|0x20 == lead[0] && strings.EqualFold(string(data[:len(lead)]), lead) {
			return lead
		}
	}
	return ""
}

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
	wordBreaks    = strings.NewReplacer("_", " ", "-", " ")
)

// LeftOut replaces a line that looked like it held a secret.
const LeftOut = "[line left out: it looked like it held a secret]"

func words(line string) string {
	return wordBreaks.Replace(camel.ReplaceAllString(line, "$1 $2"))
}

// LooksSecret reports whether one line looks like it holds a secret.
func LooksSecret(line string) bool {
	if secretLine.MatchString(words(line)) || secretShape.MatchString(line) || findShape([]byte(line)) != nil || netrcLine.MatchString(line) {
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
	out := lines[:0] // Each input line emits at most one output line.
	left := 0
	inBlock := false
	yamlIndent := -1 // inside a YAML block under a secret-named key: lines indented past this go
	inTOML := false  // inside a TOML table named like a secret: lines up to the next table go
	for _, raw := range lines {
		if yamlIndent >= 0 {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			if indentOf(raw) > yamlIndent {
				left++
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
	for w := range strings.FieldsSeq(line) {
		scheme, rest, ok := strings.Cut(w, "://")
		if !ok || scheme == "" {
			continue
		}
		_, query, ok := strings.Cut(rest, "?")
		if !ok {
			continue
		}
		query, _, _ = strings.Cut(query, "#")
		vals, _ := url.ParseQuery(query)
		for name, vs := range vals {
			if len(vs) == 0 || vs[0] == "" {
				continue
			}
			for part := range strings.FieldsSeq(strings.ToLower(strings.ReplaceAll(words(name), ".", " "))) {
				if secretParamWords[part] {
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

// placeholderPrefix is what a token shape starts with before its body (the part a key is made of).
var placeholderPrefix = regexp.MustCompile(`^(?:sk-ant-api\d+-|sk-ant-|sk-proj-|sk-|sk_live_|sk_test_|rk_live_|rk_test_|github_pat_|gh[pousr]_|xox[abprs]-|xapp-\d-|AKIA|ASIA|AIza|whsec_|orcawh_|eyJ)`)

// A made-up value says so: it is filler (runs of x, stars, dots, dashes, zeros), or it carries one
// of the words docs use for a stand-in ("your_token_here", "changeme", "REDACTED") and nothing
// else but the words a key is named by. A word like "password" or "secret" alone is no marker:
// "MySecretPassword" is a password.
var (
	placeholderMarkers = strings.NewReplacer(
		"your", "", "example", "", "redacted", "", "placeholder", "", "changeme", "", "dummy", "",
		"fake", "", "sample", "", "here", "",
	)
	placeholderMarker = regexp.MustCompile(`your|example|redacted|placeholder|changeme|dummy|fake|sample|here`)
	keyNameWords      = strings.NewReplacer("token", "", "secret", "", "password", "", "passwd", "", "key", "", "api", "", "value", "", "id", "")
	placeholderChars  = strings.NewReplacer("x", "", "*", "", ".", "", "-", "", "_", "", "0", "", "•", "", " ", "")

	// A whole value that is a variable or a template slot: ${VAR}, $VAR (upper case), %VAR%, <name>,
	// {{name}}. What is inside a <> or {{}} must itself be a stand-in ("<hunter2real>" is not).
	envVarValue   = regexp.MustCompile(`^(?:\$\{[A-Za-z_][A-Za-z0-9_]*(?::-[^}\s]*)?\}|\$[A-Z_][A-Z0-9_]*|%[A-Za-z_][A-Za-z0-9_]*%)$`)
	wrappedValue  = regexp.MustCompile(`^(?:<([A-Za-z0-9_. -]+)>|\{\{\s*([A-Za-z0-9_. -]+?)\s*\}\}|\[([A-Za-z_ -]+)\])$`)
	trailingPunct = regexp.MustCompile(`[,;.]+$`)

	// A value that is code reading a setting, not the secret: an env reader call, a call or index
	// on a dotted name, a settings object's field, an empty string literal, a minified closing.
	codeValue = regexp.MustCompile(`^(?:""|''|` +
		`Environment\.GetEnvironmentVariable\(|os\.environ(?:\.get)?[\[(]|os\.getenv\(|getenv\(|System\.getenv\(|ENV\[|env::var\(|process\.env\.[A-Z_][A-Z0-9_]*|env\.[A-Z_]+(?:[,;)}\]]|$)|` +
		`[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+[(\[]|` +
		`(?:config|cfg|settings|opts|options|self|this|args|params|p|c|s)(?:\.[A-Za-z_$][\w$]*)+(?:$|[,;)}\]])|` +
		`[a-z]{1,2}\}[,;)])`)
	keywordValue = regexp.MustCompile(`(?is)^[^A-Za-z0-9_]?(?:password|passwd|api[_-]?key|secret[_-]?key)\s*[:=]\s*(\S+)`)
)

// isStandIn reports whether b, lower-cased and without quotes, is a made-up value: only filler, or
// an explicit marker word with nothing but filler and key-name words around it.
func isStandIn(b string) bool {
	b = strings.ToLower(strings.Trim(b, "\"'`"))
	if len(placeholderChars.Replace(b)) <= 2 {
		return true
	}
	if !placeholderMarker.MatchString(b) {
		return false
	}
	return len(placeholderChars.Replace(keyNameWords.Replace(placeholderMarkers.Replace(b)))) <= 2
}

// valueIsStandIn: the value a secret word is given is a stand-in, a variable, a template slot or
// code reading a setting, as a whole. The text after it is scanned on its own by FindSecret.
func valueIsStandIn(v string) bool {
	if codeValue.MatchString(v) {
		return true
	}
	t := trailingPunct.ReplaceAllString(strings.Trim(v, "\"'`"), "")
	if envVarValue.MatchString(t) {
		return true
	}
	if m := wrappedValue.FindStringSubmatch(t); m != nil {
		inner := strings.ToLower(m[1] + m[2] + m[3])
		// "<password>", "<your-api-key>": nothing but key-name words and stand-in markers.
		return isStandIn(inner) || len(placeholderChars.Replace(keyNameWords.Replace(placeholderMarkers.Replace(inner)))) <= 2
	}
	return isStandIn(trailingPunct.ReplaceAllString(v, ""))
}

// tokenMatchIsStandIn: m, a token shape's match, is a made-up key. A private key block never is.
func tokenMatchIsStandIn(m string, tail []byte) bool {
	if strings.Contains(m, "-----BEGIN") {
		return false
	}
	if kv := keywordValue.FindStringSubmatch(m); kv != nil {
		return valueIsStandIn(kv[1]) && !(envReaderValue.MatchString(kv[1]) && envDefaultHoldsSecret(tail))
	}
	t := strings.TrimLeft(m, " \t\r\n\"'`([{<=:,;")
	t = strings.TrimRight(t, " \t\r\n")
	if strings.HasPrefix(t, "AKIAIOSFODNN7EXAMPLE") { // AWS's documented example key
		return true
	}
	loc := placeholderPrefix.FindStringIndex(t)
	if loc == nil {
		return false
	}
	body := t[loc[1]:]
	if strings.HasPrefix(t, "eyJ") {
		body = strings.ReplaceAll(body, ".", "")
	}
	// The AWS shape owns the character after the key; it is no part of the body.
	if strings.HasPrefix(t, "AKIA") || strings.HasPrefix(t, "ASIA") {
		body = strings.TrimRight(body, "\n\r\t -,;.:)]}'\"`")
	}
	return isStandIn(body)
}

// envReaderValue: a value that reads an environment variable. What stands after it on the line may
// still hold the real secret, as a default ("os.getenv("PW", "hunter2real9")").
var (
	envReaderValue = regexp.MustCompile(`^(?:Environment\.GetEnvironmentVariable\(|os\.environ|os\.getenv|getenv\(|System\.getenv\(|ENV\[|env::var\(|process\.env\.)`)
	quotedLiteral  = regexp.MustCompile(`["']([^"'\s]{8,})["']`)
)

// envDefaultHoldsSecret: the rest of the line after an env reader has a quoted literal of eight
// or more characters that mixes letters and digits.
func envDefaultHoldsSecret(tail []byte) bool {
	line, _, _ := bytes.Cut(tail[:min(len(tail), 240)], []byte("\n"))
	for _, m := range quotedLiteral.FindAllSubmatch(line, -1) {
		hasLetter, hasDigit := false, false
		for _, c := range m[1] {
			switch {
			case c >= '0' && c <= '9':
				hasDigit = true
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
				hasLetter = true
			}
		}
		if hasLetter && hasDigit {
			return true
		}
	}
	return false
}

// FindSecret returns the line (from 1) of the first thing in data that looks like a secret, or 0.
// A made-up key (ghp_xxxxxxxx, sk-your-key-here, password: <password>, ${TOKEN}) is not one. After
// a match that is let go the scan goes on one character in, so a real key that touches a made-up
// one (the character a shape takes after it, or a value running into it) is still found.
func FindSecret(data []byte) int {
	for off := 0; off < len(data); {
		loc := findShape(data[off:])
		if loc == nil {
			return 0
		}
		start, end := off+loc[0], off+loc[1]
		m := string(data[start:end])
		if !tokenMatchIsStandIn(m, data[start:]) {
			if data[start] == '\n' && start+1 < len(data) {
				start++ // the character before the key shape was the line break
			}
			return 1 + bytes.Count(data[:start], []byte("\n"))
		}
		off = start + 1
	}
	return 0
}
