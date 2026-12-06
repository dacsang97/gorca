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

func TestFailedHelperStageKeepsActiveGeneration(t *testing.T) {
	m := Manager{dir: t.TempDir(), client: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}}
	active := writeTestGeneration(t, &m, "set-running", "orcad-v1.0.0-gorca.1")
	if err := m.writeReceipt("active.json", active); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Install(t.Context(), true); err == nil {
		t.Fatal("helper install unexpectedly succeeded")
	}
	got, err := m.Current()
	if want := paths(filepath.Join(m.dir, active.Dir), active.Version); err != nil || got != want {
		t.Fatalf("active helpers = %+v (%v), want %+v", got, err, want)
	}
}

func TestRestoreHelperGeneration(t *testing.T) {
	for _, scenario := range []string{"restore", "tampered previous", "superseded candidate"} {
		t.Run(scenario, func(t *testing.T) {
			m := Manager{dir: t.TempDir()}
			previous := writeTestGeneration(t, &m, "set-previous", "orcad-v1.0.0-gorca.1")
			candidate := writeTestGeneration(t, &m, "set-candidate", "orcad-v1.0.0-gorca.2")
			active := candidate
			switch scenario {
			case "tampered previous":
				if err := os.WriteFile(paths(filepath.Join(m.dir, previous.Dir), previous.Version).PtyHost, []byte("modified"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "superseded candidate":
				active = writeTestGeneration(t, &m, "set-newer", "orcad-v1.0.0-gorca.3")
			}
			if err := m.writeReceipt("active.json", active); err != nil {
				t.Fatal(err)
			}
			_, err := m.Restore(candidate.Dir, previous.Dir)
			want := active
			if scenario == "restore" {
				if err != nil {
					t.Fatal(err)
				}
				want = previous
			} else if err == nil {
				t.Fatal("unsafe helper rollback succeeded")
			}
			got, err := m.Current()
			if expected := paths(filepath.Join(m.dir, want.Dir), want.Version); err != nil || got != expected {
				t.Fatalf("active helpers = %+v (%v), want %+v", got, err, expected)
			}
		})
	}
}

func writeTestGeneration(t *testing.T, m *Manager, generation, version string) receipt {
	t.Helper()
	dir := filepath.Join(m.dir, generation)
	if err := os.MkdirAll(filepath.Join(dir, "mobile-web"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := receipt{Dir: generation, Version: version, Files: make(map[string]string)}
	pty, sidecar := executableNames()
	for _, name := range []string{pty, sidecar, "mobile-web/manifest.json"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(version+name), 0o600); err != nil {
			t.Fatal(err)
		}
		digest, err := checksum(path)
		if err != nil {
			t.Fatal(err)
		}
		r.Files[name] = digest
	}
	if err := m.writeReceipt(generation+".json", r); err != nil {
		t.Fatal(err)
	}
	return r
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
