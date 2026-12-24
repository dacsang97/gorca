package e2e

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
)

// Exercise the desktop RPC path against an isolated runtime and real Git
// checkouts. No helper installation, external clone or user data is needed.
func TestNestedProjectDesktopLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	base := makeShortTempDir(t, "gorca-group-")
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("XDG_CONFIG_HOME", base)
	t.Setenv("GORCA_GO_ORCAD_PROFILE", filepath.Join(base, "runtime"))
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	parent := filepath.Join(base, "naops")
	first, second := filepath.Join(parent, "gorca"), filepath.Join(parent, "nakube")
	for _, path := range []string{first, second, filepath.Join(parent, "plans"), filepath.Join(parent, "ref", "orca")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{first, second, filepath.Join(parent, "ref", "orca")} {
		runGitIn(t, ctx, path, "init", "-b", "main")
		runGitIn(t, ctx, path, "-c", "user.email=dev@example.invalid", "-c", "user.name=Dev", "commit", "--allow-empty", "-m", "initial")
	}
	runGitIn(t, ctx, first, "worktree", "add", "-b", "extra", filepath.Join(parent, "new-worktree"))
	if err := os.WriteFile(filepath.Join(parent, "plans", "notes.txt"), []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	cl := connectGroupRuntime(t, ctx, filepath.Join(base, "runtime"))
	root, err := cl.RepoAdd(ctx, parent)
	if err != nil || root.Kind != "folder" {
		t.Fatalf("parent registration: %+v %v", root, err)
	}
	scanned, err := cl.ScanNested(ctx, root.Path)
	if err != nil || len(scanned) != 2 {
		t.Fatalf("expected only direct Git roots: %+v %v", scanned, err)
	}
	for i, path := range []string{first, second} {
		members, err := cl.ImportNested(ctx, orcarpc.NestedImportParams{ParentID: root.ID, Paths: []string{path}})
		if err != nil || len(members) != i+1 {
			t.Fatalf("import %d: %+v %v", i, members, err)
		}
	}
	repos, err := cl.RepoList(ctx)
	if err != nil || len(repos) != 3 {
		t.Fatalf("list: %+v %v", repos, err)
	}
	var firstID string
	for _, r := range repos {
		if r.ID != root.ID && r.ProjectGroupID != root.ID {
			t.Fatalf("lost membership %v", r)
		}
		if workspace.PathsEqual(r.Path, first) {
			firstID = r.ID
		}
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil {
		t.Fatal(err)
	}
	main := slices.IndexFunc(wts, func(w orcarpc.WorktreeInfo) bool { return w.RepoID == root.ID && w.IsMainWorktree })
	linked := slices.IndexFunc(wts, func(w orcarpc.WorktreeInfo) bool { return w.RepoID == firstID && w.Branch == "extra" })
	if main < 0 || linked < 0 {
		t.Fatalf("missing checkout in %+v", wts)
	}
	if err := cl.WorktreeActivate(ctx, wts[linked].ID); err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(nil)
	app := shell.NewApp(store, nil, "")
	app.SetClient(cl)
	defer app.SetClient(nil)
	for store.Drain().WorktreeByID[wts[linked].ID].ID == "" {
		select {
		case <-ctx.Done():
			t.Fatal("desktop did not receive the linked checkout")
		case <-time.After(10 * time.Millisecond):
		}
	}
	app.ActivateWorktree(wts[linked].ID)
	if got := store.Drain().ActiveWorktreeID; got != wts[linked].ID {
		t.Fatalf("desktop activated %q instead of linked checkout", got)
	}
	if app.Explorer.CurrentWorktreeID() != wts[main].ID || app.Explorer.ActiveFolder() != "gorca" {
		t.Fatalf("wrong Explorer root and folder %q %q", app.Explorer.CurrentWorktreeID(), app.Explorer.ActiveFolder())
	}
	file, err := cl.FilesRead(ctx, wts[main].ID, "plans/notes.txt")
	if err != nil || file.Content != "shared" {
		t.Fatalf("shared file: %+v %v", file, err)
	}
	if _, err := cl.FilesRead(ctx, wts[linked].ID, "../plans/notes.txt"); err == nil {
		t.Fatal("child checkout allowed a parent escape")
	}
	remaining, err := cl.ImportNested(ctx, orcarpc.NestedImportParams{ParentID: root.ID, DetachIDs: []string{firstID}})
	if err != nil || len(remaining) != 1 || !workspace.PathsEqual(remaining[0].Path, second) {
		t.Fatalf("detach %+v %v", remaining, err)
	}
	if _, err := cl.WorktreeShow(ctx, wts[linked].ID); err != nil {
		t.Fatalf("detach lost worktree: %v", err)
	}
}

func connectGroupRuntime(t *testing.T, ctx context.Context, profile string) *orcarpc.Client {
	t.Helper()
	runCtx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := orcadserver.RunWithOptions(runCtx, profile, "", "", "", writer, orcadserver.RunOptions{InitEmptyDevProfile: true, AllowDeferredImport: true, PinnedBind: "127.0.0.1", NoPairing: true, RefusePublic: true})
		_ = writer.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		_ = reader.Close()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("runtime shutdown timed out")
		}
	})
	var ready orcad.Readiness
	if err := json.NewDecoder(reader).Decode(&ready); err != nil {
		t.Fatal(err)
	}
	meta, err := orcad.ReadRuntimeMetadata(profile)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{RuntimeInfo: &orcad.RuntimeInfo{Metadata: meta, UserDataDir: profile, Readiness: &ready, Owned: true}, DisableReconnect: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}
