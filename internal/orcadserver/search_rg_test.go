package orcadserver

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFuzzyScorePathRanking(t *testing.T) {
	query := fuzzyPathQuery("avgo")
	sc1, ok1 := fuzzyScorePath("internal/ui/shell/app_view.go", query)
	sc2, ok2 := fuzzyScorePath("internal/available_go_helper_long_name.txt", query)
	if !ok1 || !ok2 {
		t.Fatalf("expected both paths to match, got ok1=%v ok2=%v", ok1, ok2)
	}
	if sc1 <= sc2 {
		t.Fatalf("expected boundary match app_view.go (%f) to outrank %f", sc1, sc2)
	}
	if _, ok := fuzzyScorePath("foo/bar.go", fuzzyPathQuery("zzz")); ok {
		t.Fatal("expected non-subsequence to return false")
	}
}

func TestFuzzyScorePathFilenamePrefix(t *testing.T) {
	for _, tc := range []struct{ query, first, second string }{
		{"repository", "repo/lib/repository.py", "test_repository.py"},
		{"repo", "lib/repo.go", "repository.go"},
		{"my-file", "lib/my_file.go", "test-my-file.go"},
		{"env", "lib/.env", "env_setup.go"},
		{"-", "hello-world.go", "longer_name.go"},
	} {
		query := fuzzyPathQuery(tc.query)
		first, ok := fuzzyScorePath(tc.first, query)
		second, secondOK := fuzzyScorePath(tc.second, query)
		if !ok || (tc.query != "-" && !secondOK) || (secondOK && first <= second) {
			t.Errorf("%q: expected %q (%v, %f) before %q (%v, %f)", tc.query, tc.first, ok, first, tc.second, secondOK, second)
		}
	}
}

func TestFuzzyScorePathCanonicalUnicode(t *testing.T) {
	for _, path := range []string{"docs/Café.md", "docs/Cafe\u0301.md"} {
		for _, query := range []string{"CAFÉ", "CAFE\u0301"} {
			if _, ok := fuzzyScorePath(path, fuzzyPathQuery(query)); !ok {
				t.Errorf("%q did not match %q", query, path)
			}
		}
	}
}

func TestHardenedRipgrepAdversarialAndUTF8Columns(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("target outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "escape.txt")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("target in git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "utf8.txt"), []byte("xin chào 🚀 target\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Adversarial flag-injection query must not execute commands or fail catastrophically.
	pwnFile := filepath.Join(dir, "pwned")
	_, _, _ = searchWorkspaceContentRG(context.Background(), dir, root, "--pre=touch "+pwnFile, false, false, false, 10)
	if _, err := os.Stat(pwnFile); err == nil {
		t.Fatal("flag injection executed --pre!")
	}

	// Verify UTF-8 1-based rune column, symlink rejection, and .git exclusion.
	if matches, _, ok := searchWorkspaceContentRG(context.Background(), dir, root, "target", false, false, false, 50); ok {
		if len(matches) != 1 || matches[0].RelPath != "utf8.txt" {
			t.Fatalf("expected only utf8.txt match, got %+v", matches)
		}
		// "xin chào 🚀 " is 11 runes -> 't' is at 1-based rune column 12.
		if matches[0].Column != 12 {
			t.Fatalf("expected 1-based UTF-8 rune column 12, got %d", matches[0].Column)
		}
	}
}

func TestRipgrepRegexCRLFLineAnchors(t *testing.T) {
	if _, ok := rgAvailable(); !ok {
		t.Skip("rg is unavailable")
	}

	dir := t.TempDir()
	for _, f := range []struct{ name, text string }{
		{"unix.txt", "TODO\ntodo\n"},
		{"win.txt", "TODO\r\ntodo\r\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	both := []rgLineMatch{
		{RelPath: "unix.txt", Line: 1, Column: 1, Text: "TODO"},
		{RelPath: "win.txt", Line: 1, Column: 1, Text: "TODO"},
	}
	for _, tc := range []struct {
		name       string
		query      string
		ignoreCase bool
		want       []rgLineMatch
	}{
		{name: "line anchor", query: `TODO$`, want: both},
		{name: "negated case folding", query: `(?-i:TODO)$`, ignoreCase: true, want: both},
		{name: "non-CR escape", query: `TOD\x4f$`, want: both},
		{name: "escaped backslash", query: `\\x0d|TODO$`, want: both},
		{name: "carriage return", query: `TODO\r$`, want: both[1:]},
		{name: "hex carriage return", query: `TODO\x{0D}$`, want: both[1:]},
		{name: "lookaround and line anchor", query: `TO(?<=TO)DO$`, want: both},
		{name: "backreference", query: `T(O)D\1`, want: both},
		{name: "PCRE2 control carriage return", query: `TODO\cM$`, want: both[1:]},
		{name: "PCRE2 octal carriage return", query: `TODO\015$`, want: both[1:]},
		{name: "end of input", query: `TODO\z|never$`, want: both[:1]},
		{name: "negated multiline", query: `(?-m:TODO$)`, want: both[:1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matches, truncated, ok := searchWorkspaceContentRG(context.Background(), dir, root, tc.query, true, false, !tc.ignoreCase, 10)
			slices.SortFunc(matches, func(a, b rgLineMatch) int { return strings.Compare(a.RelPath, b.RelPath) })
			if !ok || truncated || !slices.Equal(matches, tc.want) {
				t.Fatalf("query %q: got (%+v, truncated=%v, ok=%v), want %+v", tc.query, matches, truncated, ok, tc.want)
			}
		})
	}
}

func TestParseDarwinProcArgs2StopsAtArgc(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only KERN_PROCARGS2 parser")
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, int32(2))
	buf.WriteString("/usr/bin/sleep\x00\x00\x00")
	buf.WriteString("sleep\x00")
	buf.WriteString("5\x00")
	// Simulated envp with sensitive API key and agent token that must NEVER be read.
	buf.WriteString("ANTHROPIC_API_KEY=sk-secret-@anthropic-ai/claude-code\x00")

	// Use build-tag helper directly via readProcessArgs parser when on darwin.
	raw := buf.Bytes()
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	if argc != 2 {
		t.Fatalf("unexpected argc %d", argc)
	}
	// Verify classifyAgentFromArgs does not misclassify sleep when parsed cleanly.
	parsed := testParseProcArgs2(raw)
	if parsed != "sleep 5" {
		t.Fatalf("got %q, want %q", parsed, "sleep 5")
	}
	if strings.Contains(parsed, "ANTHROPIC_API_KEY") || strings.Contains(parsed, "claude") {
		t.Fatalf("envp leaked into parsed args: %q", parsed)
	}
}
