package orcadserver

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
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
		return cat.dispatchFiles(t.Context(), nil, localrpc.Request{Method: method, Params: params})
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

func TestWorkspaceSearchPCRE2(t *testing.T) {
	rg, ok := rgAvailable()
	if !ok || exec.CommandContext(t.Context(), rg, "--pcre2-version").Run() != nil {
		t.Skip("ripgrep with PCRE2 is unavailable")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "text.txt"), []byte("foo_\r\nfoo\r\nbook\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	for _, tc := range []struct {
		query string
		line  int
		col   int
	}{
		{`foo(?=_)`, 1, 1},
		{`b(\w)\1k`, 3, 1},
		{`foo\cM$`, 2, 1},
		{`foo\015$`, 2, 1},
		{`foo\o{15}$`, 2, 1},
		{`foo\N{U+000D}$`, 2, 1},
	} {
		t.Run(tc.query, func(t *testing.T) {
			out, rpcErr, _ := cat.dispatchFileContentSearch(t.Context(), localrpc.Request{Params: mustJSON(map[string]any{
				"worktree": "id:folder::" + root, "query": tc.query, "useRegex": true,
			})})
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			var result struct {
				Matches []struct{ Line, Column int }
			}
			data, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Matches) != 1 || result.Matches[0].Line != tc.line || result.Matches[0].Column != tc.col {
				t.Fatalf("matches = %+v, want one at %d:%d", result.Matches, tc.line, tc.col)
			}
		})
	}
}

func TestFilesRenameNoClobber(t *testing.T) {
	root := t.TempDir()
	for name, contents := range map[string]string{"source.txt": "source", "existing.txt": "destination"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}}
	rename := func(dst string) *orcarpc.RPCError {
		params, err := json.Marshal(map[string]any{
			"worktree":        "id:folder::" + root,
			"oldRelativePath": "source.txt",
			"newRelativePath": dst,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, rpcErr := server.dispatch(t.Context(), nil, localrpc.Request{Method: "files.renameNoClobber", Params: params})
		return rpcErr
	}
	assertContents := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v; want %q", name, got, err, want)
		}
	}

	if err := rename("existing.txt"); err == nil || err.Code != "runtime_error" || err.Message != "already_exists" {
		t.Fatalf("expected destination collision, got %v", err)
	}
	assertContents("existing.txt", "destination")
	assertContents("source.txt", "source")

	if err := rename("source.txt"); err != nil {
		t.Fatalf("rename to same path: %v", err)
	}
	if err := rename("nested/new.txt"); err != nil {
		t.Fatalf("rename to unused path: %v", err)
	}
	assertContents("nested/new.txt", "source")
	if _, err := os.Lstat(filepath.Join(root, "source.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still present or inaccessible after rename: %v", err)
	}
}

func TestPairedMarkdownDocumentListing(t *testing.T) {
	root := t.TempDir()
	server := &runtimeServer{
		id:      "markdown-listing-test",
		catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "folder", Path: root, Kind: "folder"}}},
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	mux := &multiplex{server: server}
	listener := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, mux.dispatch))
	t.Cleanup(listener.Close)
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         "ws" + strings.TrimPrefix(listener.URL, "http"),
		DeviceToken:      token,
		PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	const method = "files.listMarkdownDocuments"
	worktree := "id:folder::" + root
	params := map[string]string{"worktree": worktree}
	type document struct {
		FilePath     string `json:"filePath"`
		RelativePath string `json:"relativePath"`
		Basename     string `json:"basename"`
		Name         string `json:"name"`
	}
	list := func(want []document) {
		t.Helper()
		var raw json.RawMessage
		if err := client.Call(ctx, method, params, &raw); err != nil {
			t.Fatal(err)
		}
		var got []document
		if err := json.Unmarshal(raw, &got); err != nil || got == nil || !slices.Equal(got, want) {
			t.Fatalf("Markdown listing = %s (%v), want %+v", raw, err, want)
		}
		t.Logf("Markdown listing: %s", raw)
	}

	list([]document{})
	for path, content := range map[string]string{
		"README.md":              "# Workspace\n\n[[Guide]]",
		"docs/Guide.MARKDOWN":    "# Guide",
		"docs/Intro.mdx":         "# Intro",
		"notes.txt":              "Not Markdown",
		"node_modules/hidden.md": "Ignored",
	} {
		file := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list([]document{
		{filepath.Join(root, "README.md"), "README.md", "README.md", "README"},
		{filepath.Join(root, "docs", "Guide.MARKDOWN"), "docs/Guide.MARKDOWN", "Guide.MARKDOWN", "Guide"},
		{filepath.Join(root, "docs", "Intro.mdx"), "docs/Intro.mdx", "Intro.mdx", "Intro"},
	})

	var read orcarpc.FileReadResult
	if err := client.Call(ctx, "files.read", map[string]string{
		"worktree": worktree, "relativePath": "docs/Guide.MARKDOWN",
	}, &read); err != nil || read.Content != "# Guide" {
		t.Fatalf("reading linked document: %+v, %v", read, err)
	}

	var limited json.RawMessage
	err = client.Call(ctx, method, map[string]any{"worktree": worktree, "maxResults": 1}, &limited)
	if rpcErr, ok := errors.AsType[*orcarpc.RPCError](err); !ok || rpcErr.Code != "markdown_document_listing_capacity" {
		t.Fatalf("expected capacity error instead of an incomplete index, got %s (%v)", limited, err)
	}
	for _, legacyMethod := range []string{"files.list", "files.listAll"} {
		var legacy struct {
			Paths []string `json:"paths"`
		}
		if err := client.Call(ctx, legacyMethod, params, &legacy); err != nil || !slices.Contains(legacy.Paths, "notes.txt") {
			t.Fatalf("%s no longer returns general file listings: %+v, %v", legacyMethod, legacy, err)
		}
	}
}
