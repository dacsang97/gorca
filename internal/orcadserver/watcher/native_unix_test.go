//go:build !windows

package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeSnapshotSpansDirectoryBatches(t *testing.T) {
	root := t.TempDir()
	for i := range nativeReadDirBatch + 1 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := snapshotTree(t.Context(), nil, compileFilter(root, Filter{}))
	if err != nil {
		t.Fatal(err)
	}
	for i := range nativeReadDirBatch + 1 {
		path := filepath.Join(root, fmt.Sprintf("file-%d", i))
		if _, ok := got[path]; !ok {
			t.Errorf("snapshot missed %q", path)
		}
	}
}

func TestNativeSnapshotRejectsInterruptedCrawl(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tracked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	filter := compileFilter(root, Filter{})

	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		if got, err := snapshotTree(ctx, nil, filter); !errors.Is(err, context.DeadlineExceeded) || got != nil {
			t.Fatalf("snapshot = %v, %v; want no snapshot and deadline exceeded", got, err)
		}
	})
	t.Run("watch closed", func(t *testing.T) {
		done := make(chan struct{})
		close(done)
		if got, err := snapshotTree(t.Context(), done, filter); !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("snapshot = %v, %v; want no snapshot and cancellation", got, err)
		}
	})
}

func TestNativeShallowSnapshotLimitsGitMetadataCrawl(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"HEAD", "logs/HEAD", "logs/refs/heads/main", "objects/pack/file", "worktrees/linked/HEAD"} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := snapshotTree(t.Context(), nil, compileFilter(root, Filter{
		Mode:    "shallow",
		Include: []string{"HEAD", "logs/HEAD", "worktrees"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"HEAD", "logs/HEAD", "worktrees/linked/HEAD"} {
		if _, ok := got[filepath.Join(root, filepath.FromSlash(rel))]; !ok {
			t.Errorf("snapshot missed included metadata %q", rel)
		}
	}
	for _, rel := range []string{"logs/refs/heads/main", "objects/pack/file"} {
		if _, ok := got[filepath.Join(root, filepath.FromSlash(rel))]; ok {
			t.Errorf("snapshot included unrelated Git data %q", rel)
		}
	}
}
