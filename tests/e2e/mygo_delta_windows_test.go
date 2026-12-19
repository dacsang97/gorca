package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"golang.org/x/sys/windows"
)

const (
	mygoFixtureApp      = "delta-fixture.exe"
	mygoFixtureManifest = "update-windows-amd64.json"
	mygoFixtureArchive  = "delta-fixture-1.0.1-windows-amd64.tar.gz"
	mygoFixtureDelta    = "delta-fixture-1.0.0-to-1.0.1-windows-amd64.delta"
)

func TestWindowsMyGoDeltaPreservesLivePTY(t *testing.T) {
	fixtures := os.Getenv("GORCA_TEST_WINDOWS_UPGRADE_ROOT")
	if fixtures == "" {
		t.Skip("requires the staged Windows orcad and verified ConPTY bridge")
	}

	root := t.TempDir()
	old := filepath.Join(root, "old", "windows-amd64")
	candidate := filepath.Join(root, "new", "windows-amd64")
	var mu sync.Mutex
	var requests []string
	serving, badDelta, badArchive := old, false, false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch name {
		case mygoFixtureManifest, mygoFixtureDelta, mygoFixtureArchive, "delta-fixture-1.0.0-windows-amd64.tar.gz":
		default:
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		requests = append(requests, name)
		file := filepath.Join(serving, name)
		corrupt := name == mygoFixtureDelta && badDelta || name == mygoFixtureArchive && badArchive
		mu.Unlock()
		if !corrupt {
			http.ServeFile(w, r, file)
			return
		}
		b, err := os.ReadFile(file)
		if err != nil || len(b) < 5 {
			t.Errorf("read fixture asset %s to corrupt: %v", file, err)
			http.NotFound(w, r)
			return
		}
		// Keep the signed size unchanged. For the full archive this changes
		// only the gzip timestamp, so the signature (not extraction) must fail.
		b[4] ^= 1
		if _, err := w.Write(b); err != nil {
			t.Errorf("serve corrupt fixture asset: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	buildMyGoDeltaFixture(t, root, server)
	oldApp, newApp := windowsUpgradeSHA(t, filepath.Join(old, mygoFixtureApp)), windowsUpgradeSHA(t, filepath.Join(candidate, mygoFixtureApp))
	if oldApp == newApp {
		t.Fatal("fixture versions must have different desktop executables")
	}

	for _, tt := range []struct {
		name                 string
		badDelta, badArchive bool
		wantVersion          string
	}{
		{name: "valid_delta", wantVersion: "1.0.1"},
		{name: "corrupt_delta_falls_back", badDelta: true, wantVersion: "1.0.1"},
		{name: "corrupt_archive_is_rejected", badDelta: true, badArchive: true, wantVersion: "1.0.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mu.Lock()
			serving, badDelta, badArchive, requests = candidate, tt.badDelta, tt.badArchive, nil
			mu.Unlock()

			base := t.TempDir()
			install := filepath.Join(base, "install")
			if err := os.CopyFS(install, os.DirFS(old)); err != nil {
				t.Fatal(err)
			}
			// Like a legacy installation, the live worker is below a sibling
			// of the managed gorcad-payload, not in the files MyGo may replace.
			workerExe := filepath.Join(install, "gorcad", "gorcad.exe")
			copyMyGoFixtureFile(t, workerExe, filepath.Join(fixtures, "dist", "windows-amd64", "gorcad-payload", "gorcad.exe"))
			applyMyGoUpdateWithPTY(t, base, install, workerExe, filepath.Join(fixtures, "orca-terminal-host.exe"), func() {
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				app := filepath.Join(install, mygoFixtureApp)
				out, err := exec.CommandContext(ctx, app, filepath.Join(root, "server.pem")).CombinedOutput()
				if tt.badArchive {
					if err == nil || !strings.Contains(string(out), "not signed") {
						t.Fatalf("expected full archive signature error, got %v: %s", err, out)
					}
				} else if err != nil {
					t.Fatalf("install MyGo update: %v: %s", err, out)
				}
				wantSHA := newApp
				if tt.badArchive {
					wantSHA = oldApp
				}
				if got := windowsUpgradeSHA(t, app); got != wantSHA {
					t.Fatalf("installed desktop SHA-256 %s, want %s", got, wantSHA)
				}
				out, err = exec.CommandContext(ctx, app).CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != tt.wantVersion {
					t.Fatalf("installed desktop version: %q (%v), want %s", out, err, tt.wantVersion)
				}
				payload, err := os.ReadFile(filepath.Join(install, "gorcad-payload", "version.txt"))
				if err != nil || string(payload) != tt.wantVersion {
					t.Fatalf("installed companion payload version: %q (%v), want %s", payload, err, tt.wantVersion)
				}
			})
			wantRequests := []string{mygoFixtureManifest, mygoFixtureDelta}
			if tt.badDelta {
				wantRequests = append(wantRequests, mygoFixtureArchive)
			}
			mu.Lock()
			gotRequests := slices.Clone(requests)
			mu.Unlock()
			if !slices.Equal(gotRequests, wantRequests) {
				t.Fatalf("update requests %v, want %v", gotRequests, wantRequests)
			}
		})
	}
}

func buildMyGoDeltaFixture(t *testing.T, root string, server *httptest.Server) {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "app")
	source := filepath.Join(repo, "tests", "e2e", "testdata", "mygo_delta")
	for _, name := range []string{"go.mod", "go.sum"} {
		copyMyGoFixtureFile(t, filepath.Join(project, name), filepath.Join(repo, name))
	}
	copyMyGoFixtureFile(t, filepath.Join(project, "main.go"), filepath.Join(source, "main.go"))
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(root, "server.pem"), cert, 0o600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"name":"delta-fixture","slug":"delta-fixture","identifier":"io.gnas.gorca.delta-fixture","version":"1.0.0","main":".","updates":{"url":%q,"publicKey":%q,"deltas":1}}`, server.URL, base64.StdEncoding.EncodeToString(pub))
	if err := os.WriteFile(filepath.Join(project, "mygo.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	list := exec.CommandContext(ctx, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/egoist/mygo")
	list.Dir = repo
	dir, err := list.Output()
	if err != nil || len(strings.TrimSpace(string(dir))) == 0 {
		t.Fatalf("locate pinned MyGo source: %v", err)
	}
	// A disposable copy lets the test adapter call the CLI without modifying
	// the pinned module cache or the Windows trust store.
	localMyGo := filepath.Join(root, "mygo")
	if err := os.CopyFS(localMyGo, os.DirFS(strings.TrimSpace(string(dir)))); err != nil {
		t.Fatal(err)
	}
	copyMyGoFixtureFile(t, filepath.Join(localMyGo, "cmd", "mygo", "gorca_delta_fixture_test.go"), filepath.Join(source, "build_test.go"))
	replace := exec.CommandContext(ctx, "go", "mod", "edit", "-replace=github.com/egoist/mygo=../mygo")
	replace.Dir = project
	if out, err := replace.CombinedOutput(); err != nil {
		t.Fatalf("use disposable MyGo source: %v\n%s", err, out)
	}
	build := exec.CommandContext(ctx, "go", "test", "-count=1", "-run", "^TestGOrcaBuildDeltaFixture$", "github.com/egoist/mygo/cmd/mygo")
	build.Dir = project
	build.Env = append(os.Environ(), "GORCA_MYGO_FIXTURE_ROOT="+root, "MYGO_UPDATER_PRIVATE_KEY="+base64.StdEncoding.EncodeToString(key), "CGO_ENABLED=0", "GOWORK=off", "GOFLAGS=-tags=mygo_nowebview")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build signed MyGo fixture: %v\n%s", err, out)
	}
	for _, name := range []string{mygoFixtureManifest, mygoFixtureArchive, mygoFixtureDelta} {
		if _, err := os.Stat(filepath.Join(root, "new", "windows-amd64", name)); err != nil {
			t.Fatalf("MyGo did not generate %s: %v", name, err)
		}
	}
}

func copyMyGoFixtureFile(t *testing.T, dst, src string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(out, in)
	if closeErr := out.Close(); copyErr != nil || closeErr != nil {
		t.Fatalf("copy %s to %s: write %v, close %v", src, dst, copyErr, closeErr)
	}
}

func applyMyGoUpdateWithPTY(t *testing.T, base, install, workerExe, bridge string, apply func()) {
	t.Helper()
	state := filepath.Join(base, "pty")
	worker, err := startWindowsUpgradeProcess(workerExe, windows.ComposeCommandLine([]string{"--pty-daemon-worker", state, "--pty-host", bridge}))
	if err != nil {
		t.Fatalf("start live orcad worker: %v", err)
	}
	t.Cleanup(func() {
		if err := worker.close(); err != nil {
			t.Errorf("clean up PTY worker: %v", err)
		}
	})
	pid := int(worker.pid)
	started, ok := orcad.ProcessStartTimeMS(pid)
	if !ok {
		t.Fatal("cannot obtain PTY worker creation time")
	}
	digest := sha256.Sum256([]byte(strings.ToLower(state)))
	endpoint := fmt.Sprintf(`\\.\pipe\gorca-terminal-host-v68-%x`, digest[:10])
	peer := orcad.PeerExpectation{PID: pid, StartedAtMS: started}
	client := dialWindowsUpgradeWorker(t, endpoint, state, peer)
	t.Cleanup(func() { _ = client.Close() })
	identity := client.Identity()
	if identity.PID != pid || !strings.EqualFold(identity.SpawnerExecPath, workerExe) {
		t.Fatalf("unexpected worker identity: %+v", identity)
	}

	const session = "windows-mygo-delta"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	before, err := client.CreateOrAttach(ctx, ptyhost.CreateRequest{
		SessionID: session, CWD: install, Cols: 100, Rows: 24,
		ShellOverride: os.Getenv("ComSpec"), TerminalShellArgs: []string{"/D", "/Q"},
	})
	if err != nil || !before.IsNew || before.PID == nil || before.IncarnationID == "" {
		t.Fatalf("create real Windows PTY: %+v, %v", before, err)
	}
	shellPID := int(*before.PID)
	shellStarted, ok := orcad.ProcessStartTimeMS(shellPID)
	if !ok {
		t.Fatal("cannot obtain PTY shell creation time")
	}
	marker := rand.Text()
	if err := client.Write(ctx, session, "set \"GORCA_UPGRADE_MARKER="+marker+"\"\r"); err != nil {
		t.Fatal(err)
	}
	checkWindowsUpgradeShell(t, client, session, "before", marker)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}

	apply()

	clientAfter := dialWindowsUpgradeWorker(t, endpoint, state, peer)
	defer clientAfter.Close()
	if got := clientAfter.Identity(); !got.SameInstance(identity) {
		t.Fatalf("worker identity changed: got %+v, want %+v", got, identity)
	}
	afterCtx, afterCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer afterCancel()
	after, err := clientAfter.CreateOrAttach(afterCtx, ptyhost.CreateRequest{SessionID: session, AttachOnly: true})
	if err != nil || after.IsNew || after.IncarnationID != before.IncarnationID || after.PID == nil || *after.PID != *before.PID {
		t.Fatalf("original PTY session did not reattach: %+v, %v", after, err)
	}
	if started, ok := orcad.ProcessStartTimeMS(shellPID); !ok || started != shellStarted {
		t.Fatalf("original shell PID %d stopped", shellPID)
	}
	checkWindowsUpgradeShell(t, clientAfter, session, "after", marker)
}
