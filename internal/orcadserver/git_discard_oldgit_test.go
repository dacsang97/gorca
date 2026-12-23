package orcadserver

import (
	"bytes"
	"testing"
)

// Git before 2.36 has no `worktree list -z`: its newline form must read as the -z form does, and a
// list it cannot read safely must be refused rather than missing a worktree.
func TestNulTerminatedWorktreeList(t *testing.T) {
	plain := []byte("worktree /repo\nHEAD abc\nbranch refs/heads/main\n\nworktree /repo/wt\r\nHEAD def\ndetached\nlocked reason\n\n")
	got, err := nulTerminatedWorktreeList(plain)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("worktree /repo\x00HEAD abc\x00branch refs/heads/main\x00\x00worktree /repo/wt\x00HEAD def\x00detached\x00locked reason\x00\x00\x00")
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := nulTerminatedWorktreeList([]byte("worktree /repo/odd\nname\nHEAD abc\n")); err == nil {
		t.Fatal("a path with a newline was read as if it were safe")
	}
}
