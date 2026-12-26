package orcad

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveUserDataDirPrecedence(t *testing.T) {
	t.Setenv("ORCA_USER_DATA_PATH", "/tmp/path-wins")
	t.Setenv("ORCA_USER_DATA", "/tmp/data-loses")
	got, err := ResolveUserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean("/tmp/path-wins") {
		t.Fatalf("got %q, want /tmp/path-wins", got)
	}

	t.Setenv("ORCA_USER_DATA_PATH", "")
	got, err = ResolveUserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean("/tmp/data-loses") {
		t.Fatalf("got %q, want /tmp/data-loses", got)
	}
}

func TestIsTailnetIPv4AndResolveBindTarget(t *testing.T) {
	if !IsTailnetIPv4(net.ParseIP("100.64.0.1")) || !IsTailnetIPv4(net.ParseIP("100.127.255.254")) {
		t.Fatalf("expected Tailnet 100.64.0.0/10 to be recognized")
	}
	if IsTailnetIPv4(net.ParseIP("100.63.255.255")) || IsTailnetIPv4(net.ParseIP("192.168.1.5")) {
		t.Fatalf("expected non-Tailnet IP to be rejected")
	}

	host, refuse := ResolveBindTarget(BindModeAuto, "", func() string { return "100.90.1.2" })
	if host != "100.90.1.2" || !refuse {
		t.Fatalf("Tailscale auto failed: host=%q refuse=%v", host, refuse)
	}
	host, refuse = ResolveBindTarget(BindModeAuto, "", func() string { return "" })
	if host != "127.0.0.1" || !refuse {
		t.Fatalf("Loopback fallback failed: host=%q refuse=%v", host, refuse)
	}
	host, refuse = ResolveBindTarget(BindModeLAN, "", func() string { return "100.90.1.2" })
	if host != "0.0.0.0" || refuse {
		t.Fatalf("LAN mode failed: host=%q refuse=%v", host, refuse)
	}
}

func TestBuildOrcadEnvSetsBothVarsAndDisablesBrowserProvider(t *testing.T) {
	env := buildOrcadEnv([]string{"PATH=/usr/bin", "ORCA_USER_DATA=/old"}, "/tmp/new-profile")
	found := map[string]string{}
	for _, kv := range env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				found[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if found["ORCA_USER_DATA"] != "/tmp/new-profile" {
		t.Fatalf("ORCA_USER_DATA=%q", found["ORCA_USER_DATA"])
	}
	if found["ORCA_USER_DATA_PATH"] != "/tmp/new-profile" {
		t.Fatalf("ORCA_USER_DATA_PATH=%q", found["ORCA_USER_DATA_PATH"])
	}
	if found["ORCA_DISABLE_BROWSER_PROVIDER"] != "1" {
		t.Fatalf("ORCA_DISABLE_BROWSER_PROVIDER=%q", found["ORCA_DISABLE_BROWSER_PROVIDER"])
	}
}

func TestValidateUnixSocketPathSecurity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	secureDir := filepath.Join(dir, "s")
	if err := os.Mkdir(secureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(secureDir, "rpc.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(sockPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(sockPath); err != nil {
		t.Fatalf("expected valid 0700/0600 socket, got %v", err)
	}

	// Insecure directory mode (0755) must fail.
	if err := os.Chmod(secureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(sockPath); err == nil {
		t.Fatalf("expected insecure 0755 parent dir to be rejected")
	}
	_ = os.Chmod(secureDir, 0o700)

	// Symlink parent dir must fail.
	linkDir := filepath.Join(dir, "link")
	if err := os.Symlink(secureDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(filepath.Join(linkDir, "rpc.sock")); err == nil {
		t.Fatalf("expected symlink parent dir to be rejected")
	}
}

func TestRetireDetachedOrcadPreservesSupervisedAndRetiresOrphan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX reparent-to-init test")
	}
	ctx := context.Background()
	root := t.TempDir()

	// 1. Supervised child (parent is this live test process, PPID > 1): MUST NOT be retired!
	supChild := exec.Command("/bin/sh", "-c", "sleep 10")
	if err := supChild.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = supChild.Process.Kill()
		_ = supChild.Wait()
	})
	supPID := supChild.Process.Pid
	supStart, _ := ProcessStartTimeMS(supPID)
	supMeta, _ := json.Marshal(RuntimeMetadata{RuntimeID: "rt_sup", PID: supPID, StartedAt: supStart})
	if err := os.WriteFile(RuntimeMetadataPath(root), supMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	retired, err := RetireDetachedOrcadIfPresent(ctx, root)
	if err != nil || retired {
		t.Fatalf("expected supervised child (ppid=%d) NOT to be retired: retired=%v err=%v", os.Getpid(), retired, err)
	}
	if _, statErr := os.Stat(StopRequestPath(root)); !os.IsNotExist(statErr) {
		t.Fatal("StopRequestPath was written for an actively supervised orcad")
	}

	// 2. Orphaned/detached process (PPID == 1) watching StopRequestPath: MUST be retired cleanly!
	stopFile := StopRequestPath(root)
	pidOutFile := filepath.Join(root, "orphan.pid")
	launcher := exec.Command("/bin/sh", "-c",
		`(while [ ! -f "$1" ]; do sleep 0.05; done; exit 0) </dev/null >/dev/null 2>&1 & echo $! > "$2"`,
		"sh", stopFile, pidOutFile,
	)
	if err := launcher.Run(); err != nil {
		t.Fatal(err)
	}
	rawPID, err := os.ReadFile(pidOutFile)
	if err != nil {
		t.Fatal(err)
	}
	orphanPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || orphanPID <= 1 {
		t.Fatalf("invalid orphan pid %q: %v", string(rawPID), err)
	}
	t.Cleanup(func() {
		if p, fErr := os.FindProcess(orphanPID); fErr == nil {
			_ = p.Kill()
		}
	})

	// Wait briefly until kernel reparents orphan to launchd/init (PPID <= 1).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ppid, ok := ProcessParentPID(orphanPID); ok && ppid <= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	orphanStart, _ := ProcessStartTimeMS(orphanPID)
	orphanMeta, _ := json.Marshal(RuntimeMetadata{RuntimeID: "rt_orphan", PID: orphanPID, StartedAt: orphanStart})
	if err := os.WriteFile(RuntimeMetadataPath(root), orphanMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	retired, err = RetireDetachedOrcadIfPresent(ctx, root)
	if err != nil || !retired {
		t.Fatalf("expected detached orphan (pid=%d) to be retired cleanly: retired=%v err=%v", orphanPID, retired, err)
	}
	if _, statErr := os.Stat(stopFile); !os.IsNotExist(statErr) {
		t.Fatal("expected leftover .orcad-stop-request marker to be cleaned up")
	}
}

func writeSupervisorIncumbent(t *testing.T, pid int) (string, RuntimeMetadata) {
	t.Helper()
	startedAt, ok := ProcessStartTimeMS(pid)
	if !ok || startedAt <= 0 {
		t.Fatalf("cannot verify test incumbent PID %d", pid)
	}
	dir := t.TempDir()
	meta := RuntimeMetadata{RuntimeID: "supervisor-incumbent", PID: pid, StartedAt: startedAt}
	lock, err := json.Marshal(OrcadLockRecord{PID: pid, StartedAtMS: &startedAt, Role: "orcad", Nonce: "test-incumbent"})
	if err != nil {
		t.Fatal(err)
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		".gorca-go-orcad":          []byte("gorca-go-orcad\n"),
		OrcadLockFileName:          lock,
		PrimaryRuntimeMetadataFile: rawMeta,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, meta
}

func requireSupervisorIncumbent(t *testing.T, info *RuntimeInfo, meta RuntimeMetadata) {
	t.Helper()
	if info == nil || info.Metadata == nil || info.PID != meta.PID || info.Owned ||
		info.Metadata.RuntimeID != meta.RuntimeID || info.Metadata.StartedAt != meta.StartedAt {
		t.Fatalf("did not attach the verified incumbent: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(info.UserDataDir, "orcad-go.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("startup touched the launch log while attaching: %v", err)
	}
}

func TestSupervisorStartWaitsForResponsiveIncumbent(t *testing.T) {
	dir, meta := writeSupervisorIncumbent(t, os.Getpid())
	calls := 0
	sup := NewSupervisor(SupervisorOptions{
		UserDataDir:    dir,
		GoCompanion:    "must-not-resolve-a-replacement",
		StartupTimeout: 2 * time.Second,
		Probe: func(context.Context, *RuntimeMetadata) error {
			calls++
			if calls == 1 {
				return errors.New("incumbent RPC temporarily unavailable")
			}
			return nil
		},
	})
	info, err := sup.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	requireSupervisorIncumbent(t, info, meta)
	if calls != 2 {
		t.Fatalf("probe calls = %d, want initial failure then recovery", calls)
	}
}

func TestSupervisorStartLiveIncumbentTimeoutDoesNotLaunch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		attachOnly bool
		lockOnly   bool
		cancel     bool
	}{
		{name: "startup-timeout"},
		{name: "caller-cancellation", cancel: true},
		{name: "attach-only", attachOnly: true},
		{name: "lock-before-metadata", lockOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := writeSupervisorIncumbent(t, os.Getpid())
			if tc.lockOnly {
				if err := os.Remove(RuntimeMetadataPath(dir)); err != nil {
					t.Fatal(err)
				}
			}
			lockPath := filepath.Join(dir, OrcadLockFileName)
			before, err := os.ReadFile(lockPath)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			startupTimeout := 40 * time.Millisecond
			if tc.cancel {
				// Avoid racing a 40ms timeout against process-start probing on loaded CI runners
				// before Probe has a chance to cancel ctx.
				startupTimeout = 5 * time.Second
			}
			sup := NewSupervisor(SupervisorOptions{
				UserDataDir:    dir,
				AttachOnly:     tc.attachOnly,
				GoCompanion:    "must-not-resolve-a-replacement",
				StartupTimeout: startupTimeout,
				Probe: func(context.Context, *RuntimeMetadata) error {
					if tc.cancel {
						cancel()
					}
					return errors.New("incumbent RPC unavailable")
				},
			})
			info, err := sup.Start(ctx)
			wantErr := context.DeadlineExceeded
			if tc.cancel {
				wantErr = context.Canceled
			}
			if info != nil || !errors.Is(err, wantErr) {
				t.Fatalf("Start = %+v, %v; want %v without replacement", info, err, wantErr)
			}
			if !tc.attachOnly && !errors.Is(err, ErrInstanceLockHeld) {
				t.Fatalf("live-owner timeout lost its lock-held identity: %v", err)
			}
			var configErr *ConfigurationError
			if errors.As(err, &configErr) {
				t.Fatalf("live-owner waiting became a candidate configuration error: %v", err)
			}
			after, readErr := os.ReadFile(lockPath)
			if readErr != nil || string(after) != string(before) {
				t.Fatalf("incumbent lock changed: %q, %v", after, readErr)
			}
			if _, err := os.Stat(filepath.Join(dir, "orcad-go.log")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("startup touched the launch log: %v", err)
			}
		})
	}
}

func TestSupervisorConcurrentStartAttachesIncumbent(t *testing.T) {
	dir, meta := writeSupervisorIncumbent(t, os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	sup := NewSupervisor(SupervisorOptions{
		UserDataDir:    dir,
		GoCompanion:    "must-not-resolve-a-replacement",
		StartupTimeout: 2 * time.Second,
		Probe: func(ctx context.Context, _ *RuntimeMetadata) error {
			if calls.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
	})
	type result struct {
		info *RuntimeInfo
		err  error
	}
	results := make(chan result, 2)
	start := func() {
		info, err := sup.Start(ctx)
		results <- result{info, err}
	}
	go start()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first Start never reached the incumbent probe")
	}
	go start()
	waitCtx, cancelWait := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancelWait()
	if info, err := sup.Start(waitCtx); info != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued Start ignored its context: %+v, %v", info, err)
	}
	if _, err := sup.Start(waitCtx); !errors.Is(err, ErrInstanceLockHeld) {
		t.Fatalf("queued startup lost the verified live owner's lock identity: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("%d probes ran while the first Start was still active", got)
	}
	close(release)
	for range 2 {
		select {
		case got := <-results:
			if got.err != nil {
				t.Fatal(got.err)
			}
			requireSupervisorIncumbent(t, got.info, meta)
		case <-ctx.Done():
			t.Fatal("concurrent Start did not attach after the first completed")
		}
	}
}

func TestSupervisorStartAfterIncumbentExitsReachesBundleValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test child")
	}
	child := exec.Command("/bin/sh", "-c", "read -r line")
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	dir, _ := writeSupervisorIncumbent(t, child.Process.Pid)
	sup := NewSupervisor(SupervisorOptions{
		UserDataDir:    dir,
		GoCompanion:    "replacement-reaches-path-validation",
		StartupTimeout: 2 * time.Second,
		Probe: func(context.Context, *RuntimeMetadata) error {
			_ = input.Close()
			_ = child.Wait()
			return errors.New("incumbent exited")
		},
	})
	info, err := sup.Start(context.Background())
	if info != nil || err == nil || !strings.Contains(err.Error(), "GoCompanion executable path must be absolute") {
		t.Fatalf("Start did not proceed to replacement validation after exit: %+v, %v", info, err)
	}
}

type supervisorTestExitError int

func (e supervisorTestExitError) Error() string { return "exit status " + strconv.Itoa(int(e)) }
func (e supervisorTestExitError) ExitCode() int { return int(e) }

func TestSupervisorConfigurationExitOnlyAttachesVerifiedLockWinner(t *testing.T) {
	for _, tc := range []struct {
		name         string
		historical   string
		current      string
		noMarker     bool
		failedOwns   bool
		recoverProbe bool
		cancelProbe  bool
		wantAttach   bool
	}{
		{name: "lock-winner", current: "orcad_instance_lock_held: acquire candidate profile lease\n", wantAttach: true},
		{name: "lock-winner-recovers", current: "orcad_instance_lock_held\n", recoverProbe: true, wantAttach: true},
		{name: "lock-winner-unresponsive", current: "orcad_instance_lock_held\n", cancelProbe: true},
		{name: "real-configuration-error", current: "orcad: invalid bind address\n"},
		{name: "historical-lock-error", historical: "orcad_instance_lock_held\n", current: "orcad: invalid bind address\n"},
		{name: "unverified-winner", current: "orcad_instance_lock_held\n", noMarker: true},
		{name: "failed-candidate-not-winner", current: "orcad_instance_lock_held\n", failedOwns: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, meta := writeSupervisorIncumbent(t, os.Getpid())
			if tc.noMarker {
				if err := os.Remove(filepath.Join(dir, ".gorca-go-orcad")); err != nil {
					t.Fatal(err)
				}
			}
			logPath := filepath.Join(dir, "orcad-go.log")
			if err := os.WriteFile(logPath, []byte(tc.historical+tc.current), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if tc.noMarker {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
			}
			defer cancel()
			probes := 0
			sup := NewSupervisor(SupervisorOptions{Probe: func(context.Context, *RuntimeMetadata) error {
				probes++
				if tc.cancelProbe {
					cancel()
					return errors.New("winner still unresponsive")
				}
				if tc.recoverProbe && probes == 1 {
					return errors.New("winner RPC starting")
				}
				return nil
			}})
			failedPID := meta.PID + 1
			if tc.failedOwns {
				failedPID = meta.PID
			}
			info, err := sup.companionStartupExit(ctx, dir, failedPID, logPath, int64(len(tc.historical)), supervisorTestExitError(78))
			if tc.wantAttach {
				if err != nil || info == nil || info.Metadata.RuntimeID != meta.RuntimeID || info.PID != meta.PID || info.Owned {
					t.Fatalf("failed to attach verified lock winner: %+v, %v", info, err)
				}
			} else {
				var configErr *ConfigurationError
				if info != nil || !errors.As(err, &configErr) || configErr.ExitCode != ExitCodeConfiguration {
					t.Fatalf("masked configuration error: %+v, %v", info, err)
				}
				if tc.cancelProbe && (!errors.Is(err, context.Canceled) || !errors.Is(err, ErrInstanceLockHeld)) {
					t.Fatalf("lock-winner wait lost cancellation or lock identity: %v", err)
				}
				if !tc.noMarker && !tc.cancelProbe && probes != 0 {
					t.Fatalf("configuration failure probed an unrelated runtime %d times", probes)
				}
			}
		})
	}
}
