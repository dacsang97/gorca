package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
