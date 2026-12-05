package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

func TestCatalogEventsRefreshActiveSpacesWithoutActivation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-catalog-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	firstRead, release := make(chan struct{}), make(chan struct{})
	served := make(chan error, 1)
	const active = "project::/fixture/main"
	const created = "project::/fixture/topic"
	go func() {
		for pass := range 2 {
			if err := serveCatalogRPC(listener, "repo.list", func() (json.RawMessage, error) {
				return json.RawMessage(`[{"id":"project","displayName":"Fixture","path":"/fixture/main"}]`), nil
			}); err != nil {
				served <- err
				return
			}
			if err := serveCatalogRPC(listener, "worktree.list", func() (json.RawMessage, error) {
				rows := []orcarpc.WorktreeInfo{{ID: active, RepoID: "project"}}
				if pass == 1 {
					rows = append(rows, orcarpc.WorktreeInfo{ID: created, RepoID: "project", DisplayName: "Topic"})
				} else {
					close(firstRead)
					select {
					case <-release:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				return json.Marshal(rows)
			}); err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()

	redraw := make(chan struct{}, 1)
	store := state.NewStore(func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	})
	store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: active})
	store.Drain()
	app := NewApp(store, nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	app.HandleClientEvent(json.RawMessage(`{"type":"worktreesChanged","repoId":"project"}`))
	select {
	case <-firstRead:
	case err := <-served:
		t.Fatalf("catalog refresh: %v", err)
	case <-ctx.Done():
		t.Fatal("worktree event did not start a catalog refresh")
	}
	app.HandleClientEvent(json.RawMessage(`{"type":"reposChanged"}`))
	app.HandleClientEvent(json.RawMessage(`{"type":"worktreesChanged","repoId":"project"}`))
	close(release)

	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("catalog refresh: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("invalidation during an in-flight refresh did not trigger a trailing catalog read")
	}
	for {
		snap := store.Drain()
		if space, found := snap.WorktreeByID[created]; found {
			if space.Name != "Topic" || snap.ActiveWorktreeID != active {
				t.Fatalf("catalog refresh changed focus or missed the row label: active=%q space=%+v", snap.ActiveWorktreeID, space)
			}
			break
		}
		select {
		case <-redraw:
		case <-ctx.Done():
			t.Fatal("catalog refresh did not present the new Space")
		}
	}
}

func serveCatalogRPC(listener net.Listener, method string, reply func() (json.RawMessage, error)) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	var req orcarpc.Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return err
	}
	if req.Method != method {
		return fmt.Errorf("expected catalog call %q; got %q", method, req.Method)
	}
	result, err := reply()
	if err != nil {
		return err
	}
	return json.NewEncoder(conn).Encode(orcarpc.Response{ID: req.ID, OK: true, Result: result})
}
