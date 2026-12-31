package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/watcher"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestNativeFileWatchRPC(t *testing.T) {
	testFileWatchRPC(t, watcher.NativeWatcherSentinel)
}

func TestRustFileWatchRPC(t *testing.T) {
	binary := os.Getenv("GORCA_TEST_RUST_WATCHER_BIN")
	if binary == "" {
		t.Skip("set GORCA_TEST_RUST_WATCHER_BIN to the actual Orca Rust watcher")
	}
	testFileWatchRPC(t, binary)
}

func testFileWatchRPC(t *testing.T, binary string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git", "refs", "heads"), 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tok := rand.Text()
	server := &runtimeServer{id: "watch-test", catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "watch", Path: dir, Kind: "folder"}}}, watches: &fileWatches{binary: binary, active: make(map[string]watchLease)}}
	t.Cleanup(func() { _ = server.watches.Close() })
	mux := &multiplex{server: server}
	listener := httptest.NewServer(paired.NewStreaming(key, func(c string) bool { return c == tok }, mux.dispatch))
	defer listener.Close()
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: tok, PinnedDesktopPub: key.PublicKey().Bytes()})
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := client.Subscribe(ctx, "files.watch", map[string]string{"worktree": "id:watch::" + dir})
	if err != nil {
		t.Fatal(err)
	}
	type item struct {
		Type   string `json:"type"`
		ID     string `json:"subscriptionId"`
		Events []struct {
			Kind string `json:"kind"`
			Path string `json:"absolutePath"`
		} `json:"events"`
	}
	next := func() item {
		t.Helper()
		select {
		case data, ok := <-feed:
			if !ok {
				t.Fatal("watch stream closed")
			}
			var ev item
			if err := json.Unmarshal(data, &ev); err != nil {
				t.Fatal(err)
			}
			return ev
		case <-ctx.Done():
			t.Fatal("timed out waiting for file watch event")
		}
		return item{}
	}
	starting, ready := next(), next()
	if starting.Type != "starting" || ready.Type != "ready" || ready.ID == "" || starting.ID != ready.ID {
		t.Fatalf("unexpected lifecycle: %+v → %+v", starting, ready)
	}
	want := map[string]bool{}
	files := []string{"new.txt", ".git/HEAD"}
	if binary == watcher.NativeWatcherSentinel {
		// Loose refs can change without a HEAD or packed-refs write.
		files = append(files, ".git/refs/heads/main")
	}
	for _, file := range files {
		path := filepath.Join(dir, file)
		if err := os.WriteFile(path, []byte("watch"), 0o600); err != nil {
			t.Fatal(err)
		}
		want[path] = true
	}
	for len(want) != 0 {
		ev := next()
		if ev.Type != "changed" {
			t.Fatalf("unexpected event: %+v", ev)
		}
		for _, e := range ev.Events {
			if e.Kind == "create" || e.Kind == "update" {
				delete(want, e.Path)
			}
		}
	}
	var stopped struct {
		Unsubscribed bool `json:"unsubscribed"`
	}
	if err := client.Call(ctx, "files.unwatch", map[string]string{"subscriptionId": ready.ID}, &stopped); err != nil || !stopped.Unsubscribed {
		t.Fatalf("unwatch: %v (%+v)", err, stopped)
	}
	// FSEvents can deliver create and update in separate batches already queued before unwatch.
	for ev := next(); ev.Type != "end"; ev = next() {
		if ev.Type != "changed" || len(ev.Events) == 0 {
			t.Fatalf("expected a pending change or end, got %+v", ev)
		}
	}
	select {
	case _, ok := <-feed:
		if ok {
			t.Fatal("stream kept emitting")
		}
	case <-ctx.Done():
		t.Fatal("stream failed to end")
	}

	desktop := &orcarpc.Client{WS: client}
	watchCtx, unwatch := context.WithCancel(ctx)
	defer unwatch()
	events := make(chan orcarpc.FileWatchEvent, 16)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		desktop.FilesWatch(watchCtx, "watch::"+dir, func(event orcarpc.FileWatchEvent) {
			select {
			case events <- event:
			case <-watchCtx.Done():
			}
		})
	}()
	select {
	case ready := <-events:
		if ready.Type != "ready" || ready.WorktreePath != dir {
			t.Fatalf("unexpected watch ready: %+v", ready)
		}
	case <-ctx.Done():
		t.Fatal("desktop watch did not become ready")
	}
	newFile := filepath.Join(dir, "desktop.txt")
	if err := os.WriteFile(newFile, []byte("desktop"), 0o600); err != nil {
		t.Fatal(err)
	}
desktopChanged:
	for {
		select {
		case event := <-events:
			for _, change := range event.Events {
				if change.Path == newFile {
					break desktopChanged
				}
			}
		case <-ctx.Done():
			t.Fatal("desktop watch did not deliver the new file")
		}
	}
	unwatch()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("desktop watch did not stop")
	}
	server.watches.mu.Lock()
	remaining := len(server.watches.active)
	server.watches.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("desktop closed its watcher but left %d active leases on the server", remaining)
	}
}
