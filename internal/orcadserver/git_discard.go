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
