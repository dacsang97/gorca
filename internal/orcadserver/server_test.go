package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestPrepareDevProfileBeforeLogging(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".gorca", "dev-orcad-profile")
	root, err := PrepareDevProfile(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, orcad.OrcadLogFile), []byte("start\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := candidateRoot(path, ""); err != nil {
		t.Fatalf("daemon rejected newly prepared profile: %v", err)
	}
	if _, err := PrepareDevProfile(path, ""); err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if _, err := PrepareDevProfile(dir, ""); err == nil {
		t.Fatal("accepted an unrelated directory")
	}
}

func TestCandidateRejectsSourceAndUnrelatedDirectory(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "original")
	other := filepath.Join(dir, "unrelated")
	for _, p := range []string{source, other} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{source, filepath.Join(source, "candidate"), dir, other} {
		if _, err := candidateRoot(p, source); err == nil {
			t.Fatalf("unexpectedly accepted candidate %q", p)
		}
		if _, err := os.Stat(filepath.Join(p, ".gorca-go-orcad")); !os.IsNotExist(err) {
			t.Fatalf("wrote candidate marker in %q", p)
		}
	}
	root, err := candidateRoot(filepath.Join(dir, "candidate"), source)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireRuntimeLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if second, err := acquireRuntimeLock(root); err == nil {
		second.Close()
		t.Fatal("two writers admitted")
	}
}

// This test never opens the installed profile as a writer or sends RPC to it.
// The only shell it runs is an isolated candidate PTY with an empty temp cwd.
func TestInstalledMacOrcaParallel(t *testing.T) {
	src, binary := os.Getenv("GORCA_TEST_ORCA_SOURCE"), os.Getenv("GORCA_TEST_RUST_PTY_BIN")
	if runtime.GOOS != "darwin" || src == "" || binary == "" {
		t.Skip("set GORCA_TEST_ORCA_SOURCE and GORCA_TEST_RUST_PTY_BIN for the macOS live test")
	}
	dir := t.TempDir()
	profile := filepath.Join(dir, "candidate")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	ready := make(chan orcad.Readiness, 1)
	go func() { finished <- Run(ctx, profile, src, binary, "", readyWriter(ready)) }()
	defer func() {
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("candidate did not stop")
		}
		cleanCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if _, err := os.Stat(filepath.Join(profile, "native-pty", "host.token")); err == nil {
			host, err := ptyhost.Start(cleanCtx, binary, filepath.Join(profile, "native-pty"))
			if err == nil {
				_, err = ptyhost.RetireIdle(cleanCtx, host, host.Identity())
				_ = host.Close()
			}
			if err != nil {
				t.Errorf("retire test helper: %v", err)
			}
		}
	}()
	var r orcad.Readiness
	select {
	case r = <-ready:
	case err := <-finished:
		finished <- nil
		t.Fatalf("candidate boot: %v", err)
	case <-ctx.Done():
		t.Fatal("candidate did not report readiness")
	}
	meta, err := orcad.ReadRuntimeMetadata(profile)
	if err != nil {
		t.Fatal(err)
	}
	if r.RuntimeID != meta.RuntimeID || !strings.HasPrefix(r.Endpoint, "ws://127.0.0.1:") {
		t.Fatal("wrong runtime/listener")
	}
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{RuntimeInfo: &orcad.RuntimeInfo{Metadata: meta, Owned: true, UserDataDir: profile}, CredentialDir: filepath.Join(dir, "client")})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	st, err := cl.StatusGet(ctx)
	if err != nil || st == nil || st.RuntimeID != r.RuntimeID || st.AppVersion != BuildVersion {
		t.Fatalf("wrong status: %v", err)
	}
	repos, err := cl.RepoList(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Candidate connected over E2EE; imported %d repositories and discovered %d local worktrees", len(repos), len(wts))
	term, err := cl.TerminalCreate(ctx, orcarpc.TerminalCreateParams{Cwd: dir})
	if err != nil || term.Handle == "" {
		t.Fatalf("terminal create: %v", err)
	}
	defer func() { cl.TerminalClose(context.Background(), term.Handle) }()
	frames := make(chan orcarpc.TerminalStreamFrame, 128)
	id, err := cl.Mux.Subscribe(ctx, term.Handle, 92, 30, "gorca-e2e", func(f orcarpc.TerminalStreamFrame) {
		select {
		case frames <- f:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	for {
		select {
		case f := <-frames:
			if f.Opcode == orcarpc.OpSnapshotEnd {
				if err := cl.Mux.SendInput(id, 1, []byte("printf 'GORCA_%s\\n' PTY_OK\r")); err != nil {
					t.Fatal(err)
				}
			}
			if f.Opcode == orcarpc.OpError {
				t.Fatalf("stream error: %s", f.Payload)
			}
			if f.Opcode == orcarpc.OpOutput {
				output.Write(f.Payload)
				if bytes.Contains(output.Bytes(), []byte("GORCA_PTY_OK")) {
					return
				}
			}
		case <-ctx.Done():
			t.Fatal("Rust terminal output not received")
		}
	}
}

type readyWriter chan orcad.Readiness

func (w readyWriter) Write(p []byte) (int, error) {
	var r orcad.Readiness
	if err := json.Unmarshal(p, &r); err != nil {
		return 0, err
	}
	w <- r
	return len(p), nil
}

var _ io.Writer = readyWriter(nil)

func TestLoopbackRuntimeDoesNotMintNetworkMobileQR(t *testing.T) {
	root := filepath.Join(t.TempDir(), "candidate")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	ready := make(chan orcad.Readiness, 1)
	done := make(chan error, 1)
	go func() {
		done <- RunWithOptions(ctx, root, "", "", "", readyWriter(ready), RunOptions{
			InitEmptyDevProfile: true,
			PinnedBind:          "127.0.0.1",
			RefusePublic:        true,
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("orcad: %v", err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("loopback daemon did not become ready")
	}
	meta, err := orcad.ReadRuntimeMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	mobile, err := owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "mobile", Reach: "network"})
	if err != nil {
		t.Fatal(err)
	}
	if mobile.Available || mobile.Reason != "loopback_only" || mobile.PairingURL != "" {
		t.Fatalf("expected no mobile QR for loopback: available=%v reason=%q", mobile.Available, mobile.Reason)
	}
	desktop, err := owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "runtime", Reach: "this-computer"})
	if err != nil || !desktop.Available || desktop.Endpoint == nil || !strings.HasPrefix(*desktop.Endpoint, "ws://127.0.0.1:") {
		t.Fatalf("desktop provisioning should still work on loopback: %v", err)
	}
}

func TestDevProfileColdStartRecovery(t *testing.T) {
	for _, name := range []string{"", orcad.DesktopLogFile, orcad.OrcadLogFile, "foreign.txt"} {
		dir := t.TempDir()
		if name != "" {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("preserve"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := PrepareDevProfile(dir, "")
		if (err == nil) == (name == "foreign.txt") {
			t.Fatalf("%q: unexpected result %v", name, err)
		}
		if name != "" {
			raw, readErr := os.ReadFile(filepath.Join(dir, name))
			if readErr != nil || string(raw) != "preserve" {
				t.Fatalf("%q changed", name)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".gorca-go-orcad")); (err == nil) == (name == "foreign.txt") {
			t.Fatalf("unexpected marker for %q", name)
		}
	}
}
