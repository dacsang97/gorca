package orcadserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestImportedWorktreeDirectoryAndFileBoundary(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "other.txt")
	for path, contents := range map[string]string{filepath.Join(root, "same.txt"): "Việt Nam", outside: "outside"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, filepath.Join(root, "external")); err != nil {
			t.Fatal(err)
		}
	}
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	call := func(method, path string) (any, *orcarpc.RPCError) {
		params, _ := json.Marshal(map[string]string{"worktree": "id:folder::" + root, "relativePath": path})
		return cat.dispatchFiles(t.Context(), localrpc.Request{Method: method, Params: params})
	}
	out, err := call("files.readDir", "")
	if err != nil {
		t.Fatal(err)
	}
	entries := out.([]orcarpc.DirEntry)
	if len(entries) < 2 || entries[0].Name != "docs" || !entries[0].IsDirectory {
		t.Fatalf("unexpected directory projection: %+v", entries)
	}
	out, err = call("files.read", "same.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	var res orcarpc.FileReadResult
	if err := json.Unmarshal(data, &res); err != nil || res.Content != "Việt Nam" || res.ByteLength != int64(len(res.Content)) {
		t.Fatalf("unexpected file result %+v, %v", res, err)
	}
	for _, invalid := range []string{"../other.txt", outside, "external"} {
		if out, err := call("files.read", invalid); err == nil {
			t.Fatalf("relative escape returned %+v", out)
		}
	}
}
