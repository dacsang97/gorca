package orcadserver

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveInRootRecursiveAndReadOnlyFiles(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(base, "repo")
	packDir := filepath.Join(target, ".git", "objects", "pack")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	packFile := filepath.Join(packDir, "pack-1234.idx")
	if err := os.WriteFile(packFile, []byte("readonly"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Make directory read-only too to exercise chmod fallback on Unix/Windows.
	if err := os.Chmod(packFile, 0o444); err != nil {
		t.Fatal(err)
	}
	// Symlink inside repo pointing outside must not delete outside target.
	linkPath := filepath.Join(target, "outside-link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Non-recursive delete of non-empty directory must fail.
	if err := removeInRoot(root, "repo", false); err == nil {
		t.Fatal("expected non-recursive delete of non-empty dir to fail")
	}

	// Recursive delete must succeed and remove read-only files without touching symlink target.
	if err := removeInRoot(root, "repo", true); err != nil {
		t.Fatalf("removeInRoot recursive failed: %v", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected repo to be removed, lstat err=%v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("symlink target outside root was affected: %v", err)
	}

	// Missing path must still return ErrNotExist.
	if err := removeInRoot(root, "repo", true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist for missing path, got %v", err)
	}
}
