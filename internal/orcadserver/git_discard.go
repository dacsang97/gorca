package orcadserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

var errDiscardCollision = errors.New("untracked content would be overwritten")

func discardGitPaths(ctx context.Context, root *os.Root, repo string, paths []string) *orcarpc.RPCError {
	var restore, remove []string
	removed := make(map[string]bool)
	entries := make(map[string]bool)
	for _, raw := range paths {
		rel, ok := normalizeSafeRelPath(raw, false)
		if !ok {
			return rpcError("invalid_argument", "invalid_relative_path")
		}
		out, stderr, err := runGitCommand(ctx, repo, 5*time.Second, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", rel)
		if err != nil {
			return rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
		}
		if len(out) == 0 {
			if !removed[rel] {
				removed[rel] = true
				remove = append(remove, rel)
			}
			continue
		}
		restore = append(restore, rel)
		for record := range bytes.SplitSeq(out, []byte{0}) {
			mode, name, ok := bytes.Cut(record, []byte{'\t'})
			if ok && !bytes.HasPrefix(mode, []byte("160000 ")) {
				entries[string(name)] = true
			}
		}
	}
	for name := range entries {
		if err := checkDiscardRestore(root, name, removed); err != nil {
			if errors.Is(err, errDiscardCollision) {
				return rpcError("runtime_error", err.Error())
			}
			return fileFailure(err)
		}
	}
	if err := checkDiscardWorktrees(ctx, root, repo, remove); err != nil {
		return rpcError("runtime_error", err.Error())
	}
	for _, rel := range remove {
		if err := removeInRoot(root, rel, true); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fileFailure(err)
		}
	}
	if len(restore) > 0 {
		args := append([]string{"--literal-pathspecs", "checkout", "--"}, restore...)
		if _, stderr, err := runGitCommand(ctx, repo, 10*time.Second, args...); err != nil {
			return rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
		}
	}
	return nil
}

// Check the live Git catalog before any mutation; an untracked directory can
// contain a linked checkout even though nothing below it is in this index.
func checkDiscardWorktrees(ctx context.Context, root *os.Root, repo string, remove []string) error {
	var dirs map[string]string
	for _, rel := range remove {
		native := filepath.FromSlash(rel)
		info, err := root.Lstat(native)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(repo, native))
		if err != nil {
			return err
		}
		if dirs == nil {
			dirs = make(map[string]string)
		}
		dirs[canonicalPathKey(real)] = rel
	}
	if len(dirs) == 0 {
		return nil
	}
	out, stderr, err := runGitCommand(ctx, repo, 5*time.Second, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		// Git before 2.36 (Ubuntu 22.04 has 2.34) has no -z: read the newline form instead.
		var plain []byte
		plain, stderr, err = runGitCommand(ctx, repo, 5*time.Second, "worktree", "list", "--porcelain")
		if err == nil {
			out, err = nulTerminatedWorktreeList(plain)
		}
	}
	if err != nil {
		return fmt.Errorf("cannot check Git worktrees: %s", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
	}
	main := true
	for field := range bytes.SplitSeq(out, []byte{0}) {
		value, ok := bytes.CutPrefix(field, []byte("worktree "))
		if !ok {
			continue
		}
		worktree := string(value)
		isMain := main
		main = false
		marker, err := os.Lstat(filepath.Join(worktree, ".git"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if marker.IsDir() && !isMain {
			continue // A clone replacing a stale linked checkout.
		}
		real, err := filepath.EvalSymlinks(worktree)
		if err != nil {
			return err
		}
		for dir := canonicalPathKey(real); ; dir = filepath.Dir(dir) {
			if rel, ok := dirs[dir]; ok {
				return fmt.Errorf("cannot discard %q: Git worktree %q is still checked out", rel, worktree)
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	return nil
}

// plainWorktreeList matches the newline form of `git worktree list --porcelain`: every record has
// its attributes once each and in Git's order, so the rest of a path cut at a newline (even one
// that reads like an attribute) is followed by an attribute out of place.
var plainWorktreeList = regexp.MustCompile(`\A(?:worktree [^\n]+\n` +
	`(?:bare\n|HEAD (?:[0-9a-f]{40}|[0-9a-f]{64})\n(?:detached\n|branch [^\n]+\n)?)` +
	`(?:locked(?: [^\n]*)?\n)?(?:prunable(?: [^\n]*)?\n)?\n)+\z`)

// nulTerminatedWorktreeList turns the newline form of `git worktree list --porcelain` into the
// NUL-terminated one. A list with a newline in a path is refused: reading it would miss that
// worktree.
func nulTerminatedWorktreeList(plain []byte) ([]byte, error) {
	if !plainWorktreeList.Match(plain) {
		return nil, errors.New("this Git (before 2.36) cannot list the worktrees safely; a worktree path may contain a newline")
	}
	return bytes.ReplaceAll(plain, []byte{'\n'}, []byte{0}), nil
}

func checkDiscardRestore(root *os.Root, name string, removed map[string]bool) error {
	blocked := func(p string) error {
		return fmt.Errorf("cannot restore %q: %w at %q", name, errDiscardCollision, p)
	}
	for i := range len(name) {
		if name[i] != '/' {
			continue
		}
		prefix := name[:i]
		if removed[prefix] {
			return nil
		}
		info, err := root.Lstat(filepath.FromSlash(prefix))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return blocked(prefix)
		}
	}
	info, err := root.Lstat(filepath.FromSlash(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return err
	}
	// Git may replace a directory with the indexed file. Permit the replacement
	// only if every file in it is explicitly covered by this discard.
	return fs.WalkDir(root.FS(), name, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == name {
			return nil
		}
		if removed[p] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path.Base(p) == ".git" {
				return blocked(p)
			}
			return nil
		}
		return blocked(p)
	})
}
