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
	"runtime"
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
	if want := paths(filepath.Join(m.dir, active.Dir), active.Version, active.Files); err != nil || got != want {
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
				if err := os.WriteFile(paths(filepath.Join(m.dir, previous.Dir), previous.Version, previous.Files).PtyHost, []byte("modified"), 0o600); err != nil {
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
			if expected := paths(filepath.Join(m.dir, want.Dir), want.Version, want.Files); err != nil || got != expected {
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

func TestDesktopLaunchDoesNotNeedWebShellNetwork(t *testing.T) {
	t.Setenv("GORCA_LEGACY_PTY_BRIDGE", "")
	t.Setenv("GORCA_LEGACY_WATCHER", "")
	requests := 0
	m := Manager{dir: t.TempDir(), client: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("offline")
	})}}
	launchWithoutWeb := func() {
		t.Helper()
		if set, err := m.ForDesktopLaunch(t.Context()); err != nil || set != (Set{}) || requests != 0 {
			t.Fatalf("native startup depended on Web Shell: %+v, %v, requests=%d", set, err, requests)
		}
	}
	launchWithoutWeb()
	r := writeTestGeneration(t, &m, "set-local", "web-shell-v1.0.0")
	if err := m.writeReceipt("active.json", r); err != nil {
		t.Fatal(err)
	}
	set, err := m.ForDesktopLaunch(t.Context())
	if err != nil || set.Version != r.Version || set.WebRoot == "" || requests != 0 {
		t.Fatalf("verified offline installation was not used: %+v, %v", set, err)
	}
	if err := os.WriteFile(filepath.Join(set.WebRoot, "manifest.json"), []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	launchWithoutWeb()
	t.Setenv("GORCA_LEGACY_PTY_BRIDGE", "1")
	_, err = m.ForDesktopLaunch(t.Context())
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64", "darwin/arm64":
		// The legacy Rust helpers exist for these: startup must go and fetch them.
		if err == nil || requests == 0 {
			t.Fatal("legacy startup must still provision required executables")
		}
	default:
		// None are published elsewhere: legacy startup must refuse, not fall back to anything.
		if err == nil {
			t.Fatal("legacy startup succeeded on a platform with no legacy helpers")
		}
	}
}

func TestWebShellOnlyReceiptAndPreflight(t *testing.T) {
	m := Manager{dir: t.TempDir()}
	gen := "set-webshell-only"
	dir := filepath.Join(m.dir, gen)
	webDir := filepath.Join(dir, "mobile-web")
	if err := os.MkdirAll(webDir, 0o700); err != nil {
		t.Fatal(err)
	}
	indexContent := []byte("<!doctype html><title>Orca</title>")
	indexPath := filepath.Join(webDir, "index.html")
	if err := os.WriteFile(indexPath, indexContent, 0o600); err != nil {
		t.Fatal(err)
	}
	indexSHA, err := checksum(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestJSON := `{"schemaVersion":1,"buildId":"test-build","assets":[{"path":"index.html","sha256":"` + indexSHA + `","byteLength":34}],"catalogs":[]}`
	manifestPath := filepath.Join(webDir, "manifest.json")
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestSHA, err := checksum(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	r := receipt{
		Dir:     gen,
		Version: "orcad-v1.4.302-gorca.2",
		Files: map[string]string{
			"mobile-web/index.html":    indexSHA,
			"mobile-web/manifest.json": manifestSHA,
		},
	}
	if err := m.writeReceipt(gen+".json", r); err != nil {
		t.Fatal(err)
	}
	if err := m.writeReceipt("active.json", r); err != nil {
		t.Fatal(err)
	}

	got, err := m.Current()
	if err != nil {
		t.Fatalf("Current() failed for Web Shell-only receipt: %v", err)
	}
	if got.WebRoot != webDir || got.PtyHost != "" || got.Sidecar != "" {
		t.Fatalf("unexpected Web Shell-only Set: %+v", got)
	}
	preflightSet, err := m.Preflight(t.Context(), "")
	if err != nil {
		t.Fatalf("Preflight() failed for Web Shell-only receipt: %v", err)
	}
	if preflightSet != got {
		t.Fatalf("Preflight() = %+v, want %+v", preflightSet, got)
	}

	// Legacy opt-in still requires Rust helper binaries in the receipt.
	t.Setenv("GORCA_LEGACY_PTY_BRIDGE", "1")
	if _, err := m.Current(); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected missing Rust helper error when GORCA_LEGACY_PTY_BRIDGE=1, got %v", err)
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
	if pref, err := m.Preflight(ctx, ""); err != nil || pref != installed {
		t.Fatalf("Preflight after live Ensure failed: %+v (%v)", pref, err)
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
