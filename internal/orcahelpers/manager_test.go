package orcahelpers

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHelperArchiveRejectsUnsafeEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
	}{
		{"mobile-web/../../escape", tar.TypeReg},
		{"mobile-web/escape", tar.TypeSymlink},
		{"foreign/file", tar.TypeReg},
		{"mobile-web/drive:name", tar.TypeReg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			f, err := os.CreateTemp(t.TempDir(), "archive")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			gz := gzip.NewWriter(f)
			tw := tar.NewWriter(gz)
			if err := tw.WriteHeader(&tar.Header{Name: tc.name, Typeflag: tc.kind, Linkname: "../outside", Mode: 0o600}); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			size, err := f.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if err := unpack(root, f, size, false, true, map[string]string{}); err == nil {
				t.Fatal("unsafe entry accepted")
			}
		})
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestHelperDownloadRejectsWrongDigest(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m := Manager{dir: dir, client: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("bad"))}, nil
	})}}
	if err := m.extract(t.Context(), root, asset{URL: "https://github.com/asset", Size: 3, Digest: "sha256:" + strings.Repeat("0", 64)}, false, map[string]string{}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected archive checksum refusal, got %v", err)
	}
}

func TestLiveOrcaHelpers(t *testing.T) {
	if os.Getenv("GORCA_TEST_LIVE_HELPERS") != "1" {
		t.Skip("downloads the public Orca release once")
	}
	m, err := New()
	if err != nil {
		t.Fatal(err)
	}
	m.dir = t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	installed, err := m.Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := os.Getenv("GORCA_TEST_EXPECT_HELPER_TAG"); want != "" && installed.Version != want {
		t.Fatalf("installed helper release %q, want %q", installed.Version, want)
	}
	t.Logf("installed and negotiated the PTY protocol for %s", installed.Version)
	m.client = &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if cached, err := m.Ensure(ctx); err != nil || cached != installed {
		t.Fatalf("verified helpers were not reused offline: %v", err)
	}
	if err := os.WriteFile(filepath.Join(installed.WebRoot, "manifest.json"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Current(); err == nil {
		t.Fatal("tampered helper installation accepted")
	}
}
