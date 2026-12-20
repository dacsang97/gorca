package orcarpc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

type renameFixtureRequest struct {
	ID     string
	Method string
	Params map[string]any
}

// serveRenameFixture answers each request with answer and records it.
func serveRenameFixture(t *testing.T, answer func(renameFixtureRequest) Response) (*Client, func() []renameFixtureRequest) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-rename-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "rpc.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var requests []renameFixtureRequest
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// LocalClient reuses the socket for the fallback request. Match
			// orcad so that the next write cannot race a per-response close.
			dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
			for {
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				var req renameFixtureRequest
				if err := dec.Decode(&req); err != nil {
					break
				}
				requests = append(requests, req)
				res := answer(req)
				res.ID = req.ID
				if err := enc.Encode(res); err != nil {
					t.Errorf("write %s response: %v", req.Method, err)
					break
				}
			}
			conn.Close()
		}
	}()
	client := &Client{Local: NewLocalClient(path, "fixture")}
	stop := func() {
		_ = client.Local.Close()
		_ = ln.Close()
		<-done
	}
	t.Cleanup(stop)
	return client, func() []renameFixtureRequest {
		stop()
		return requests
	}
}

func TestRenameWorkspaceSendsOrcaRequests(t *testing.T) {
	ok := func(result string) Response { return Response{OK: true, Result: json.RawMessage(result)} }
	client, stop := serveRenameFixture(t, func(req renameFixtureRequest) Response {
		if req.Method == "folderWorkspace.update" {
			return ok(`{"folderWorkspace":{"id":"f1","name":"Notes"}}`)
		}
		return ok(`{"worktree":{"id":"repo::/w"}}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.RenameWorkspace(ctx, "repo::/w", "  Feature A  "); err != nil {
		t.Fatal(err)
	}
	if err := client.RenameWorkspace(ctx, "folder:f1", "Notes"); err != nil {
		t.Fatal(err)
	}
	if err := client.RenameWorkspace(ctx, "folder:f1", "   "); err == nil {
		t.Fatal("an empty name was sent")
	}
	got := stop()
	want := []renameFixtureRequest{
		{Method: "worktree.set", Params: map[string]any{"worktree": "id:repo::/w", "displayName": "Feature A"}},
		{Method: "folderWorkspace.update", Params: map[string]any{
			"folderWorkspaceId": "f1", "requireUniqueId": true,
			"updates": map[string]any{"name": "Notes", "pendingFirstAgentMessageRename": false, "firstAgentMessageRenameError": nil},
		}},
	}
	for i := range got {
		got[i].ID = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests:\n got %#v\nwant %#v", got, want)
	}
}

func TestRenameWorkspaceFallsBackForOlderGorcaRuntime(t *testing.T) {
	client, stop := serveRenameFixture(t, func(req renameFixtureRequest) Response {
		if _, orcaShape := req.Params["folderWorkspaceId"]; orcaShape {
			return Response{Error: &RPCError{Code: "invalid_argument", Message: "id is required"}}
		}
		return Response{OK: true, Result: json.RawMessage(`{"folder":{"id":"f1"},"ok":true}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.RenameWorkspace(ctx, "folder:f1", "Notes"); err != nil {
		t.Fatal(err)
	}
	got := stop()
	if len(got) != 2 || !reflect.DeepEqual(got[1].Params, map[string]any{"id": "f1", "name": "Notes"}) {
		t.Fatalf("requests = %#v", got)
	}
}

func TestRenameWorkspaceReportsAMissingFolderWorkspace(t *testing.T) {
	client, stop := serveRenameFixture(t, func(renameFixtureRequest) Response {
		return Response{OK: true, Result: json.RawMessage(`{"folderWorkspace":null}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := client.RenameWorkspace(ctx, "folder:gone", "Notes")
	stop()
	if err == nil {
		t.Fatal("renaming a missing folder workspace reported success")
	}
}
