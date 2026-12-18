// Package orcahelpers provisions the independently released Orca components.
package orcahelpers

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
)

const (
	feed              = "https://api.github.com/repos/dacsang97/gorca-helpers/releases"
	releaseBase       = "https://github.com/dacsang97/gorca-helpers/releases/download/"
	legacyFeed        = "https://api.github.com/repos/dacsang97/orca/releases"
	legacyReleaseBase = "https://github.com/dacsang97/orca/releases/download/"
	maxArchive        = 64 << 20
	maxExtract        = 128 << 20
	maxEntries        = 4096
	maxReceipt        = 1 << 20
	protocol          = "pty-bridge-v1"
)

var releaseTag = regexp.MustCompile(`^(orcad-v[0-9]+\.[0-9]+\.[0-9]+-gorca\.[0-9]+|web-shell-v[0-9]+\.[0-9]+\.[0-9]+.*)$`)

type Manager struct {
	dir    string
	client *http.Client
}

type Set struct {
	Version, PtyHost, Sidecar, WebRoot string
}

type asset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
}

type release struct {
	Tag        string  `json:"tag_name"`
	Prerelease bool    `json:"prerelease"`
	Draft      bool    `json:"draft"`
	Assets     []asset `json:"assets"`
}

type receipt struct {
	Version string            `json:"version"`
	Dir     string            `json:"directory"`
	Files   map[string]string `json:"files"`
}

func New() (*Manager, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" {
			return errors.New("refused helper download redirect")
		}
		switch req.URL.Hostname() {
		case "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
		return errors.New("refused helper download redirect outside GitHub")
	}}
	return &Manager{dir: filepath.Join(base, "GOrca", "orca-helpers", protocol, runtime.GOOS+"-"+runtime.GOARCH), client: client}, nil
}

func needLegacyRustHelpers() bool {
	return os.Getenv("GORCA_LEGACY_PTY_BRIDGE") == "1" || os.Getenv("GORCA_LEGACY_WATCHER") == "1"
}

func executableNames() (string, string) {
	if runtime.GOOS == "windows" {
		return "orca-terminal-host.exe", "orca-sidecar.exe"
	}
	return "orca-terminal-host", "orca-sidecar"
}

func (m *Manager) Current() (Set, error) {
	r, err := m.readReceipt("active.json")
	if err != nil {
		return Set{}, err
	}
	return m.verifyReceipt(r)
}

func validGeneration(dir string) bool {
	return filepath.Base(dir) == dir && strings.HasPrefix(dir, "set-")
}

func (m *Manager) readReceipt(file string) (receipt, error) {
	name, _, err := orcad.LstatRegularNoSymlink(m.dir, file)
	if err != nil {
		return receipt{}, err
	}
	raw, err := readSmall(name, maxReceipt)
	if err != nil {
		return receipt{}, err
	}
	var r receipt
	if json.Unmarshal(raw, &r) != nil || !releaseTag.MatchString(r.Version) || !validGeneration(r.Dir) {
		return receipt{}, errors.New("invalid installed helper receipt")
	}
	return r, nil
}

func (m *Manager) verifyReceipt(r receipt) (Set, error) {
	root := filepath.Join(m.dir, r.Dir)
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return Set{}, errors.New("installed helper directory missing or invalid")
	}
	required := []string{"mobile-web/manifest.json"}
	if r.Files["rust-helpers-manifest.json"] != "" || needLegacyRustHelpers() {
		pty, sidecar := executableNames()
		required = append(required, pty, sidecar)
	}
	for _, name := range required {
		if !validDigest(r.Files[name]) {
			return Set{}, fmt.Errorf("installed helper receipt is missing %s", name)
		}
	}
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || !validDigest(r.Files[filepath.ToSlash(rel)]) {
			return fmt.Errorf("unexpected file in helper installation: %s", rel)
		}
		return nil
	}); err != nil {
		return Set{}, err
	}
	for rel, want := range r.Files {
		p, _, err := orcad.LstatRegularNoSymlink(root, rel)
		if err != nil {
			return Set{}, err
		}
		got, err := checksum(p)
		if err != nil || got != want {
			return Set{}, fmt.Errorf("installed helper checksum mismatch: %s", rel)
		}
	}
	return paths(root, r.Version, r.Files), nil
}

// Preflight verifies the inventory and that the generation can launch its PTY bridge.
// An empty generation selects the active receipt.
func (m *Manager) Preflight(ctx context.Context, generation string) (Set, error) {
	r, err := m.generationReceipt(generation)
	if err != nil {
		return Set{}, err
	}
	set, err := m.verifyReceipt(r)
	if err != nil {
		return Set{}, err
	}
	if err := validateHelperSet(ctx, set, r.Files); err != nil {
		return Set{}, err
	}
	return set, nil
}

func (m *Manager) generationReceipt(generation string) (receipt, error) {
	r, err := m.readReceipt("active.json")
	if generation == "" || (err == nil && r.Dir == generation) {
		return r, err
	}
	if !validGeneration(generation) {
		return receipt{}, errors.New("invalid helper generation")
	}
	r, err = m.readReceipt(generation + ".json")
	if err == nil && r.Dir != generation {
		return receipt{}, errors.New("helper generation receipt mismatch")
	}
	return r, err
}

// Restore switches back only if the failed candidate still owns the active receipt.
func (m *Manager) Restore(candidate, previous string) (Set, error) {
	if candidate == "" || previous == "" || candidate == previous {
		return Set{}, errors.New("invalid helper rollback generations")
	}
	lock, err := orcad.AcquireOrcadInstanceLock(m.dir, "orca-helpers")
	if err != nil {
		return Set{}, fmt.Errorf("lock helper rollback: %w", err)
	}
	defer lock.Close()
	active, err := m.readReceipt("active.json")
	if err != nil {
		return Set{}, err
	}
	if active.Dir != candidate {
		return Set{}, errors.New("active helper generation changed; refusing rollback")
	}
	r, err := m.generationReceipt(previous)
	if err != nil {
		return Set{}, err
	}
	set, err := m.verifyReceipt(r)
	if err != nil {
		return Set{}, err
	}
	if err := m.writeReceipt("active.json", r); err != nil {
		return Set{}, err
	}
	return set, nil
}

func (m *Manager) writeReceipt(file string, r receipt) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(raw) > maxReceipt {
		return errors.New("helper file inventory exceeds receipt limit")
	}
	return orcad.WritePrivateFileAtomic(filepath.Join(m.dir, file), raw)
}

func paths(dir, version string, files map[string]string) Set {
	set := Set{Version: version, WebRoot: filepath.Join(dir, "mobile-web")}
	pty, sidecar := executableNames()
	if validDigest(files[pty]) {
		set.PtyHost = filepath.Join(dir, pty)
	}
	if validDigest(files[sidecar]) {
		set.Sidecar = filepath.Join(dir, sidecar)
	}
	return set
}

func (m *Manager) Check(ctx context.Context) (string, error) {
	r, _, err := m.latest(ctx)
	if err != nil {
		return "", err
	}
	return r.Tag, nil
}

// ForDesktopLaunch never waits for the optional Web Shell download. Native
// PTYs and file watching live in Orcad itself. Legacy deployments, however,
// cannot start until their external executables have been verified.
func (m *Manager) ForDesktopLaunch(ctx context.Context) (Set, error) {
	if needLegacyRustHelpers() {
		return m.Ensure(ctx)
	}
	set, err := m.Current()
	if err != nil {
		// Never pass an unverified path to Orcad. The desktop provisions
		// missing or damaged assets separately after it has connected.
		return Set{}, nil
	}
	return set, nil
}

func (m *Manager) Ensure(ctx context.Context) (Set, error) {
	if set, err := m.Current(); err == nil {
		return set, nil
	}
	return m.Install(ctx, false)
}

func (m *Manager) Install(ctx context.Context, force bool) (Set, error) {
	if err := orcad.EnsurePrivateDir(m.dir); err != nil {
		return Set{}, err
	}
	lock, err := orcad.AcquireOrcadInstanceLock(m.dir, "orca-helpers")
	if err != nil {
		return Set{}, fmt.Errorf("lock helper installation: %w", err)
	}
	defer lock.Close()
	r, assets, err := m.latest(ctx)
	if err != nil {
		return Set{}, err
	}
	if !force {
		if set, err := m.Current(); err == nil && set.Version == r.Tag {
			return set, nil
		}
	}
	staging, err := os.MkdirTemp(m.dir, "set-")
	if err != nil {
		return Set{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := orcad.EnsurePrivateDir(staging); err != nil {
		return Set{}, err
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		return Set{}, err
	}
	defer root.Close()
	files := make(map[string]string)
	for _, a := range assets {
		if err := m.extract(ctx, root, a, a.Name == "orcad-mobile-web.tar.gz", files); err != nil {
			return Set{}, fmt.Errorf("install %s: %w", a.Name, err)
		}
	}
	set := paths(staging, r.Tag, files)
	if err := validateHelperSet(ctx, set, files); err != nil {
		return Set{}, err
	}
	// Older installs stored only the active receipt. Retain it before replacing
	// that pointer so a daemon still using this generation can roll back.
	if previous, err := m.readReceipt("active.json"); err == nil {
		if err := m.writeReceipt(previous.Dir+".json", previous); err != nil {
			return Set{}, err
		}
	}
	rInstalled := receipt{Version: r.Tag, Dir: filepath.Base(staging), Files: files}
	if err := m.writeReceipt(rInstalled.Dir+".json", rInstalled); err != nil {
		return Set{}, err
	}
	if err := m.writeReceipt("active.json", rInstalled); err != nil {
		_ = os.Remove(filepath.Join(m.dir, rInstalled.Dir+".json"))
		return Set{}, err
	}
	keep = true
	return set, nil
}

func (m *Manager) latest(ctx context.Context) (release, []asset, error) {
	var r release
	native := ""
	activeFeed, activeBase := feed, releaseBase
	if needLegacyRustHelpers() {
		activeFeed, activeBase = legacyFeed, legacyReleaseBase
		switch runtime.GOOS + "/" + runtime.GOARCH {
		case "windows/amd64":
			native = "orcad-rust-helpers-windows-amd64.zip"
		case "darwin/arm64":
			native = "orcad-rust-helpers-darwin-arm64.tar.gz"
		default:
			return r, nil, errors.New("legacy Rust helpers are available for macOS Apple Silicon and Windows x64")
		}
	}
	for page := 1; page <= 4; page++ {
		resp, err := m.get(ctx, fmt.Sprintf("%s?per_page=25&page=%d", activeFeed, page))
		if err != nil {
			return r, nil, err
		}
		const maxFeed = 4 << 20
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxFeed+1))
		_ = resp.Body.Close()
		var releases []release
		if readErr != nil || len(raw) > maxFeed || json.Unmarshal(raw, &releases) != nil {
			return r, nil, errors.New("invalid Orca Web Shell release metadata")
		}
		for _, candidate := range releases {
			if assets := helperAssets(candidate, native, activeBase); assets != nil {
				return candidate, assets, nil
			}
		}
		if len(releases) < 25 {
			break
		}
	}
	return r, nil, errors.New("no stable release publishes a verified Orca Web Shell bundle")
}

func helperAssets(r release, native, baseURL string) []asset {
	if r.Draft || r.Prerelease || !releaseTag.MatchString(r.Tag) {
		return nil
	}
	want := []string{"orcad-mobile-web.tar.gz"}
	if native != "" {
		want = []string{native, "orcad-mobile-web.tar.gz"}
	}
	var assets []asset
	for _, name := range want {
		var found asset
		for _, a := range r.Assets {
			if a.Name != name {
				continue
			}
			if found.Name != "" {
				return nil
			}
			found = a
		}
		if found.Size <= 0 || found.Size > maxArchive || found.URL != baseURL+r.Tag+"/"+name || !strings.HasPrefix(found.Digest, "sha256:") || !validDigest(strings.TrimPrefix(found.Digest, "sha256:")) {
			return nil
		}
		assets = append(assets, found)
	}
	return assets
}

func (m *Manager) get(ctx context.Context, location string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("Orca helper download returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (m *Manager) extract(ctx context.Context, root *os.Root, a asset, web bool, files map[string]string) error {
	resp, err := m.get(ctx, a.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.CreateTemp(m.dir, "archive-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, a.Size+1))
	if err != nil {
		return err
	}
	if n != a.Size || "sha256:"+hex.EncodeToString(h.Sum(nil)) != a.Digest {
		return errors.New("release archive size or SHA-256 mismatch")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return unpack(root, f, n, strings.HasSuffix(a.Name, ".zip"), web, files)
}

func unpack(root *os.Root, f *os.File, size int64, isZip, web bool, files map[string]string) error {
	var count int
	var total int64
	pty, sidecar := executableNames()
	write := func(name string, mode os.FileMode, size int64, r io.Reader) error {
		count++
		name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
		if count > maxEntries || size < 0 || size > maxExtract-total || !filepath.IsLocal(filepath.FromSlash(name)) || path.Clean(name) != name || strings.ContainsAny(name, `\:`) {
			return fmt.Errorf("unsafe helper archive entry %q", name)
		}
		if web {
			if name != "mobile-web" && !strings.HasPrefix(name, "mobile-web/") {
				return fmt.Errorf("unexpected mobile web path %q", name)
			}
		} else if name != pty && name != sidecar && name != "rust-helpers-manifest.json" {
			return fmt.Errorf("unexpected Rust helper path %q", name)
		}
		if mode.IsDir() && web {
			return root.MkdirAll(name, 0o700)
		}
		if !mode.IsRegular() {
			return fmt.Errorf("unsupported archive entry %q", name)
		}
		if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
			return err
		}
		perm := os.FileMode(0o600)
		if !web && name != "rust-helpers-manifest.json" {
			perm = 0o700
		}
		out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(r, size+1))
		closeErr := out.Close()
		if n != size || copyErr != nil || closeErr != nil {
			return fmt.Errorf("could not extract %s: %w", name, errors.Join(copyErr, closeErr, io.ErrUnexpectedEOF))
		}
		total += n
		files[name] = hex.EncodeToString(h.Sum(nil))
		return nil
	}
	if isZip {
		zr, err := zip.NewReader(f, size)
		if err != nil {
			return err
		}
		for _, entry := range zr.File {
			if entry.UncompressedSize64 > maxExtract {
				return errors.New("oversized helper ZIP entry")
			}
			r, err := entry.Open()
			if err != nil {
				return err
			}
			err = write(entry.Name, entry.Mode(), int64(entry.UncompressedSize64), r)
			r.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := write(header.Name, header.FileInfo().Mode(), header.Size, tr); err != nil {
			return err
		}
	}
}

func validateHelperSet(ctx context.Context, set Set, files map[string]string) error {
	if err := validateMobileManifest(set.WebRoot, files); err != nil {
		return err
	}
	// Web Shell-only releases omit Rust binaries; only validate Rust helpers when present.
	if files["rust-helpers-manifest.json"] == "" {
		return nil
	}
	pty, sidecar := executableNames()
	var rust struct {
		Platform   string `json:"platform"`
		Protocol   string `json:"protocol"`
		PtySHA     string `json:"orcaTerminalHostSha256"`
		SidecarSHA string `json:"orcaSidecarSha256"`
	}
	raw, err := readSmall(filepath.Join(filepath.Dir(set.PtyHost), "rust-helpers-manifest.json"), 1<<20)
	if err != nil || json.Unmarshal(raw, &rust) != nil || rust.Platform != runtime.GOOS+"-"+runtime.GOARCH || rust.Protocol != protocol || !validDigest(rust.PtySHA) || rust.PtySHA != files[pty] || !validDigest(rust.SidecarSHA) || rust.SidecarSHA != files[sidecar] {
		return errors.New("incompatible Rust helper platform, protocol or manifest")
	}
	for _, binary := range []string{set.PtyHost, set.Sidecar} {
		if err := orcad.VerifyHelperExecutable(binary); err != nil {
			return err
		}
	}
	bridge, _, err := ptyhost.StartBridge(ctx, set.PtyHost, filepath.Dir(set.PtyHost), nil, nil)
	if err != nil {
		return fmt.Errorf("incompatible terminal helper: %w", err)
	}
	return bridge.Close()
}

func validateMobileManifest(root string, files map[string]string) error {
	type webAsset struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Bytes  int64  `json:"byteLength"`
		Brotli *int64 `json:"brotliByteLength"`
	}
	var manifest struct {
		Schema   int        `json:"schemaVersion"`
		BuildID  string     `json:"buildId"`
		Assets   []webAsset `json:"assets"`
		Catalogs []webAsset `json:"catalogs"`
	}
	raw, err := readSmall(filepath.Join(root, "manifest.json"), 8<<20)
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.Schema != 1 || manifest.BuildID == "" || len(manifest.Assets) == 0 {
		return errors.New("incompatible mobile web bundle manifest")
	}
	remaining := int64(maxExtract)
	seen := make(map[string]bool)
	for _, entries := range [][]webAsset{manifest.Assets, manifest.Catalogs} {
		for _, a := range entries {
			if a.Path == "" || path.Clean(a.Path) != a.Path || !filepath.IsLocal(filepath.FromSlash(a.Path)) || seen[a.Path] || a.Bytes < 0 || a.Bytes > remaining || !validDigest(a.SHA256) {
				return fmt.Errorf("invalid mobile web asset %q", a.Path)
			}
			seen[a.Path] = true
			remaining -= a.Bytes
			name := filepath.Join(root, filepath.FromSlash(a.Path))
			key := "mobile-web/" + a.Path
			if digest, exists := files[key]; exists {
				if st, err := os.Stat(name); err != nil || st.Size() != a.Bytes || digest != a.SHA256 {
					return fmt.Errorf("mobile web asset %q failed verification", a.Path)
				}
				continue
			}
			if a.Brotli == nil || files[key+".br"] == "" {
				return fmt.Errorf("mobile web asset %q is missing", a.Path)
			}
			f, err := os.Open(name + ".br")
			if err != nil {
				return err
			}
			h := sha256.New()
			st, statErr := f.Stat()
			n, err := io.Copy(h, io.LimitReader(brotli.NewReader(f), a.Bytes+1))
			_ = f.Close()
			if statErr != nil || st.Size() != *a.Brotli || err != nil || n != a.Bytes || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
				return fmt.Errorf("compressed mobile web asset %q failed verification", a.Path)
			}
		}
	}
	return nil
}

func validDigest(d string) bool {
	if len(d) != sha256.Size*2 || strings.ToLower(d) != d {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil
}

func readSmall(name string, limit int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("oversized helper metadata")
	}
	return b, err
}

func checksum(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxExtract+1))
	if err == nil && n > maxExtract {
		err = errors.New("oversized helper file")
	}
	return hex.EncodeToString(h.Sum(nil)), err
}
