package orcarpc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceCreateCapability(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	for _, tt := range []struct {
		name, mode, base string
		advertise, git   bool
		wantCalls        []string
	}{
		{name: "legacy shared mode blocked", wantCalls: []string{"status.get"}},
		{name: "legacy Git mode allowed", git: true, base: "release", wantCalls: []string{"worktree.create"}},
		{name: "shared mode supported", advertise: true, mode: WorkspaceModeSharedFolder, wantCalls: []string{"status.get", "worktree.create"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "gorca-space-rpc-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			path := filepath.Join(dir, "rpc.sock")
			ln, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o600); err != nil {
				ln.Close()
				t.Fatal(err)
			}
			type request struct {
				ID     string
				Method string
				Params WorktreeCreateParams
			}
			var requests []request
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					_ = conn.SetDeadline(time.Now().Add(time.Second))
					// The client can reuse the status.get connection for worktree.create.
					dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
					for {
						var req request
						if err := dec.Decode(&req); err != nil {
							break
						}
						requests = append(requests, req)
						result := json.RawMessage(`{"worktree":{"id":"created-space"}}`)
						if req.Method == "status.get" {
							status := StatusResult{RuntimeID: "fixture"}
							if tt.advertise {
								status.Capabilities = []string{SharedFolderSpaceCapability}
							}
							result, _ = json.Marshal(status)
						}
						if err := enc.Encode(Response{ID: req.ID, OK: true, Result: result}); err != nil {
							break
						}
					}
					conn.Close()
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			client := &Client{Local: NewLocalClient(path, "fixture")}
			row, callErr := client.WorkspaceCreate(ctx, "project", "Review notes", "release", tt.git)
			_ = client.Close()
			ln.Close()
			<-done
			var methods []string
			for _, req := range requests {
				methods = append(methods, req.Method)
				if req.Method == "worktree.create" && (req.Params.Repo != "id:project" || req.Params.WorkspaceMode != tt.mode || req.Params.BaseBranch != tt.base) {
					t.Fatalf("wrong options for the selected mode: %+v", req.Params)
				}
			}
			if !slices.Equal(methods, tt.wantCalls) {
				t.Fatalf("RPC calls = %v, want %v", methods, tt.wantCalls)
			}
			if !tt.advertise && !tt.git {
				if row != nil || callErr == nil || !strings.Contains(callErr.Error(), "does not support shared-folder spaces") {
					t.Fatalf("unsupported runtime did not fail closed: %+v, %v", row, callErr)
				}
			} else if row == nil || row.ID != "created-space" || callErr != nil {
				t.Fatalf("space creation failed: %+v, %v", row, callErr)
			}
		})
	}
}
