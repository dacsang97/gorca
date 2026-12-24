package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestWorktreeScanNotifiesPairedClientsOfExternalChanges(t *testing.T) {
	repo := t.TempDir()
	initTestGitRepo(t, repo)
	t.Cleanup(func() { invalidateWorktreeCache(repo) })
	events := make(chan json.RawMessage, 4)
	s := &runtimeServer{clientEvents: map[string]*clientEventSubscriber{"paired": {events: events}}}
	c := catalog{server: s, repos: []orcarpc.RepoInfo{{ID: "repo", Path: repo, Kind: "git"}}}
	scan := func(count int, wantEvent bool) {
		t.Helper()
		result, rpcErr := c.listWorktrees(t.Context(), "", 0)
		if rpcErr != nil || len(result.Worktrees) != count {
			t.Fatalf("scan returned %d worktrees, want %d (error: %v)", len(result.Worktrees), count, rpcErr)
		}
		select {
		case event := <-events:
			if !wantEvent || string(event) != `{"type":"worktreesChanged","repoId":"repo"}` {
				t.Fatalf("unexpected event %s", event)
			}
		default:
			if wantEvent {
				t.Fatal("scan did not notify paired clients")
			}
		}
	}

	scan(1, false)
	runGitTestCmd(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "advance HEAD")
	gitWatchGen.Add(1)
	scan(1, false)

	linked := filepath.Join(t.TempDir(), "linked")
	runGitTestCmd(t, repo, "worktree", "add", "--detach", linked)
	gitWatchGen.Add(1)
	scan(2, true)
	gitWatchGen.Add(1)
	scan(2, false)

	runGitTestCmd(t, repo, "worktree", "remove", linked)
	gitWatchGen.Add(1)
	scan(1, true)
}

func TestPairedTerminalSleepClientEvents(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	server := &runtimeServer{id: "client-events-test"}
	mux := &multiplex{server: server}
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, mux.dispatch))
	t.Cleanup(listener.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	connect := func() *orcarpc.WSClient {
		t.Helper()
		client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(),
		})
		t.Cleanup(func() { _ = client.Close() })
		if err := client.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		return client
	}
	type streamItem struct {
		terminalSleepClientEvent
		SubscriptionID string `json:"subscriptionId"`
		Snapshot       struct {
			SSHStates []json.RawMessage `json:"sshStates"`
		} `json:"snapshot"`
	}
	next := func(feed <-chan json.RawMessage) streamItem {
		t.Helper()
		select {
		case payload, ok := <-feed:
			if !ok {
				t.Fatal("client event stream closed early")
			}
			var item streamItem
			if err := json.Unmarshal(payload, &item); err != nil {
				t.Fatal(err)
			}
			return item
		case <-ctx.Done():
			t.Fatal("timed out waiting for client event")
			return streamItem{}
		}
	}
	client, other := connect(), connect()
	feed, err := client.Subscribe(ctx, "runtime.clientEvents.subscribe", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	ready := next(feed)
	if ready.Type != "ready" || ready.SubscriptionID == "" || ready.Snapshot.SSHStates == nil {
		t.Fatalf("unexpected ready frame: %+v", ready)
	}
	unsubscribe := func(c *orcarpc.WSClient) {
		t.Helper()
		var result struct {
			OK bool `json:"ok"`
		}
		if err := c.Call(ctx, "runtime.clientEvents.unsubscribe", map[string]string{"subscriptionId": ready.SubscriptionID}, &result); err != nil || !result.OK {
			t.Fatalf("unsubscribe: %v (%+v)", err, result)
		}
	}

	unsubscribe(other)
	for _, phase := range []string{"started", "cancelled", "started", "committed", "woken"} {
		handles := []string{"terminal-1"}
		if phase == "woken" {
			handles = nil
		}
		server.emitTerminalSleepState("fixture-worktree", 42, phase, handles)
		item := next(feed)
		if item.Type != "worktreeTerminalSleepState" || item.WorktreeID != "fixture-worktree" || item.Generation != 42 || item.Phase != phase || item.PTYIDs == nil || item.TerminalHandles == nil || !slices.Equal(item.TerminalHandles, handles) {
			t.Fatalf("phase %q: unexpected event %+v", phase, item)
		}
	}

	unsubscribe(client)
	server.emitTerminalSleepState("fixture-worktree", 43, "started", nil)
	if end := next(feed); end.Type != "end" {
		t.Fatalf("expected end frame, got %+v", end)
	}
	select {
	case _, ok := <-feed:
		if ok {
			t.Fatal("client event stream continued after unsubscribe")
		}
	case <-ctx.Done():
		t.Fatal("client event stream did not close after unsubscribe")
	}
}

func TestPairedCatalogClientEvents(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	server, _ := newTestParityServer(t)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	mux := &multiplex{server: server}
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, mux.dispatch))
	t.Cleanup(listener.Close)
	// Real Git worktree operations can use most of a five-second budget
	// on Windows CI. Bound the whole scenario separately from event delivery.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(listener.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := client.Subscribe(ctx, "runtime.clientEvents.subscribe", nil)
	if err != nil {
		t.Fatal(err)
	}
	type event struct {
		Type           string  `json:"type"`
		RepoID         *string `json:"repoId"`
		SubscriptionID string  `json:"subscriptionId"`
	}
	next := func(wantType, wantRepoID string) event {
		t.Helper()
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		select {
		case payload, ok := <-feed:
			if !ok {
				t.Fatalf("catalog event stream closed before %s (repo ID %q); scenario context: %v", wantType, wantRepoID, ctx.Err())
			}
			var item event
			if err := json.Unmarshal(payload, &item); err != nil {
				t.Fatal(err)
			}
			if item.Type != wantType ||
				(wantRepoID == "" && item.RepoID != nil) ||
				(wantRepoID != "" && (item.RepoID == nil || *item.RepoID != wantRepoID)) {
				t.Fatalf("expected %s (repo ID %q), got %s", wantType, wantRepoID, payload)
			}
			return item
		case <-wait.Done():
			t.Fatalf("waiting for %s (repo ID %q): %v", wantType, wantRepoID, wait.Err())
			return event{}
		}
	}
	ready := next("ready", "")
	local := func(method string, params map[string]string) any {
		t.Helper()
		result, rpcErr := server.dispatchLocal(ctx, localrpc.Request{Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return result
	}
	assertWorkspaceListed := func(repoID, id string, want bool) {
		t.Helper()
		var listed worktreeList
		if err := client.Call(ctx, "worktree.list", map[string]string{"repo": "id:" + repoID}, &listed); err != nil {
			t.Fatal(err)
		}
		if found := slices.ContainsFunc(listed.Worktrees, func(w orcarpc.WorktreeInfo) bool { return w.ID == id }); found != want {
			t.Fatalf("catalog listing contains %q: got %t, want %t", id, found, want)
		}
	}

	repoDir := filepath.Join(t.TempDir(), "project")
	repo := local("repo.create", map[string]string{"path": repoDir}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	next("reposChanged", "")
	if _, stderr, err := runGitCommand(ctx, repoDir, 5*time.Second, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial"); err != nil {
		t.Fatalf("fixture Git commit: %v (%s)", err, stderr)
	}
	createParams := map[string]string{"repo": "id:" + repo.ID, "name": "scope-test"}
	created := local("worktree.create", createParams).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	next("worktreesChanged", repo.ID)
	assertWorkspaceListed(repo.ID, created.ID, true)
	if _, rpcErr := server.dispatchLocal(ctx, localrpc.Request{Method: "worktree.create", Params: mustJSON(createParams)}); rpcErr == nil {
		t.Fatal("duplicate worktree creation unexpectedly succeeded")
	}
	// worktree.set renames as Orca's sidebar does and answers with the worktree.
	// Named selectors resolve to the exact id, so metadata and sidebar events land on the right space.
	set := local("worktree.set", map[string]string{"worktree": "name:" + created.DisplayName, "displayName": "Renamed space"}).(map[string]any)
	next("worktreesChanged", repo.ID)
	if wt, ok := set["worktree"].(orcarpc.WorktreeInfo); !ok || wt.DisplayName != "Renamed space" {
		t.Fatalf("worktree.set answer = %#v", set)
	}
	local("worktree.rm", map[string]string{"worktree": "path:" + created.Path})
	next("worktreesChanged", repo.ID)
	assertWorkspaceListed(repo.ID, created.ID, false)

	folderPath := t.TempDir()
	var folderProject struct {
		Repo orcarpc.RepoInfo `json:"repo"`
	}
	if err := client.Call(ctx, "repo.add", map[string]string{"path": folderPath, "kind": "folder"}, &folderProject); err != nil {
		t.Fatal(err)
	}
	next("reposChanged", "")
	local("repo.add", map[string]string{"path": folderPath, "kind": "folder"}) // Already registered; no event.
	shared := local("worktree.create", map[string]string{
		"repo": "id:" + folderProject.Repo.ID, "name": "Shared folder space", "workspaceMode": orcarpc.WorkspaceModeSharedFolder,
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	next("worktreesChanged", folderProject.Repo.ID)
	assertWorkspaceListed(folderProject.Repo.ID, shared.ID, true)

	local("repo.setBaseRef", map[string]string{"repo": "id:" + folderProject.Repo.ID, "ref": "refs/heads/topic"})
	next("reposChanged", "")
	folder := local("folderWorkspace.create", map[string]string{"folderPath": t.TempDir()}).(map[string]any)["folder"].(map[string]any)
	next("reposChanged", "")
	folderID := folder["id"].(string)
	local("folderWorkspace.update", map[string]string{"id": folderID, "name": "Updated folder"})
	next("reposChanged", "")
	// Orca's request for Home makes one folder workspace under the profile and returns it again.
	threadHome := func() (id, path string) {
		t.Helper()
		var out struct {
			Folder struct{ ID, Name, FolderPath string } `json:"folder"`
		}
		if err := json.Unmarshal(mustJSON(local("folderWorkspace.create", map[string]string{"projectGroupId": threadHomeRequest})), &out); err != nil {
			t.Fatal(err)
		}
		if out.Folder.Name != "Home" {
			t.Fatalf("Home is named %q", out.Folder.Name)
		}
		return out.Folder.ID, out.Folder.FolderPath
	}
	homeID, homePath := threadHome()
	next("reposChanged", "")
	if st, err := os.Stat(homePath); err != nil || !st.IsDir() || filepath.Base(filepath.Dir(homePath)) != "threads" {
		t.Fatalf("Home should be a folder under the profile's threads: %q, %v", homePath, err)
	}
	if again, _ := threadHome(); again != homeID || homeID == "" {
		t.Fatalf("Home should be reused: %q then %q", homeID, again)
	}
	// Orca's shape, as Orca's sidebar rename and CLI send it.
	orcaUpdate := func(params map[string]any) (map[string]any, *orcarpc.RPCError) {
		t.Helper()
		out, rpcErr := server.dispatchLocal(ctx, localrpc.Request{Method: "folderWorkspace.update", Params: mustJSON(params)})
		if rpcErr != nil {
			return nil, rpcErr
		}
		return out.(map[string]any), nil
	}
	renamed, rpcErr := orcaUpdate(map[string]any{
		"folderWorkspaceId": folderID, "requireUniqueId": true,
		"updates": map[string]any{"name": "Renamed folder", "pendingFirstAgentMessageRename": false, "firstAgentMessageRenameError": nil},
	})
	if rpcErr != nil {
		t.Fatalf("Orca-shaped folderWorkspace.update: %v", rpcErr)
	}
	next("reposChanged", "")
	row, _ := renamed["folderWorkspace"].(map[string]json.RawMessage)
	if string(row["name"]) != `"Renamed folder"` || string(row["pendingFirstAgentMessageRename"]) != "false" || string(row["firstAgentMessageRenameError"]) != "null" {
		t.Fatalf("renamed folder workspace = %v", renamed)
	}
	if missing, rpcErr := orcaUpdate(map[string]any{"folderWorkspaceId": "missing", "updates": map[string]any{"name": "x"}}); rpcErr != nil || missing["folderWorkspace"] != nil {
		t.Fatalf("unknown folder workspace: %v, %v", missing, rpcErr)
	}
	if _, rpcErr := orcaUpdate(map[string]any{"folderWorkspaceId": folderID, "updates": map[string]any{"folderPath": "/elsewhere"}}); rpcErr == nil {
		t.Fatal("an unsupported folder workspace update was accepted")
	}
	local("worktree.rm", map[string]string{"worktree": "id:folder:" + folderID})
	next("reposChanged", "")
	local("folderWorkspace.delete", map[string]string{"id": folderID}) // Already removed; no event.
	local("repo.rm", map[string]string{"repo": "id:" + folderProject.Repo.ID})
	next("reposChanged", "")
	local("repo.rm", map[string]string{"repo": "id:" + folderProject.Repo.ID}) // Already removed; no event.

	// Unsubscribe is a deterministic fence: any unexpected event must precede end.
	if err := client.Call(ctx, "runtime.clientEvents.unsubscribe", map[string]string{"subscriptionId": ready.SubscriptionID}, nil); err != nil {
		t.Fatal(err)
	}
	next("end", "")
}
