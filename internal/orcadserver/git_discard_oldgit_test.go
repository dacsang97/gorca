package orcadserver

import (
	"strings"
	"testing"
)

// Git before 2.36 has no `worktree list -z`: its newline form must read as the -z form does, and a
// list it cannot read safely must be refused rather than missing a worktree.
func TestNulTerminatedWorktreeList(t *testing.T) {
	head := "HEAD " + strings.Repeat("0a", 20) + "\n"
	for _, plain := range []string{
		"worktree /repo\n" + head + "branch refs/heads/main\n\nworktree /repo/wt\n" + head + "detached\nlocked reason\nprunable gone\n\n",
		"worktree /repo.git\nbare\n\nworktree /wt\nHEAD " + strings.Repeat("0a", 32) + "\ndetached\nlocked\n\n",
		"worktree /repo/ends in return\r\n" + head + "detached\n\n", // the \r is the path's
		"worktree /repo/not \xff UTF-8\n" + head + "\n",
	} {
		got, err := nulTerminatedWorktreeList([]byte(plain))
		if want := strings.ReplaceAll(plain, "\n", "\x00"); err != nil || string(got) != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
	for _, rest := range []string{"name", "locked", "prunable", "bare", "detached", "branch x", strings.TrimSpace(head), strings.TrimSpace(head) + "\ndetached\nlocked", "", "worktree /x"} {
		if got, err := nulTerminatedWorktreeList([]byte("worktree /repo/odd\n" + rest + "\n" + head + "detached\n\n")); err == nil {
			t.Errorf("a path ending in a newline and %q was read as if it were safe: %q", rest, got)
		}
	}
	if _, err := nulTerminatedWorktreeList([]byte("worktree /repo\n" + head)); err == nil {
		t.Error("a list cut short was read as if it were whole")
	}
}
