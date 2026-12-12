package ptyhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	startTimeout       = 30 * time.Second
	hostProbeTimeout   = 2 * time.Second
	daemonExitOccupied = 20
)

// Start attaches to the authenticated terminal host in dir, or starts binary in
// that isolated directory. The host is detached from this process so its PTYs
// survive a Gorca/orcad restart. Start verifies peer process identity before
// transmitting bearer tokens and never terminates an occupied host.
func Start(ctx context.Context, binary, dir string) (*Client, error) {
	return StartWithWorkerExec(ctx, "", binary, dir)
}

// StartWithWorkerExec is identical to Start, allowing callers to supply an explicit `orcad`
// executable path for spawning `--pty-daemon-worker` when `binary` speaks `pty-bridge-v1`.
func StartWithWorkerExec(ctx context.Context, workerExe, binary, dir string) (*Client, error) {
	return startWithWorkerExec(ctx, workerExe, binary, dir, false)
}

// StartManagedWithWorkerExec adopts a new helper only if the existing worker
// can retire without closing a live terminal.
func StartManagedWithWorkerExec(ctx context.Context, workerExe, binary, dir string) (*Client, error) {
	return startWithWorkerExec(ctx, workerExe, binary, dir, true)
}

func startWithWorkerExec(ctx context.Context, workerExe, binary, dir string, managed bool) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, errors.New("PTY host state directory is required")
	}
	isNative := binary == "" || binary == NativePTYBinarySentinel
	stateDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve PTY host state directory: %w", err)
	}
	if err := orcad.EnsurePrivateDir(stateDir); err != nil {
		return nil, fmt.Errorf("create PTY host state directory: %w", err)
	}
	stateInfo, err := os.Stat(stateDir)
	if err != nil {
		return nil, fmt.Errorf("inspect PTY host state directory: %w", err)
	}
	if !stateInfo.IsDir() {
		return nil, fmt.Errorf("PTY host state path is not a directory: %s", stateDir)
	}
	if runtime.GOOS != "windows" && stateInfo.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("PTY host state directory must not be accessible by group or other users: %s", stateDir)
	}

	endpoint, err := hostEndpoint(stateDir)
	if err != nil {
		return nil, err
	}
	tokenPath := filepath.Join(stateDir, "host.token")
	pidPath := filepath.Join(stateDir, "host.pid")
	binaryPath := NativePTYBinarySentinel
	if !isNative {
		var absErr error
		binaryPath, absErr = filepath.Abs(binary)
		if absErr != nil {
			return nil, fmt.Errorf("resolve PTY host binary: %w", absErr)
		}
	}
	var desiredWorker string
	if managed {
		if rw, wErr := resolveWorkerExecutable(workerExe, binaryPath); wErr == nil {
			desiredWorker = rw
		}
	}
	if client, ok := dialPublishedHost(ctx, endpoint, tokenPath, pidPath); ok {
		if !managed || managedDaemonMatchesCurrentBuild(client.Identity(), binaryPath, desiredWorker) {
			return client, nil
		}
		outcome, err := CoordinateDaemonRetirement(ctx, client.wireVersion, endpoint, tokenPath, pidPath)
		if err != nil || outcome == RetirementDeferredBusy {
			client.staleBuild = true
			return client, nil
		}
		_ = client.Close()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !isNative {
		info, err := os.Stat(binaryPath)
		if err != nil {
			return nil, fmt.Errorf("inspect PTY host binary: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("PTY host binary is not a regular file: %s", binaryPath)
		}
	}
	launchNonce, err := newClientID()
	if err != nil {
		return nil, fmt.Errorf("create PTY host launch identity: %w", err)
	}

	var cmd *exec.Cmd
	if isNative || managed || IsBridgeBinary(ctx, binaryPath) {
		resolvedWorker, wErr := resolveWorkerExecutable(workerExe, binaryPath)
		if wErr != nil {
			return nil, wErr
		}
		cmd = exec.Command(resolvedWorker,
			"--pty-daemon-worker", stateDir,
			"--pty-host", binaryPath,
			"--launch-nonce", launchNonce,
		)
	} else {
		spawnerPath, _ := os.Executable()
		cmd = exec.Command(binaryPath,
			"--socket", endpoint,
			"--token", tokenPath,
			"--pid-record", pidPath,
			"--launch-nonce", launchNonce,
			"--entry-path", binaryPath,
			"--spawner-exec-path", spawnerPath,
			"--fresh-daemon-scope",
		)
	}
	cmd.Dir = stateDir
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start PTY host: %w", err)
	}
	spawnedPID := cmd.Process.Pid
	spawnedStartMS, ok := orcad.ProcessStartTimeMS(spawnedPID)
	if !ok || spawnedStartMS <= 0 {
		spawnedStartMS = time.Now().UnixMilli()
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	waitCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var lastDialErr error
	for {
		if token, readErr := readHostToken(tokenPath); readErr == nil {
			peer := orcad.PeerExpectation{PID: spawnedPID, StartedAtMS: spawnedStartMS}
			client, dialErr := dialHostWithFallback(waitCtx, endpoint, token, peer)
			if dialErr == nil {
				if client.identity.LaunchNonce != launchNonce {
					_ = client.Close()
					return nil, errors.New("PTY endpoint was claimed by a different host")
				}
				return client, nil
			}
			lastDialErr = dialErr
		}
		select {
		case err := <-exited:
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == daemonExitOccupied {
				if client, ok := dialPublishedHost(waitCtx, endpoint, tokenPath, pidPath); ok {
					return client, nil
				}
			}
			if err == nil {
				err = errors.New("host exited before publishing its endpoint")
			}
			return nil, fmt.Errorf("PTY host startup failed: %w", err)
		case <-waitCtx.Done():
			if lastDialErr != nil {
				return nil, fmt.Errorf("wait for PTY host: %w: %v", waitCtx.Err(), lastDialErr)
			}
			return nil, fmt.Errorf("wait for PTY host: %w", waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func canonicalExecutablePath(p string) string {
	if p == "" {
		return ""
	}
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		cleaned = filepath.Clean(resolved)
	}
	return cleaned
}

func sameExecutablePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := canonicalExecutablePath(a), canonicalExecutablePath(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// managedDaemonMatchesCurrentBuild verifies both the PTY bridge binary (`EntryPath`)
// and the Go `--pty-daemon-worker` executable (`SpawnerExecPath`, plus mtime guard for
// older workers launched through a `runtime-images/current/orcad` symlink before symlink
// resolution was recorded) so idle workers from older Go `orcad` builds retire cleanly.
func managedDaemonMatchesCurrentBuild(ident Identity, binaryPath, desiredWorker string) bool {
	if !sameExecutablePath(ident.EntryPath, binaryPath) {
		return false
	}
	if desiredWorker == "" {
		return true
	}
	if ident.SpawnerExecPath != "" && !sameExecutablePath(ident.SpawnerExecPath, desiredWorker) {
		return false
	}
	if st, err := os.Stat(desiredWorker); err == nil && ident.StartedAtMS > 0 {
		if st.ModTime().UnixMilli() > int64(math.Round(ident.StartedAtMS))+1000 {
			return false
		}
	}
	return true
}

// ForceRetireHost retires the terminal host published in dir even while it
// owns live terminals, closing them. The caller stops every client of the
// host first; the next Start launches the current build.
func ForceRetireHost(ctx context.Context, dir string) (RetirementOutcome, error) {
	stateDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve PTY host state directory: %w", err)
	}
	endpoint, err := hostEndpoint(stateDir)
	if err != nil {
		return "", err
	}
	return ForceRetireDaemon(ctx, protocolVersion, endpoint, filepath.Join(stateDir, "host.token"), filepath.Join(stateDir, "host.pid"))
}

func resolveWorkerExecutable(explicitWorker, ptyBinaryPath string) (string, error) {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	var candidates []string
	if strings.TrimSpace(explicitWorker) != "" {
		candidates = append(candidates, strings.TrimSpace(explicitWorker))
	}
	if selfExe, err := os.Executable(); err == nil && selfExe != "" {
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(selfExe), ".exe"))
		if base == "orcad" || os.Getenv("GORCA_PTY_WORKER_SELF_EXEC") == "1" {
			candidates = append(candidates, selfExe)
		}
	}
	if envBin := strings.TrimSpace(os.Getenv("GORCA_ORCAD_BIN")); envBin != "" {
		candidates = append(candidates, envBin)
	}
	candidates = append(candidates, filepath.Join(filepath.Dir(ptyBinaryPath), "orcad"+ext))

	for _, cand := range candidates {
		if abs, err := filepath.Abs(cand); err == nil {
			if st, sErr := os.Stat(abs); sErr == nil && st.Mode().IsRegular() {
				return abs, nil
			}
		}
	}
	return "", fmt.Errorf("could not locate Go orcad executable to host pty-bridge-v1 worker alongside %s", ptyBinaryPath)
}

func dialHostWithFallback(ctx context.Context, endpoint, token string, peer orcad.PeerExpectation) (*Client, error) {
	c, err := DialOptions(ctx, endpoint, token, protocolVersion, binaryFramingV2, peer)
	if err != nil && strings.Contains(err.Error(), "Protocol version mismatch") {
		return DialOptions(ctx, endpoint, token, 67, binaryFraming, peer)
	}
	return c, err
}

func dialPublishedHost(ctx context.Context, endpoint, tokenPath, pidPath string) (*Client, bool) {
	token, err := readHostToken(tokenPath)
	if err != nil {
		return nil, false
	}
	pidRaw, readErr := os.ReadFile(pidPath)
	if readErr != nil {
		return nil, false
	}
	var rec Identity
	if json.Unmarshal(pidRaw, &rec) != nil || rec.PID <= 0 {
		return nil, false
	}
	startedInt := int64(math.Round(rec.StartedAtMS))
	if startedInt <= 0 || !orcad.IsSameLiveProcess(rec.PID, startedInt) {
		return nil, false
	}
	peer := orcad.PeerExpectation{PID: rec.PID, StartedAtMS: startedInt}
	probeCtx, cancel := context.WithTimeout(ctx, hostProbeTimeout)
	defer cancel()
	client, err := dialHostWithFallback(probeCtx, endpoint, token, peer)
	return client, err == nil
}

func readHostToken(path string) (string, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(contents))
	if token == "" {
		return "", errors.New("PTY host token file is empty")
	}
	return token, nil
}
