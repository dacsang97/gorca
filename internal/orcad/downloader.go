package orcad

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultReleaseRepo = "dacsang97/orca"
	DefaultReleaseTag  = "orcad-v1.4.214-gorca.1"
)

type DownloadOptions struct {
	CacheDir   string
	Repo       string // default: GORCA_ORCAD_RELEASE_REPO or "dacsang97/orca"
	Tag        string // default: GORCA_ORCAD_RELEASE_TAG or "latest"
	BaseURL    string // optional override (mirrors / tests)
	GOOS       string // default: runtime.GOOS
	GOARCH     string // default: runtime.GOARCH
	HTTPClient *http.Client
	Logger     func(format string, args ...any)
}

func PlatformAssetName(goos, goarch string) (string, error) {
	platform := goos + "-" + goarch
	switch platform {
	case "darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64":
		return "orcad-" + platform + ".tar.gz", nil
	case "windows-amd64", "windows-arm64":
		return "orcad-" + platform + ".zip", nil
	default:
		return "", fmt.Errorf("orcad: unsupported release platform %s", platform)
	}
}

func EffectiveReleaseTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		tag = strings.TrimSpace(os.Getenv("GORCA_ORCAD_RELEASE_TAG"))
	}
	if tag == "" {
		tag = DefaultReleaseTag
	}
	return tag
}

func CachedPlatformDir(cacheDir, tag, goos, goarch string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return filepath.Join(cacheDir, EffectiveReleaseTag(tag), goos+"-"+goarch)
}

func ReleaseBaseURL(repo, tag string) string {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = strings.TrimSpace(os.Getenv("GORCA_ORCAD_RELEASE_REPO"))
	}
	if repo == "" {
		repo = DefaultReleaseRepo
	}
	tag = EffectiveReleaseTag(tag)
	if tag == "latest" {
		return "https://github.com/" + repo + "/releases/latest/download"
	}
	return "https://github.com/" + repo + "/releases/download/" + tag
}

// DownloadOrcad fetches the prebuilt standalone orcad + pinned Node archive from GitHub Releases,
// verifies its SHA-256 against SHA256SUMS.txt, and atomically extracts it into CacheDir/<goos>-<goarch>.
func DownloadOrcad(ctx context.Context, opts DownloadOptions) (BundledOrcadPaths, error) {
	if opts.CacheDir == "" {
		return BundledOrcadPaths{}, errors.New("orcad: download CacheDir is required")
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if opts.Logger == nil {
		opts.Logger = func(string, ...any) {}
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}

	assetName, err := PlatformAssetName(goos, goarch)
	if err != nil {
		return BundledOrcadPaths{}, err
	}
	baseURL := strings.TrimRight(opts.BaseURL, "/")
	if baseURL == "" {
		baseURL = ReleaseBaseURL(opts.Repo, opts.Tag)
	}

	targetDir := CachedPlatformDir(opts.CacheDir, opts.Tag, goos, goarch)
	tagDir := filepath.Dir(targetDir)
	// Reuse existing verified extraction if already present.
	if existing, err := ResolveBundledOrcad(targetDir); err == nil && existing.Bundled {
		return existing, nil
	}

	if err := EnsurePrivateDir(tagDir); err != nil {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: prepare cache dir: %w", err)
	}

	// 1. Download and parse SHA256SUMS.txt
	sumsURL := baseURL + "/SHA256SUMS.txt"
	opts.Logger("orcad: fetching checksums from %s", sumsURL)
	expectedHash, err := fetchExpectedSHA256(ctx, client, sumsURL, assetName)
	if err != nil {
		return BundledOrcadPaths{}, err
	}

	// 2. Download archive to temp file while streaming SHA-256
	assetURL := baseURL + "/" + assetName
	opts.Logger("orcad: downloading %s", assetURL)
	tmpFile, err := os.CreateTemp(tagDir, "orcad-dl-*")
	if err != nil {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: create temp archive: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	actualHash, err := downloadToFileWithSHA256(ctx, client, assetURL, tmpFile)
	_ = tmpFile.Close()
	if err != nil {
		return BundledOrcadPaths{}, err
	}
	if !strings.EqualFold(actualHash, expectedHash) {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: SHA-256 mismatch for %s (got %s, want %s)", assetName, actualHash, expectedHash)
	}
	opts.Logger("orcad: verified SHA-256 (%s) for %s", actualHash[:12], assetName)

	// 3. Extract into staging directory with path traversal protection
	stageDir, err := os.MkdirTemp(tagDir, "orcad-stage-*")
	if err != nil {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: create stage dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	if strings.HasSuffix(assetName, ".tar.gz") {
		if err := extractTarGzSafe(tmpPath, stageDir); err != nil {
			return BundledOrcadPaths{}, fmt.Errorf("orcad: extract %s: %w", assetName, err)
		}
	} else if strings.HasSuffix(assetName, ".zip") {
		if err := extractZipSafe(tmpPath, stageDir); err != nil {
			return BundledOrcadPaths{}, fmt.Errorf("orcad: extract %s: %w", assetName, err)
		}
	} else {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: unsupported archive extension: %s", assetName)
	}

	// Verify staged contents contain orcad/orcad.js and pinned node runtime.
	if _, err := ResolveBundledOrcad(stageDir); err != nil {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: downloaded archive invalid: %w", err)
	}

	// 4. Atomically swap staging dir into targetDir
	_ = os.RemoveAll(targetDir)
	if err := os.Rename(stageDir, targetDir); err != nil {
		return BundledOrcadPaths{}, fmt.Errorf("orcad: install extracted runtime: %w", err)
	}

	return ResolveBundledOrcad(targetDir)
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, sumsURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gorca-orcad-downloader/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("orcad: fetch SHA256SUMS.txt: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("orcad: fetch SHA256SUMS.txt HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		if name == assetName && len(hash) == 64 {
			return strings.ToLower(hash), nil
		}
	}
	return "", fmt.Errorf("orcad: SHA256SUMS.txt has no entry for %s", assetName)
}

func downloadToFileWithSHA256(ctx context.Context, client *http.Client, url string, dst *os.File) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gorca-orcad-downloader/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("orcad: download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("orcad: download %s HTTP %d", url, resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), resp.Body); err != nil {
		return "", fmt.Errorf("orcad: stream download: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func safeExtractPath(destDir, entryName string) (string, error) {
	clean := filepath.Clean(strings.ReplaceAll(entryName, "\\", "/"))
	if clean == "." || clean == "" {
		return destDir, nil
	}
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || strings.Contains(clean, string(os.PathSeparator)+"..") {
		return "", fmt.Errorf("unsafe archive path %q", entryName)
	}
	target := filepath.Join(destDir, clean)
	rel, err := filepath.Rel(destDir, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("archive path escapes root: %q", entryName)
	}
	return target, nil
}

func extractTarGzSafe(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeExtractPath(destDir, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o755
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) {
				return fmt.Errorf("unsafe absolute symlink %q -> %q", hdr.Name, hdr.Linkname)
			}
			resolved := filepath.Join(filepath.Dir(target), hdr.Linkname)
			rel, rerr := filepath.Rel(destDir, resolved)
			if rerr != nil || strings.HasPrefix(rel, "..") {
				return fmt.Errorf("symlink escapes root: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func extractZipSafe(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	for _, f := range zr.File {
		target, err := safeExtractPath(destDir, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode() & 0o755
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cerr := io.Copy(out, rc)
		_ = rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
	}
	return nil
}
