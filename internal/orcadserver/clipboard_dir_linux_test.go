//go:build linux

package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClipboardAttachmentsGoInTheUsersRuntimeFolder(t *testing.T) {
	run := t.TempDir()
	if err := os.Chmod(run, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", run)
	path, err := writeClipboardAttachment([]byte("png"), ".png")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != filepath.Join(run, "gorca-clipboard-images") {
		t.Fatalf("attachment written to %s, not under $XDG_RUNTIME_DIR", path)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("attachment is readable by others: %v %v", fi, err)
	}
}

func TestClipboardAttachmentsNeverUseAFolderSomebodyElseCouldHold(t *testing.T) {
	// No usable runtime folder: the shared temporary folder, under a name of this user's.
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", "")
	dir, err := clipboardAttachmentDir()
	if err != nil || !strings.HasPrefix(filepath.Base(dir), "gorca-clipboard-images-") {
		t.Fatalf("clipboardAttachmentDir() = %q, %v", dir, err)
	}

	// A folder of this user's that others could enter is tightened before it is used.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeClipboardAttachment([]byte("x"), ".png"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder was left open to others: %v %v", fi, err)
	}

	// A runtime folder that is not private is not trusted.
	open := t.TempDir()
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", open)
	if dir, _ := clipboardAttachmentDir(); strings.HasPrefix(dir, open) {
		t.Fatalf("an open $XDG_RUNTIME_DIR was used: %s", dir)
	}
}

// A folder another user made (here root's /usr, standing in for one) is never taken for ours.
func TestAFolderOfAnotherUserIsNotPrivateToThisOne(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns /usr: nothing to tell apart")
	}
	if err := ownedPrivateDir("/usr"); err == nil {
		t.Fatal("a folder of another user was taken for a private folder")
	}
	if err := ownedPrivateDir(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing folder was taken for a private folder")
	}
}
