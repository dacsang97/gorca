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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if binary == "" || dir == "" {
		return nil, errors.New("PTY host binary and state directory are required")
	}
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
	if client, ok := dialPublishedHost(ctx, endpoint, tokenPath, pidPath); ok {
		return client, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	binaryPath, err := filepath.Abs(binary)
	if err != nil {
		return nil, fmt.Errorf("resolve PTY host binary: %w", err)
	}
	info, err := os.Stat(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("inspect PTY host binary: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("PTY host binary is not a regular file: %s", binaryPath)
	}
	launchNonce, err := newClientID()
	if err != nil {
		return nil, fmt.Errorf("create PTY host launch identity: %w", err)
	}
	spawnerPath, _ := os.Executable()
	cmd := exec.Command(binaryPath,
		"--socket", endpoint,
		"--token", tokenPath,
		"--pid-record", pidPath,
		"--launch-nonce", launchNonce,
		"--entry-path", binaryPath,
		"--spawner-exec-path", spawnerPath,
		"--fresh-daemon-scope",
	)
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
			client, dialErr := DialOptions(waitCtx, endpoint, token, protocolVersion, binaryFraming, peer)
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
	client, err := DialOptions(probeCtx, endpoint, token, protocolVersion, binaryFraming, peer)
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
