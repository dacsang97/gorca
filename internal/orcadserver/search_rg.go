package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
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
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, `\`, `/`), "./")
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
		if !(errorsAsExit(waitErr, &ee) && ee.ExitCode() == 1) {
			return nil, false
		}
	}
	sort.Strings(paths)
	return paths, true
}

func errorsAsExit(err error, dst **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*dst = ee
		return true
	}
	return false
}

// fuzzyScorePath computes a single-pass boundary/streak subsequence fuzzy score for query against path.
// Returns (score, true) when query is a case-insensitive subsequence of path, or (0, false) otherwise.
func fuzzyScorePath(path, query string) (float64, bool) {
	q := []rune(strings.ToLower(strings.TrimSpace(query)))
	if len(q) == 0 {
		return 0, true
	}
	p := []rune(path)
	pLow := []rune(strings.ToLower(path))

	qi := 0
	lastMatch := -1
	streak := 0
	score := 0.0

	for pi := 0; pi < len(pLow) && qi < len(q); pi++ {
		if pLow[pi] != q[qi] {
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
	}
	if qi < len(q) {
		return 0, false
	}
	score -= 0.02 * float64(len(p))
	return score, true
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
		rawRel := strings.TrimPrefix(strings.ReplaceAll(env.Data.Path.Text, `\`, `/`), "./")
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
		if !(errorsAsExit(waitErr, &ee) && ee.ExitCode() == 1) {
			return nil, false, false
		}
	}
	return matches, truncated, true
}
