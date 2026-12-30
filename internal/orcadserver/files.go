package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const maxFilePreviewBytes = 512 << 10

func (c catalog) dispatchFiles(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "files.read", "files.readDir":
		return c.dispatchFileReadOrList(ctx, req)
	case "files.write", "files.writeIfUnchanged":
		return c.dispatchFileWrite(ctx, req)
	case "files.createFile":
		return c.dispatchFileCreate(ctx, req, false)
	case "files.createDir":
		return c.dispatchFileCreate(ctx, req, true)
	case "files.searchPaths":
		return c.dispatchFileSearchPaths(ctx, req)
	case "files.resolveTerminalPath":
		return c.dispatchResolveTerminalPath(ctx, principal, req)
	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}

// openWorktreeRoot returns a caller-owned root and the resolved worktree ID.
func (c catalog) openWorktreeRoot(ctx context.Context, selector string) (*os.Root, string, *orcarpc.RPCError) {
	tree, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(selector, "id:"))
	if rpcErr != nil {
		return nil, "", rpcErr
	}
	root, err := os.OpenRoot(tree.Path)
	if err != nil {
		return nil, "", fileFailure(err)
	}
	return root, tree.ID, nil
}

func (c catalog) dispatchFileReadOrList(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	directory := req.Method == "files.readDir"
	var params struct {
		Worktree       string `json:"worktree"`
		Path           string `json:"relativePath"`
		AltPath        string `json:"path"`
		FollowSymlinks *bool  `json:"followSymlinks"`
		After          *struct {
			Name        string `json:"name"`
			IsDirectory bool   `json:"isDirectory"`
		} `json:"after"`
		Limit int `json:"limit"`
	}
	if json.Unmarshal(req.Params, &params) != nil || params.Worktree == "" || (!directory && (params.After != nil || params.Limit != 0)) || params.Limit < 0 {
		return nil, rpcError("invalid_argument", "Invalid or unsupported file arguments")
	}
	rawPath := params.Path
	if rawPath == "" && params.AltPath != "" {
		rawPath = params.AltPath
	}
	path := filepath.ToSlash(rawPath)
	if directory && path == "" {
		path = "."
	}
	if !fs.ValidPath(path) || (!directory && path == ".") || (len(path) >= 2 && path[1] == ':') {
		return nil, rpcError("invalid_argument", "invalid_relative_path")
	}
	root, treeID, rpcErr := c.openWorktreeRoot(ctx, params.Worktree)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defer root.Close()
	if directory {
		rows, lErr := listWorkspaceDirectoryRows(root, path, params.FollowSymlinks == nil || *params.FollowSymlinks)
		if lErr != nil {
			return nil, lErr
		}
		if params.Limit > 0 || params.After != nil {
			limit := params.Limit
			if limit <= 0 || limit > 5000 {
				limit = 5000
			}
			start := 0
			if params.After != nil {
				cursor := orcarpc.DirEntry{Name: params.After.Name, IsDirectory: params.After.IsDirectory}
				for start < len(rows) && compareDirEntryOrder(rows[start], cursor) <= 0 {
					start++
				}
			}
			end := min(start+limit, len(rows))
			return map[string]any{
				"entries": rows[start:end],
				"total":   len(rows),
				"hasMore": end < len(rows),
			}, nil
		}
		return rows, nil
	}
	preview, readErr := readWorkspaceFile(root, treeID, path)
	if readErr != nil {
		return nil, readErr
	}
	return preview, nil
}

func (c catalog) dispatchFileWrite(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree         string `json:"worktree"`
		RelativePath     string `json:"relativePath"`
		Content          string `json:"content"`
		DiskPrecondition *struct {
			ExpectedSignature string `json:"expectedSignature"`
		} `json:"diskPrecondition"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "Invalid file write arguments")
	}
	rel := filepath.ToSlash(p.RelativePath)
	if !fs.ValidPath(rel) || rel == "." || (len(rel) >= 2 && rel[1] == ':') {
		return nil, rpcError("invalid_argument", "invalid_relative_path")
	}
	root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defer root.Close()

	nativeRel := filepath.FromSlash(rel)
	var writeEncoding fileEncoding
	var writeHasBOM bool
	if req.Method == "files.writeIfUnchanged" {
		if p.DiskPrecondition == nil || strings.TrimSpace(p.DiskPrecondition.ExpectedSignature) == "" {
			return nil, rpcError("invalid_argument", "diskPrecondition.expectedSignature is required")
		}
		f, oErr := root.Open(nativeRel)
		if oErr != nil {
			if errors.Is(oErr, fs.ErrNotExist) {
				return map[string]any{"ok": false, "diskConflict": "missing"}, nil
			}
			return nil, fileFailure(oErr)
		}
		existing, rErr := io.ReadAll(io.LimitReader(f, (8<<20)+1))
		_ = f.Close()
		if rErr != nil {
			return nil, fileFailure(rErr)
		}
		existingEncoding, existingHasBOM := detectUTF16BOM(existing)
		existingText := string(existing)
		if existingHasBOM {
			decoded, ok := decodeUTF16Text(existing[2:], existingEncoding)
			if !ok {
				return map[string]any{"ok": false, "diskConflict": "not-utf8"}, nil
			}
			existingText = decoded
		} else if !utf8.Valid(existing) {
			return map[string]any{"ok": false, "diskConflict": "not-utf8"}, nil
		}
		if orcarpc.DiskBaselineSignature(existingText) != p.DiskPrecondition.ExpectedSignature {
			return map[string]any{"ok": false, "diskConflict": "changed"}, nil
		}
		if existingText == p.Content {
			return map[string]any{"ok": true, "unchanged": true}, nil
		}
		writeEncoding, writeHasBOM = existingEncoding, existingHasBOM
	} else {
		writeEncoding, writeHasBOM = existingFileUTF16Encoding(root, nativeRel)
	}

	if parent := pathParentSlash(rel); parent != "" {
		if err := mkdirAllInRoot(root, parent); err != nil {
			return nil, fileFailure(err)
		}
	}
	wf, err := root.OpenFile(nativeRel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fileFailure(err)
	}
	writeBytes := []byte(p.Content)
	if writeHasBOM {
		writeBytes = encodeUTF16(p.Content, writeEncoding)
	}
	_, wErr := wf.Write(writeBytes)
	cErr := wf.Close()
	if wErr != nil {
		return nil, fileFailure(wErr)
	}
	if cErr != nil {
		return nil, fileFailure(cErr)
	}
	c.noteWorkspaceMutated()
	return map[string]any{"ok": true, "written": true}, nil
}

func (c catalog) dispatchFileCreate(ctx context.Context, req localrpc.Request, isDir bool) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree     string `json:"worktree"`
		RelativePath string `json:"relativePath"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "Invalid create arguments")
	}
	rel := filepath.ToSlash(p.RelativePath)
	if !fs.ValidPath(rel) || rel == "." || (len(rel) >= 2 && rel[1] == ':') {
		return nil, rpcError("invalid_argument", "invalid_relative_path")
	}
	root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defer root.Close()
	nativeRel := filepath.FromSlash(rel)
	if isDir {
		if err := mkdirAllInRoot(root, rel); err != nil {
			return nil, fileFailure(err)
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true}, nil
	}
	if parent := pathParentSlash(rel); parent != "" {
		if err := mkdirAllInRoot(root, parent); err != nil {
			return nil, fileFailure(err)
		}
	}
	f, err := root.OpenFile(nativeRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fileFailure(err)
	}
	_ = f.Close()
	c.noteWorkspaceMutated()
	return map[string]any{"ok": true}, nil
}

func pathParentSlash(rel string) string {
	idx := strings.LastIndexByte(rel, '/')
	if idx <= 0 {
		return ""
	}
	return rel[:idx]
}

func mkdirAllInRoot(root *os.Root, relSlash string) error {
	parts := strings.Split(relSlash, "/")
	var cur string
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + string(filepath.Separator) + seg
		}
		if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			if st, sErr := root.Stat(cur); sErr == nil && st.IsDir() {
				continue
			}
			return err
		}
	}
	return nil
}

func (c catalog) dispatchFileSearchPaths(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree string `json:"worktree"`
		Query    string `json:"query"`
		Limit    int    `json:"limit"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree is required")
	}
	if p.Limit <= 0 || p.Limit > 32 {
		p.Limit = 32
	}
	root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
	if rpcErr != nil {
		return nil, rpcErr
	}
	defer root.Close()

	needle := fuzzyPathQuery(p.Query)
	var literalPath string
	if query := strings.TrimSpace(p.Query); strings.Contains(query, "/") {
		literalPath = strings.TrimPrefix(query, "./")
	}
	type matchRow struct {
		RelativePath string `json:"relativePath"`
	}
	type scoredMatch struct {
		rel   string
		score float64
	}
	var candidates []string
	if rgPaths, ok := listWorkspacePathsRG(ctx, root.Name(), root, false, 20000); ok {
		candidates = rgPaths
	} else {
		_ = fs.WalkDir(root.FS(), ".", func(relPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || relPath == "." {
				return nil
			}
			if ctx.Err() != nil || len(candidates) >= 20000 {
				return fs.SkipAll
			}
			if d.IsDir() {
				if slices.Contains(defaultWatcherIgnoreDirs, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			candidates = append(candidates, relPath)
			return nil
		})
	}

	var scored []scoredMatch
	for _, relPath := range candidates {
		if len(needle) == 0 {
			scored = append(scored, scoredMatch{rel: relPath})
			if len(scored) >= p.Limit {
				break
			}
			continue
		}
		if relPath == literalPath {
			// Preserve the requested spelling before fuzzy matching folds case and Unicode.
			scored = append(scored, scoredMatch{rel: relPath, score: math.Inf(1)})
		} else if sc, ok := fuzzyScorePath(relPath, needle); ok {
			scored = append(scored, scoredMatch{rel: relPath, score: sc})
		}
	}
	if len(needle) != 0 && len(scored) > 1 {
		sort.Slice(scored, func(i, j int) bool {
			if scored[i].score != scored[j].score {
				return scored[i].score > scored[j].score
			}
			return scored[i].rel < scored[j].rel
		})
	}
	if len(scored) > p.Limit {
		scored = scored[:p.Limit]
	}
	matches := make([]matchRow, len(scored))
	for i, s := range scored {
		matches[i] = matchRow{RelativePath: s.rel}
	}
	return map[string]any{"files": matches}, nil
}

func compareDirEntryOrder(a, b orcarpc.DirEntry) int {
	if a.IsDirectory != b.IsDirectory {
		if a.IsDirectory {
			return -1
		}
		return 1
	}
	if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
		return cmp
	}
	return strings.Compare(a.Name, b.Name)
}

func listWorkspaceDirectoryRows(root *os.Root, path string, followSymlinks bool) ([]orcarpc.DirEntry, *orcarpc.RPCError) {
	entries, err := fs.ReadDir(root.FS(), path)
	if err != nil {
		return nil, fileFailure(err)
	}
	rows := make([]orcarpc.DirEntry, 0, len(entries))
	for _, entry := range entries {
		isLink := entry.Type()&fs.ModeSymlink != 0
		isDir := entry.IsDir()
		if isLink && followSymlinks {
			if target, err := root.Stat(filepath.Join(path, entry.Name())); err == nil {
				isDir = target.IsDir()
			}
		}
		rows = append(rows, orcarpc.DirEntry{Name: entry.Name(), IsDirectory: isDir, IsSymlink: isLink})
	}
	slices.SortStableFunc(rows, compareDirEntryOrder)
	return rows, nil
}

type workspacePreview struct {
	Worktree     string `json:"worktree"`
	RelativePath string `json:"relativePath"`
	Content      string `json:"content"`
	Truncated    bool   `json:"truncated"`
	ByteLength   int    `json:"byteLength"`
	Encoding     string `json:"encoding,omitempty"`
}

func readWorkspaceFile(root *os.Root, worktree, path string) (*workspacePreview, *orcarpc.RPCError) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".avif", ".bmp", ".gif", ".heic", ".ico", ".jpeg", ".jpg", ".mov", ".mp3", ".mp4", ".pdf", ".png", ".webp", ".zip":
		return nil, rpcError("runtime_error", "binary_file")
	}
	st, err := root.Stat(filepath.FromSlash(path))
	if err != nil {
		return nil, fileFailure(err)
	}
	if !st.Mode().IsRegular() {
		return nil, rpcError("runtime_error", "not_a_file")
	}
	f, err := root.Open(filepath.FromSlash(path))
	if err != nil {
		return nil, fileFailure(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFilePreviewBytes+1))
	if err != nil {
		return nil, fileFailure(err)
	}
	res := &workspacePreview{Worktree: worktree, RelativePath: path, ByteLength: len(b), Truncated: len(b) > maxFilePreviewBytes}
	if res.Truncated {
		b = b[:maxFilePreviewBytes]
	}
	if enc, hasBOM := detectUTF16BOM(b); hasBOM {
		data := b[2:]
		if res.Truncated && len(data) >= 2 && isUTF16HighSurrogate(utf16UnitAt(data, len(data)/2-1, enc)) {
			data = data[:len(data)-2]
		}
		decoded, ok := decodeUTF16Text(data, enc)
		if !ok {
			return nil, rpcError("runtime_error", "binary_file")
		}
		res.Encoding = enc.wireName()
		res.Content = decoded
		return res, nil
	}
	if bytes.IndexByte(b, 0) != -1 {
		return nil, rpcError("runtime_error", "binary_file")
	}
	res.Content = strings.ToValidUTF8(string(b), "\ufffd")
	return res, nil
}

func fileFailure(err error) *orcarpc.RPCError {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rpcError("runtime_error", "file_not_found")
	case errors.Is(err, fs.ErrPermission):
		return rpcError("runtime_error", "permission_denied")
	case errors.Is(err, fs.ErrExist):
		return rpcError("runtime_error", "already_exists")
	default:
		return rpcError("runtime_error", "Unable to read workspace path")
	}
}
