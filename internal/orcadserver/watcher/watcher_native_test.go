//go:build darwin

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

func TestNativeSidecarFilterAndClose(t *testing.T) {
	binary := nativeSidecarPath(t)
	workspace := t.TempDir()
	gitDir := filepath.Join(workspace, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	w, err := Open(ctx, binary, workspace, Filter{
		Ignore: []string{".git"}, MaxEventsPerBatch: 512,
	})
	if err != nil {
		t.Fatalf("open native watcher: %v", err)
	}
	defer func() {
		cancel()
		if err := w.Close(); err != nil {
			t.Errorf("close native watcher: %v", err)
		}
	}()

	time.Sleep(120 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(gitDir, "objects", "noise"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	watched := filepath.Join(workspace, "watched.txt")
	if err := os.WriteFile(watched, []byte("watched"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case event, ok := <-w.Events():
			if !ok {
				t.Fatal("event channel closed before watched file event")
			}
			if event.Err != nil {
				t.Fatalf("watcher event error: %v", event.Err)
			}
			path := filepath.ToSlash(event.Path)
			if strings.HasSuffix(path, "/.git/objects/noise") {
				t.Fatalf("filter leaked .git event: %+v", event)
			}
			if strings.HasSuffix(path, "/watched.txt") {
				return
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for watched file event")
		}
	}
}

func TestNativeSidecarOverflow(t *testing.T) {
	binary := nativeSidecarPath(t)
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	w, err := Open(ctx, binary, root, Filter{MaxEventsPerBatch: 15})
	if err != nil {
		cancel()
		t.Fatalf("open native watcher: %v", err)
	}
	defer func() {
		cancel()
		if err := w.Close(); err != nil {
			t.Errorf("close native watcher: %v", err)
		}
	}()

	time.Sleep(120 * time.Millisecond)
	for i := range 120 {
		name := filepath.Join(root, fmt.Sprintf("burst-%d", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event, ok := <-w.Events():
			if !ok {
				t.Fatal("event channel closed before overflow")
			}
			if event.Err != nil {
				t.Fatalf("watcher event error: %v", event.Err)
			}
			if event.Kind == EventOverflow {
				return
			}
		case <-timer.C:
			t.Fatal("timed out waiting for overflow")
		}
	}
}

func TestNativeSidecarPreservesSubscribeFailure(t *testing.T) {
	binary := nativeSidecarPath(t)
	missing := filepath.Join(t.TempDir(), "missing")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Open(ctx, binary, missing, Filter{})
	if err == nil {
		t.Fatal("expected missing-root subscribe failure")
	}
	var sidecarErr *SidecarError
	if !errors.As(err, &sidecarErr) {
		t.Fatalf("expected SidecarError, got %T: %v", err, err)
	}
	if sidecarErr.Op != "subscribe-failed" || sidecarErr.Message == "" {
		t.Fatalf("subscribe failure did not preserve protocol fields: %+v", sidecarErr)
	}
}

func nativeSidecarPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	binary := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "orca-dacsang97", "out", "orcad", "bin", "orca-sidecar"))
	info, err := os.Stat(binary)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skipf("native sidecar is not built: %s", binary)
		}
		t.Fatalf("stat native sidecar: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Skipf("native sidecar is not executable: %s", binary)
	}
	return binary
}
