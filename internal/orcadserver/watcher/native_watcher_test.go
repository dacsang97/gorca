package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWatchRejectsFilesystemRootsBeforeStartingBackend(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "missing-watcher")
	root := filepath.VolumeName(dir) + string(filepath.Separator)
	roots := []string{root, root + "worktree" + string(filepath.Separator) + ".."}
	if runtime.GOOS == "windows" {
		roots = append(roots, `C:/`, `\\server\share`, `\\server\share\`, `\\?\C:\`, `\\?\UNC\server\share`)
	}
	alias := filepath.Join(dir, "root-alias")
	if err := os.Symlink(root, alias); err == nil {
		roots = append(roots, alias)
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	shared := NewSharedSidecar(binary)
	t.Cleanup(func() { _ = shared.Close() })
	for _, root := range roots {
		t.Run(root, func(t *testing.T) {
			if _, err := shared.Subscribe(t.Context(), root, Filter{}); !errors.Is(err, ErrFilesystemRoot) {
				t.Fatalf("shared Subscribe(%q): got %v, want filesystem root rejection", root, err)
			}
			if _, err := Open(t.Context(), binary, root, Filter{}); !errors.Is(err, ErrFilesystemRoot) {
				t.Fatalf("Open(%q): got %v, want filesystem root rejection", root, err)
			}
		})
	}
}

func TestNativeWatchClosesWhenContextIsCanceled(t *testing.T) {
	shared := NewSharedSidecar(NativeWatcherSentinel)
	t.Cleanup(func() { _ = shared.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	sub, err := shared.Subscribe(ctx, t.TempDir(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case batch, ok := <-sub.Batches():
		if ok {
			t.Fatalf("received %v instead of a closed watch stream", batch)
		}
	case <-timer.C:
		t.Fatal("watch stream stayed open after cancellation")
	}
}

func TestPureGoNativeWatcherFilterOverflowAndClose(t *testing.T) {
	workspace := t.TempDir()
	gitDir := filepath.Join(workspace, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}

	shared := NewSharedSidecar(NativeWatcherSentinel)
	defer shared.Close()

	// Missing directory must surface *SidecarError.
	if _, err := shared.Subscribe(context.Background(), filepath.Join(workspace, "does-not-exist"), Filter{}); err == nil {
		t.Fatal("expected error for missing directory")
	} else {
		var se *SidecarError
		if !errors.As(err, &se) {
			t.Fatalf("expected *SidecarError, got %T: %v", err, err)
		}
	}

	sub, err := shared.Subscribe(context.Background(), workspace, Filter{
		Ignore:            []string{".git"},
		MaxEventsPerBatch: 15,
	})
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	defer sub.Close()

	if err := os.WriteFile(filepath.Join(gitDir, "objects", "noise"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "watched.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	found := false
	for !found {
		select {
		case batch, ok := <-sub.Batches():
			if !ok {
				t.Fatal("batches closed prematurely")
			}
			for _, ev := range batch {
				p := filepath.ToSlash(ev.Path)
				if strings.HasSuffix(p, "/.git/objects/noise") {
					t.Fatalf("filter leaked ignored .git event: %+v", ev)
				}
				if strings.HasSuffix(p, "/watched.txt") {
					found = true
				}
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for watched.txt create event")
		}
	}

	// Burst > MaxEventsPerBatch must coalesce into EventOverflow.
	for i := range 30 {
		if err := os.WriteFile(filepath.Join(workspace, fmt.Sprintf("burst-%d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ovTimer := time.NewTimer(3 * time.Second)
	defer ovTimer.Stop()
waitForOverflow:
	for {
		select {
		case batch, ok := <-sub.Batches():
			if !ok {
				t.Fatal("batches closed before overflow")
			}
			for _, ev := range batch {
				if ev.Kind == EventOverflow {
					break waitForOverflow
				}
			}
		case <-ovTimer.C:
			t.Fatal("timed out waiting for EventOverflow on burst")
		}
	}

	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sub.done:
	default:
		t.Fatal("closing the watcher did not signal the subscription to stop")
	}
	deadline.Reset(3 * time.Second)
	for {
		select {
		case _, ok := <-sub.Batches():
			if !ok {
				return
			}
		case <-deadline.C:
			t.Fatal("batches remained open after closing the watcher")
		}
	}
}
