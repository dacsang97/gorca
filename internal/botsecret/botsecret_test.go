package botsecret

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestRedactLeavesOutSecretLines(t *testing.T) {
	in := strings.Join([]string{
		"# Persona",
		"Be kind.",
		"apiKey: abcdefgh12345",
		"DATABASE_PASSWORD=hunter2hunter2",
		"Authorization: Bearer xyz",
		"see https://mcp.example.com/sse?token=abc123&x=1 for tools",
		"https://user:pw@host.example/path?q=1",
		"slack xoxb-123456789012-abcdef",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"AAAAB3NzaC1yc2EAAAADAQABAAABAQC",
		"-----END OPENSSH PRIVATE KEY-----",
		"the task-management-skill is fine",
		"My token budget is 4000 words", // a secret word with "is": left out, as Orca does
	}, "\n")
	out, n := Redact(in)
	for _, leak := range []string{"abcdefgh12345", "hunter2", "Bearer xyz", "abc123", "pw@", "xoxb-", "AAAAB3"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"# Persona", "Be kind.", "task-management-skill", "https://host.example/path?…"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q left out:\n%s", keep, out)
		}
	}
	if n != 7 {
		t.Errorf("left out %d:\n%s", n, out)
	}
}

func TestImportReadRefusal(t *testing.T) {
	for path, refused := range map[string]bool{
		"/h/.openclaw/workspace/SOUL.md":        false,
		"/h/.openclaw/workspace/memory/day.md":  false,
		"/h/.openclaw/openclaw.json":            true,
		"/h/.openclaw/credentials/x.md":         true,
		"/h/.hermes/config.yaml":                true,
		"/h/.hermes/.env":                       true,
		"/h/.hermes/sessions/s1.json":           true,
		"/h/OpenBot/Agents/a/openbot.db":        true,
		"/h/x/my-api-token.txt":                 true,
		"/h/x/auth.json":                        true,
		`C:\Users\h\.openclaw\identity\id.json`: true,
	} {
		if got := ImportReadRefusal(path) != ""; got != refused {
			t.Errorf("%s: refused=%v", path, got)
		}
	}
}

func TestRedactNetrcPasswordsAndSecretBlocks(t *testing.T) {
	in := strings.Join([]string{
		"machine api.example.com login bob password s3cretValue",
		"PASSWORD hunter2",
		"password reset needs an email", // a plain word after it: kept
		"hook secret whsec_abcdefghij123",
		"cloud orcawh_" + strings.Repeat("a", 43),
		"settings:",
		"  name: molty",
		"  api_key: |",
		"    line-one-of-key",
		"    line-two-of-key",
		"  color: blue",
		"secrets:",
		"  github: abcdef",
		"  slack: ghijkl",
		"after: yes",
		"[server]",
		"port = 8080",
		"[credentials.slack]",
		"bot = \"xyz123\"",
		"[other]",
		"x = 1",
	}, "\n")
	out, _ := Redact(in)
	for _, leak := range []string{"s3cretValue", "hunter2", "whsec_", "orcawh_", "line-one", "line-two", "abcdef", "ghijkl", "xyz123"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"password reset needs an email", "name: molty", "color: blue", "after: yes", "port = 8080", "[other]", "x = 1"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q left out:\n%s", keep, out)
		}
	}
}

func TestMoreNeverReadFiles(t *testing.T) {
	for _, p := range []string{"/h/.netrc", "/h/_netrc", "/h/.npmrc", "/h/.pypirc", "/h/.pgpass", "/h/.git-credentials", "/h/.docker/config.json", "/h/.kube/config", "/h/.config/gh/hosts.yml", "/h/.zsh_history", "/h/.bash_history"} {
		if ImportReadRefusal(p) == "" {
			t.Errorf("%s may be read", p)
		}
	}
	if ImportReadRefusal("/h/.config/other/notes.md") != "" {
		t.Error("an ordinary config file refused")
	}
}

func TestFindShapeIsShape(t *testing.T) {
	parts := []string{
		"sk-", "sk_live_", "rk_test_", "ghp_", "gh", "github_pat_", "xoxb-", "xapp-1-", "AKIA", "ASIA", "akia", "AIza", "eyJ", ".eyJ", ".",
		"password", "PassWd", "api_key", "API-KEY", "secret key", "secret_key", "\u017fecret_key", "whsec_", "orcawh_", "-----BEGIN ", "RSA PRIVATE KEY", "-",
		"abcdefghij", "ABCDEFGHIJ012345", "0123456789", "a", "Z", "_", " ", "\n", "=", ": ", "é", "\xff",
	}
	r := rand.New(rand.NewPCG(1, 2))
	found := 0
	for range 40000 {
		var text []byte
		for range 1 + r.IntN(9) {
			text = append(text, parts[r.IntN(len(parts))]...)
		}
		want, got := Shape.FindIndex(text), findShape(text)
		if !slices.Equal(got, want) {
			t.Fatalf("%q: %v, want %v", text, got, want)
		}
		if want != nil {
			found++
		}
	}
	if found < 1000 {
		t.Fatalf("only %d texts held a shape", found)
	}
}
