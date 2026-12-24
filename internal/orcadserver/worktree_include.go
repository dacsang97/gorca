package orcadserver

import (
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	worktreeIncludeFile = ".worktreeinclude"
	worktreeIncludeMax  = 64 << 10 // max .worktreeinclude file size
)

type worktreeIncludeRule struct {
	negated   bool
	dirOnly   bool
	anchored  bool
	pattern   string // slash-separated, leading/trailing slashes stripped
	hasSlash  bool
}

type worktreeIncludeResult struct {
	Copied  []string          `json:"copied,omitempty"`
	Skipped []string          `json:"skipped,omitempty"`
	Failed  map[string]string `json:"failed,omitempty"`
}

func (r *worktreeIncludeResult) empty() bool {
	return len(r.Copied) == 0 && len(r.Skipped) == 0 && len(r.Failed) == 0
}

func parseWorktreeInclude(data []byte) []worktreeIncludeRule {
	var rules []worktreeIncludeRule
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		var rule worktreeIncludeRule
		if strings.HasPrefix(line, "!") {
			rule.negated = true
			line = line[1:]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.ReplaceAll(line, `\`, "/")
		if strings.HasSuffix(line, "/") {
			rule.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			rule.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		if line == "" {
			continue
		}
		rule.hasSlash = strings.Contains(line, "/")
		rule.pattern = path.Clean(line)
		rules = append(rules, rule)
	}
	return rules
}

func matchWorktreeInclude(rules []worktreeIncludeRule, relSlash string) bool {
	relSlash = strings.TrimPrefix(path.Clean(relSlash), "/")
	if relSlash == "" || relSlash == "." || relSlash == ".." || strings.HasPrefix(relSlash, "../") {
		return false
	}
	if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
		return false
	}
	matched := false
	for _, rule := range rules {
		if rule.matches(relSlash) {
			matched = !rule.negated
		}
	}
	return matched
}

func (r worktreeIncludeRule) matches(relSlash string) bool {
	if r.dirOnly {
		// A directory rule matches any file inside a matching directory.
		parts := strings.Split(relSlash, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if r.matchTarget(dir) {
				return true
			}
		}
		return false
	}
	return r.matchTarget(relSlash)
}

func (r worktreeIncludeRule) matchTarget(target string) bool {
	if r.anchored || r.hasSlash {
		return matchGlobStar(r.pattern, target)
	}
	// Unanchored pattern without slash matches the basename or any ancestor component.
	if matchGlobStar(r.pattern, path.Base(target)) {
		return true
	}
	return false
}

// matchGlobStar matches a slash-separated pattern supporting '*', '?', and '**'.
func matchGlobStar(pattern, name string) bool {
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, name)
		return err == nil && ok
	}
	pSegs := strings.Split(pattern, "/")
	nSegs := strings.Split(name, "/")
	return matchSegs(pSegs, nSegs)
}

func matchSegs(p, n []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			// Skip consecutive '**'
			for len(p) > 1 && p[1] == "**" {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(n); i++ {
				if matchSegs(p[1:], n[i:]) {
					return true
				}
			}
			return false
		}
		if len(n) == 0 {
			return false
		}
		ok, err := path.Match(p[0], n[0])
		if err != nil || !ok {
			return false
		}
		p = p[1:]
		n = n[1:]
	}
	return len(n) == 0
}

// applyWorktreeInclude copies opt-in untracked/gitignored regular files listed in
// repoPath/.worktreeinclude into wtPath. It returns (result, true) when a regular
// .worktreeinclude file exists, or (nil, false) when absent or not a regular file.
func applyWorktreeInclude(ctx context.Context, repoPath, wtPath string) (*worktreeIncludeResult, bool) {
	incPath := filepath.Join(repoPath, worktreeIncludeFile)
	info, err := os.Lstat(incPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	if info.Size() > worktreeIncludeMax {
		return &worktreeIncludeResult{
			Failed: map[string]string{worktreeIncludeFile: "file exceeds size limit"},
		}, true
	}
	data, err := os.ReadFile(incPath)
	if err != nil {
		return &worktreeIncludeResult{
			Failed: map[string]string{worktreeIncludeFile: err.Error()},
		}, true
	}
	rules := parseWorktreeInclude(data)
	res := &worktreeIncludeResult{}
	if len(rules) == 0 {
		return res, true
	}

	// Only consider untracked + gitignored files; never copy tracked files.
	out, _, err := runGitCommand(ctx, repoPath, 15*time.Second, "ls-files", "--others", "-z")
	if err != nil {
		res.Failed = map[string]string{worktreeIncludeFile: "git ls-files failed: " + err.Error()}
		return res, true
	}

	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		relSlash := filepath.ToSlash(string(raw))
		if !matchWorktreeInclude(rules, relSlash) {
			continue
		}
		src := filepath.Join(repoPath, filepath.FromSlash(relSlash))
		srcInfo, lErr := os.Lstat(src)
		if lErr != nil {
			res.recordFail(relSlash, lErr.Error())
			continue
		}
		if !srcInfo.Mode().IsRegular() {
			res.Skipped = append(res.Skipped, relSlash)
			continue
		}
		dst := filepath.Join(wtPath, filepath.FromSlash(relSlash))
		if _, dErr := os.Lstat(dst); dErr == nil {
			// Never overwrite an existing or tracked file in the new worktree.
			res.Skipped = append(res.Skipped, relSlash)
			continue
		}
		if cErr := copyRegularFileNoFollow(wtPath, relSlash, src, srcInfo.Mode().Perm()); cErr != nil {
			res.recordFail(relSlash, cErr.Error())
			continue
		}
		res.Copied = append(res.Copied, relSlash)
	}
	return res, true
}

func (r *worktreeIncludeResult) recordFail(rel, msg string) {
	if r.Failed == nil {
		r.Failed = make(map[string]string)
	}
	r.Failed[rel] = msg
}

func copyRegularFileNoFollow(wtPath, relSlash, src string, perm os.FileMode) error {
	rel := filepath.FromSlash(relSlash)
	parent := filepath.Dir(rel)
	if parent != "." {
		cur := wtPath
		for _, part := range strings.Split(filepath.ToSlash(parent), "/") {
			if part == "" || part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
			st, err := os.Lstat(cur)
			if err == nil {
				if !st.IsDir() {
					return os.ErrExist
				}
				continue
			}
			if !os.IsNotExist(err) {
				return err
			}
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		}
	}
	dst := filepath.Join(wtPath, rel)
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	return nil
}
