package orcad

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newMockClient(routes map[string][]byte) (*http.Client, *int) {
	hits := 0
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits++
			body, ok := routes[r.URL.Path]
			if !ok {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("not found")),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}, &hits
}

func buildTestTarGz(t *testing.T, files map[string]struct {
	body string
	mode int64
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, f := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     f.mode,
			Size:     int64(len(f.body)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestDownloadOrcadTarGzAndZipVerifySHA256(t *testing.T) {
	tarBytes := buildTestTarGz(t, map[string]struct {
		body string
		mode int64
	}{
		"orcad/orcad.js":                   {body: "// orcad\n", mode: 0o644},
		"orcad/.runtime-node":              {body: "abc123\n", mode: 0o644},
		"runtimes/node-abc123/bin/node":    {body: "#!/bin/sh\n", mode: 0o755},
	})
	zipBytes := buildTestZip(t, map[string]string{
		"orcad/orcad.js":                "// orcad win\n",
		"orcad/.runtime-node":           "def456\n",
		"runtimes/node-def456/node.exe": "MZ",
	})

	sums := fmt.Sprintf("%s  orcad-darwin-arm64.tar.gz\n%s  orcad-windows-amd64.zip\n", sha256Hex(tarBytes), sha256Hex(zipBytes))
	client, hits := newMockClient(map[string][]byte{
		"/SHA256SUMS.txt":            []byte(sums),
		"/orcad-darwin-arm64.tar.gz": tarBytes,
		"/orcad-windows-amd64.zip":   zipBytes,
	})

	cacheDir := t.TempDir()
	// 1. macOS tar.gz download + verify
	gotMac, err := DownloadOrcad(context.Background(), DownloadOptions{
		CacheDir:   cacheDir,
		BaseURL:    "https://example.invalid",
		GOOS:       "darwin",
		GOARCH:     "arm64",
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("DownloadOrcad darwin-arm64 failed: %v", err)
	}
	if !gotMac.Bundled || !strings.HasSuffix(gotMac.OrcadJS, filepath.Join("orcad", "orcad.js")) {
		t.Fatalf("unexpected darwin paths: %+v", gotMac)
	}
	if info, err := os.Stat(gotMac.NodeBinary); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("expected executable bit on extracted node binary, err=%v mode=%v", err, info)
	}

	// Second call hits cache with zero extra HTTP calls.
	hitsBefore := *hits
	if _, err := DownloadOrcad(context.Background(), DownloadOptions{
		CacheDir:   cacheDir,
		BaseURL:    "https://example.invalid",
		GOOS:       "darwin",
		GOARCH:     "arm64",
		HTTPClient: client,
	}); err != nil {
		t.Fatalf("cached DownloadOrcad failed: %v", err)
	}
	if *hits != hitsBefore {
		t.Fatalf("expected cache hit without HTTP calls; got %d new hits", *hits-hitsBefore)
	}

	// 2. Windows zip download + verify
	gotWin, err := DownloadOrcad(context.Background(), DownloadOptions{
		CacheDir:   cacheDir,
		BaseURL:    "https://example.invalid",
		GOOS:       "windows",
		GOARCH:     "amd64",
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("DownloadOrcad windows-amd64 failed: %v", err)
	}
	if !strings.HasSuffix(gotWin.OrcadJS, filepath.Join("orcad", "orcad.js")) {
		t.Fatalf("unexpected windows paths: %+v", gotWin)
	}
}

func TestDownloadOrcadRejectsTamperedSHA256AndZipSlip(t *testing.T) {
	// 1. Tampered SHA-256
	badClient, _ := newMockClient(map[string][]byte{
		"/SHA256SUMS.txt":            []byte(strings.Repeat("0", 64) + "  orcad-darwin-arm64.tar.gz\n"),
		"/orcad-darwin-arm64.tar.gz": []byte("tampered-payload"),
	})

	if _, err := DownloadOrcad(context.Background(), DownloadOptions{
		CacheDir:   t.TempDir(),
		BaseURL:    "https://example.invalid",
		GOOS:       "darwin",
		GOARCH:     "arm64",
		HTTPClient: badClient,
	}); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}

	// 2. Zip-slip path traversal
	evilTar := buildTestTarGz(t, map[string]struct {
		body string
		mode int64
	}{
		"../../evil.txt": {body: "pwned", mode: 0o644},
	})
	evilClient, _ := newMockClient(map[string][]byte{
		"/SHA256SUMS.txt":            []byte(sha256Hex(evilTar) + "  orcad-darwin-arm64.tar.gz\n"),
		"/orcad-darwin-arm64.tar.gz": evilTar,
	})

	if _, err := DownloadOrcad(context.Background(), DownloadOptions{
		CacheDir:   t.TempDir(),
		BaseURL:    "https://example.invalid",
		GOOS:       "darwin",
		GOARCH:     "arm64",
		HTTPClient: evilClient,
	}); err == nil || !strings.Contains(err.Error(), "unsafe archive path") {
		t.Fatalf("expected unsafe archive path error, got: %v", err)
	}
}
