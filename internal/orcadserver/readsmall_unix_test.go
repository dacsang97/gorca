//go:build !windows

package orcadserver

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWorkspaceGitNeverWaitsOnAFIFO(t *testing.T) {
	dir := t.TempDir()
	writeGitWorkspace(t, dir, "x", "https://github.com/o/r")
	head := filepath.Join(dir, ".git", "HEAD")
	_ = os.Remove(head)
	if err := syscall.Mkfifo(head, 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan workspaceGit, 1)
	go func() { done <- readWorkspaceGit(dir, "") }()
	select {
	case g := <-done:
		if g.branch != "" || g.repo != "o/r" {
			t.Fatalf("FIFO HEAD: %+v", g)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reading a FIFO HEAD blocked")
	}
	// A link is not followed either.
	_ = os.Remove(head)
	target := filepath.Join(t.TempDir(), "HEAD")
	_ = os.WriteFile(target, []byte("ref: refs/heads/linked\n"), 0o600)
	_ = os.Symlink(target, head)
	if g := readWorkspaceGit(dir, ""); g.branch != "" {
		t.Fatalf("followed a HEAD link: %+v", g)
	}
}
