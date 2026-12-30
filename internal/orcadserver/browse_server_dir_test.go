package orcadserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func browsed(t *testing.T, path string) orcarpc.HostDir {
	t.Helper()
	params, err := json.Marshal(map[string]any{"path": path, "markGitRepos": true})
	if err != nil {
		t.Fatal(err)
	}
	result, rpcErr := browseServerDir(params)
	if rpcErr != nil {
		t.Fatalf("browse %q: %v", path, rpcErr)
	}
	return result.(orcarpc.HostDir)
}

func TestBrowseServerDirListsFoldersBeforeTheLimit(t *testing.T) {
	root := t.TempDir()
	for i := range browseServerDirLimit + 1 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("a-%04d.txt", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "zebra", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := browsed(t, root)
	if !dir.Truncated || len(dir.Entries) != browseServerDirLimit {
		t.Fatalf("listed %d entries, truncated %v", len(dir.Entries), dir.Truncated)
	}
	if first := dir.Entries[0]; first.Name != "zebra" || !first.IsDirectory || !first.IsGitRepo {
		t.Fatalf("the folder came after files: %+v", first)
	}
}

func TestBrowseServerDirKnowsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "code"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"": home, "~": home, "~/code": filepath.Join(home, "code"), filepath.Join(home, "code", ".."): home} {
		if got := browsed(t, path).Path; got != want {
			t.Errorf("browse %q opened %q, want %q", path, got, want)
		}
	}
	if _, rpcErr := browseServerDir(json.RawMessage(`{"path":"~nobody"}`)); rpcErr == nil {
		t.Error("another user's home was taken for this one")
	}
}
