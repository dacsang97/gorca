package orcadserver

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestParseGitWorktreesDistinguishesLocalBranches(t *testing.T) {
	repo := orcarpc.RepoInfo{ID: "repo", Path: t.TempDir()}
	const head = "0123456789012345678901234567890123456789"
	for _, tc := range []struct {
		name, ref, branch, display string
	}{
		{"non-branch ref", "refs/tags/release", "", "checkout"},
		{"local branch named like a tag ref", "refs/heads/refs/tags/release", "refs/tags/release", "refs/tags/release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(repo.Path, "checkout")
			data := fmt.Appendf(nil, "worktree %s\x00HEAD %s\x00branch %s\x00\x00worktree %s\x00HEAD %s\x00branch %s\x00\x00", repo.Path, head, "refs/heads/main", path, head, tc.ref)
			rows, _ := parseGitWorktrees(repo, data, profile.Workspace{}, "")
			if len(rows) != 2 {
				t.Fatalf("got %d worktrees, want 2", len(rows))
			}
			if got := rows[1]; got.Head != head || got.Branch != tc.branch || got.DisplayName != tc.display {
				t.Fatalf("got HEAD %q, branch %q, display %q; want %q, %q, %q", got.Head, got.Branch, got.DisplayName, head, tc.branch, tc.display)
			}
		})
	}
}
