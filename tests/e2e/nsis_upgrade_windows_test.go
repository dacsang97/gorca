package e2e

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestWindowsNSISUpgradePreservesLegacyPTY(t *testing.T) {
	fixtures := os.Getenv("GORCA_TEST_WINDOWS_UPGRADE_ROOT")
	if fixtures == "" {
		t.Skip("requires verified release fixtures and a candidate NSIS installer")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Fatal("the real NSIS installer may only run on a disposable GitHub-hosted runner")
	}

	stage := filepath.Join(fixtures, "dist", "windows-amd64")
	setup, err := filepath.Glob(filepath.Join(stage, "gorca-setup-*-amd64.exe"))
	if err != nil || len(setup) != 1 {
		t.Fatalf("want exactly one candidate NSIS installer in %s, got %v (%v)", stage, setup, err)
	}
	const app = "gorca.exe"
	const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\io.gnas.gorca`
	if key, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE); err == nil {
		_ = key.Close()
		t.Fatal("refusing to replace an existing GOrca installation")
	} else if !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("check existing installation: %v", err)
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		t.Fatal(err)
	}
	shortcut := filepath.Join(programs, "GOrca.lnk")
	if _, err := os.Lstat(shortcut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refusing to replace an existing GOrca shortcut (stat result: %v)", err)
	}

	base, err := os.MkdirTemp(fixtures, "install-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			t.Errorf("remove disposable install and profile: %v", err)
		}
	})
	install := filepath.Join(base, "GOrca")
	appData := filepath.Join(base, "appdata")
	if err := os.Mkdir(appData, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", appData) // Keep the installer hooks' independently managed helpers disposable.
	t.Cleanup(func() {
		// Run the uninstaller in place logically, but from outside $INSTDIR so it can remove the directory.
		uninstaller := filepath.Join(base, "Uninstall.exe")
		if err := os.Rename(filepath.Join(install, "Uninstall.exe"), uninstaller); err == nil {
			if err := runWindowsUpgradeNSIS(uninstaller, `/S _?=`+install); err != nil {
				t.Errorf("uninstall disposable GOrca: %v", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("move disposable uninstaller: %v", err)
		}
		if err := registry.DeleteKey(registry.CURRENT_USER, uninstallKey); !errors.Is(err, registry.ErrNotExist) {
			t.Errorf("uninstaller left the GOrca registry entry (cleanup result: %v)", err)
		}
		if err := os.Remove(shortcut); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("uninstaller left the GOrca shortcut (cleanup result: %v)", err)
		}
	})

	// NSIS requires /D to be last, with an unquoted value even when the path contains spaces.
	installArgs := `/S /D=` + install
	if err := runWindowsUpgradeNSIS(filepath.Join(fixtures, "gorca-setup-0.2.1-amd64.exe"), installArgs); err != nil {
		t.Fatalf("install published GOrca v0.2.1: %v", err)
	}
	legacyApp := windowsUpgradeSHA(t, filepath.Join(install, app))
	legacyWorker := filepath.Join(install, "orcad", "orcad.exe")
	legacySHA := windowsUpgradeSHA(t, legacyWorker)
	candidateApp := windowsUpgradeSHA(t, filepath.Join(stage, app))
	candidateWorker := filepath.Join("gorcad-payload", "gorcad.exe")
	if candidateApp == legacyApp {
		t.Fatal("candidate desktop binary matches the legacy release; cannot prove a replacement")
	}

	stateDir := filepath.Join(base, "pty")
	bridge := filepath.Join(fixtures, "orca-terminal-host.exe")
	workerArgs := windows.ComposeCommandLine([]string{"--pty-daemon-worker", stateDir, "--pty-host", bridge})
	worker, err := startWindowsUpgradeProcess(legacyWorker, workerArgs)
	if err != nil {
		t.Fatalf("start installed v0.2.1 PTY worker: %v", err)
	}
	t.Cleanup(func() {
		if err := worker.close(); err != nil {
			t.Errorf("clean up owned PTY process tree: %v", err)
		}
	})
	workerPID := int(worker.pid)
	workerStart, ok := orcad.ProcessStartTimeMS(workerPID)
	if !ok {
		t.Fatal("could not read installed worker's process creation time")
	}
	// The pinned v0.2.1 worker publishes its token in stateDir and listens on this Windows named pipe.
	digest := sha256.Sum256([]byte(strings.ToLower(stateDir)))
	endpoint := fmt.Sprintf(`\\.\pipe\gorca-terminal-host-v68-%x`, digest[:10])
	peer := orcad.PeerExpectation{PID: workerPID, StartedAtMS: workerStart}
	client := dialWindowsUpgradeWorker(t, endpoint, stateDir, peer)
	t.Cleanup(func() { _ = client.Close() })
	identity := client.Identity()
	if identity.PID != workerPID || !strings.EqualFold(identity.SpawnerExecPath, legacyWorker) {
		t.Fatalf("connected to the wrong legacy worker: %+v", identity)
	}

	const session = "windows-nsis-upgrade"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	before, err := client.CreateOrAttach(ctx, ptyhost.CreateRequest{
		SessionID: session, CWD: base, Cols: 100, Rows: 24,
		ShellOverride: os.Getenv("ComSpec"), TerminalShellArgs: []string{"/D", "/Q"},
	})
	if err != nil || !before.IsNew || before.PID == nil || before.IncarnationID == "" {
		t.Fatalf("create real Windows PTY: %+v, %v", before, err)
	}
	shellPID := int(*before.PID)
	shellStart, ok := orcad.ProcessStartTimeMS(shellPID)
	if !ok {
		t.Fatal("could not read PTY shell's process creation time")
	}
	marker := rand.Text()
	if err := client.Write(ctx, session, "set \"GORCA_UPGRADE_MARKER="+marker+"\"\r"); err != nil {
		t.Fatal(err)
	}
	checkWindowsUpgradeShell(t, client, session, "before", marker)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("legacy PTY ready: worker PID %d, shell PID %d", workerPID, shellPID)

	if err := runWindowsUpgradeNSIS(setup[0], installArgs); err != nil {
		t.Fatalf("upgrade with the candidate NSIS installer: %v", err)
	}
	if got := windowsUpgradeSHA(t, filepath.Join(install, app)); got != candidateApp {
		t.Fatal("installer did not replace the legacy desktop with the candidate binary")
	}
	if got := windowsUpgradeSHA(t, filepath.Join(install, candidateWorker)); got != windowsUpgradeSHA(t, filepath.Join(stage, candidateWorker)) {
		t.Fatal("installer did not stage the candidate companion beside the legacy one")
	}
	if state, err := windows.WaitForSingleObject(worker.process, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("installer interrupted the original worker PID %d (wait status %d, %v)", workerPID, state, err)
	}
	if got := windowsUpgradeSHA(t, legacyWorker); got != legacySHA {
		t.Fatal("installer overwrote the running v0.2.1 worker executable")
	}

	// Reconnect only; never start a replacement worker or create a replacement shell.
	reconnected := dialWindowsUpgradeWorker(t, endpoint, stateDir, peer)
	defer reconnected.Close()
	if got := reconnected.Identity(); !got.SameInstance(identity) {
		t.Fatalf("worker identity changed: got %+v, want %+v", got, identity)
	}
	afterCtx, afterCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer afterCancel()
	after, err := reconnected.CreateOrAttach(afterCtx, ptyhost.CreateRequest{SessionID: session, AttachOnly: true})
	if err != nil || after.IsNew || after.IncarnationID != before.IncarnationID || after.PID == nil || *after.PID != *before.PID {
		t.Fatalf("original PTY session did not reattach: %+v, %v", after, err)
	}
	if started, ok := orcad.ProcessStartTimeMS(shellPID); !ok || started != shellStart {
		t.Fatalf("installer interrupted the original shell PID %d", shellPID)
	}
	checkWindowsUpgradeShell(t, reconnected, session, "after", marker)

	// Start and probe the upgraded candidate `orcad.exe` daemon (verifying running PID + RuntimeImageSHA256)
	// while the legacy detached PTY worker and shell stay alive!
	profileDir := filepath.Join(base, "runtime-profile")
	installedCandidateCompanion := filepath.Join(install, candidateWorker)
	candBundle, err := orcad.VerifyPackagedOrcad(filepath.Dir(installedCandidateCompanion))
	if err != nil {
		t.Fatalf("VerifyPackagedOrcad(installed candidate): %v", err)
	}
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:           profileDir,
		GoCompanion:           installedCandidateCompanion,
		RequireSignedManifest: true,
		BindMode:              orcad.BindModeLoopback,
		ResolveHelpers: func(context.Context) (orcad.NativeOrcadBundle, error) {
			return orcad.NativeOrcadBundle{
				PtyHostBinary:    bridge,
				HelperGeneration: "nsis-upgrade-helpers",
			}, nil
		},
		Probe: func(pctx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, pErr := orcarpc.NewLocalClientFromMetadata(meta)
			if pErr != nil {
				return pErr
			}
			defer lc.Close()
			var st orcarpc.StatusResult
			if pErr := lc.Call(pctx, "status.get", map[string]any{}, &st); pErr != nil {
				return pErr
			}
			if st.RuntimeID != meta.RuntimeID || st.PID != meta.PID {
				return fmt.Errorf("candidate status identity mismatch: got (%s,%d), want (%s,%d)",
					st.RuntimeID, st.PID, meta.RuntimeID, meta.PID)
			}
			return nil
		},
	})
	t.Cleanup(func() {
		shutCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		_ = sup.ShutdownRuntime(shutCtx)
		stop()
	})
	candInfo, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("start upgraded candidate orcad daemon: %v", err)
	}
	if candInfo.Metadata.RuntimeImageSHA256 != candBundle.RuntimeImageSHA256 || candInfo.Metadata.PID <= 0 {
		t.Fatalf("upgraded candidate runtime metadata mismatch: got sha=%q pid=%d, want sha=%q",
			candInfo.Metadata.RuntimeImageSHA256, candInfo.Metadata.PID, candBundle.RuntimeImageSHA256)
	}
	if err := sup.ShutdownRuntime(ctx); err != nil {
		t.Fatalf("shut down probed candidate daemon: %v", err)
	}
	if started, ok := orcad.ProcessStartTimeMS(shellPID); !ok || started != shellStart {
		t.Fatalf("probing candidate daemon interrupted original shell PID %d", shellPID)
	}
	checkWindowsUpgradeShell(t, reconnected, session, "post-daemon-probe", marker)
}

func dialWindowsUpgradeWorker(t *testing.T, endpoint, stateDir string, peer orcad.PeerExpectation) *ptyhost.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var err error
	for ctx.Err() == nil && orcad.IsSameLiveProcess(peer.PID, peer.StartedAtMS) {
		var token []byte
		if token, err = os.ReadFile(filepath.Join(stateDir, "host.token")); err == nil {
			probe, stop := context.WithTimeout(ctx, time.Second)
			var client *ptyhost.Client
			client, err = ptyhost.DialOptions(probe, endpoint, strings.TrimSpace(string(token)), 68, "binary-v1", peer)
			stop()
			if err == nil {
				return client
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("could not reach original worker PID %d: %v (deadline: %v)", peer.PID, err, ctx.Err())
	return nil
}

func checkWindowsUpgradeShell(t *testing.T, client *ptyhost.Client, session, phase, marker string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Require expanded shell output, not just the echoed input containing %GORCA_UPGRADE_MARKER%.
	if err := client.Write(ctx, session, "echo "+phase+"-%GORCA_UPGRADE_MARKER%\r"); err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		snapshot, err := client.Snapshot(ctx, session, 50)
		if err != nil {
			t.Fatalf("read PTY output %s upgrade: %v", phase, err)
		}
		if strings.Contains(string(snapshot), phase+"-"+marker) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("shell did not expand its in-memory marker %s upgrade", phase)
}

func windowsUpgradeSHA(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func runWindowsUpgradeNSIS(exe, args string) (err error) {
	owned, err := startWindowsUpgradeProcess(exe, args)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, owned.close()) }()
	state, err := windows.WaitForSingleObject(owned.process, uint32((2*time.Minute)/time.Millisecond))
	if err != nil || state != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("waiting for %s: status %d, error %v", filepath.Base(exe), state, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(owned.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s exited with code %d", filepath.Base(exe), code)
	}
	return nil
}

type windowsUpgradeProcess struct {
	pid          uint32
	process, job windows.Handle
}

func startWindowsUpgradeProcess(exe, args string) (owned windowsUpgradeProcess, err error) {
	image, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return owned, err
	}
	line, err := windows.UTF16PtrFromString(windows.EscapeArg(exe) + " " + args)
	if err != nil {
		return owned, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return owned, err
	}
	defer func() {
		if err != nil {
			_ = windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return owned, err
	}
	// Add the process to its cleanup job before it can spawn the bridge, shell or installer helpers.
	var startup windows.StartupInfo
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var process windows.ProcessInformation
	if err := windows.CreateProcess(image, line, nil, nil, false, windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW, nil, nil, &startup, &process); err != nil {
		return owned, err
	}
	defer windows.CloseHandle(process.Thread)
	defer func() {
		if err != nil {
			_ = windows.TerminateProcess(process.Process, 1)
			_ = windows.CloseHandle(process.Process)
		}
	}()
	if err := windows.AssignProcessToJobObject(job, process.Process); err != nil {
		return owned, err
	}
	if _, err := windows.ResumeThread(process.Thread); err != nil {
		return owned, err
	}
	return windowsUpgradeProcess{pid: process.ProcessId, process: process.Process, job: job}, nil
}

func (p windowsUpgradeProcess) close() error {
	jobErr := windows.CloseHandle(p.job)
	state, waitErr := windows.WaitForSingleObject(p.process, 5000)
	if waitErr == nil && state != windows.WAIT_OBJECT_0 {
		waitErr = fmt.Errorf("owned process %d did not exit on job cleanup (status %d)", p.pid, state)
	}
	return errors.Join(jobErr, waitErr, windows.CloseHandle(p.process))
}
