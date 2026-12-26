package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	maxDiffSideBytes       = 10 << 20
	remoteDiffBudgetBytes  = 3500 << 10
	maxClipboardUploadConc = 8
	maxClipboardBytes      = 20 << 20
)

type clipboardUploadEntry struct {
	expectedB64Len int
	receivedB64Len int
	fileName       string
	mobileDeviceID string
	chunks         []string
	expiresAt      time.Time
}

type clipboardUploadManager struct {
	mu      sync.Mutex
	uploads map[string]*clipboardUploadEntry
}

func newClipboardUploadManager() *clipboardUploadManager {
	return &clipboardUploadManager{uploads: make(map[string]*clipboardUploadEntry)}
}

func (m *clipboardUploadManager) pruneLocked(now time.Time) {
	for id, u := range m.uploads {
		if !now.Before(u.expiresAt) {
			delete(m.uploads, id)
		}
	}
}

func (m *clipboardUploadManager) dispatch(principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	callerMobileID := ""
	if principal != nil && principal.Scope == "mobile" {
		callerMobileID = strings.TrimSpace(principal.DeviceID)
		if callerMobileID == "" {
			return nil, rpcError("unauthorized", "Clipboard image upload requires an authenticated mobile client")
		}
	}
	switch req.Method {
	case "clipboard.saveImageAsTempFile":
		var p struct {
			ContentBase64 string `json:"contentBase64"`
			DataBase64    string `json:"dataBase64"`
			FileName      string `json:"fileName"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid clipboard image payload")
		}
		rawB64 := firstNonempty(p.ContentBase64, p.DataBase64)
		if rawB64 == "" {
			return nil, rpcError("invalid_argument", "contentBase64 is required")
		}
		decoded, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil || len(decoded) == 0 || len(decoded) > maxClipboardBytes {
			return nil, rpcError("invalid_argument", "Invalid or oversized base64 clipboard image")
		}
		saved, err := saveTempClipboardImage(decoded, p.FileName)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		return saved, nil

	case "clipboard.startImageUpload":
		var p struct {
			ExpectedBase64Length int    `json:"expectedBase64Length"`
			TotalBytes           int    `json:"totalBytes"`
			ByteLength           int    `json:"byteLength"`
			FileName             string `json:"fileName"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid startImageUpload parameters")
		}
		exp := p.ExpectedBase64Length
		rawBytes := p.TotalBytes
		if rawBytes <= 0 {
			rawBytes = p.ByteLength
		}
		if exp <= 0 && rawBytes > 0 {
			exp = ((rawBytes + 2) / 3) * 4
		}
		if exp < 0 || exp == 0 && p.FileName == "" || exp > ((maxClipboardBytes+2)/3)*4 {
			return nil, rpcError("invalid_argument", "expectedBase64Length is out of range")
		}
		now := time.Now()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.pruneLocked(now)
		if len(m.uploads) >= maxClipboardUploadConc {
			return nil, rpcError("runtime_error", "Too many clipboard image uploads are in progress")
		}
		id, err := orcad.NewUUIDv4()
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		m.uploads[id] = &clipboardUploadEntry{
			expectedB64Len: exp,
			fileName:       p.FileName,
			mobileDeviceID: callerMobileID,
			expiresAt:      now.Add(5 * time.Minute),
		}
		return map[string]any{"uploadId": id}, nil

	case "clipboard.appendImageUploadChunk":
		var p struct {
			UploadID      string `json:"uploadId"`
			Offset        int    `json:"offset"`
			ContentBase64 string `json:"contentBase64"`
			DataBase64    string `json:"dataBase64"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.UploadID == "" {
			return nil, rpcError("invalid_argument", "uploadId is required")
		}
		chunk := firstNonempty(p.ContentBase64, p.DataBase64)
		now := time.Now()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.pruneLocked(now)
		u := m.uploads[p.UploadID]
		if u == nil || (callerMobileID != "" && u.mobileDeviceID != callerMobileID) {
			return nil, rpcError("runtime_error", "Clipboard image upload was not found")
		}
		if p.Offset != u.receivedB64Len {
			return nil, rpcError("runtime_error", "Clipboard image chunk offset is out of order")
		}
		next := u.receivedB64Len + len(chunk)
		if next > u.expectedB64Len {
			return nil, rpcError("runtime_error", "Clipboard image upload exceeded expected size")
		}
		u.chunks = append(u.chunks, chunk)
		u.receivedB64Len = next
		u.expiresAt = now.Add(5 * time.Minute)
		return map[string]any{"receivedBase64Length": u.receivedB64Len}, nil

	case "clipboard.commitImageUpload":
		var p struct {
			UploadID string `json:"uploadId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.UploadID == "" {
			return nil, rpcError("invalid_argument", "uploadId is required")
		}
		now := time.Now()
		m.mu.Lock()
		m.pruneLocked(now)
		u := m.uploads[p.UploadID]
		if u == nil || (callerMobileID != "" && u.mobileDeviceID != callerMobileID) {
			m.mu.Unlock()
			return nil, rpcError("runtime_error", "Clipboard image upload was not found")
		}
		delete(m.uploads, p.UploadID)
		m.mu.Unlock()
		if u.receivedB64Len != u.expectedB64Len {
			return nil, rpcError("runtime_error", "Clipboard image upload is incomplete")
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.Join(u.chunks, ""))
		if err != nil || len(decoded) == 0 && u.fileName == "" || len(decoded) > maxClipboardBytes {
			return nil, rpcError("invalid_argument", "Invalid base64 image data")
		}
		var saved string
		if u.fileName != "" {
			saved, err = saveNamedTerminalAttachment(decoded, u.fileName)
		} else {
			saved, err = saveTempClipboardImage(decoded, "")
		}
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		return saved, nil

	case "clipboard.abortImageUpload":
		var p struct {
			UploadID string `json:"uploadId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.UploadID == "" {
			return nil, rpcError("invalid_argument", "uploadId is required")
		}
		m.mu.Lock()
		u := m.uploads[p.UploadID]
		if u != nil && callerMobileID != "" && u.mobileDeviceID != callerMobileID {
			m.mu.Unlock()
			return nil, rpcError("runtime_error", "Clipboard image upload was not found")
		}
		delete(m.uploads, p.UploadID)
		m.mu.Unlock()
		return map[string]any{"aborted": true}, nil
	}
	return nil, rpcError("method_not_found", "Unknown clipboard method: "+req.Method)
}

func saveTempClipboardImage(data []byte, fileName string) (string, error) {
	ext := ".png"
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		ext = ".jpg"
	} else if len(data) >= 4 && string(data[:4]) == "GIF8" {
		ext = ".gif"
	} else if e := strings.ToLower(filepath.Ext(fileName)); e == ".png" || e == ".jpg" || e == ".jpeg" || e == ".gif" || e == ".webp" {
		ext = e
	}
	return writeClipboardAttachment(data, ext)
}

func saveNamedTerminalAttachment(data []byte, name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name), ". ")
	if name == "" || name == "/" || len(name) > 200 {
		return "", errors.New("invalid terminal attachment name")
	}
	return writeClipboardAttachment(data, "-"+name)
}

func writeClipboardAttachment(data []byte, suffix string) (string, error) {
	dir, err := clipboardAttachmentDir()
	if err != nil {
		return "", err
	}
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "clipboard-"+id+suffix)
	if err := orcad.WritePrivateFileAtomic(dst, data); err != nil {
		return "", err
	}
	return dst, nil
}

// ---------- Extended Files Domain ----------

func normalizeSafeRelPath(raw string, allowDot bool) (string, bool) {
	return validateRelativePath(filepath.ToSlash(strings.TrimSpace(raw)), allowDot)
}

// Git paths preserve literal backslashes on POSIX; only Windows treats them as separators.
func validateRelativePath(rel string, allowDot bool) (string, bool) {
	rel = strings.TrimPrefix(rel, "./")
	if rel == "" {
		if allowDot {
			return ".", true
		}
		return "", false
	}
	if !fs.ValidPath(rel) || (!allowDot && rel == ".") || (len(rel) >= 2 && rel[1] == ':') {
		return "", false
	}
	return rel, true
}

func (c catalog) dispatchFilesExtra(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "files.list", "files.listAll", "files.listMarkdownDocuments":
		var p struct {
			Worktree       string `json:"worktree"`
			MaxResults     int    `json:"maxResults"`
			IncludeIgnored bool   `json:"includeIgnored"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		maxItems := p.MaxResults
		if maxItems <= 0 || maxItems > 5000 {
			maxItems = 2000
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		onlyMD := req.Method == "files.listMarkdownDocuments"
		type fileRow struct {
			Name         string `json:"name"`
			Path         string `json:"path"`
			RelativePath string `json:"relativePath"`
			IsDirectory  bool   `json:"isDirectory"`
		}
		var files []fileRow
		var paths []string
		// Unlike the general file listings, Orca's Markdown link index takes a bare array.
		type markdownDocument struct {
			FilePath     string `json:"filePath"`
			RelativePath string `json:"relativePath"`
			Basename     string `json:"basename"`
			Name         string `json:"name"`
		}
		documents := []markdownDocument{}
		truncated := false
		_ = fs.WalkDir(root.FS(), ".", func(relPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || relPath == "." {
				return nil
			}
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if d.IsDir() {
				if !p.IncludeIgnored && slices.Contains(defaultWatcherIgnoreDirs, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if onlyMD {
				name := d.Name()
				ext := filepath.Ext(name)
				if !d.Type().IsRegular() || ext == name {
					return nil
				}
				switch strings.ToLower(ext) {
				case ".md", ".mdx", ".markdown":
				default:
					return nil
				}
				if len(documents) >= maxItems {
					truncated = true
					return fs.SkipAll
				}
				documents = append(documents, markdownDocument{
					FilePath:     filepath.Join(root.Name(), filepath.FromSlash(relPath)),
					RelativePath: relPath,
					Basename:     name,
					Name:         strings.TrimSuffix(name, ext),
				})
				return nil
			}
			if len(files) >= maxItems {
				truncated = true
				return fs.SkipAll
			}
			files = append(files, fileRow{
				Name:         d.Name(),
				Path:         relPath,
				RelativePath: relPath,
				IsDirectory:  false,
			})
			paths = append(paths, relPath)
			return nil
		})
		if onlyMD {
			// An incomplete index would incorrectly tell the editor that links do not exist.
			if truncated {
				return nil, rpcError("markdown_document_listing_capacity", "Workspace is too large for Markdown link completion."), true
			}
			return documents, nil, true
		}
		if files == nil {
			files = []fileRow{}
			paths = []string{}
		}
		return map[string]any{
			"files":     files,
			"entries":   files,
			"paths":     paths,
			"truncated": truncated,
		}, nil, true

	case "files.stat":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Path         string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree and relativePath are required"), true
		}
		rel, ok := normalizeSafeRelPath(firstNonempty(p.RelativePath, p.Path), true)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		nativeRel := filepath.FromSlash(rel)
		lst, lErr := root.Lstat(nativeRel)
		if lErr != nil {
			return nil, fileFailure(lErr), true
		}
		isLink := lst.Mode()&os.ModeSymlink != 0
		st := lst
		if isLink {
			targetSt, tErr := root.Stat(nativeRel)
			if tErr != nil {
				return nil, fileFailure(tErr), true
			}
			st = targetSt
		}
		ms := st.ModTime().UnixMilli()
		return map[string]any{
			"exists":      true,
			"isFile":      st.Mode().IsRegular(),
			"isDirectory": st.IsDir(),
			"isSymlink":   isLink,
			"size":        st.Size(),
			"mtime":       ms,
			"ctime":       ms,
			"mtimeMs":     ms,
			"mode":        uint32(st.Mode().Perm()),
		}, nil, true

	case "files.pathsExist":
		var p struct {
			Worktree      string   `json:"worktree"`
			RelativePaths []string `json:"relativePaths"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.RelativePaths == nil {
			return nil, rpcError("invalid_argument", "worktree and relativePaths are required"), true
		}
		if len(p.RelativePaths) > maxPathExistenceBatch {
			return nil, rpcError("invalid_argument", fmt.Sprintf("relativePaths exceeds maximum batch size of %d", maxPathExistenceBatch)), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		results := make([]map[string]any, len(p.RelativePaths))
		for i, rp := range p.RelativePaths {
			rel, ok := normalizeSafeRelPath(rp, true)
			if !ok {
				results[i] = map[string]any{"error": "invalid_relative_path"}
				continue
			}
			_, sErr := root.Stat(filepath.FromSlash(rel))
			if sErr == nil {
				results[i] = map[string]any{"exists": true}
			} else if errors.Is(sErr, fs.ErrNotExist) {
				results[i] = map[string]any{"exists": false}
			} else {
				results[i] = map[string]any{"error": sErr.Error()}
			}
		}
		return results, nil, true

	case "files.readPreview", "files.readDocPreview":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Path         string `json:"path"`
			MaxBytes     int    `json:"maxBytes"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree and relativePath are required"), true
		}
		rel, ok := normalizeSafeRelPath(firstNonempty(p.RelativePath, p.Path), false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, treeID, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		nativeRel := filepath.FromSlash(rel)
		st, err := root.Stat(nativeRel)
		if err != nil {
			return nil, fileFailure(err), true
		}
		if !st.Mode().IsRegular() {
			return nil, rpcError("runtime_error", "not_a_file"), true
		}
		f, err := root.Open(nativeRel)
		if err != nil {
			return nil, fileFailure(err), true
		}
		defer f.Close()
		out, fErr := formatPreviewPayloadFromFile(f, st, rel, previewableBinaryByteLimit(principal))
		if fErr != nil {
			return nil, fErr, true
		}
		out["worktree"] = treeID
		out["relativePath"] = rel
		out["byteLength"] = st.Size()
		out["size"] = st.Size()
		out["mtimeMs"] = st.ModTime().UnixMilli()
		return out, nil, true

	case "files.readChunk", "files.readDocPreviewChunk":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Path         string `json:"path"`
			Offset       int64  `json:"offset"`
			Length       int    `json:"length"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid readChunk arguments"), true
		}
		if p.Offset < 0 || p.Length < 1 || p.Length > maxFileRangeReadBytes {
			return nil, rpcError("invalid_argument", "Invalid file read range"), true
		}
		rel, ok := normalizeSafeRelPath(firstNonempty(p.RelativePath, p.Path), false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		f, err := root.Open(filepath.FromSlash(rel))
		if err != nil {
			return nil, fileFailure(err), true
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, fileFailure(err), true
		}
		if !st.Mode().IsRegular() {
			return nil, rpcError("runtime_error", "not_a_file"), true
		}
		if p.Offset > st.Size() {
			return nil, rpcError("invalid_argument", "File read offset exceeds file size"), true
		}
		take := min(int64(p.Length), st.Size()-p.Offset)
		buf := make([]byte, take)
		n, rErr := f.ReadAt(buf, p.Offset)
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			return nil, fileFailure(rErr), true
		}
		chunk := buf[:n]
		return map[string]any{
			"contentBase64": base64.StdEncoding.EncodeToString(chunk),
			"bytesRead":     n,
			"eof":           p.Offset+int64(n) >= st.Size(),
		}, nil, true

	case "files.readChatImage":
		var p struct {
			Worktree string `json:"worktree"`
			Path     string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || strings.TrimSpace(p.Path) == "" || len(p.Path) > 4096 {
			return nil, rpcError("invalid_argument", "worktree and path are required"), true
		}
		tree, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		rawPath := strings.TrimSpace(p.Path)
		if strings.HasPrefix(rawPath, `\\`) {
			return nil, rpcError("forbidden", "UNC paths are not allowed"), true
		}
		if rawPath == "~" || strings.HasPrefix(rawPath, "~/") || strings.HasPrefix(rawPath, `~\`) {
			if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
				if rawPath == "~" {
					rawPath = home
				} else {
					rawPath = filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(rawPath[2:], `\`, `/`)))
				}
			}
		}
		var targetFile *os.File
		var targetRoot *os.Root
		var targetInfo fs.FileInfo
		if filepath.IsAbs(rawPath) {
			canonTarget, eErr := filepath.EvalSymlinks(rawPath)
			if eErr != nil {
				return nil, fileFailure(eErr), true
			}
			if strings.HasPrefix(canonTarget, `\\`) {
				return nil, rpcError("forbidden", "UNC paths are not allowed"), true
			}
			r, oErr := os.OpenRoot(filepath.Dir(canonTarget))
			if oErr != nil {
				return nil, fileFailure(oErr), true
			}
			targetRoot = r
			base := filepath.Base(canonTarget)
			lst, lErr := r.Lstat(base)
			if lErr != nil {
				_ = r.Close()
				return nil, fileFailure(lErr), true
			}
			if !lst.Mode().IsRegular() {
				_ = r.Close()
				return nil, rpcError("runtime_error", "not_an_image"), true
			}
			f, fErr := r.Open(base)
			if fErr != nil {
				_ = r.Close()
				return nil, fileFailure(fErr), true
			}
			targetFile = f
			targetInfo = lst
		} else {
			rel, ok := normalizeSafeRelPath(rawPath, false)
			if !ok {
				return nil, rpcError("invalid_argument", "invalid_relative_path"), true
			}
			r, oErr := os.OpenRoot(tree.Path)
			if oErr != nil {
				return nil, fileFailure(oErr), true
			}
			targetRoot = r
			nativeRel := filepath.FromSlash(rel)
			st, sErr := r.Stat(nativeRel)
			if sErr != nil {
				_ = r.Close()
				return nil, fileFailure(sErr), true
			}
			if !st.Mode().IsRegular() {
				_ = r.Close()
				return nil, rpcError("runtime_error", "not_an_image"), true
			}
			f, fErr := r.Open(nativeRel)
			if fErr != nil {
				_ = r.Close()
				return nil, fileFailure(fErr), true
			}
			targetFile = f
			targetInfo = st
		}
		defer func() {
			if targetFile != nil {
				_ = targetFile.Close()
			}
			if targetRoot != nil {
				_ = targetRoot.Close()
			}
		}()

		var head [512]byte
		nHead, _ := io.ReadFull(targetFile, head[:])
		mime, okImg := verifyImageMime(rawPath, head[:nHead], true)
		if !okImg {
			return nil, rpcError("runtime_error", "not_an_image"), true
		}
		limit := previewableBinaryByteLimit(principal)
		if targetInfo.Size() > limit {
			return nil, rpcError("runtime_error", "file_too_large"), true
		}
		if _, err := targetFile.Seek(0, io.SeekStart); err != nil {
			return nil, fileFailure(err), true
		}
		b, err := io.ReadAll(io.LimitReader(targetFile, limit+1))
		if err != nil {
			return nil, fileFailure(err), true
		}
		if int64(len(b)) > limit {
			return nil, rpcError("runtime_error", "file_too_large"), true
		}
		return map[string]any{
			"content":    base64.StdEncoding.EncodeToString(b),
			"isBinary":   true,
			"isImage":    true,
			"mimeType":   mime,
			"byteLength": len(b),
		}, nil, true

	case "files.writeBase64", "files.writeBase64Chunk":
		var p struct {
			Worktree      string `json:"worktree"`
			RelativePath  string `json:"relativePath"`
			ContentBase64 string `json:"contentBase64"`
			Append        bool   `json:"append"`
			CreateMode    *int   `json:"createMode"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid writeBase64 arguments"), true
		}
		mode := os.FileMode(0o644)
		if req.Method == "files.writeBase64Chunk" && p.CreateMode != nil {
			if *p.CreateMode < 0 || *p.CreateMode > 0o777 {
				return nil, rpcError("invalid_argument", "Invalid createMode"), true
			}
			if !p.Append {
				mode = os.FileMode(*p.CreateMode) | 0o200
			}
		}
		rel, ok := normalizeSafeRelPath(p.RelativePath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		decoded, err := base64.StdEncoding.DecodeString(p.ContentBase64)
		if err != nil {
			return nil, rpcError("invalid_argument", "Invalid base64 payload"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		if parent := pathParentSlash(rel); parent != "" {
			if err := mkdirAllInRoot(root, parent); err != nil {
				return nil, fileFailure(err), true
			}
		}
		flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if req.Method == "files.writeBase64Chunk" && p.Append {
			flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		wf, err := root.OpenFile(filepath.FromSlash(rel), flags, mode)
		if err != nil {
			return nil, fileFailure(err), true
		}
		_, wErr := wf.Write(decoded)
		cErr := wf.Close()
		if wErr != nil {
			return nil, fileFailure(wErr), true
		}
		if cErr != nil {
			return nil, fileFailure(cErr), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true, "written": true}, nil, true

	case "files.createDirNoClobber":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid createDirNoClobber arguments"), true
		}
		rel, ok := normalizeSafeRelPath(p.RelativePath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		if parent := pathParentSlash(rel); parent != "" {
			if err := mkdirAllInRoot(root, parent); err != nil {
				return nil, fileFailure(err), true
			}
		}
		if err := root.Mkdir(filepath.FromSlash(rel), 0o755); err != nil {
			return nil, fileFailure(err), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true}, nil, true

	case "files.rename", "files.renameNoClobber", "files.commitUpload", "files.replaceWithUpload":
		var p struct {
			Worktree          string `json:"worktree"`
			OldRelativePath   string `json:"oldRelativePath"`
			NewRelativePath   string `json:"newRelativePath"`
			TempRelativePath  string `json:"tempRelativePath"`
			FinalRelativePath string `json:"finalRelativePath"`
			FromPath          string `json:"fromPath"`
			ToPath            string `json:"toPath"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid rename arguments"), true
		}
		srcRel, ok1 := normalizeSafeRelPath(firstNonempty(p.OldRelativePath, p.TempRelativePath, p.FromPath), false)
		dstRel, ok2 := normalizeSafeRelPath(firstNonempty(p.NewRelativePath, p.FinalRelativePath, p.ToPath), false)
		if !ok1 || !ok2 {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		if parent := pathParentSlash(dstRel); parent != "" {
			if err := mkdirAllInRoot(root, parent); err != nil {
				return nil, fileFailure(err), true
			}
		}
		srcPath, dstPath := filepath.FromSlash(srcRel), filepath.FromSlash(dstRel)
		var renameErr error
		if req.Method == "files.renameNoClobber" {
			renameErr = renameNoClobber(root, srcPath, dstPath)
		} else {
			renameErr = root.Rename(srcPath, dstPath)
		}
		if renameErr != nil {
			return nil, fileFailure(renameErr), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true, "path": dstRel}, nil, true

	case "files.copy":
		var p struct {
			Worktree                string `json:"worktree"`
			SourceRelativePath      string `json:"sourceRelativePath"`
			DestinationRelativePath string `json:"destinationRelativePath"`
			SourcePath              string `json:"sourcePath"`
			DestinationPath         string `json:"destinationPath"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid copy arguments"), true
		}
		srcRel, ok1 := normalizeSafeRelPath(firstNonempty(p.SourceRelativePath, p.SourcePath), false)
		dstRel, ok2 := normalizeSafeRelPath(firstNonempty(p.DestinationRelativePath, p.DestinationPath), false)
		if !ok1 || !ok2 {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		if err := copyInRootRecursive(root, srcRel, dstRel); err != nil {
			return nil, fileFailure(err), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true, "path": dstRel}, nil, true

	case "files.delete":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Path         string `json:"path"`
			Recursive    *bool  `json:"recursive"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "Invalid delete arguments"), true
		}
		rel, ok := normalizeSafeRelPath(firstNonempty(p.RelativePath, p.Path), false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		defer root.Close()
		rec := p.Recursive == nil || *p.Recursive
		if err := removeInRoot(root, rel, rec); err != nil {
			return nil, fileFailure(err), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true}, nil, true

	case "files.search":
		return c.dispatchFileContentSearch(ctx, req)

	case "files.browseServerDir":
		var p struct {
			Path         string `json:"path"`
			MarkGitRepos bool   `json:"markGitRepos"`
		}
		_ = json.Unmarshal(req.Params, &p)
		target := strings.TrimSpace(p.Path)
		if target == "" {
			if home, err := os.UserHomeDir(); err == nil {
				target = home
			} else {
				target = "."
			}
		}
		abs, err := filepath.Abs(target)
		if err != nil {
			return nil, rpcError("invalid_argument", "Invalid directory path"), true
		}
		ents, err := os.ReadDir(abs)
		if err != nil {
			return nil, fileFailure(err), true
		}
		type serverEntry struct {
			Name        string `json:"name"`
			Path        string `json:"path"`
			IsDirectory bool   `json:"isDirectory"`
			IsGitRepo   bool   `json:"isGitRepo,omitempty"`
		}
		out := make([]serverEntry, 0, min(len(ents), 500))
		for i, e := range ents {
			if i >= 500 {
				break
			}
			full := filepath.Join(abs, e.Name())
			isDir := e.IsDir()
			if e.Type()&fs.ModeSymlink != 0 {
				if st, sErr := os.Stat(full); sErr == nil {
					isDir = st.IsDir()
				}
			}
			isGit := false
			if isDir && p.MarkGitRepos {
				if _, gErr := os.Stat(filepath.Join(full, ".git")); gErr == nil {
					isGit = true
				}
			}
			out = append(out, serverEntry{Name: e.Name(), Path: full, IsDirectory: isDir, IsGitRepo: isGit})
		}
		return map[string]any{"path": abs, "entries": out}, nil, true

	case "files.formatText":
		var p struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return map[string]any{"content": p.Content, "formatted": false}, nil, true

	case "files.open", "files.openDiff":
		var p struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Path         string `json:"path"`
			FilePath     string `json:"filePath"`
			Navigation   string `json:"navigation"`
			Line         *int   `json:"line"`
			Column       *int   `json:"column"`
			Staged       bool   `json:"staged"`
			OldPath      string `json:"oldPath"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "worktree and relativePath are required"), true
		}
		rawRel := firstNonempty(p.RelativePath, p.Path, p.FilePath)
		if p.Worktree == "" || rawRel == "" {
			return nil, rpcError("invalid_argument", "worktree and relativePath are required"), true
		}
		if p.Column != nil && p.Line == nil {
			return nil, rpcError("invalid_argument", "column requires line"), true
		}
		if (p.Line != nil && *p.Line < 1) || (p.Column != nil && *p.Column < 1) {
			return nil, rpcError("invalid_argument", "line and column must be >= 1"), true
		}
		rel, ok := normalizeSafeRelPath(rawRel, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		if p.OldPath != "" {
			if _, okOld := normalizeSafeRelPath(p.OldPath, false); !okOld {
				return nil, rpcError("invalid_argument", "invalid_relative_path"), true
			}
		}
		tree, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		store := c.currentStore()
		if store == nil {
			return nil, rpcError("renderer_unavailable", "renderer_unavailable"), true
		}

		isDiff := req.Method == "files.openDiff"
		var sample []byte
		root, rErr := os.OpenRoot(tree.Path)
		if rErr != nil {
			return nil, fileFailure(rErr), true
		}
		defer root.Close()
		nativeRel := filepath.FromSlash(rel)
		fullPath := filepath.Join(tree.Path, nativeRel)
		st, sErr := root.Stat(nativeRel)
		if sErr != nil {
			if !errors.Is(sErr, fs.ErrNotExist) {
				return nil, fileFailure(sErr), true
			}
			if !isDiff || !gitReportsMissingDiffPath(ctx, root, nativeRel) {
				return nil, rpcError("runtime_error", fmt.Sprintf("ENOENT: no such file or directory, open '%s'", fullPath)), true
			}
		} else if st.IsDir() {
			return nil, rpcError("runtime_error", fmt.Sprintf("EISDIR: illegal operation on a directory, open '%s'", fullPath)), true
		}
		if sErr == nil && st.Mode().IsRegular() {
			if f, oErr := root.Open(nativeRel); oErr == nil {
				var probe [512]byte
				n, _ := io.ReadFull(f, probe[:])
				sample = append([]byte(nil), probe[:n]...)
				_ = f.Close()
			}
		}

		nav := strings.TrimSpace(p.Navigation)
		if nav == "" {
			nav = "caller"
		}
		if nav != "caller" && nav != "host" && nav != "all" {
			return nil, rpcError("invalid_argument", "invalid navigation target"), true
		}
		activateSharedFocus := nav == "host" || nav == "all"
		if _, mutErr := c.openWorkspaceFileOrDiffTab(ctx, store, tree, p.Worktree, rel, "", activateSharedFocus, isDiff, p.Staged); mutErr != nil {
			return nil, mutErr, true
		}
		kind := classifyOpenedFileKind(rel, sample, isDiff)
		return map[string]any{
			"worktree":     tree.ID,
			"relativePath": rel,
			"kind":         kind,
			"opened":       true,
		}, nil, true
	}
	return nil, nil, false
}

func copyInRootRecursive(root *os.Root, srcSlash, dstSlash string) error {
	srcNative := filepath.FromSlash(srcSlash)
	st, err := root.Stat(srcNative)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		f, err := root.Open(srcNative)
		if err != nil {
			return err
		}
		data, rErr := io.ReadAll(io.LimitReader(f, (64<<20)+1))
		_ = f.Close()
		if rErr != nil {
			return rErr
		}
		if len(data) > (64 << 20) {
			return errors.New("file exceeds 64 MiB copy limit")
		}
		if parent := pathParentSlash(dstSlash); parent != "" {
			if err := mkdirAllInRoot(root, parent); err != nil {
				return err
			}
		}
		wf, err := root.OpenFile(filepath.FromSlash(dstSlash), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, st.Mode().Perm())
		if err != nil {
			return err
		}
		_, wErr := wf.Write(data)
		cErr := wf.Close()
		if wErr != nil {
			return wErr
		}
		return cErr
	}
	if err := mkdirAllInRoot(root, dstSlash); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), srcSlash)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := copyInRootRecursive(root, srcSlash+"/"+ent.Name(), dstSlash+"/"+ent.Name()); err != nil {
			return err
		}
	}
	return nil
}

func removeInRoot(root *os.Root, relSlash string, recursive bool) error {
	nativeRel := filepath.FromSlash(relSlash)
	st, err := root.Lstat(nativeRel)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		if rErr := root.Remove(nativeRel); rErr != nil {
			if errors.Is(rErr, fs.ErrPermission) && st.Mode()&os.ModeSymlink == 0 {
				_ = root.Chmod(nativeRel, 0o600)
				return root.Remove(nativeRel)
			}
			return rErr
		}
		return nil
	}
	if !recursive {
		return root.Remove(nativeRel)
	}
	err = root.RemoveAll(nativeRel)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// Read-only git object packs or directories (especially on Windows) can cause
	// RemoveAll to fail with permission denied; make remaining entries writable and retry.
	_ = fs.WalkDir(root.FS(), relSlash, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		np := filepath.FromSlash(p)
		if d.IsDir() {
			_ = root.Chmod(np, 0o700)
		} else {
			_ = root.Chmod(np, 0o600)
		}
		return nil
	})
	return root.RemoveAll(nativeRel)
}

func (c catalog) dispatchFileContentSearch(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	var p struct {
		Worktree      string `json:"worktree"`
		Query         string `json:"query"`
		CaseSensitive bool   `json:"caseSensitive"`
		WholeWord     bool   `json:"wholeWord"`
		UseRegex      bool   `json:"useRegex"`
		Regex         bool   `json:"regex"`
		MaxResults    int    `json:"maxResults"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree is required"), true
	}
	if strings.TrimSpace(p.Query) == "" {
		return map[string]any{"files": []any{}, "matches": []any{}, "truncated": false}, nil, true
	}
	maxRes := p.MaxResults
	if maxRes <= 0 || maxRes > 2000 {
		maxRes = 200
	}
	root, _, rpcErr := c.openWorktreeRoot(ctx, p.Worktree)
	if rpcErr != nil {
		return nil, rpcErr, true
	}
	defer root.Close()

	type lineMatch struct {
		Line        int    `json:"line"`
		Column      int    `json:"column"`
		LineContent string `json:"lineContent"`
	}
	type fileGroup struct {
		RelativePath string      `json:"relativePath"`
		FilePath     string      `json:"filePath"`
		Matches      []lineMatch `json:"matches"`
	}
	type flatMatch struct {
		File   string `json:"file"`
		Line   int    `json:"line"`
		Column int    `json:"column"`
		Text   string `json:"text"`
	}
	var groups []fileGroup
	var flat []flatMatch
	total := 0
	truncated := false

	if rgMatches, rgTrunc, ok := searchWorkspaceContentRG(ctx, root.Name(), root, p.Query, p.UseRegex || p.Regex, p.WholeWord, p.CaseSensitive, maxRes); ok {
		truncated = rgTrunc
		groupIdx := make(map[string]int)
		for _, m := range rgMatches {
			idx, exists := groupIdx[m.RelPath]
			if !exists {
				idx = len(groups)
				groupIdx[m.RelPath] = idx
				groups = append(groups, fileGroup{
					RelativePath: m.RelPath,
					FilePath:     m.RelPath,
				})
			}
			groups[idx].Matches = append(groups[idx].Matches, lineMatch{
				Line:        m.Line,
				Column:      m.Column,
				LineContent: m.Text,
			})
			flat = append(flat, flatMatch{File: m.RelPath, Line: m.Line, Column: m.Column, Text: m.Text})
			total++
		}
		if groups == nil {
			groups = []fileGroup{}
		}
		if flat == nil {
			flat = []flatMatch{}
		}
		return map[string]any{
			"files":        groups,
			"matches":      flat,
			"totalMatches": total,
			"truncated":    truncated,
		}, nil, true
	}

	pattern := p.Query
	if !(p.UseRegex || p.Regex) {
		pattern = regexp.QuoteMeta(pattern)
	}
	if p.WholeWord {
		pattern = `\b` + pattern + `\b`
	}
	if !p.CaseSensitive {
		pattern = `(?i)` + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid search pattern: "+err.Error()), true
	}

	_ = fs.WalkDir(root.FS(), ".", func(relPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || relPath == "." {
			return nil
		}
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if d.IsDir() {
			if slices.Contains(defaultWatcherIgnoreDirs, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		f, oErr := root.Open(filepath.FromSlash(relPath))
		if oErr != nil {
			return nil
		}
		defer f.Close()
		var probe [8192]byte
		pn, pErr := f.Read(probe[:])
		if pErr != nil && pErr != io.EOF {
			return nil
		}
		if bytes.IndexByte(probe[:pn], 0) != -1 {
			return nil
		}
		mr := io.MultiReader(bytes.NewReader(probe[:pn]), f)
		var fMatches []lineMatch
		sc := bufio.NewScanner(mr)
		sc.Buffer(make([]byte, 4096), 1024*1024)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := sc.Text()
			loc := re.FindStringIndex(line)
			if loc == nil {
				continue
			}
			if total >= maxRes {
				truncated = true
				return fs.SkipAll
			}
			col := utf8.RuneCountInString(line[:loc[0]]) + 1
			trimmed := line
			if len(trimmed) > 500 {
				trimmed = trimmed[:500]
			}
			fMatches = append(fMatches, lineMatch{Line: lineNo, Column: col, LineContent: trimmed})
			flat = append(flat, flatMatch{File: relPath, Line: lineNo, Column: col, Text: trimmed})
			total++
		}
		if len(fMatches) > 0 {
			groups = append(groups, fileGroup{
				RelativePath: relPath,
				FilePath:     relPath,
				Matches:      fMatches,
			})
		}
		return nil
	})
	if groups == nil {
		groups = []fileGroup{}
	}
	if flat == nil {
		flat = []flatMatch{}
	}
	return map[string]any{
		"files":        groups,
		"matches":      flat,
		"totalMatches": total,
		"truncated":    truncated,
	}, nil, true
}

// ---------- Extended Git Domain ----------

// worktreeRemoveTimeout bounds git worktree remove, which deletes the whole
// checkout (node_modules included) and can take minutes on a large one.
const worktreeRemoveTimeout = 15 * time.Minute

// Git can report an autostash reapply conflict on stderr while exiting successfully.
var autoStashReapplyConflict = regexp.MustCompile(`(?i)applying autostash resulted in conflicts|local changes are stashed, however applying them\s+resulted in conflicts|could not apply autostash`)

func gitReportsMissingDiffPath(ctx context.Context, root *os.Root, path string) bool {
	// Start Git in the closest existing parent so deleted submodule files
	// are checked against the submodule, not the enclosing repository.
	dir := filepath.Dir(path)
	for dir != "." {
		info, err := root.Stat(dir)
		if err == nil && info.IsDir() {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		dir = filepath.Dir(dir)
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	gitPath := filepath.ToSlash(rel)
	cwd := filepath.Join(root.Name(), dir)
	for _, staged := range []bool{false, true} {
		args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--relative", "--name-only", "-z", "--no-renames"}
		if staged {
			args = append(args, "--cached")
		}
		out, _, err := runGitCommand(ctx, cwd, 5*time.Second, append(args, "--", gitPath)...)
		if err != nil {
			continue
		}
		for entry := range bytes.SplitSeq(out, []byte{0}) {
			if string(entry) == gitPath {
				return true
			}
		}
	}
	return false
}

func runGitCommand(ctx context.Context, cwd string, timeout time.Duration, args ...string) ([]byte, []byte, error) {
	return runGitCommandWithInput(ctx, cwd, timeout, nil, args...)
}

func runGitCommandWithInput(ctx context.Context, cwd string, timeout time.Duration, input io.Reader, args ...string) ([]byte, []byte, error) {
	gCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !acquireGitSem(gCtx, gitGeneralSem) {
		return nil, nil, gCtx.Err()
	}
	defer func() { <-gitGeneralSem }()
	fullArgs := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false", "-C", cwd}, args...)
	cmd := exec.CommandContext(gCtx, "git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if len(args) > 0 && args[0] == "--literal-pathspecs" {
		// Git reads these before applying its global command-line option.
		cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=0", "GIT_GLOB_PATHSPECS=0",
			"GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0")
	}
	orcad.HideConsoleWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = input
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// A diff tab can be restored with only its destination path. Look up the
// source in the index diff so both restored tabs and direct RPCs use HEAD.
func stagedRenameSource(ctx context.Context, cwd, rel string) string {
	out, _, err := runGitCommand(ctx, cwd, 5*time.Second, "diff", "--cached", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--")
	if err != nil {
		return ""
	}
	nul := []byte{0}
	for len(out) > 0 {
		_, rest, statusOK := bytes.Cut(out, nul)
		old, rest, oldOK := bytes.Cut(rest, nul)
		dest, rest, destOK := bytes.Cut(rest, nul)
		if !statusOK || !oldOK || !destOK {
			break
		}
		if string(dest) == rel {
			return string(old)
		}
		out = rest
	}
	return ""
}

func readGitBlobOrEmpty(ctx context.Context, cwd, spec string) ([]byte, bool, bool) {
	out, _, err := runGitCommand(ctx, cwd, 8*time.Second, "cat-file", "-p", spec)
	if err != nil {
		return nil, false, false
	}
	if len(out) > maxDiffSideBytes {
		return nil, false, true
	}
	return out, isGitDiffBinary(spec, out), false
}

func isGitDiffBinary(path string, data []byte) bool {
	return (strings.EqualFold(filepath.Ext(path), ".pdf") &&
		bytes.Contains(data[:min(len(data), 1024)], []byte("%PDF-"))) ||
		bytes.IndexByte(data, 0) != -1
}

func buildGitDiffPayload(orig []byte, origBin, origLarge bool, mod []byte, modBin, modLarge bool, remoteCall bool) map[string]any {
	if origLarge || modLarge {
		return map[string]any{
			"kind":             "binary",
			"originalContent":  "",
			"modifiedContent":  "",
			"originalIsBinary": true,
			"modifiedIsBinary": true,
			"tooLarge":         true,
			"sizeBytes":        len(orig) + len(mod),
		}
	}
	if origBin || modBin {
		return map[string]any{
			"kind":             "binary",
			"originalContent":  "",
			"modifiedContent":  "",
			"originalIsBinary": origBin,
			"modifiedIsBinary": modBin,
			"sizeBytes":        len(orig) + len(mod),
		}
	}
	if remoteCall && len(orig)+len(mod) > remoteDiffBudgetBytes {
		return map[string]any{
			"kind":                  "binary",
			"originalContent":       "",
			"modifiedContent":       "",
			"originalIsBinary":      false,
			"modifiedIsBinary":      true,
			"tooLargeForConnection": true,
			"sizeBytes":             len(orig) + len(mod),
		}
	}
	origStr := strings.ToValidUTF8(string(orig), "\ufffd")
	modStr := strings.ToValidUTF8(string(mod), "\ufffd")
	return map[string]any{
		"kind":             "text",
		"originalContent":  origStr,
		"modifiedContent":  modStr,
		"original":         origStr,
		"modified":         modStr,
		"originalIsBinary": false,
		"modifiedIsBinary": false,
		"isBinary":         false,
		"sizeBytes":        len(orig) + len(mod),
	}
}

func isSafeGitRefOrArg(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && !strings.HasPrefix(s, "-") && !strings.ContainsRune(s, 0)
}

func (c catalog) resolveGitWorktreePath(ctx context.Context, rawSelector string) (orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	w, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(rawSelector, "id:"))
	if rpcErr != nil {
		return orcarpc.WorktreeInfo{}, rpcErr
	}
	for _, r := range c.currentRepos() {
		if r.ID == w.RepoID && r.Kind == "folder" {
			return orcarpc.WorktreeInfo{}, rpcError("runtime_error", "Workspace is not a Git worktree")
		}
	}
	if strings.HasPrefix(w.ID, "folder:") {
		return orcarpc.WorktreeInfo{}, rpcError("runtime_error", "Workspace is not a Git worktree")
	}
	return w, nil
}

// Normalize the request's own path slice before passing literal pathspecs to Git.
func normalizeGitPaths(paths []string) *orcarpc.RPCError {
	if len(paths) == 0 {
		return rpcError("invalid_argument", "filePath is required")
	}
	for i, path := range paths {
		rel, ok := normalizeSafeRelPath(path, false)
		if !ok {
			return rpcError("invalid_argument", "invalid_relative_path")
		}
		paths[i] = rel
	}
	return nil
}

func (c catalog) dispatchGitExtra(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	isRemote := principal != nil
	switch req.Method {
	case "git.diff":
		var p struct {
			Worktree           string `json:"worktree"`
			FilePath           string `json:"filePath"`
			OldPath            string `json:"oldPath"`
			Staged             bool   `json:"staged"`
			CompareAgainstHead bool   `json:"compareAgainstHead"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.FilePath == "" {
			return nil, rpcError("invalid_argument", "worktree and filePath are required"), true
		}
		rel, ok := validateRelativePath(filepath.ToSlash(p.FilePath), false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		oldRel := rel
		if p.OldPath != "" {
			if cleanOld, okOld := validateRelativePath(filepath.ToSlash(p.OldPath), false); okOld {
				oldRel = cleanOld
			}
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		var origBytes, modBytes []byte
		var origBin, origLarge, modBin, modLarge bool
		if p.Staged {
			origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, "HEAD:"+oldRel)
			modBytes, modBin, modLarge = readGitBlobOrEmpty(ctx, w.Path, ":0:"+rel)
			if p.OldPath == "" && origBytes == nil && !origLarge && (modBytes != nil || modLarge) {
				if source := stagedRenameSource(ctx, w.Path, rel); source != "" {
					origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, "HEAD:"+source)
				}
			}
		} else {
			if p.CompareAgainstHead {
				origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, "HEAD:"+oldRel)
			} else {
				origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, ":0:"+oldRel)
				if origBytes == nil && !origLarge {
					origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, "HEAD:"+oldRel)
				}
			}
			root, err := os.OpenRoot(w.Path)
			if err != nil {
				return nil, fileFailure(err), true
			}
			defer root.Close()
			f, err := root.Open(filepath.FromSlash(rel))
			if err == nil {
				defer f.Close()
				b, err := io.ReadAll(io.LimitReader(f, maxDiffSideBytes+1))
				if err != nil {
					return nil, fileFailure(err), true
				}
				if len(b) > maxDiffSideBytes {
					modLarge = true
				} else {
					modBytes = b
					modBin = isGitDiffBinary(rel, b)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, fileFailure(err), true
			}
		}
		return buildGitDiffPayload(origBytes, origBin, origLarge, modBytes, modBin, modLarge, isRemote), nil, true

	case "git.branchCompare":
		var p struct {
			Worktree string `json:"worktree"`
			BaseRef  string `json:"baseRef"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || strings.TrimSpace(p.BaseRef) == "" {
			return nil, rpcError("invalid_argument", "worktree and baseRef are required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		headOut, _, hErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "HEAD")
		if hErr != nil {
			return map[string]any{
				"summary": map[string]any{"baseRef": p.BaseRef, "compareRef": "HEAD", "status": "unborn-head", "changedFiles": 0},
				"entries": []any{},
			}, nil, true
		}
		headOID := strings.TrimSpace(string(headOut))
		if !isSafeGitRefOrArg(p.BaseRef) {
			return nil, rpcError("invalid_argument", "Invalid baseRef"), true
		}
		baseOut, _, bErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "--verify", "--end-of-options", p.BaseRef)
		if bErr != nil {
			return map[string]any{
				"summary": map[string]any{"baseRef": p.BaseRef, "compareRef": "HEAD", "headOid": headOID, "status": "invalid-base", "changedFiles": 0},
				"entries": []any{},
			}, nil, true
		}
		baseOID := strings.TrimSpace(string(baseOut))
		mbOut, _, mbErr := runGitCommand(ctx, w.Path, 5*time.Second, "merge-base", baseOID, headOID)
		if mbErr != nil {
			return map[string]any{
				"summary": map[string]any{"baseRef": p.BaseRef, "baseOid": baseOID, "compareRef": "HEAD", "headOid": headOID, "status": "no-merge-base", "changedFiles": 0},
				"entries": []any{},
			}, nil, true
		}
		mergeBase := strings.TrimSpace(string(mbOut))
		var ahead, behind int
		if lrOut, _, lrErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-list", "--left-right", "--count", baseOID+"..."+headOID); lrErr == nil {
			fields := strings.Fields(string(lrOut))
			if len(fields) == 2 {
				behind, _ = strconv.Atoi(fields[0])
				ahead, _ = strconv.Atoi(fields[1])
			}
		}
		entries := readGitNameStatusEntries(ctx, w.Path, mergeBase, headOID)
		return map[string]any{
			"summary": map[string]any{
				"baseRef":       p.BaseRef,
				"baseOid":       baseOID,
				"compareRef":    "HEAD",
				"headOid":       headOID,
				"mergeBase":     mergeBase,
				"changedFiles":  len(entries),
				"commitsAhead":  ahead,
				"commitsBehind": behind,
				"status":        "ready",
			},
			"entries": entries,
		}, nil, true

	case "git.branchDiff":
		var p struct {
			Worktree string `json:"worktree"`
			FilePath string `json:"filePath"`
			OldPath  string `json:"oldPath"`
			BaseRef  string `json:"baseRef"`
			Compare  *struct {
				BaseRef   string `json:"baseRef"`
				HeadOid   string `json:"headOid"`
				MergeBase string `json:"mergeBase"`
			} `json:"compare"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.FilePath == "" {
			return nil, rpcError("invalid_argument", "worktree and filePath are required"), true
		}
		rel, ok := normalizeSafeRelPath(p.FilePath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		oldRel := rel
		if p.OldPath != "" {
			if cleanOld, okOld := normalizeSafeRelPath(p.OldPath, false); okOld {
				oldRel = cleanOld
			}
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		mb := ""
		head := "HEAD"
		if p.Compare != nil {
			mb = p.Compare.MergeBase
			if p.Compare.HeadOid != "" {
				if !isSafeGitRefOrArg(p.Compare.HeadOid) {
					return nil, rpcError("invalid_argument", "Invalid headOid"), true
				}
				head = p.Compare.HeadOid
			}
			if mb != "" && !isSafeGitRefOrArg(mb) {
				return nil, rpcError("invalid_argument", "Invalid mergeBase"), true
			}
			if mb == "" && isSafeGitRefOrArg(p.Compare.BaseRef) {
				if out, _, err := runGitCommand(ctx, w.Path, 5*time.Second, "merge-base", "--end-of-options", p.Compare.BaseRef, head); err == nil {
					mb = strings.TrimSpace(string(out))
				}
			}
		} else if isSafeGitRefOrArg(p.BaseRef) {
			if out, _, err := runGitCommand(ctx, w.Path, 5*time.Second, "merge-base", "--end-of-options", p.BaseRef, head); err == nil {
				mb = strings.TrimSpace(string(out))
			}
		}
		if mb == "" {
			return nil, rpcError("invalid_argument", "mergeBase or baseRef is required"), true
		}
		origBytes, origBin, origLarge := readGitBlobOrEmpty(ctx, w.Path, mb+":"+oldRel)
		modBytes, modBin, modLarge := readGitBlobOrEmpty(ctx, w.Path, head+":"+rel)
		return buildGitDiffPayload(origBytes, origBin, origLarge, modBytes, modBin, modLarge, isRemote), nil, true

	case "git.commitCompare":
		var p struct {
			Worktree string `json:"worktree"`
			CommitID string `json:"commitId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.CommitID == "" {
			return nil, rpcError("invalid_argument", "worktree and commitId are required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		if !isSafeGitRefOrArg(p.CommitID) {
			return nil, rpcError("invalid_argument", "Invalid commitId"), true
		}
		cOut, _, cErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "--verify", "--end-of-options", p.CommitID+"^{commit}")
		if cErr != nil {
			return map[string]any{
				"summary": map[string]any{"commitOid": p.CommitID, "status": "invalid-commit", "changedFiles": 0},
				"entries": []any{},
			}, nil, true
		}
		commitOID := strings.TrimSpace(string(cOut))
		var parentOID *string
		baseSpec := "4b825dc642cb6eb9a060e54bf8d69288fbee4904" // Git empty tree OID
		if pOut, _, pErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "--verify", commitOID+"^"); pErr == nil {
			ps := strings.TrimSpace(string(pOut))
			parentOID = &ps
			baseSpec = ps
		}
		entries := readGitNameStatusEntries(ctx, w.Path, baseSpec, commitOID)
		return map[string]any{
			"summary": map[string]any{
				"commitOid":    commitOID,
				"parentOid":    parentOID,
				"compareRef":   commitOID,
				"baseRef":      baseSpec,
				"changedFiles": len(entries),
				"status":       "ready",
			},
			"entries": entries,
		}, nil, true

	case "git.commitDiff":
		var p struct {
			Worktree   string `json:"worktree"`
			CommitOid  string `json:"commitOid"`
			CommitHash string `json:"commitHash"`
			ParentOid  string `json:"parentOid"`
			FilePath   string `json:"filePath"`
			OldPath    string `json:"oldPath"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.FilePath == "" {
			return nil, rpcError("invalid_argument", "worktree, commitOid, and filePath are required"), true
		}
		cid := firstNonempty(p.CommitOid, p.CommitHash)
		if !isSafeGitRefOrArg(cid) || (p.ParentOid != "" && !isSafeGitRefOrArg(p.ParentOid)) {
			return nil, rpcError("invalid_argument", "Valid commitOid is required"), true
		}
		rel, ok := normalizeSafeRelPath(p.FilePath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		oldRel := rel
		if p.OldPath != "" {
			if cleanOld, okOld := normalizeSafeRelPath(p.OldPath, false); okOld {
				oldRel = cleanOld
			}
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		parent := p.ParentOid
		if parent == "" {
			if pOut, _, pErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "--verify", cid+"^"); pErr == nil {
				parent = strings.TrimSpace(string(pOut))
			}
		}
		var origBytes []byte
		var origBin, origLarge bool
		if parent != "" {
			origBytes, origBin, origLarge = readGitBlobOrEmpty(ctx, w.Path, parent+":"+oldRel)
		}
		modBytes, modBin, modLarge := readGitBlobOrEmpty(ctx, w.Path, cid+":"+rel)
		return buildGitDiffPayload(origBytes, origBin, origLarge, modBytes, modBin, modLarge, isRemote), nil, true

	case "git.blame":
		var p struct {
			Worktree string `json:"worktree"`
			FilePath string `json:"filePath"`
			Path     string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "worktree and filePath are required"), true
		}
		targetPath := firstNonempty(p.FilePath, p.Path)
		if p.Worktree == "" || targetPath == "" {
			return nil, rpcError("invalid_argument", "worktree and filePath are required"), true
		}
		rel, ok := normalizeSafeRelPath(targetPath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		hOut, _, _ := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "HEAD")
		headText, _, _ := readGitBlobOrEmpty(ctx, w.Path, "HEAD:"+rel)
		var blameLines []map[string]any
		if bOut, _, bErr := runGitCommand(ctx, w.Path, 10*time.Second, "blame", "--line-porcelain", "HEAD", "--", rel); bErr == nil {
			curOID, curAuthor := "", ""
			var curTime int64
			lineNo := 0
			for _, ln := range strings.Split(string(bOut), "\n") {
				if strings.HasPrefix(ln, "\t") {
					lineNo++
					blameLines = append(blameLines, map[string]any{
						"lineNumber": lineNo,
						"commitOid":  curOID,
						"author":     curAuthor,
						"authorTime": curTime,
						"content":    ln[1:],
					})
					continue
				}
				fields := strings.Fields(ln)
				if len(fields) >= 3 && len(fields[0]) == 40 {
					curOID = fields[0]
				} else if a, ok := strings.CutPrefix(ln, "author "); ok {
					curAuthor = a
				} else if at, ok := strings.CutPrefix(ln, "author-time "); ok {
					curTime, _ = strconv.ParseInt(strings.TrimSpace(at), 10, 64)
				}
			}
		}
		if blameLines == nil {
			blameLines = []map[string]any{}
		}
		return map[string]any{
			"kind":     "ready",
			"headOid":  strings.TrimSpace(string(hOut)),
			"headText": string(headText),
			"lines":    blameLines,
		}, nil, true

	case "git.stage", "git.bulkStage":
		var p struct {
			Worktree  string   `json:"worktree"`
			FilePath  string   `json:"filePath"`
			FilePaths []string `json:"filePaths"`
			Scope     string   `json:"scope"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		paths := p.FilePaths
		if p.FilePath != "" {
			paths = []string{p.FilePath}
		}
		if len(paths) == 0 && (req.Method == "git.bulkStage" || p.Scope == "all") {
			if _, stderr, err := runGitCommand(ctx, w.Path, 10*time.Second, "add", "-A"); err != nil {
				return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
			}
			c.noteWorkspaceMutated()
			return map[string]any{"ok": true}, nil, true
		}
		if rpcErr := normalizeGitPaths(paths); rpcErr != nil {
			return nil, rpcErr, true
		}
		args := append([]string{"--literal-pathspecs", "add", "--"}, paths...)
		if _, stderr, err := runGitCommand(ctx, w.Path, 10*time.Second, args...); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true}, nil, true

	case "git.unstage", "git.bulkUnstage":
		var p struct {
			Worktree  string   `json:"worktree"`
			FilePath  string   `json:"filePath"`
			FilePaths []string `json:"filePaths"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		paths := p.FilePaths
		if p.FilePath != "" {
			paths = []string{p.FilePath}
		}
		_, _, headErr := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "--verify", "HEAD")
		hasHead := headErr == nil
		if len(paths) == 0 && req.Method == "git.bulkUnstage" {
			var err error
			var stderr []byte
			if hasHead {
				_, stderr, err = runGitCommand(ctx, w.Path, 10*time.Second, "reset", "HEAD")
			} else {
				_, stderr, err = runGitCommand(ctx, w.Path, 10*time.Second, "rm", "-r", "--cached", ".")
			}
			if err != nil {
				return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
			}
			return map[string]any{"ok": true}, nil, true
		}
		if rpcErr := normalizeGitPaths(paths); rpcErr != nil {
			return nil, rpcErr, true
		}
		var args []string
		if hasHead {
			args = append([]string{"--literal-pathspecs", "reset", "HEAD", "--"}, paths...)
		} else {
			args = append([]string{"--literal-pathspecs", "rm", "--cached", "--"}, paths...)
		}
		if _, stderr, err := runGitCommand(ctx, w.Path, 10*time.Second, args...); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true}, nil, true

	case "git.discard", "git.bulkDiscard":
		var p struct {
			Worktree       string   `json:"worktree"`
			FilePath       string   `json:"filePath"`
			FilePaths      []string `json:"filePaths"`
			UntrackedPaths []string `json:"untrackedPaths"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		all := append([]string{}, p.FilePaths...)
		if p.FilePath != "" {
			all = append(all, p.FilePath)
		}
		all = append(all, p.UntrackedPaths...)
		if len(all) == 0 {
			return nil, rpcError("invalid_argument", "filePath is required"), true
		}
		root, err := os.OpenRoot(w.Path)
		if err != nil {
			return nil, fileFailure(err), true
		}
		defer root.Close()
		if err := discardGitPaths(ctx, root, w.Path, all); err != nil {
			return nil, err, true
		}
		return map[string]any{"ok": true}, nil, true

	case "git.commit":
		var p struct {
			Worktree string `json:"worktree"`
			Message  string `json:"message"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || strings.TrimSpace(p.Message) == "" {
			return nil, rpcError("invalid_argument", "worktree and non-empty commit message are required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		if _, stderr, err := runGitCommand(ctx, w.Path, 20*time.Second, "commit", "-m", p.Message); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		c.noteWorkspaceMutated()
		oidOut, _, _ := runGitCommand(ctx, w.Path, 5*time.Second, "rev-parse", "HEAD")
		brOut, _, _ := runGitCommand(ctx, w.Path, 5*time.Second, "symbolic-ref", "--short", "-q", "HEAD")
		return map[string]any{
			"ok":         true,
			"commitHash": strings.TrimSpace(string(oidOut)),
			"branch":     strings.TrimSpace(string(brOut)),
		}, nil, true

	case "git.generateCommitMessage":
		var p struct {
			Worktree string `json:"worktree"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		st := readWorkspaceGitStatus(ctx, w.Path, false)
		if len(st.Entries) == 0 {
			return map[string]any{"success": false, "error": "No changes to summarize"}, nil, true
		}
		names := make([]string, 0, min(3, len(st.Entries)))
		seen := make(map[string]bool)
		for _, e := range st.Entries {
			base := filepath.Base(e.Path)
			if !seen[base] {
				seen[base] = true
				names = append(names, base)
				if len(names) == 3 {
					break
				}
			}
		}
		subject := "chore: update " + strings.Join(names, ", ")
		if len(st.Entries) > 3 {
			subject = fmt.Sprintf("chore: update %s and %d other files", strings.Join(names[:2], ", "), len(st.Entries)-2)
		}
		return map[string]any{
			"success": true,
			"subject": subject,
			"message": subject,
		}, nil, true

	case "git.localBranches", "git.refs":
		var p struct {
			Worktree string `json:"worktree"`
			Query    string `json:"query"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		refPrefix := "refs/heads/"
		if req.Method == "git.refs" {
			refPrefix = "refs/"
		}
		out, _, err := runGitCommand(ctx, w.Path, 5*time.Second, "for-each-ref", "--format=%(refname:short)", refPrefix)
		if err != nil {
			return nil, rpcError("runtime_error", "Unable to list Git refs"), true
		}
		curOut, _, _ := runGitCommand(ctx, w.Path, 5*time.Second, "symbolic-ref", "--short", "-q", "HEAD")
		needle := strings.ToLower(strings.TrimSpace(p.Query))
		var branches []string
		for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
			b := strings.TrimSpace(line)
			if b == "" {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(b), needle) {
				continue
			}
			branches = append(branches, b)
		}
		if branches == nil {
			branches = []string{}
		}
		return map[string]any{
			"current":  strings.TrimSpace(string(curOut)),
			"branches": branches,
			"refs":     branches,
		}, nil, true

	case "git.switchBranch", "git.checkout":
		var p struct {
			Worktree string `json:"worktree"`
			Branch   string `json:"branch"`
			Detached bool   `json:"detached"`
			Create   bool   `json:"create"`
			Target   *struct {
				Kind string `json:"kind"` // "local" | "new" | "remote"
				Name string `json:"name"`
			} `json:"target"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		var gitArgs []string
		branchName := p.Branch
		if p.Target != nil {
			branchName = strings.TrimSpace(p.Target.Name)
			switch p.Target.Kind {
			case "new":
				gitArgs = []string{"checkout", "-b", branchName}
			case "remote":
				remoteName := strings.TrimPrefix(branchName, "refs/remotes/")
				remoteRef := "refs/remotes/" + remoteName
				_, localName, _ := strings.Cut(remoteName, "/")
				if localName == "" || strings.HasPrefix(localName, "-") {
					return nil, rpcError("invalid_argument", "Valid remote branch name is required"), true
				}
				out, stderr, err := runGitCommand(ctx, w.Path, 5*time.Second, "for-each-ref",
					"--format=%(refname)%09%(upstream)%09%(upstream:remoteref)", "refs/heads/")
				if err != nil {
					return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
				}
				var tracker string
				for line := range strings.SplitSeq(string(out), "\n") {
					ref, fields, _ := strings.Cut(line, "\t")
					upstream, remoteHead, _ := strings.Cut(fields, "\t")
					if upstream != remoteRef {
						continue
					}
					if tracker == "" || ref == remoteHead {
						tracker = strings.TrimPrefix(ref, "refs/heads/")
					}
					if ref == remoteHead {
						break
					}
				}
				branchName = localName
				if tracker == "" {
					gitArgs = []string{"checkout", "-b", localName, "--track", remoteRef}
				} else {
					branchName = tracker
					gitArgs = []string{"checkout", tracker}
				}
			default:
				gitArgs = []string{"checkout", branchName}
			}
		} else if p.Create {
			gitArgs = []string{"checkout", "-b", branchName}
		} else if p.Detached {
			gitArgs = []string{"checkout", "--detach", branchName}
		} else {
			gitArgs = []string{"checkout", branchName}
		}
		if strings.TrimSpace(branchName) == "" || strings.HasPrefix(branchName, "-") {
			return nil, rpcError("invalid_argument", "Valid branch name is required"), true
		}
		if _, stderr, err := runGitCommand(ctx, w.Path, 15*time.Second, gitArgs...); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		c.noteWorkspaceMutated()
		return map[string]any{"ok": true, "branch": branchName}, nil, true

	case "git.history":
		var p struct {
			Worktree string `json:"worktree"`
			Limit    int    `json:"limit"`
			Skip     int    `json:"skip"`
			BaseRef  string `json:"baseRef"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		limit := p.Limit
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		args := []string{"log", "-z", fmt.Sprintf("-n%d", limit+1)}
		if p.Skip > 0 {
			args = append(args, fmt.Sprintf("--skip=%d", p.Skip))
		}
		args = append(args, "--format=%H\x1f%h\x1f%s\x1f%an\x1f%ae\x1f%ct\x1f%P")
		if strings.TrimSpace(p.BaseRef) != "" {
			if !isSafeGitRefOrArg(p.BaseRef) {
				return nil, rpcError("invalid_argument", "Invalid baseRef"), true
			}
			args = append(args, "--end-of-options", strings.TrimSpace(p.BaseRef))
		}
		out, _, err := runGitCommand(ctx, w.Path, 10*time.Second, args...)
		if err != nil {
			return map[string]any{"commits": []any{}, "hasMore": false}, nil, true
		}
		rawRecords := bytes.Split(out, []byte{0})
		var commits []map[string]any
		hasMore := false
		for _, rec := range rawRecords {
			if len(rec) == 0 {
				continue
			}
			if len(commits) >= limit {
				hasMore = true
				break
			}
			parts := strings.Split(string(rec), "\x1f")
			if len(parts) < 7 {
				continue
			}
			ts, _ := strconv.ParseInt(parts[5], 10, 64)
			parents := strings.Fields(parts[6])
			if parents == nil {
				parents = []string{}
			}
			commits = append(commits, map[string]any{
				"hash":        parts[0],
				"oid":         parts[0],
				"shortHash":   parts[1],
				"subject":     parts[2],
				"authorName":  parts[3],
				"authorEmail": parts[4],
				"committedAt": ts * 1000,
				"parents":     parents,
			})
		}
		if commits == nil {
			commits = []map[string]any{}
		}
		return map[string]any{"commits": commits, "hasMore": hasMore}, nil, true

	case "git.upstreamStatus":
		var p struct {
			Worktree string `json:"worktree"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		st := readWorkspaceGitStatus(ctx, w.Path, false)
		up := st.UpstreamStatus
		if up == nil {
			up = &orcarpc.GitUpstreamStatus{}
		}
		return map[string]any{
			"branch":       strings.TrimPrefix(st.Branch, "refs/heads/"),
			"hasUpstream":  up.HasUpstream,
			"upstream":     up.UpstreamName,
			"upstreamName": up.UpstreamName,
			"ahead":        up.Ahead,
			"behind":       up.Behind,
		}, nil, true

	case "git.fetch", "git.pull", "git.fastForward", "git.push":
		var p struct {
			Worktree       string `json:"worktree"`
			Publish        bool   `json:"publish"`
			ForceWithLease bool   `json:"forceWithLease"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		var gitArgs []string
		switch req.Method {
		case "git.fetch":
			gitArgs = []string{"fetch", "--prune"}
		case "git.pull":
			gitArgs = []string{"pull"}
		case "git.fastForward":
			gitArgs = []string{"pull", "--ff-only"}
		case "git.push":
			gitArgs = []string{"push"}
			if p.ForceWithLease {
				gitArgs = append(gitArgs, "--force-with-lease")
			}
			if p.Publish {
				stdout, stderr, err := runGitCommand(ctx, w.Path, 10*time.Second, "remote")
				if err != nil {
					return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
				}
				remote := "origin"
				// Match Git's default without guessing between multiple non-origin remotes.
				if names := strings.Fields(string(stdout)); len(names) == 1 {
					remote = names[0]
				}
				gitArgs = append(gitArgs, "-u", "--end-of-options", remote, "HEAD")
			}
		}
		stdout, stderr, err := runGitCommand(ctx, w.Path, 45*time.Second, gitArgs...)
		if err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		result := map[string]any{"ok": true, "stdout": string(stdout), "stderr": string(stderr)}
		if req.Method == "git.pull" || req.Method == "git.fastForward" {
			result["autostashConflict"] = autoStashReapplyConflict.Match(stderr)
		}
		return result, nil, true

	case "git.checkIgnored":
		var p struct {
			Worktree string   `json:"worktree"`
			Paths    []string `json:"paths"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		ignored := []string{}
		if len(p.Paths) > 0 {
			var input strings.Builder
			for _, path := range p.Paths {
				if path == "" || strings.IndexByte(path, 0) >= 0 {
					return nil, rpcError("invalid_argument", "paths must be non-empty and cannot contain NUL"), true
				}
				input.WriteString(path)
				input.WriteByte(0)
			}
			out, stderr, err := runGitCommandWithInput(ctx, w.Path, 15*time.Second, strings.NewReader(input.String()), "check-ignore", "-z", "--stdin")
			var exitErr *exec.ExitError
			if err != nil && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 1) {
				return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
			}
			for path := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
				if path != "" {
					ignored = append(ignored, path)
				}
			}
		}
		return map[string]any{"ignoredPaths": ignored}, nil, true

	case "git.mutationInFlight":
		return map[string]any{"inFlight": false}, nil, true

	case "git.rebaseAutoStash":
		return map[string]any{"hasAutoStash": false}, nil, true

	case "git.abortMerge":
		return c.runSimpleGitOp(ctx, req.Params, "merge", "--abort")
	case "git.completeMerge":
		return c.runSimpleGitOp(ctx, req.Params, "commit", "--no-edit")
	case "git.abortRebase":
		return c.runSimpleGitOp(ctx, req.Params, "rebase", "--abort")
	case "git.continueRebase":
		return c.runSimpleGitOp(ctx, req.Params, "rebase", "--continue")
	case "git.rebaseFromBase":
		var p struct {
			Worktree string `json:"worktree"`
			BaseRef  string `json:"baseRef"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || !isSafeGitRefOrArg(p.BaseRef) {
			return nil, rpcError("invalid_argument", "worktree and valid baseRef are required"), true
		}
		return c.runSimpleGitOp(ctx, req.Params, "rebase", "--end-of-options", p.BaseRef)
	case "git.resolveConflict":
		var p struct {
			Worktree   string `json:"worktree"`
			FilePath   string `json:"filePath"`
			Resolution string `json:"resolution"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" || p.FilePath == "" {
			return nil, rpcError("invalid_argument", "worktree and filePath are required"), true
		}
		rel, ok := normalizeSafeRelPath(p.FilePath, false)
		if !ok {
			return nil, rpcError("invalid_argument", "invalid_relative_path"), true
		}
		w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		flagSide := "--ours"
		if p.Resolution == "theirs" {
			flagSide = "--theirs"
		}
		if _, stderr, err := runGitCommand(ctx, w.Path, 10*time.Second, "--literal-pathspecs", "checkout", flagSide, "--", rel); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		_, _, _ = runGitCommand(ctx, w.Path, 10*time.Second, "--literal-pathspecs", "add", "--", rel)
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (c catalog) runSimpleGitOp(ctx context.Context, rawParams json.RawMessage, gitArgs ...string) (any, *orcarpc.RPCError, bool) {
	var p struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree is required"), true
	}
	w, rpcErr := c.resolveGitWorktreePath(ctx, p.Worktree)
	if rpcErr != nil {
		return nil, rpcErr, true
	}
	if len(gitArgs) == 2 && gitArgs[0] == "cherry-pick" && gitArgs[1] == "--continue" && cherryPickStepUnapplied(ctx, w.Path) {
		return nil, rpcError("runtime_error", "Git stopped before applying the current commit. Abort the cherry-pick, resolve local changes, and retry."), true
	}
	if _, stderr, err := runGitCommand(ctx, w.Path, 20*time.Second, gitArgs...); err != nil {
		return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
	}
	c.noteWorkspaceMutated()
	return map[string]any{"ok": true}, nil, true
}

func readGitNameStatusEntries(ctx context.Context, cwd, fromRev, toRev string) []map[string]any {
	out, _, err := runGitCommand(ctx, cwd, 10*time.Second, "diff", "--name-status", "-z", fromRev, toRev)
	if err != nil {
		return []map[string]any{}
	}
	tokens := bytes.Split(out, []byte{0})
	var entries []map[string]any
	for i := 0; i < len(tokens); {
		code := string(tokens[i])
		if code == "" {
			i++
			continue
		}
		if (strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C")) && i+2 < len(tokens) {
			oldP := string(tokens[i+1])
			newP := string(tokens[i+2])
			st := "renamed"
			if strings.HasPrefix(code, "C") {
				st = "copied"
			}
			entries = append(entries, map[string]any{"path": newP, "oldPath": oldP, "status": st})
			i += 3
			continue
		}
		if i+1 < len(tokens) {
			p := string(tokens[i+1])
			st := gitStatusWord(code[0])
			if st == "" {
				st = "modified"
			}
			entries = append(entries, map[string]any{"path": p, "status": st})
			i += 2
			continue
		}
		break
	}
	if entries == nil {
		entries = []map[string]any{}
	}
	return entries
}

// ---------- Worktree Create/Remove, FolderWorkspaces, Projects & Ports ----------

var branchSlugUnsafe = regexp.MustCompile(`[^\p{L}\p{M}\p{N}._/-]+`)

// A bare remote-only branch lets older Git versions guess a checkout and
// ignore worktree add -b. Resolve it to an explicit remote-tracking ref first.
func resolveWorktreeStartPoint(ctx context.Context, path, base string) (string, error) {
	if _, _, err := runGitCommand(ctx, path, 5*time.Second, "rev-parse", "--verify", "--end-of-options", base+"^{commit}"); err == nil {
		return base, nil
	}
	remotes, _, err := runGitCommand(ctx, path, 5*time.Second, "remote")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(base, "refs/") {
		var matches []string
		for remote := range strings.Lines(string(remotes)) {
			remote = strings.TrimSpace(remote)
			ref := "refs/remotes/" + remote + "/" + base
			if _, _, err := runGitCommand(ctx, path, 5*time.Second, "show-ref", "--verify", "--quiet", ref); err != nil {
				continue
			}
			if remote == "origin" {
				return ref, nil
			}
			matches = append(matches, ref)
		}
		switch len(matches) {
		case 1:
			return matches[0], nil
		case 0:
		default:
			return "", fmt.Errorf("base branch %q matches multiple remotes: %s", base, strings.Join(matches, ", "))
		}
	}
	return "", fmt.Errorf("base branch %q does not resolve to a commit", base)
}

func (c catalog) dispatchWorkspaceExtras(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	store := c.currentStore()
	switch req.Method {
	case "worktree.create":
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration before creating worktrees"), true
		}
		var p struct {
			Repo               string `json:"repo"`
			Name               string `json:"name"`
			Branch             string `json:"branch"`
			BranchNameOverride string `json:"branchNameOverride"`
			BaseBranch         string `json:"baseBranch"`
			WorkspaceMode      string `json:"workspaceMode"`
			NoParent           bool   `json:"noParent"`
			CallerToolToken    string `json:"callerToolToken"`
			CallerTerminal     string `json:"callerTerminal"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Repo) == "" {
			return nil, rpcError("invalid_argument", "repo selector is required"), true
		}
		repo, ok := c.findLocalRepo(p.Repo)
		if !ok || !isLocalRepo(repo) {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		switch p.WorkspaceMode {
		case orcarpc.WorkspaceModeSharedFolder:
			row, rpcErr := c.createSharedFolderSpace(ctx, repo, p.Name)
			if rpcErr != nil {
				return nil, rpcErr, true
			}
			return map[string]any{"worktree": row}, nil, true
		case "":
			if repo.Kind == "folder" {
				return nil, rpcError("invalid_argument", "Folder projects do not support Git worktrees"), true
			}
		default:
			return nil, rpcError("invalid_argument", "Unknown workspaceMode"), true
		}
		rawName := firstNonempty(p.BranchNameOverride, p.Branch, p.Name)
		if rawName == "" {
			id, _ := orcad.NewUUIDv4()
			rawName = "wt-" + id[:8]
		}
		name := strings.Trim(branchSlugUnsafe.ReplaceAllString(strings.TrimSpace(rawName), "-"), "-/")
		if name == "" || strings.HasPrefix(name, "-") {
			return nil, rpcError("invalid_argument", "Invalid worktree branch name"), true
		}
		dirSlug := strings.ReplaceAll(name, "/", "-")
		// Git reserves .lock at the end of any ref component, not in directory names.
		components := strings.Split(name, "/")
		for i, component := range components {
			if stem, ok := strings.CutSuffix(component, ".lock"); ok {
				components[i] = strings.TrimSuffix(stem, "-") + "-lock"
			}
		}
		branch := strings.Join(components, "/")
		wtPath := filepath.Join(filepath.Dir(repo.Path), filepath.Base(repo.Path)+"-"+dirSlug)
		if _, statErr := os.Stat(wtPath); statErr == nil {
			return nil, rpcError("worktree_create_collision", "Target worktree directory already exists: "+wtPath), true
		}
		var gitArgs []string
		if _, _, refErr := runGitCommand(ctx, repo.Path, 5*time.Second, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); refErr == nil {
			gitArgs = []string{"worktree", "add", wtPath, branch}
		} else {
			gitArgs = []string{"worktree", "add", "-b", branch, wtPath}
			p.BaseBranch = firstNonempty(strings.TrimSpace(p.BaseBranch), repo.WorktreeBaseRef)
			if p.BaseBranch != "" {
				if !isSafeGitRefOrArg(p.BaseBranch) {
					return nil, rpcError("invalid_argument", "Invalid baseBranch"), true
				}
				base, err := resolveWorktreeStartPoint(ctx, repo.Path, strings.TrimSpace(p.BaseBranch))
				if err != nil {
					return nil, rpcError("invalid_argument", err.Error()), true
				}
				gitArgs = append(gitArgs, base)
			}
		}
		if _, stderr, err := runGitCommand(ctx, repo.Path, 30*time.Second, gitArgs...); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		includeRes, hasInclude := applyWorktreeInclude(ctx, repo.Path, wtPath)
		c.noteWorkspaceMutated()
		normPath := wtPath
		if resolved, rErr := filepath.EvalSymlinks(wtPath); rErr == nil {
			normPath = resolved
		}
		wtInfo := orcarpc.WorktreeInfo{
			ID:          repo.ID + "::" + filepath.ToSlash(normPath),
			RepoID:      repo.ID,
			RepoName:    repo.Label(),
			Name:        branch,
			DisplayName: branch,
			Branch:      branch,
			Path:        normPath,
			HostID:      "local",
		}
		invalidateWorktreeCache(repo.Path)
		// Match actual git worktree list ID formatting on this OS
		if listed, lErr := c.worktreeList(ctx, mustJSON(map[string]string{"repo": "id:" + repo.ID})); lErr == nil {
			for _, row := range listed.(worktreeList).Worktrees {
				if workspace.PathsEqual(row.Path, normPath) || workspace.PathsEqual(row.Path, wtPath) {
					wtInfo = row
					break
				}
			}
		}
		if c.server != nil && (strings.TrimSpace(p.CallerToolToken) != "" || strings.TrimSpace(p.CallerTerminal) != "") {
			callerSession := c.server.sessionOfToolToken(p.CallerToolToken)
			if ownerBot, originChat := c.server.owningBotOfCaller(callerSession, p.CallerTerminal); ownerBot != "" {
				c.server.stampBotCreatedWorktree(ctx, &wtInfo, ownerBot, originChat, p.NoParent)
			}
		}
		resp := map[string]any{"worktree": wtInfo}
		if hasInclude && includeRes != nil && !includeRes.empty() {
			resp["worktreeInclude"] = includeRes
		}
		return resp, nil, true

	case "worktree.rm":
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration before removing worktrees"), true
		}
		var p struct {
			Worktree     string `json:"worktree"`
			Force        bool   `json:"force"`
			DeleteBranch bool   `json:"deleteBranch"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Worktree) == "" {
			return nil, rpcError("invalid_argument", "worktree selector is required"), true
		}
		w, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		if strings.HasPrefix(w.ID, "folder:") {
			fid := strings.TrimPrefix(w.ID, "folder:")
			if rpcErr := c.refuseDirectBotHomeRemoval(ctx, fid); rpcErr != nil {
				return nil, rpcErr, true
			}
			return c.removeFolderWorkspaceByID(ctx, fid)
		}
		if w.IsMainWorktree {
			return nil, rpcError("invalid_argument", "Cannot remove the main repository worktree"), true
		}
		repo, ok := c.findLocalRepo("id:" + w.RepoID)
		if !ok {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		if _, wtPath, instance, _ := workspace.SplitWorktreeID(w.ID); instance != "" && workspace.PathsEqual(wtPath, repo.Path) {
			if err := removeWorktreeMeta(ctx, store, w.ID); err != nil {
				return nil, rpcError("runtime_error", err.Error()), true
			}
			return map[string]any{"removed": true, "worktreeId": w.ID}, c.invalidateWorktreeThreads(w.ID), true
		}
		args := []string{"worktree", "remove"}
		if p.Force {
			args = append(args, "--force")
		}
		args = append(args, w.Path)
		// git deletes the checkout file by file; stopping it part-way leaves a
		// half-deleted worktree that git still registers and then refuses to
		// remove without --force. So the removal outlives the caller and only
		// a generous bound stops it.
		rmCtx := context.WithoutCancel(ctx)
		if _, stderr, err := runGitCommand(rmCtx, repo.Path, worktreeRemoveTimeout, args...); err != nil {
			return nil, rpcError("runtime_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error())), true
		}
		invalidateWorktreeCache(repo.Path)
		historyErr := c.invalidateWorktreeThreads(w.ID)
		if p.DeleteBranch && w.Branch != "" {
			_, _, _ = runGitCommand(rmCtx, repo.Path, 10*time.Second, "branch", "-D", w.Branch)
		}
		_ = removeWorktreeMeta(rmCtx, store, w.ID)
		return map[string]any{"removed": true, "worktreeId": w.ID}, historyErr, true

	case "worktree.lineageList":
		ws := c.currentWorkspace()
		lineage := ws.WorktreeLineageByID
		if lineage == nil {
			lineage = map[string]profile.WorktreeLineage{}
		}
		out := map[string]any{
			"lineage":           lineage,
			"workspaceLineage":  map[string]any{},
			"crossStoreLineage": map[string]any{},
		}
		if c.server != nil {
			if ident := c.server.currentIdentity(); ident != nil && ident.Descriptor.InstallationID != "" {
				out["installationId"] = ident.Descriptor.InstallationID
			}
		}
		return out, nil, true

	case "worktree.autoName", "worktree.autoRenameBranch":
		return map[string]any{"renamed": false}, nil, true

	case "repo.gitAvailable":
		_, err := exec.LookPath("git")
		return map[string]any{"available": err == nil}, nil, true

	case "repo.show":
		var p struct {
			Repo string `json:"repo"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Repo == "" {
			return nil, rpcError("invalid_argument", "repo is required"), true
		}
		repo, ok := c.findLocalRepo(p.Repo)
		if !ok {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		return map[string]any{"repo": repo}, nil, true

	case "repo.update", "repo.setHidden", "repo.setBaseRef":
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration before updating repositories"), true
		}
		var p struct {
			Repo       string                     `json:"repo"`
			RepoHostID string                     `json:"repoHostId"`
			Hidden     *bool                      `json:"hidden"`
			Ref        string                     `json:"ref"`
			Updates    map[string]json.RawMessage `json:"updates"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Repo == "" {
			return nil, rpcError("invalid_argument", "repo is required"), true
		}
		repo, ok := c.findLocalRepo(p.Repo)
		if !ok {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		hostID := firstNonempty(repo.ExecutionHostID, "local")
		if p.RepoHostID != "" && p.RepoHostID != hostID {
			return nil, rpcError("repo_not_found", "Repository not found on selected host"), true
		}
		if req.Method == "repo.setHidden" && p.Hidden == nil {
			return nil, rpcError("invalid_argument", "hidden is required"), true
		}
		if req.Method != "repo.update" {
			p.Updates = nil
		} else {
			if p.Updates == nil {
				return nil, rpcError("invalid_argument", "updates are required"), true
			}
			for _, key := range []string{"id", "path", "addedAt", "connectionId", "executionHostId"} {
				delete(p.Updates, key)
			}
			if raw, ok := p.Updates["externalWorktreeVisibility"]; ok && string(raw) != "null" && string(raw) != `"show"` && string(raw) != `"hide"` {
				return nil, rpcError("invalid_argument", "Invalid external worktree visibility"), true
			}
		}
		if req.Method == "repo.setBaseRef" {
			p.Ref = strings.TrimSpace(p.Ref)
			if !isSafeGitRefOrArg(p.Ref) || p.Ref == "" {
				return nil, rpcError("invalid_argument", "Invalid base ref"), true
			}
		}
		var updated map[string]json.RawMessage
		_, err := store.MutateDomains(ctx, []string{"repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			var list []map[string]json.RawMessage
			if err := json.Unmarshal(cur["repos"], &list); err != nil {
				return nil, err
			}
			for i := range list {
				var id string
				_ = json.Unmarshal(list[i]["id"], &id)
				if id == repo.ID {
					if req.Method == "repo.setHidden" {
						delete(list[i], "isHidden")
						if *p.Hidden {
							if len(list[i]["hiddenAt"]) == 0 || string(list[i]["hiddenAt"]) == "null" {
								list[i]["hiddenAt"] = mustJSON(time.Now().UnixMilli())
							}
						} else {
							delete(list[i], "hiddenAt")
						}
					}
					if req.Method == "repo.setBaseRef" && p.Ref != "" {
						list[i]["worktreeBaseRef"], _ = json.Marshal(p.Ref)
					}
					for k, v := range p.Updates {
						list[i][k] = v
					}
					updated = list[i]
				}
			}
			b, mErr := json.Marshal(list)
			return map[string]json.RawMessage{"repos": b}, mErr
		})
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		if updated == nil {
			return nil, rpcError("repo_not_found", "Repository is no longer registered"), true
		}
		if req.Method == "repo.setHidden" {
			return map[string]any{"repo": updated, "hostId": hostID, "hidden": *p.Hidden}, nil, true
		}
		return map[string]any{"repo": updated}, nil, true

	case "repo.searchRefs":
		var p struct {
			Repo  string `json:"repo"`
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Repo == "" {
			return nil, rpcError("invalid_argument", "repo is required"), true
		}
		repo, ok := c.findLocalRepo(p.Repo)
		if !ok {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		out, _, _ := runGitCommand(ctx, repo.Path, 5*time.Second, "for-each-ref", "--format=%(refname:short)", "refs/")
		needle := strings.ToLower(strings.TrimSpace(p.Query))
		lim := p.Limit
		if lim <= 0 || lim > 100 {
			lim = 50
		}
		var refs []string
		for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
			r := strings.TrimSpace(line)
			if r != "" && (needle == "" || strings.Contains(strings.ToLower(r), needle)) {
				refs = append(refs, r)
				if len(refs) >= lim {
					break
				}
			}
		}
		if refs == nil {
			refs = []string{}
		}
		return map[string]any{"refs": refs}, nil, true

	case "folderWorkspace.list":
		ws := c.currentWorkspace()
		if ws.FolderWorkspaces == nil {
			ws.FolderWorkspaces = []profile.FolderWorkspace{}
		}
		return map[string]any{"folders": ws.FolderWorkspaces, "folderWorkspaces": ws.FolderWorkspaces}, nil, true

	case "folderWorkspace.create", "folderWorkspace.add", "folderWorkspace.openOrAdd":
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration before creating folder workspaces"), true
		}
		var p struct {
			Path           string `json:"path"`
			FolderPath     string `json:"folderPath"`
			Name           string `json:"name"`
			DisplayName    string `json:"displayName"`
			GroupID        string `json:"groupId"`
			ProjectGroupID string `json:"projectGroupId"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid folderWorkspace parameters"), true
		}
		rawPath := firstNonempty(p.Path, p.FolderPath)
		if p.ProjectGroupID == threadHomeRequest && strings.TrimSpace(rawPath) == "" {
			// Orca's request for the profile's one Home, where a thread starts outside any project.
			home, err := ensureThreadHome(store.Root(), store.ActiveProfileID())
			if err != nil {
				return nil, rpcError("runtime_error", err.Error()), true
			}
			rawPath, p.Name, p.DisplayName, p.GroupID, p.ProjectGroupID = home, "Home", "", "", ""
		}
		if strings.TrimSpace(rawPath) == "" {
			return nil, rpcError("invalid_argument", "path is required"), true
		}
		absPath, err := filepath.Abs(rawPath)
		if err != nil {
			return nil, rpcError("invalid_argument", "Invalid folder path"), true
		}
		if st, err := os.Stat(absPath); err != nil || !st.IsDir() {
			return nil, rpcError("not_found", "Folder does not exist"), true
		}
		for _, existing := range c.currentWorkspace().FolderWorkspaces {
			if workspace.PathsEqual(existing.FolderPath, absPath) {
				return map[string]any{"folder": existing}, nil, true
			}
		}
		newID, _ := orcad.NewUUIDv4()
		name := firstNonempty(p.DisplayName, p.Name, filepath.Base(absPath))
		grp := firstNonempty(p.GroupID, p.ProjectGroupID)
		entry := map[string]any{
			"id":              newID,
			"name":            name,
			"folderPath":      absPath,
			"projectGroupId":  grp,
			"addedAt":         time.Now().UnixMilli(),
			"isArchived":      false,
			"isPinned":        false,
			"sortOrder":       0,
			"executionHostId": "local",
		}
		_, err = store.MutateDomains(ctx, []string{"folderWorkspaces"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			var list []json.RawMessage
			_ = json.Unmarshal(cur["folderWorkspaces"], &list)
			b, _ := json.Marshal(entry)
			list = append(list, b)
			enc, mErr := json.Marshal(list)
			return map[string]json.RawMessage{"folderWorkspaces": enc}, mErr
		})
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		return map[string]any{"folder": entry}, nil, true

	case "folderWorkspace.delete", "folderWorkspace.remove":
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
			return nil, rpcError("invalid_argument", "id is required"), true
		}
		fid := strings.TrimPrefix(p.ID, "folder:")
		if rpcErr := c.refuseDirectBotHomeRemoval(ctx, fid); rpcErr != nil {
			return nil, rpcErr, true
		}
		return c.removeFolderWorkspaceByID(ctx, fid)

	case "folderWorkspace.update", "folderWorkspace.activate":
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration first"), true
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(req.Params, &fields) != nil {
			return nil, rpcError("invalid_argument", "Invalid folderWorkspace parameters"), true
		}
		if _, orcaShape := fields["folderWorkspaceId"]; orcaShape && req.Method == "folderWorkspace.update" {
			out, rpcErr := c.updateFolderWorkspace(ctx, store, fields)
			return out, rpcErr, true
		}
		var id string
		_ = json.Unmarshal(fields["id"], &id)
		id = strings.TrimPrefix(id, "folder:")
		if id == "" {
			return nil, rpcError("invalid_argument", "id is required"), true
		}
		if req.Method == "folderWorkspace.activate" {
			actReq, _ := json.Marshal(map[string]string{"worktree": "folder:" + id})
			out, rpcErr := c.worktreeActivate(ctx, actReq)
			return out, rpcErr, true
		}
		// The older GOrca shape: id plus top-level fields.
		var updated map[string]json.RawMessage
		_, err := store.MutateDomains(ctx, []string{"folderWorkspaces"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			var list []map[string]json.RawMessage
			_ = json.Unmarshal(cur["folderWorkspaces"], &list)
			for i := range list {
				var curID string
				_ = json.Unmarshal(list[i]["id"], &curID)
				if curID == id {
					for _, k := range []string{"name", "displayName", "isArchived", "isPinned", "sortOrder", "projectGroupId"} {
						if v, ok := fields[k]; ok {
							if k == "displayName" {
								list[i]["name"] = v
							} else {
								list[i][k] = v
							}
						}
					}
					updated = list[i]
				}
			}
			enc, mErr := json.Marshal(list)
			return map[string]json.RawMessage{"folderWorkspaces": enc}, mErr
		})
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		return map[string]any{"folder": updated, "ok": true}, nil, true

	case "project.list":
		repos := c.currentRepos()
		ws := c.currentWorkspace()
		seenIDs := make(map[string]bool, len(ws.Projects)+len(repos)+len(ws.FolderWorkspaces))
		projects := make([]map[string]any, 0, len(ws.Projects)+len(repos)+len(ws.FolderWorkspaces))
		for _, p := range ws.Projects {
			seenIDs[p.ID] = true
			label := firstNonempty(p.DisplayName, p.ID)
			row := make(map[string]any)
			_ = json.Unmarshal(p.Payload, &row)
			row["id"] = p.ID
			row["kind"] = firstNonempty(p.Kind, "git")
			row["name"] = label
			row["displayName"] = label
			row["badgeColor"] = p.BadgeColor
			row["sourceRepoIds"] = p.SourceRepoIDs
			projects = append(projects, row)
		}
		for _, r := range repos {
			if seenIDs[r.ID] {
				continue
			}
			seenIDs[r.ID] = true
			label := r.Label()
			projects = append(projects, map[string]any{
				"id":              r.ID,
				"kind":            firstNonempty(r.Kind, "git"),
				"name":            label,
				"displayName":     label,
				"path":            r.Path,
				"executionHostId": firstNonempty(r.ExecutionHostID, "local"),
			})
		}
		for _, fw := range ws.FolderWorkspaces {
			fid := "folder:" + fw.ID
			if seenIDs[fid] {
				continue
			}
			seenIDs[fid] = true
			projects = append(projects, map[string]any{
				"id":             fid,
				"kind":           "folder",
				"name":           fw.Name,
				"displayName":    fw.Name,
				"path":           fw.FolderPath,
				"projectGroupId": fw.ProjectGroupID,
			})
		}
		return map[string]any{"projects": projects}, nil, true

	case "project.reorderRoots":
		return map[string]any{"ok": true}, nil, true

	case "projectGroup.list":
		var groups []json.RawMessage
		if store != nil {
			if raw, err := store.ReadRawDomain(ctx, "projectGroups"); err == nil && len(raw) > 0 {
				_ = json.Unmarshal(raw, &groups)
			}
		}
		if groups == nil {
			groups = []json.RawMessage{}
		}
		return map[string]any{"groups": groups}, nil, true

	case "projectHostSetup.list":
		var setups []json.RawMessage
		if store != nil {
			if raw, err := store.ReadRawDomain(ctx, "projectHostSetups"); err == nil && len(raw) > 0 {
				_ = json.Unmarshal(raw, &setups)
			}
		}
		coveredRepoIDs := make(map[string]bool, len(setups))
		for _, rawSetup := range setups {
			var probe struct {
				RepoID string `json:"repoId"`
			}
			if json.Unmarshal(rawSetup, &probe) == nil && probe.RepoID != "" {
				coveredRepoIDs[probe.RepoID] = true
			}
		}
		ws := c.currentWorkspace()
		projectIDByRepo := make(map[string]string, len(ws.Projects))
		for _, proj := range ws.Projects {
			for _, rid := range proj.SourceRepoIDs {
				if rid != "" && projectIDByRepo[rid] == "" {
					projectIDByRepo[rid] = proj.ID
				}
			}
		}
		for _, r := range c.currentRepos() {
			if coveredRepoIDs[r.ID] || !isLocalRepo(r) {
				continue
			}
			projID := firstNonempty(projectIDByRepo[r.ID], r.ID)
			synth, mErr := json.Marshal(map[string]any{
				"id":              "setup:local:" + r.ID,
				"projectId":       projID,
				"hostId":          "local",
				"executionHostId": "local",
				"repoId":          r.ID,
				"path":            r.Path,
				"displayName":     r.Label(),
				"kind":            firstNonempty(r.Kind, "git"),
				"setupState":      "ready",
				"setupMethod":     "local",
			})
			if mErr == nil {
				setups = append(setups, synth)
			}
		}
		if setups == nil {
			setups = []json.RawMessage{}
		}
		return map[string]any{"setups": setups, "hostSetups": setups}, nil, true

	case "workspaceCleanup.preview", "workspaceCleanup.report", "workspaceCleanup.runNow":
		out, rpcErr := c.dispatchWorkspaceCleanup(ctx, req)
		return out, rpcErr, true

	case "workspacePorts.list", "workspacePorts.scanHost":
		return map[string]any{"ports": []any{}}, nil, true

	case "network.probeLocalPort":
		var p struct {
			Port int `json:"port"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Port <= 0 || p.Port > 65535 {
			return nil, rpcError("invalid_argument", "valid port 1..65535 is required"), true
		}
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port)), 400*time.Millisecond)
		reachable := err == nil
		if conn != nil {
			_ = conn.Close()
		}
		return map[string]any{"port": p.Port, "reachable": reachable}, nil, true
	}
	return nil, nil, false
}

func (c catalog) createSharedFolderSpace(ctx context.Context, repo orcarpc.RepoInfo, name string) (orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	name = strings.TrimSpace(name)
	if name == "" {
		return orcarpc.WorktreeInfo{}, rpcError("invalid_argument", "Space name is required")
	}
	if st, err := os.Stat(repo.Path); err != nil || !st.IsDir() {
		return orcarpc.WorktreeInfo{}, rpcError("not_found", "Project directory does not exist or is inaccessible")
	}
	instance, err := orcad.NewUUIDv4()
	if err != nil {
		return orcarpc.WorktreeInfo{}, rpcError("runtime_error", err.Error())
	}
	id := repo.ID + "::" + repo.Path + "::workspace:" + instance
	_, rpcErr := c.worktreeSetMeta(ctx, mustJSON(map[string]string{"worktree": "id:" + id, "displayName": name}))
	if rpcErr != nil {
		return orcarpc.WorktreeInfo{}, rpcErr
	}
	return folderWorktreeRow(repo, c.currentWorkspace(), "", id, false), nil
}

func removeWorktreeMeta(ctx context.Context, store *profile.Store, id string) error {
	_, err := store.MutateDomains(ctx, []string{"worktreeMeta"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		metaMap := make(map[string]json.RawMessage)
		if len(cur["worktreeMeta"]) > 0 {
			_ = json.Unmarshal(cur["worktreeMeta"], &metaMap)
		}
		for k := range metaMap {
			if workspace.WorktreeIDsEqual(k, id) {
				delete(metaMap, k)
			}
		}
		b, err := json.Marshal(metaMap)
		return map[string]json.RawMessage{"worktreeMeta": b}, err
	})
	return err
}

func (c catalog) findLocalRepo(selector string) (orcarpc.RepoInfo, bool) {
	for _, r := range c.currentRepos() {
		if repoMatchesSelector(r, selector) {
			return r, true
		}
	}
	return orcarpc.RepoInfo{}, false
}

// repoMatchesSelector accepts the repo selectors Orca's CLI documents: a bare id,
// path or display name, or one prefixed with `id:`, `path:` or `name:`.
func repoMatchesSelector(r orcarpc.RepoInfo, selector string) bool {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return false
	}
	if v, ok := strings.CutPrefix(sel, "id:"); ok {
		return r.ID == v
	}
	if v, ok := strings.CutPrefix(sel, "path:"); ok {
		return workspace.PathsEqual(r.Path, v)
	}
	if v, ok := strings.CutPrefix(sel, "name:"); ok {
		return r.Label() == v
	}
	return r.ID == sel || workspace.PathsEqual(r.Path, sel) || r.Label() == sel
}

func (c catalog) refuseDirectBotHomeRemoval(ctx context.Context, fid string) *orcarpc.RPCError {
	if c.server == nil || fid == "" {
		return nil
	}
	if bots, err := c.server.readBots(ctx); err == nil {
		for _, b := range bots {
			if strings.TrimPrefix(botString(b, "folderWorkspaceId"), "folder:") == fid {
				return rpcError("invalid_argument", "Cannot delete a bot home folder workspace directly. Delete the bot instead.")
			}
		}
	}
	if groups, err := c.server.loadBotGroups(ctx); err == nil {
		for _, g := range groups {
			if strings.TrimPrefix(g.FolderWorkspace, "folder:") == fid {
				return rpcError("invalid_argument", "Cannot delete a bot group home folder workspace directly. Delete the bot group instead.")
			}
		}
	}
	return nil
}

func (c catalog) removeFolderWorkspaceByID(ctx context.Context, fid string) (any, *orcarpc.RPCError, bool) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before removing folder workspaces"), true
	}
	removed := false
	_, err := store.MutateDomains(ctx, []string{"folderWorkspaces"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var list []map[string]json.RawMessage
		_ = json.Unmarshal(cur["folderWorkspaces"], &list)
		kept := make([]map[string]json.RawMessage, 0, len(list))
		for _, item := range list {
			var curID string
			_ = json.Unmarshal(item["id"], &curID)
			if curID != fid {
				kept = append(kept, item)
			} else {
				removed = true
			}
		}
		enc, mErr := json.Marshal(kept)
		return map[string]json.RawMessage{"folderWorkspaces": enc}, mErr
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error()), true
	}
	var historyErr *orcarpc.RPCError
	if removed {
		historyErr = c.invalidateWorktreeThreads("folder:" + fid)
	}
	return map[string]any{"ok": true, "removed": true}, historyErr, true
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

var _ = sort.Strings
