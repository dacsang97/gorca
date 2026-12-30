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
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestFileSearchPathsPrioritizesLiteralPath(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "note.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	assertFirst := func(t *testing.T, query string) {
		t.Helper()
		out, rpcErr := cat.dispatchFiles(t.Context(), nil, localrpc.Request{
			Method: "files.searchPaths",
			Params: mustJSON(map[string]any{"worktree": "id:folder::" + root, "query": query, "limit": 1}),
		})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		got := mustJSON(out)
		if string(got) != `{"files":[{"relativePath":"sub/note.txt"}]}` {
			t.Fatalf("search %q = %s, want only sub/note.txt", query, got)
		}
	}

	t.Run("dot prefix", func(t *testing.T) {
		assertFirst(t, "./sub/note.txt")
	})
	t.Run("case collision", func(t *testing.T) {
		variant, err := os.OpenFile(filepath.Join(root, "sub", "Note.txt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			t.Skip("case-insensitive filesystem")
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := variant.Close(); err != nil {
			t.Fatal(err)
		}
		assertFirst(t, "sub/note.txt")
	})
}

func TestBOMUTF16FilePreviewAndGuardedWrite(t *testing.T) {
	root := t.TempDir()
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	worktree := "id:folder::" + root
	dispatch := func(method string, params map[string]any) (any, *orcarpc.RPCError) {
		t.Helper()
		return cat.dispatchFiles(t.Context(), nil, localrpc.Request{Method: method, Params: mustJSON(params)})
	}
	readFile := func(name string) orcarpc.FileReadResult {
		t.Helper()
		out, rpcErr := dispatch("files.read", map[string]any{"worktree": worktree, "relativePath": name})
		if rpcErr != nil {
			t.Fatalf("files.read %s: %v", name, rpcErr)
		}
		var res orcarpc.FileReadResult
		data, _ := json.Marshal(out)
		if err := json.Unmarshal(data, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	type writeResult struct {
		OK           bool   `json:"ok"`
		Unchanged    bool   `json:"unchanged"`
		DiskConflict string `json:"diskConflict"`
	}
	writeFile := func(method, name, content, expectedSig string) writeResult {
		t.Helper()
		params := map[string]any{"worktree": worktree, "relativePath": name, "content": content}
		if expectedSig != "" {
			params["diskPrecondition"] = map[string]string{"expectedSignature": expectedSig}
		}
		out, rpcErr := dispatch(method, params)
		if rpcErr != nil {
			t.Fatalf("%s %s: %v", method, name, rpcErr)
		}
		var res writeResult
		data, _ := json.Marshal(out)
		if err := json.Unmarshal(data, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}

	const original = "Hello, 世界 — 𝄞\r\nsecond line\n"
	for _, tc := range []struct {
		name string
		enc  fileEncoding
		wire string
	}{
		{"le", fileEncodingUTF16LE, "utf-16le"},
		{"be", fileEncodingUTF16BE, "utf-16be"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.name + ".txt"
			path := filepath.Join(root, name)
			if err := os.WriteFile(path, encodeUTF16(original, tc.enc), 0o600); err != nil {
				t.Fatal(err)
			}
			read := readFile(name)
			if read.Content != original || read.Encoding != tc.wire || read.Truncated {
				t.Fatalf("preview = %+v, want content %q encoding %s", read, original, tc.wire)
			}

			edited := original + "edited 𝄞"
			res := writeFile("files.writeIfUnchanged", name, edited, orcarpc.DiskBaselineSignature(original))
			if !res.OK || res.Unchanged || res.DiskConflict != "" {
				t.Fatalf("guarded write = %+v", res)
			}
			raw, err := os.ReadFile(path)
			if err != nil || !slices.Equal(raw, encodeUTF16(edited, tc.enc)) {
				t.Fatalf("disk bytes after guarded write = %x (%v), want UTF-16 with BOM preserved", raw, err)
			}
			if read := readFile(name); read.Content != edited || read.Encoding != tc.wire {
				t.Fatalf("preview after save = %+v", read)
			}

			// Stale signature: concurrent disk edit must conflict and leave disk untouched.
			res = writeFile("files.writeIfUnchanged", name, "stale overwrite", orcarpc.DiskBaselineSignature(original))
			if res.OK || res.DiskConflict != "changed" {
				t.Fatalf("stale guarded write = %+v", res)
			}
			if raw, _ := os.ReadFile(path); !slices.Equal(raw, encodeUTF16(edited, tc.enc)) {
				t.Fatalf("stale write modified disk: %x", raw)
			}

			// Saving the preview content unchanged is a no-op that keeps the bytes.
			res = writeFile("files.writeIfUnchanged", name, edited, orcarpc.DiskBaselineSignature(edited))
			if !res.OK || !res.Unchanged {
				t.Fatalf("unchanged guarded write = %+v", res)
			}
			if raw, _ := os.ReadFile(path); !slices.Equal(raw, encodeUTF16(edited, tc.enc)) {
				t.Fatalf("unchanged save rewrote disk bytes: %x", raw)
			}

			// Unguarded writes preserve the existing BOM and encoding too.
			res = writeFile("files.write", name, "forced 𝄞", "")
			if !res.OK {
				t.Fatalf("unguarded write = %+v", res)
			}
			if raw, _ := os.ReadFile(path); !slices.Equal(raw, encodeUTF16("forced 𝄞", tc.enc)) {
				t.Fatalf("disk bytes after unguarded write = %x", raw)
			}
		})
	}

	// UTF-8 previews keep reporting no encoding and write plain UTF-8.
	if err := os.WriteFile(filepath.Join(root, "utf8.txt"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if read := readFile("utf8.txt"); read.Content != "plain" || read.Encoding != "" {
		t.Fatalf("utf8 preview = %+v", read)
	}
	if res := writeFile("files.writeIfUnchanged", "utf8.txt", "plain edit", orcarpc.DiskBaselineSignature("plain")); !res.OK {
		t.Fatalf("utf8 guarded write = %+v", res)
	}
	if raw, _ := os.ReadFile(filepath.Join(root, "utf8.txt")); string(raw) != "plain edit" {
		t.Fatalf("utf8 disk bytes = %q", raw)
	}
}

func TestMalformedAndAmbiguousUTF16StaysBinary(t *testing.T) {
	root := t.TempDir()
	files := map[string][]byte{
		"odd.txt":      {0xFF, 0xFE, 0x41, 0x00, 0x42},
		"lone-le.txt":  {0xFF, 0xFE, 0x00, 0xD8, 0x41, 0x00},
		"lone-be.txt":  {0xFE, 0xFF, 0xDC, 0x00, 0x00, 0x41},
		"no-bom.txt":   {0x41, 0x00, 0x42, 0x00},
		"utf32-le.txt": {0xFF, 0xFE, 0x00, 0x00, 0x41, 0x00, 0x00, 0x00},
		"utf32-be.txt": {0x00, 0x00, 0xFE, 0xFF, 0x00, 0x00, 0x00, 0x41},
	}
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(root, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	worktree := "id:folder::" + root
	for name := range files {
		_, rpcErr := cat.dispatchFiles(t.Context(), nil, localrpc.Request{
			Method: "files.read",
			Params: mustJSON(map[string]any{"worktree": worktree, "relativePath": name}),
		})
		if rpcErr == nil || rpcErr.Message != "binary_file" {
			t.Fatalf("%s preview error = %v, want binary_file", name, rpcErr)
		}
	}
	for _, name := range []string{"odd.txt", "lone-le.txt", "utf32-le.txt"} {
		out, rpcErr := cat.dispatchFiles(t.Context(), nil, localrpc.Request{
			Method: "files.writeIfUnchanged",
			Params: mustJSON(map[string]any{
				"worktree":         worktree,
				"relativePath":     name,
				"content":          "overwrite",
				"diskPrecondition": map[string]string{"expectedSignature": orcarpc.DiskBaselineSignature("overwrite")},
			}),
		})
		if rpcErr != nil {
			t.Fatalf("%s guarded write: %v", name, rpcErr)
		}
		data, _ := json.Marshal(out)
		var res struct {
			OK           bool   `json:"ok"`
			DiskConflict string `json:"diskConflict"`
		}
		_ = json.Unmarshal(data, &res)
		if res.OK || res.DiskConflict != "not-utf8" {
			t.Fatalf("%s guarded write = %s, want not-utf8 conflict", name, data)
		}
		if got, _ := os.ReadFile(filepath.Join(root, name)); !slices.Equal(got, files[name]) {
			t.Fatalf("%s was modified: %x", name, got)
		}
	}
}

func TestUTF16PreviewTruncationDoesNotSplitSurrogatePair(t *testing.T) {
	root := t.TempDir()
	// Fill up to the raw preview limit so the cut lands on a high surrogate.
	prefix := strings.Repeat("a", maxFilePreviewBytes/2-2)
	raw := encodeUTF16(prefix+"😀tail", fileEncodingUTF16LE)
	if len(raw) <= maxFilePreviewBytes {
		t.Fatalf("fixture too small: %d bytes", len(raw))
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cat := catalog{repos: []orcarpc.RepoInfo{{Path: root, ID: "folder", Kind: "folder"}}}
	out, rpcErr := cat.dispatchFiles(t.Context(), nil, localrpc.Request{
		Method: "files.read",
		Params: mustJSON(map[string]any{"worktree": "id:folder::" + root, "relativePath": "big.txt"}),
	})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	data, _ := json.Marshal(out)
	var res orcarpc.FileReadResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.Encoding != "utf-16le" || res.Content != prefix || strings.ContainsRune(res.Content, utf8.RuneError) {
		t.Fatalf("truncated preview: truncated=%v encoding=%q len=%d suffix=%q",
			res.Truncated, res.Encoding, len(res.Content), res.Content[max(0, len(res.Content)-2):])
	}
}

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
