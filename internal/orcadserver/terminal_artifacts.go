package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/text/unicode/norm"
)

const (
	maxPairedBinaryPreviewBytes = 3 * 1024 * 1024  // 3 MiB raw (~4 MiB base64 JSON frame budget)
	maxLocalBinaryPreviewBytes  = 10 * 1024 * 1024 // 10 MiB local owner
	maxMobileTextReadBytes      = 512 * 1024       // 512 KiB
	maxFileRangeReadBytes       = 512 * 1024       // 512 KiB per chunk
	maxPathExistenceBatch       = 128
	terminalArtifactGrantTTL    = 10 * time.Minute
	maxArtifactDigestBytes      = 10 * 1024 * 1024
)

func previewableBinaryByteLimit(principal *paired.Principal) int64 {
	if principal != nil {
		return maxPairedBinaryPreviewBytes
	}
	return maxLocalBinaryPreviewBytes
}

func imageExtensionMime(ext string) (string, bool) {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	case ".bmp":
		return "image/bmp", true
	case ".ico":
		return "image/x-icon", true
	case ".avif":
		return "image/avif", true
	case ".svg":
		return "image/svg+xml", true
	default:
		return "", false
	}
}

func detectMagicImageMime(header []byte) string {
	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if len(header) >= 3 && header[0] == 0xff && header[1] == 0xd8 && header[2] == 0xff {
		return "image/jpeg"
	}
	if len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a"))) {
		return "image/gif"
	}
	if len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	if len(header) >= 2 && header[0] == 'B' && header[1] == 'M' {
		return "image/bmp"
	}
	if len(header) >= 4 && bytes.Equal(header[:4], []byte{0x00, 0x00, 0x01, 0x00}) {
		return "image/x-icon"
	}
	if len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) {
		brand := string(header[8:12])
		if brand == "avif" || brand == "avis" || brand == "mif1" {
			return "image/avif"
		}
	}
	return ""
}

func looksLikeSVG(header []byte) bool {
	if len(header) == 0 || bytes.IndexByte(header, 0) >= 0 || !utf8.Valid(header) {
		return false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(header), "\uFEFF"))
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "<svg") || (strings.HasPrefix(lower, "<?xml") && strings.Contains(lower, "<svg"))
}

func looksLikePDF(header []byte) bool {
	return len(header) >= 5 && bytes.Equal(header[:5], []byte("%PDF-"))
}

// verifyImageMime validates that `header` carries a genuine image signature (and matches `ext` when present).
func verifyImageMime(nameOrPath string, header []byte, allowExtensionless bool) (string, bool) {
	ext := strings.ToLower(filepath.Ext(nameOrPath))
	if ext == ".svg" {
		if looksLikeSVG(header) {
			return "image/svg+xml", true
		}
		return "", false
	}
	magic := detectMagicImageMime(header)
	if extMime, hasExt := imageExtensionMime(ext); hasExt {
		if magic == "" {
			return "", false
		}
		// Allow e.g. .jpg with JPEG magic or another valid raster magic when browsers rename downloads,
		// but never accept non-image bytes!
		_ = extMime
		return magic, true
	}
	if allowExtensionless && ext == "" && magic != "" {
		return magic, true
	}
	return "", false
}

// classifyPreviewBinary checks whether a file is an image or PDF eligible for base64 preview.
func classifyPreviewBinary(nameOrPath string, header []byte) (mime string, isImage bool, isPreviewableBinary bool) {
	ext := strings.ToLower(filepath.Ext(nameOrPath))
	if ext == ".pdf" && looksLikePDF(header) {
		return "application/pdf", false, true
	}
	if imgMime, ok := verifyImageMime(nameOrPath, header, false); ok {
		return imgMime, true, true
	}
	return "", false, false
}

func classifyOpenedFileKind(rel string, sample []byte, isDiff bool) string {
	ext := strings.ToLower(filepath.Ext(rel))
	if !isDiff {
		if _, isImg := imageExtensionMime(ext); isImg {
			if len(sample) == 0 {
				return "image"
			}
			if _, ok := verifyImageMime(rel, sample, false); ok {
				return "image"
			}
		}
	}
	if ext == ".md" || ext == ".markdown" || ext == ".mdx" {
		return "markdown"
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return "binary"
	}
	return "text"
}

func formatPreviewPayloadFromFile(f *os.File, st fs.FileInfo, nameOrPath string, binaryLimit int64) (map[string]any, *orcarpc.RPCError) {
	var head [512]byte
	nHead, _ := io.ReadFull(f, head[:])
	headSlice := head[:nHead]
	ext := strings.ToLower(filepath.Ext(nameOrPath))

	_, wantsImageExt := imageExtensionMime(ext)
	wantsPDFExt := ext == ".pdf"
	if mime, isImg, ok := classifyPreviewBinary(nameOrPath, headSlice); ok {
		if st.Size() > binaryLimit {
			return nil, rpcError("runtime_error", "file_too_large")
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, fileFailure(err)
		}
		raw, err := io.ReadAll(io.LimitReader(f, binaryLimit+1))
		if err != nil {
			return nil, fileFailure(err)
		}
		if int64(len(raw)) > binaryLimit {
			return nil, rpcError("runtime_error", "file_too_large")
		}
		return map[string]any{
			"content":  base64.StdEncoding.EncodeToString(raw),
			"isBinary": true,
			"isImage":  isImg,
			"mimeType": mime,
		}, nil
	} else if (wantsImageExt || wantsPDFExt) && bytes.IndexByte(headSlice, 0) >= 0 {
		// Corrupted image/PDF binary blob: report binary preview unavailable rather than text.
		return map[string]any{
			"content":  "",
			"isBinary": true,
		}, nil
	}

	// Non-image / text or generic binary path:
	var probe [8192]byte
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fileFailure(err)
	}
	nProbe, _ := io.ReadFull(f, probe[:])
	isBin := bytes.IndexByte(probe[:nProbe], 0) >= 0
	if st.Size() > maxMobileTextReadBytes {
		if isBin {
			return map[string]any{
				"content":  "",
				"isBinary": true,
			}, nil
		}
		return nil, rpcError("runtime_error", "file_too_large")
	}
	if isBin {
		return map[string]any{
			"content":  "",
			"isBinary": true,
		}, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fileFailure(err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxMobileTextReadBytes+1))
	if err != nil {
		return nil, fileFailure(err)
	}
	if len(raw) > maxMobileTextReadBytes {
		return nil, rpcError("runtime_error", "file_too_large")
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return map[string]any{
			"content":  "",
			"isBinary": true,
		}, nil
	}
	return map[string]any{
		"content":  string(raw),
		"isBinary": false,
	}, nil
}

// ---------- Scoped Read-Only Terminal Artifact Grants ----------

type terminalArtifactGrant struct {
	grantID       string
	clientKey     string
	deviceID      string
	worktreeID    string
	canonicalPath string
	readOnly      bool
	size          int64
	mtimeNano     int64
	fullDigest    string
	expiresAt     time.Time
}

type terminalArtifactStore struct {
	mu     sync.Mutex
	grants map[string]*terminalArtifactGrant
}

func newTerminalArtifactStore() *terminalArtifactStore {
	return &terminalArtifactStore{
		grants: make(map[string]*terminalArtifactGrant),
	}
}

func artifactCallerKey(principal *paired.Principal) (clientKey, deviceID string) {
	if principal != nil && strings.TrimSpace(principal.DeviceID) != "" {
		dev := strings.TrimSpace(principal.DeviceID)
		return "device:" + dev, dev
	}
	return "local-owner", ""
}

func (s *runtimeServer) ensureTerminalArtifacts() *terminalArtifactStore {
	s.terminalArtifactsOnce.Do(func() {
		s.terminalArtifacts = newTerminalArtifactStore()
	})
	return s.terminalArtifacts
}

func (st *terminalArtifactStore) sweepExpiredLocked(now time.Time) {
	for id, g := range st.grants {
		if g == nil || now.After(g.expiresAt) {
			delete(st.grants, id)
		}
	}
}

func (st *terminalArtifactStore) revokeActiveDeviceGrants(registry *paired.DeviceRegistry) {
	if st == nil || registry == nil {
		return
	}
	active := registry.ActiveDeviceIDs()
	st.mu.Lock()
	defer st.mu.Unlock()
	for id, g := range st.grants {
		if g != nil && g.deviceID != "" && !active[g.deviceID] {
			delete(st.grants, id)
		}
	}
}

func (st *terminalArtifactStore) hasGrantedParentDir(principal *paired.Principal, dirCanon string) bool {
	if st == nil || dirCanon == "" {
		return false
	}
	clientKey, _ := artifactCallerKey(principal)
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sweepExpiredLocked(now)
	for _, g := range st.grants {
		if g != nil && g.clientKey == clientKey && workspace.PathsEqual(filepath.Dir(g.canonicalPath), dirCanon) {
			return true
		}
	}
	return false
}

func computeFileDigestIfBounded(path string, size int64) (string, bool, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	lst, err := root.Lstat(base)
	if err != nil {
		return "", false, err
	}
	if !lst.Mode().IsRegular() {
		return "", false, errors.New("not a regular file")
	}
	f, err := root.Open(base)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	var probe [8192]byte
	nProbe, _ := io.ReadFull(f, probe[:])
	isBin := bytes.IndexByte(probe[:nProbe], 0) >= 0
	if size > maxArtifactDigestBytes {
		return "", isBin, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", isBin, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxArtifactDigestBytes+1)); err != nil {
		return "", isBin, err
	}
	return hex.EncodeToString(h.Sum(nil)), isBin, nil
}

func (st *terminalArtifactStore) mintReadOnlyGrant(
	principal *paired.Principal,
	worktreeID, canonicalPath string,
	fi fs.FileInfo,
	fullDigest string,
) (string, error) {
	grantID, err := orcad.NewUUIDv4()
	if err != nil {
		return "", err
	}
	clientKey, devID := artifactCallerKey(principal)
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.sweepExpiredLocked(now)
	st.grants[grantID] = &terminalArtifactGrant{
		grantID:       grantID,
		clientKey:     clientKey,
		deviceID:      devID,
		worktreeID:    strings.TrimPrefix(worktreeID, "id:"),
		canonicalPath: canonicalPath,
		readOnly:      true,
		size:          fi.Size(),
		mtimeNano:     fi.ModTime().UnixNano(),
		fullDigest:    fullDigest,
		expiresAt:     now.Add(terminalArtifactGrantTTL),
	}
	return grantID, nil
}

func (st *terminalArtifactStore) validateAndOpen(
	principal *paired.Principal,
	worktreeID, grantID, requestedPath string,
) (*os.Root, *os.File, fs.FileInfo, *terminalArtifactGrant, *orcarpc.RPCError) {
	if st == nil || strings.TrimSpace(grantID) == "" {
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_expired")
	}
	clientKey, _ := artifactCallerKey(principal)
	wtClean := strings.TrimPrefix(strings.TrimSpace(worktreeID), "id:")
	now := time.Now()

	st.mu.Lock()
	g := st.grants[grantID]
	if g == nil || now.After(g.expiresAt) {
		delete(st.grants, grantID)
		st.mu.Unlock()
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_expired")
	}
	if g.clientKey != clientKey || !worktreeKeyMatches(g.worktreeID, wtClean) {
		st.mu.Unlock()
		return nil, nil, nil, nil, rpcError("forbidden", "terminal_file_grant_mismatch")
	}
	grantCopy := *g
	st.mu.Unlock()

	if strings.TrimSpace(requestedPath) == "" {
		return nil, nil, nil, nil, rpcError("forbidden", "terminal_file_grant_mismatch")
	}
	canonReq, err := filepath.EvalSymlinks(requestedPath)
	if err != nil || !workspace.PathsEqual(canonReq, grantCopy.canonicalPath) {
		return nil, nil, nil, nil, rpcError("forbidden", "terminal_file_grant_mismatch")
	}

	parentDir := filepath.Dir(grantCopy.canonicalPath)
	baseName := filepath.Base(grantCopy.canonicalPath)
	root, err := os.OpenRoot(parentDir)
	if err != nil {
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_stale")
	}
	lst, err := root.Lstat(baseName)
	if err != nil || !lst.Mode().IsRegular() {
		_ = root.Close()
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_stale")
	}
	f, err := root.Open(baseName)
	if err != nil {
		_ = root.Close()
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_stale")
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != grantCopy.size || fi.ModTime().UnixNano() != grantCopy.mtimeNano {
		_ = f.Close()
		_ = root.Close()
		return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_stale")
	}
	if grantCopy.fullDigest != "" && fi.Size() <= maxArtifactDigestBytes {
		h := sha256.New()
		if _, err := io.Copy(h, io.LimitReader(f, maxArtifactDigestBytes+1)); err != nil || hex.EncodeToString(h.Sum(nil)) != grantCopy.fullDigest {
			_ = f.Close()
			_ = root.Close()
			return nil, nil, nil, nil, rpcError("runtime_error", "terminal_file_grant_stale")
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			_ = f.Close()
			_ = root.Close()
			return nil, nil, nil, nil, fileFailure(err)
		}
	}

	// Refresh sliding TTL without ever mutating `readOnly`.
	st.mu.Lock()
	if cur := st.grants[grantID]; cur != nil && cur.clientKey == clientKey {
		cur.expiresAt = now.Add(terminalArtifactGrantTTL)
	}
	st.mu.Unlock()

	return root, f, fi, &grantCopy, nil
}

func (s *runtimeServer) dispatchTerminalArtifactRPC(
	ctx context.Context,
	principal *paired.Principal,
	req localrpc.Request,
) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree     string `json:"worktree"`
		GrantID      string `json:"grantId"`
		AbsolutePath string `json:"absolutePath"`
		Offset       int64  `json:"offset"`
		Length       int    `json:"length"`
		Content      string `json:"content"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree, grantId, and absolutePath are required")
	}
	// Verify worktree exists on this execution host first.
	tree, rpcErr := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}
	store := s.ensureTerminalArtifacts()

	if req.Method == "files.writeTerminalArtifact" {
		// Validate grant first so expired/mismatched grants return exact grant errors,
		// and valid out-of-root read-only grants ALWAYS fail closed without touching disk!
		root, f, _, grant, gErr := store.validateAndOpen(principal, tree.ID, p.GrantID, p.AbsolutePath)
		if gErr != nil {
			return nil, gErr
		}
		_ = f.Close()
		_ = root.Close()
		_ = grant
		return nil, rpcError("forbidden", "This terminal artifact is read-only")
	}

	root, f, fi, grant, gErr := store.validateAndOpen(principal, tree.ID, p.GrantID, p.AbsolutePath)
	if gErr != nil {
		return nil, gErr
	}
	defer func() {
		_ = f.Close()
		_ = root.Close()
	}()

	switch req.Method {
	case "files.statTerminalArtifact":
		ms := fi.ModTime().UnixMilli()
		return map[string]any{
			"size":        fi.Size(),
			"isDirectory": false,
			"mtime":       ms,
			"ctime":       ms,
		}, nil

	case "files.readTerminalArtifact":
		var probe [8192]byte
		nProbe, _ := io.ReadFull(f, probe[:])
		if bytes.IndexByte(probe[:nProbe], 0) >= 0 {
			return nil, rpcError("runtime_error", "binary_file")
		}
		if fi.Size() > maxMobileTextReadBytes {
			return nil, rpcError("runtime_error", "file_too_large")
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, fileFailure(err)
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxMobileTextReadBytes+1))
		if err != nil {
			return nil, fileFailure(err)
		}
		if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			return nil, rpcError("runtime_error", "binary_file")
		}
		return map[string]any{
			"worktree":     tree.ID,
			"relativePath": grant.canonicalPath,
			"content":      string(raw),
			"truncated":    false,
			"byteLength":   fi.Size(),
		}, nil

	case "files.readTerminalArtifactPreview":
		return formatPreviewPayloadFromFile(f, fi, grant.canonicalPath, previewableBinaryByteLimit(principal))

	case "files.readTerminalArtifactChunk":
		if p.Offset < 0 || p.Length < 1 || p.Length > maxFileRangeReadBytes {
			return nil, rpcError("invalid_argument", "Invalid file read range")
		}
		if p.Offset > fi.Size() {
			return nil, rpcError("invalid_argument", "File read offset exceeds file size")
		}
		take := min(int64(p.Length), fi.Size()-p.Offset)
		buf := make([]byte, take)
		n, rErr := f.ReadAt(buf, p.Offset)
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			return nil, fileFailure(rErr)
		}
		return map[string]any{
			"contentBase64": base64.StdEncoding.EncodeToString(buf[:n]),
			"bytesRead":     n,
			"eof":           p.Offset+int64(n) >= fi.Size(),
		}, nil
	}
	return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
}

// ---------- `files.resolveTerminalPath` ----------

var (
	reTrailingLineCol  = regexp.MustCompile(`^(.*?):(\d+)(?::(\d+))?:?$`)
	reTrailingParenPos = regexp.MustCompile(`^(.*?)\((\d+)(?:,\s*(\d+))?\)$`)
	reTrailingHashLine = regexp.MustCompile(`^(.*?)#L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?$`)
)

func stripTerminalPathLocationSuffix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := reTrailingHashLine.FindStringSubmatch(s); len(m) >= 2 && m[1] != "" {
		s = m[1]
	}
	if m := reTrailingParenPos.FindStringSubmatch(s); len(m) >= 2 && m[1] != "" {
		s = m[1]
	}
	if m := reTrailingLineCol.FindStringSubmatch(s); len(m) >= 2 && m[1] != "" {
		// Preserve bare Windows drive root like "C:" or URL scheme "file:"
		prefix := m[1]
		if !strings.EqualFold(prefix, "file") && !strings.EqualFold(prefix, "http") && !strings.EqualFold(prefix, "https") {
			s = prefix
		}
	}
	return s
}

func parseTerminalInputPath(raw string) (cleaned string, isFileURI bool, rejected bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, true
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return "", false, true
	}
	if strings.HasPrefix(lower, "file:") {
		// Strip trailing `#L10` or `:10:2` after parsing URL path.
		u, err := url.Parse(s)
		if err != nil || !strings.EqualFold(u.Scheme, "file") {
			return "", true, true
		}
		host := strings.ToLower(u.Hostname())
		if host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return "", true, true
		}
		p := u.Path
		if unesc, uErr := url.PathUnescape(p); uErr == nil {
			p = unesc
		}
		// A local authority can still disguise a network path on Windows.
		if len(p) >= 2 && (p[0] == '/' || p[0] == '\\') && (p[1] == '/' || p[1] == '\\') {
			return "", true, true
		}
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
			p = p[1:]
		}
		p = stripTerminalPathLocationSuffix(p)
		if p == "" {
			return "", true, true
		}
		return filepath.FromSlash(p), true, false
	}

	s = stripTerminalPathLocationSuffix(s)
	if s == "" {
		return "", false, true
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if s == "~" {
				return home, false, false
			}
			return filepath.Join(home, filepath.FromSlash(strings.ReplaceAll(s[2:], `\`, `/`))), false, false
		}
	}
	// Normalize Windows-style backslashes when relative paths arrive from logs or Markdown on POSIX/Windows.
	if !filepath.IsAbs(s) && !(len(s) >= 2 && s[1] == ':') && !strings.HasPrefix(s, `\\`) {
		s = filepath.FromSlash(strings.ReplaceAll(s, `\`, `/`))
	}
	return s, false, false
}

func canonicalExistingRoot(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func pathContainedWithinRoot(canonTarget, canonRoot string, foldUnicode bool) (relSlash string, ok bool) {
	rel, err := filepath.Rel(canonRoot, canonTarget)
	folded := false
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		if !foldUnicode || !filepath.IsAbs(canonTarget) || !filepath.IsAbs(canonRoot) {
			return "", false
		}
		// Compare one root component at a time, without rewriting the target's suffix.
		rel = strings.TrimPrefix(canonTarget, "/")
		prefix := strings.TrimPrefix(canonRoot, "/")
		for prefix != "" {
			var rootPart, targetPart string
			rootPart, prefix, _ = strings.Cut(prefix, "/")
			targetPart, rel, _ = strings.Cut(rel, "/")
			if norm.NFC.String(rootPart) != norm.NFC.String(targetPart) {
				return "", false
			}
		}
		if rel == "" {
			rel = "."
		}
		folded = true
	}
	relSlash = filepath.ToSlash(rel)
	if !fs.ValidPath(relSlash) {
		return "", false
	}
	// Confirm via os.OpenRoot so no intermediate symlink escapes canonRoot.
	root, err := os.OpenRoot(canonRoot)
	if err != nil {
		return "", false
	}
	defer root.Close()
	rooted, err := root.Stat(rel)
	if err != nil {
		return "", false
	}
	if folded {
		// A macOS host can mount filesystems that distinguish the two spellings.
		target, err := os.Stat(canonTarget)
		if err != nil || !os.SameFile(rooted, target) {
			return "", false
		}
	}
	if rel == "." {
		return "", true
	}
	return relSlash, true
}

func (c catalog) resolveAuthenticatedBaseCWD(
	ctx context.Context,
	principal *paired.Principal,
	tree orcarpc.WorktreeInfo,
	terminalHandle, clientCWD string,
	nativeChat *struct {
		TabID     string `json:"tabId"`
		SessionID string `json:"sessionId"`
	},
	localRoots []orcarpc.WorktreeInfo,
) string {
	// 1. Live authenticated terminal handle on this host:
	if h := strings.TrimSpace(terminalHandle); h != "" && c.server != nil && c.server.terminal != nil && c.server.terminal.host != nil {
		if list, err := c.server.terminal.host.ListSessions(ctx); err == nil {
			for _, sess := range list.Sessions {
				if sess.SessionID == h && sess.CWD != nil && strings.TrimSpace(*sess.CWD) != "" {
					if abs, aErr := filepath.Abs(strings.TrimSpace(*sess.CWD)); aErr == nil {
						if st, sErr := os.Stat(abs); sErr == nil && st.IsDir() {
							return abs
						}
					}
				}
			}
		}
	}

	// 2. Live authenticated Native Chat session on this host:
	if nativeChat != nil && strings.TrimSpace(nativeChat.SessionID) != "" && c.server != nil && c.server.agentSessions != nil {
		sid := strings.TrimSpace(nativeChat.SessionID)
		c.server.agentSessions.mu.Lock()
		rec := c.server.agentSessions.sessions[sid]
		var sessWT string
		if rec != nil {
			sessWT = rec.WorktreeID
		}
		c.server.agentSessions.mu.Unlock()
		if sessWT != "" && worktreeKeyMatches(sessWT, tree.ID) {
			return tree.Path
		}
	}

	// 3. Client-supplied CWD is accepted ONLY if it lies inside an authorized local workspace root
	//    or matches the parent directory of an active artifact grant already held by this caller!
	if rawCWD := strings.TrimSpace(clientCWD); rawCWD != "" && filepath.IsAbs(rawCWD) && !strings.HasPrefix(rawCWD, `\\`) {
		if canonCWD, err := filepath.EvalSymlinks(rawCWD); err == nil && !strings.HasPrefix(canonCWD, `\\`) {
			if st, sErr := os.Stat(canonCWD); sErr == nil && st.IsDir() {
				for _, lr := range localRoots {
					canonLR := canonicalExistingRoot(lr.Path)
					if _, inside := pathContainedWithinRoot(canonCWD, canonLR, runtime.GOOS == "darwin"); inside {
						return canonCWD
					}
				}
				if c.server != nil && c.server.ensureTerminalArtifacts().hasGrantedParentDir(principal, canonCWD) {
					return canonCWD
				}
			}
		}
	}

	return tree.Path
}

func (c catalog) dispatchResolveTerminalPath(
	ctx context.Context,
	principal *paired.Principal,
	req localrpc.Request,
) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree          string `json:"worktree"`
		PathText          string `json:"pathText"`
		RawPath           string `json:"rawPath"`
		Terminal          string `json:"terminal"`
		CWD               string `json:"cwd"`
		CrossWorkspace    bool   `json:"crossWorkspace"`
		NativeChatContext *struct {
			TabID     string `json:"tabId"`
			SessionID string `json:"sessionId"`
		} `json:"nativeChatContext"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "worktree and pathText are required")
	}
	rawInput := firstNonempty(p.PathText, p.RawPath)
	if strings.TrimSpace(rawInput) == "" {
		return nil, rpcError("invalid_argument", "pathText is required")
	}
	tree, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}

	parsedPath, _, rejected := parseTerminalInputPath(rawInput)
	if rejected || parsedPath == "" || strings.HasPrefix(parsedPath, `\\`) {
		return map[string]any{"exists": false}, nil
	}

	// Collect registered local execution-host worktrees & folderWorkspaces.
	var localRoots []orcarpc.WorktreeInfo
	localTree := tree.HostKind == "" || tree.HostKind == "local"
	if localTree {
		localRoots = append(localRoots, tree)
	}
	if listed, lErr := c.listWorktrees(ctx, "", 0); lErr == nil {
		for _, w := range listed.Worktrees {
			if w.Path == "" {
				continue
			}
			if w.HostKind != "" && w.HostKind != "local" {
				continue
			}
			localRoots = append(localRoots, w)
		}
	}

	var candidateAbs string
	if filepath.IsAbs(parsedPath) {
		candidateAbs = filepath.Clean(parsedPath)
	} else {
		baseCWD := c.resolveAuthenticatedBaseCWD(ctx, principal, tree, p.Terminal, p.CWD, p.NativeChatContext, localRoots)
		candidateAbs = filepath.Join(baseCWD, parsedPath)
	}

	canonTarget, err := filepath.EvalSymlinks(candidateAbs)
	if err != nil || strings.HasPrefix(canonTarget, `\\`) {
		return map[string]any{"exists": false}, nil
	}
	st, err := os.Stat(canonTarget)
	if err != nil {
		return map[string]any{"exists": false}, nil
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		// Refuse FIFOs, sockets, and device nodes.
		return map[string]any{"exists": false}, nil
	}

	// 1. Check containment inside the primary requested worktree:
	canonTree := canonicalExistingRoot(tree.Path)
	if relSlash, inside := pathContainedWithinRoot(canonTarget, canonTree, localTree && runtime.GOOS == "darwin"); inside {
		ownerTree := tree
		ownerRel := relSlash
		// If directory & crossWorkspace, check whether canonTarget is the root of a nested registered workspace.
		if st.IsDir() && p.CrossWorkspace && relSlash != "" {
			for _, w := range localRoots {
				if rel, inside := pathContainedWithinRoot(canonTarget, canonicalExistingRoot(w.Path), runtime.GOOS == "darwin"); inside && rel == "" {
					ownerTree = w
					ownerRel = ""
					break
				}
			}
		}
		res := map[string]any{
			"worktree":     ownerTree.ID,
			"relativePath": ownerRel,
			"absolutePath": canonTarget,
			"exists":       true,
			"isDirectory":  st.IsDir(),
		}
		if !st.IsDir() {
			res["openTarget"] = map[string]any{
				"kind":         "worktree-file",
				"provider":     "local",
				"relativePath": ownerRel,
				"absolutePath": canonTarget,
			}
		}
		return res, nil
	}

	// 2. Check sibling registered local worktrees when `crossWorkspace == true`:
	if p.CrossWorkspace {
		var bestTree *orcarpc.WorktreeInfo
		var bestRel string
		bestRootLen := -1
		for i := range localRoots {
			w := localRoots[i]
			canonRoot := canonicalExistingRoot(w.Path)
			if relSlash, inside := pathContainedWithinRoot(canonTarget, canonRoot, runtime.GOOS == "darwin"); inside {
				if len(canonRoot) > bestRootLen {
					wCopy := w
					bestTree = &wCopy
					bestRel = relSlash
					bestRootLen = len(canonRoot)
				}
			}
		}
		if bestTree != nil {
			res := map[string]any{
				"worktree":     bestTree.ID,
				"relativePath": bestRel,
				"absolutePath": canonTarget,
				"exists":       true,
				"isDirectory":  st.IsDir(),
			}
			if !st.IsDir() {
				res["openTarget"] = map[string]any{
					"kind":         "worktree-file",
					"provider":     "local",
					"relativePath": bestRel,
					"absolutePath": canonTarget,
				}
			}
			return res, nil
		}
	}

	// 3. Outside all registered workspaces: mint a device/worktree-scoped READ-ONLY grant for regular files.
	if st.IsDir() {
		return map[string]any{
			"worktree":     tree.ID,
			"relativePath": nil,
			"absolutePath": canonTarget,
			"exists":       true,
			"isDirectory":  true,
		}, nil
	}
	if c.server == nil {
		return map[string]any{"exists": false}, nil
	}
	digest, isBin, dErr := computeFileDigestIfBounded(canonTarget, st.Size())
	if dErr != nil {
		return map[string]any{"exists": false}, nil
	}
	grantID, gErr := c.server.ensureTerminalArtifacts().mintReadOnlyGrant(principal, tree.ID, canonTarget, st, digest)
	if gErr != nil {
		return map[string]any{"exists": false}, nil
	}
	openTarget := map[string]any{
		"kind":         "absolute-file",
		"provider":     "local",
		"absolutePath": canonTarget,
		"grantId":      grantID,
		"readOnly":     true,
		"byteLength":   st.Size(),
	}
	if isBin {
		openTarget["binary"] = true
	}
	return map[string]any{
		"worktree":     tree.ID,
		"relativePath": nil,
		"absolutePath": canonTarget,
		"exists":       true,
		"isDirectory":  false,
		"openTarget":   openTarget,
	}, nil
}
