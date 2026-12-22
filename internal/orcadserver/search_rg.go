package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/text/unicode/norm"
)

// scrubbedRGEnv returns os.Environ() with RIPGREP_CONFIG_PATH removed so host ~/.ripgreprc
// files can never inject unexpected flags or alter search containment.
func scrubbedRGEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "RIPGREP_CONFIG_PATH=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func rgAvailable() (string, bool) {
	p, err := exec.LookPath("rg")
	if err != nil || p == "" {
		return "", false
	}
	return p, true
}

func baseRGArgs(includeIgnored bool) []string {
	args := []string{
		"--no-config",
		"--no-follow",
		"--path-separator", "/",
		"--iglob=!.git/**",
	}
	if includeIgnored {
		args = append(args, "--no-ignore")
	} else {
		for _, dir := range defaultWatcherIgnoreDirs {
			args = append(args, "-g", "!"+dir, "-g", "!"+dir+"/**")
		}
	}
	return args
}

// verifyContainedRegularFile re-verifies a relative path emitted by rg/git against os.OpenRoot
// so symlinks or escaping paths are strictly rejected.
func verifyContainedRegularFile(root *os.Root, rel string) (string, bool) {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	if rel == "" || rel == "." || !fs.ValidPath(rel) {
		return "", false
	}
	st, err := root.Lstat(filepath.FromSlash(rel))
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return rel, true
}

// listWorkspacePathsRG enumerates relative regular file paths using hardened rg --files,
// returning (paths, true) on success or (nil, false) when rg is unavailable or fails.
func listWorkspacePathsRG(ctx context.Context, treePath string, root *os.Root, includeIgnored bool, maxFiles int) ([]string, bool) {
	rgBin, ok := rgAvailable()
	if !ok {
		return nil, false
	}
	args := append(baseRGArgs(includeIgnored), "--files", "--", ".")
	cmd := exec.CommandContext(ctx, rgBin, args...)
	cmd.Dir = treePath
	cmd.Env = scrubbedRGEnv()
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	var paths []string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 4096), 256*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			break
		}
		if rel, ok := verifyContainedRegularFile(root, sc.Text()); ok {
			paths = append(paths, rel)
			if maxFiles > 0 && len(paths) >= maxFiles {
				_ = cmd.Process.Kill()
				break
			}
		}
	}
	waitErr := cmd.Wait()
	if waitErr != nil && len(paths) == 0 {
		// rg exit code 1 means zero files matched (not an error); exit 2+ is a real error.
		var ee *exec.ExitError
		if !(errors.As(waitErr, &ee) && ee.ExitCode() == 1) {
			return nil, false
		}
	}
	sort.Strings(paths)
	return paths, true
}

func fuzzyPathQuery(query string) []rune {
	return []rune(strings.ToLower(norm.NFC.String(strings.TrimSpace(query))))
}

// fuzzyScorePath scores a normalized query against a path using subsequence and boundary matches.
func fuzzyScorePath(path string, q []rune) (float64, bool) {
	if len(q) == 0 {
		return 0, true
	}
	p := []rune(norm.NFC.String(path))
	name := p
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			name = p[i+1:]
			break
		}
	}
	bonus := filenamePrefixBonus(name, q)

	qi := 0
	lastMatch := -1
	streak := 0
	score := 0.0

	for pi, r := range p {
		if unicode.ToLower(r) != q[qi] {
			streak = 0
			continue
		}
		// Base match + word boundary bonus (/ _ - . or camelCase transition).
		score += 1.0
		if pi == 0 || isPathBoundary(p[pi-1], p[pi]) {
			score += 6.0
		}
		if lastMatch >= 0 && pi == lastMatch+1 {
			streak++
			score += float64(3 * streak)
		} else {
			streak = 1
			if lastMatch >= 0 {
				gap := pi - lastMatch - 1
				if gap > 6 {
					gap = 6
				}
				score -= 0.3 * float64(gap)
			}
		}
		lastMatch = pi
		qi++
		if qi == len(q) {
			break
		}
	}
	if qi < len(q) && bonus == 0 {
		return 0, false
	}
	score -= 0.02 * float64(len(p))
	return score + bonus, true
}

func filenamePrefixBonus(name, query []rune) float64 {
	if len(name) > 0 && name[0] == '.' && query[0] != '.' {
		name = name[1:]
	}
	equivalent := false
	hasText := false
	for _, r := range query {
		if filenameSeparator(r) {
			equivalent = true
		} else {
			hasText = true
		}
	}
	if !hasText {
		return 0
	}
	end := 0
	for _, r := range query {
		if equivalent {
			if filenameSeparator(r) {
				continue
			}
			for end < len(name) && filenameSeparator(name[end]) {
				end++
			}
		}
		if end == len(name) || unicode.ToLower(name[end]) != r {
			return 0
		}
		end++
	}
	if end == len(name) {
		return 100
	}
	for i := len(name) - 1; i >= end; i-- {
		if name[i] == '.' {
			if i == end {
				return 100
			}
			break
		}
	}
	return 50
}

func filenameSeparator(r rune) bool {
	return r == '-' || r == '_' || r == ' '
}

func isPathBoundary(prev, cur rune) bool {
	if prev == '/' || prev == '\\' || prev == '_' || prev == '-' || prev == '.' || prev == ' ' {
		return true
	}
	return unicode.IsLower(prev) && unicode.IsUpper(cur)
}

type rgLineMatch struct {
	RelPath string
	Line    int
	Column  int
	Text    string
}

// --crlf lets $ match before CRLF, but prevents matching between CR and LF.
// Disable it for explicit CR escapes, \z, and negated multiline matching.
var rgCRLFIncompatibleRegex = regexp.MustCompile(`(?i)\r|\(\s*\?[[:word:][:space:]]*-[[:word:][:space:]]*m|` +
	`(?:^|[^\\])(?:\\\\)*\\(?:[rz]|c\s*m|0*15(?:[^0-9]|$)|o\s*\{[[:space:]0]*15\s*\}|(?:[xu]\s*\{|N\s*\{\s*U\+)[[:space:]0]*d\s*\}|(?:x\s*0|u(?:\s*0){3}|u(?:\s*0){7})\s*d)`)

// searchWorkspaceContentRG runs hardened `rg --json` inside treePath, re-verifying every matched
// path against os.OpenRoot and converting byte offsets to 1-based UTF-8 rune columns.
func searchWorkspaceContentRG(
	ctx context.Context,
	treePath string,
	root *os.Root,
	query string,
	useRegex, wholeWord, caseSensitive bool,
	maxRes int,
) (matches []rgLineMatch, truncated bool, ok bool) {
	rgBin, avail := rgAvailable()
	if !avail {
		return nil, false, false
	}
	args := append(baseRGArgs(false), "--json")
	if !useRegex {
		args = append(args, "--fixed-strings")
	} else {
		// Keep ripgrep's default engine unless the pattern needs PCRE2.
		args = append(args, "--engine", "auto")
		if strings.Contains(query, "$") && !rgCRLFIncompatibleRegex.MatchString(query) {
			args = append(args, "--crlf")
		}
	}
	if wholeWord {
		args = append(args, "--word-regexp")
	}
	if caseSensitive {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--ignore-case")
	}
	args = append(args, "-e", query, "--", ".")

	cmd := exec.CommandContext(ctx, rgBin, args...)
	cmd.Dir = treePath
	cmd.Env = scrubbedRGEnv()
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false, false
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 8192), 2*1024*1024)
	verifiedPaths := make(map[string]bool)

	for sc.Scan() {
		if ctx.Err() != nil {
			break
		}
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"type":"match"`)) {
			continue
		}
		var env struct {
			Type string `json:"type"`
			Data struct {
				Path struct {
					Text string `json:"text"`
				} `json:"path"`
				Lines struct {
					Text string `json:"text"`
				} `json:"lines"`
				LineNumber int `json:"line_number"`
				Submatches []struct {
					Start int `json:"start"`
				} `json:"submatches"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &env) != nil || env.Type != "match" {
			continue
		}
		rawRel := strings.TrimPrefix(filepath.ToSlash(env.Data.Path.Text), "./")
		valid, seen := verifiedPaths[rawRel]
		if !seen {
			_, valid = verifyContainedRegularFile(root, rawRel)
			verifiedPaths[rawRel] = valid
		}
		if !valid {
			continue
		}
		if len(matches) >= maxRes {
			truncated = true
			_ = cmd.Process.Kill()
			break
		}
		lineText := strings.TrimRight(env.Data.Lines.Text, "\r\n")
		byteStart := 0
		if len(env.Data.Submatches) > 0 && env.Data.Submatches[0].Start >= 0 && env.Data.Submatches[0].Start <= len(lineText) {
			byteStart = env.Data.Submatches[0].Start
		}
		col := utf8.RuneCountInString(lineText[:byteStart]) + 1
		if len(lineText) > 500 {
			lineText = lineText[:500]
		}
		matches = append(matches, rgLineMatch{
			RelPath: rawRel,
			Line:    env.Data.LineNumber,
			Column:  col,
			Text:    lineText,
		})
	}
	waitErr := cmd.Wait()
	if waitErr != nil && !truncated && len(matches) == 0 {
		var ee *exec.ExitError
		if !(errors.As(waitErr, &ee) && ee.ExitCode() == 1) {
			return nil, false, false
		}
	}
	return matches, truncated, true
}
