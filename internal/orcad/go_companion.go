package orcad

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const GoCandidateVersion = "gorca-go-dev"

// ErrRuntimeExitUnconfirmed means a replacement might still own the profile.
var ErrRuntimeExitUnconfirmed = errors.New("orcad: replacement runtime exit not confirmed")

func (s *Supervisor) startGoCompanion(ctx context.Context, dir, previousImage string) (*RuntimeInfo, error) {
	if !filepath.IsAbs(dir) || s.opts.Probe == nil {
		return nil, errors.New("orcad: native Go runtime requires an absolute profile directory and a runtime probe")
	}
	if info, err := s.awaitAvailableGoCompanion(ctx, dir); info != nil || err != nil {
		return info, err
	}
	// Do not overwrite runtime-images/current or launch competing processes
	// while the previous one is still starting, stuck, or shutting down.
	if pending := s.UnconfirmedRuntime(); pending != nil {
		return nil, fmt.Errorf("%w: canceled Orcad launch (PID %d)", ErrRuntimeExitUnconfirmed, pending.PID)
	}
	if pid, _ := findLiveOrcadHolder(dir); pid > 0 {
		return nil, fmt.Errorf("%w: profile is still held by Orcad (PID %d)", ErrRuntimeExitUnconfirmed, pid)
	}

	var replacedImage string
	if s.managesRuntimeImages() {
		replacedImage = RuntimeImageDigest(dir, filepath.Join(dir, runtimeImageDir, runtimeImageCurrentDir, filepath.Base(s.opts.GoCompanion)))
	}
	var bundle NativeOrcadBundle
	var err error
	if previousImage != "" {
		image, err := verifiedRuntimeImage(dir, previousImage, filepath.Base(s.opts.GoCompanion))
		if err != nil {
			return nil, fmt.Errorf("orcad: load previous runtime image: %w", err)
		}
		if stable, actErr := activateRuntimeImage(dir, image, previousImage); actErr == nil {
			image = stable
			// Updates restart through here: the app may have been replaced since the last record.
			recordDesktopSource(image)
			_ = activateStagedConPTYAssets(dir, previousImage)
		}
		cliImage := image
		if stagedCLI, cliDigest, cErr := verifiedCompanionCLIImage(dir, previousImage); cErr == nil {
			cliImage = stagedCLI
			if stableCLI, actErr := activateRuntimeImage(dir, stagedCLI, cliDigest); actErr == nil {
				cliImage = stableCLI
			}
		}
		bundle.OrcadBinary, bundle.OrcaCLIBinary = image, cliImage
	} else if strings.TrimSpace(s.opts.GoCompanion) != "" {
		if !filepath.IsAbs(s.opts.GoCompanion) {
			return nil, errors.New("orcad: GoCompanion executable path must be absolute")
		}
		compDir := filepath.Dir(s.opts.GoCompanion)
		if s.opts.ResolveHelpers == nil {
			bundle, err = VerifyNativeOrcadBundle(compDir, s.opts.RequireSignedManifest)
		}
		if s.opts.ResolveHelpers != nil {
			bundle, err = VerifyPackagedOrcad(compDir)
		}
		if err != nil {
			return nil, err
		}
		bundle.OrcadBinary = s.opts.GoCompanion
	} else {
		bundle, err = ResolveBundledNativeOrcad(s.opts.RequireSignedManifest, s.opts.ResourceDirs...)
		if err != nil {
			return nil, err
		}
	}
	if s.opts.ResolveHelpers != nil {
		helpers, err := s.opts.ResolveHelpers(ctx)
		if err != nil {
			return nil, fmt.Errorf("orcad: provision runtime helpers: %w", err)
		}
		bundle.PtyHostBinary, bundle.WatcherBinary, bundle.WebClientRoot = helpers.PtyHostBinary, helpers.WatcherBinary, helpers.WebClientRoot
		bundle.HelperGeneration = helpers.HelperGeneration
	}

	freshDir := false
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, statErr := os.Lstat(dir); errors.Is(statErr, os.ErrNotExist) {
		freshDir = true
	}
	if err := EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	if freshDir {
		if err := WritePrivateFileAtomic(filepath.Join(dir, ".gorca-go-orcad"), []byte("gorca-go-orcad\n")); err != nil {
			return nil, err
		}
	}
	if bundle.RuntimeImageSHA256 != "" {
		origOrcad := bundle.OrcadBinary
		origCLI := bundle.OrcaCLIBinary
		image, err := stageRuntimeImage(dir, origOrcad, bundle.RuntimeImageSHA256)
		if err != nil {
			return nil, fmt.Errorf("orcad: stage packaged runtime: %w", err)
		}
		if stable, actErr := activateRuntimeImage(dir, image, bundle.RuntimeImageSHA256); actErr == nil {
			image = stable
			recordDesktopSource(image)
		}
		cliImage := image
		if bundle.CLIImageSHA256 != "" && origCLI != "" && origCLI != origOrcad {
			if stagedCLI, cErr := stageCompanionCLIImage(dir, origCLI, bundle.RuntimeImageSHA256, bundle.CLIImageSHA256); cErr == nil {
				cliImage = stagedCLI
				if stableCLI, actErr := activateRuntimeImage(dir, stagedCLI, bundle.CLIImageSHA256); actErr == nil {
					cliImage = stableCLI
				}
			}
		}
		if bundle.ConPTYDir != "" && bundle.ConPTYDLLSHA256 != "" && bundle.OpenConsoleSHA256 != "" {
			_ = stageConPTYAssets(dir, bundle.ConPTYDir, bundle.RuntimeImageSHA256, bundle.ConPTYDLLSHA256, bundle.OpenConsoleSHA256)
			_ = activateConPTYAssets(dir, bundle.ConPTYDir, bundle.ConPTYDLLSHA256, bundle.OpenConsoleSHA256)
		}
		bundle.OrcadBinary, bundle.OrcaCLIBinary = image, cliImage
	}
	// A different supervisor may have won the profile while helpers were staged.
	if info, err := s.awaitAvailableGoCompanion(ctx, dir); info != nil || err != nil {
		return info, err
	}
	logPath := filepath.Join(dir, "orcad-go.log")
	logs, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_ = restrictPathOwnerOnly(logPath, false)
	startOffset, _ := logs.Seek(0, io.SeekEnd)

	ptyArg := "native"
	if os.Getenv("GORCA_LEGACY_PTY_BRIDGE") == "1" && bundle.PtyHostBinary != "" {
		ptyArg = bundle.PtyHostBinary
	}
	watcherArg := "native"
	if os.Getenv("GORCA_LEGACY_WATCHER") == "1" && bundle.WatcherBinary != "" {
		watcherArg = bundle.WatcherBinary
	}
	args := []string{
		"-data-dir", dir,
		"-allow-deferred-import",
		"-pty-host", ptyArg,
		"-file-watcher", watcherArg,
		"-orca-cli", bundle.OrcaCLIBinary,
	}
	if bundle.HelperGeneration != "" {
		args = append(args, "--helper-generation", bundle.HelperGeneration)
	}
	// In BindModeAuto (with no explicit IP), let `orcad`'s `OpenHostListener` + `SourceAdmissionGuard`
	// (`runtime-network-source-policy.json`) + `WidenToNetwork()` manage loopback vs LAN/Tailscale seamlessly!
	bindHost := "127.0.0.1"
	if strings.TrimSpace(s.opts.ExplicitBindIP) != "" || s.opts.BindMode == BindModeLoopback || s.opts.BindMode == BindModeLAN {
		var refusePublic bool
		bindHost, refusePublic = ResolveBindTarget(s.opts.BindMode, s.opts.ExplicitBindIP, DetectTailscaleIPv4)
		args = append(args, "--bind", bindHost)
		if refusePublic {
			args = append(args, "--refuse-public")
		}
	}
	if bundle.WebClientRoot != "" {
		args = append(args, "--web-client-root", bundle.WebClientRoot)
	}

	// Name who starts this Orcad. A second launch while one already runs is
	// otherwise indistinguishable in the log from an ordinary restart.
	WriteLifecycleLine(logs, "launch", map[string]any{"by": TraceCurrentProcess(0)})

	cmd := exec.Command(bundle.OrcadBinary, args...)
	cmd.Env = scrubCompanionEnv(os.Environ())
	// Redirect BOTH stdout and stderr directly to `orcad-go.log` (never a parent-owned pipe)
	// so `os.Exit(0)` of the MyGo UI process NEVER causes `EPIPE`/`SIGPIPE` in the detached `orcad` daemon!
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := ctx.Err(); err != nil {
		_ = logs.Close()
		return nil, err
	}
	proc, err := launchCompanion(cmd, dir, logPath, s.opts.Logger)
	_ = logs.Close()
	if err != nil {
		return nil, fmt.Errorf("orcad: launch native Go orcad: %w", err)
	}
	exit := proc.exit
	// startWithImage bounds lock acquisition, incumbent waiting and readiness with
	// one deadline; do not reset the startup budget after spawning.

	var (
		readiness  Readiness
		hasReady   bool
		readCursor = startOffset
		partial    string
	)
	pollNewReadiness := func() {
		if hasReady {
			return
		}
		rf, oErr := os.Open(logPath)
		if oErr != nil {
			return
		}
		defer rf.Close()
		if _, sErr := rf.Seek(readCursor, io.SeekStart); sErr != nil {
			return
		}
		chunk, rErr := io.ReadAll(io.LimitReader(rf, 256<<10))
		if rErr != nil || len(chunk) == 0 {
			return
		}
		readCursor += int64(len(chunk))
		combined := partial + string(bytes.ReplaceAll(chunk, []byte("\r\n"), []byte("\n")))
		lines := strings.Split(combined, "\n")
		partial = lines[len(lines)-1]
		for _, rawLine := range lines[:len(lines)-1] {
			line := strings.TrimSpace(rawLine)
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var r Readiness
			if json.Unmarshal([]byte(line), &r) == nil && r.Type == "orca_server_ready" && r.RuntimeID != "" {
				readiness = r
				hasReady = true
				return
			}
		}
	}

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		pollNewReadiness()
		expectedRuntimeID := ""
		if hasReady {
			expectedRuntimeID = readiness.RuntimeID
		}
		if info := s.probeGoCompanionWithIdentity(ctx, dir, proc.pid, expectedRuntimeID); info != nil && ctx.Err() == nil {
			if hasReady {
				info.Readiness = &readiness
			}
			info.BindHost = bindHost
			info.BindMode = s.opts.BindMode
			if ws, ok := info.Metadata.FindTransport("websocket"); ok && ws.Endpoint != "" {
				info.BindHost = ws.Endpoint
			}
			s.mu.Lock()
			s.info = cloneRuntimeInfo(info)
			s.exited = exit
			s.orcadBin = bundle.OrcadBinary
			s.mu.Unlock()
			runningImage := bundle.RuntimeImageSHA256
			if previousImage != "" {
				runningImage = previousImage
			}
			if s.managesRuntimeImages() && runningImage != "" {
				pruneRuntimeImages(dir, runningImage, replacedImage)
			}
			return info, nil
		}
		select {
		case err := <-exit:
			return s.companionStartupExit(ctx, dir, proc.pid, logPath, startOffset, err)
		case <-ctx.Done():
			cause := ctx.Err()
			if proc.startedAt > 0 {
				// A slow startup may not own its lock or publish metadata yet.
				// Keep watching this exact incarnation even after the caller
				// times out, so a late startup receives the stop request.
				go s.stopCanceledCompanionWhenOwned(dir, bundle.OrcadBinary, proc)
				if isExactLiveRuntime(proc.pid, proc.startedAt) {
					requestGracefulProcessStop(context.Background(), proc.pid, proc.startedAt, true)
				}
			}
			grace := time.NewTimer(defaultStopTimeout)
			defer grace.Stop()
			select {
			case <-exit:
				s.mu.Lock()
				if s.info != nil && s.info.PID == proc.pid {
					s.info = nil
				}
				s.mu.Unlock()
			case <-grace.C:
				if isExactLiveRuntime(proc.pid, proc.startedAt) {
					s.mu.Lock()
					s.pending = &RuntimeMetadata{PID: proc.pid, StartedAt: proc.startedAt}
					s.mu.Unlock()
				}
				return nil, fmt.Errorf("%w (PID %d): %v; see %s", ErrRuntimeExitUnconfirmed, proc.pid, cause, logPath)
			}
			return nil, fmt.Errorf("orcad: wait for native Go orcad: %w; see %s", cause, logPath)
		case <-ticker.C:
		}
	}
}

// awaitAvailableGoCompanion never treats an unresponsive live profile owner as
// permission to launch a replacement. A nil result permits launch only once no
// live owner remains; a responsive owner is attached without modifying its profile.
func (s *Supervisor) awaitAvailableGoCompanion(ctx context.Context, dir string) (*RuntimeInfo, error) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	holderPID := 0
	for {
		if err := ctx.Err(); err != nil {
			if holderPID > 0 {
				return nil, fmt.Errorf("%w: wait for live profile owner (PID %d): %w", ErrInstanceLockHeld, holderPID, err)
			}
			return nil, fmt.Errorf("orcad: wait for live profile owner: %w", err)
		}
		holderPID, _ = findLiveOrcadHolder(dir)
		if info := s.probeGoCompanion(ctx, dir, holderPID); info != nil {
			return info, nil
		}
		if holderPID <= 0 {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: wait for live profile owner (PID %d): %w", ErrInstanceLockHeld, holderPID, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) companionStartupExit(ctx context.Context, dir string, failedPID int, logPath string, startOffset int64, err error) (*RuntimeInfo, error) {
	var exitErr interface{ ExitCode() int }
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != ExitCodeConfiguration {
		return nil, fmt.Errorf("orcad: native Go orcad exited before ready (%v); see %s", err, logPath)
	}
	configErr := &ConfigurationError{ExitCode: exitErr.ExitCode(), Stderr: "see " + logPath}
	// Exit 78 also covers real configuration failures. Only a fresh lock-conflict
	// diagnostic and a different live owner justify waiting to attach a winner.
	if !companionLogHasLockConflict(logPath, startOffset) {
		return nil, configErr
	}
	if holderPID, _ := findLiveOrcadHolder(dir); holderPID <= 0 || holderPID == failedPID {
		return nil, configErr
	}
	if info, waitErr := s.awaitAvailableGoCompanion(ctx, dir); info != nil {
		return info, nil
	} else if waitErr != nil {
		return nil, errors.Join(configErr, waitErr)
	}
	return nil, configErr
}

func companionLogHasLockConflict(logPath string, startOffset int64) bool {
	logs, err := os.Open(logPath)
	if err != nil {
		return false
	}
	defer logs.Close()
	stat, err := logs.Stat()
	if err != nil || startOffset < 0 || startOffset >= stat.Size() {
		return false
	}
	lines := bufio.NewScanner(io.NewSectionReader(logs, startOffset, stat.Size()-startOffset))
	for lines.Scan() {
		if strings.Contains(lines.Text(), ErrInstanceLockHeld.Error()) {
			return true
		}
	}
	return false
}

func (s *Supervisor) stopCanceledCompanionWhenOwned(dir, binary string, proc *companionProcess) {
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(s.opts.StartupTimeout)
	for time.Now().Before(deadline) && isExactLiveRuntime(proc.pid, proc.startedAt) {
		holder, started := findLiveOrcadHolder(dir)
		if holder == proc.pid && started == proc.startedAt {
			target := &RuntimeMetadata{PID: proc.pid, StartedAt: proc.startedAt}
			if meta, err := ReadRuntimeMetadata(dir); err == nil && meta.PID == proc.pid &&
				meta.StartedAt == proc.startedAt {
				target = meta
				s.mu.Lock()
				if s.info == nil || s.info.PID == proc.pid {
					s.info = &RuntimeInfo{UserDataDir: dir, Metadata: meta, PID: meta.PID, Owned: true, Bundled: true}
					s.exited = proc.exit
					s.orcadBin = binary
				}
				s.mu.Unlock()
			}
			if _, err := writeTargetedStopRequest(dir, target); err == nil {
				return
			}
		}
		<-ticker.C
	}
}

func scrubCompanionEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		up := strings.ToUpper(k)
		switch up {
		case "ORCA_USER_DATA",
			"ORCA_USER_DATA_PATH",
			"ORCA_INSTANCE_ID",
			"GORCA_PROFILE", "GORCA_DEV_PROFILE", "GORCA_USER_DATA", "GORCA_USER_DATA_PATH", "GORCA_GO_ORCAD_PROFILE",
			"GORCA_CLI_MULTICALL", "ORCA_CLI_MULTICALL", "GORCA_CLI_COMMAND", "ORCA_CLI_COMMAND",
			"GORCA_DAEMON_BIN", "GORCA_CLI_BIN", "GORCA_ORCAD_BIN", "GORCA_ORCA_CLI_BIN",
			"GORCA_PARALLEL_DEV_SNAPSHOT",
			"GORCA_TEST_ORCA_SOURCE",
			"ORCA_RUNTIME_SOURCE_ID",
			"ORCA_RUNTIME_SOURCE_INCARNATION",
			"ORCA_RUNTIME_SOURCE_PROFILE_PATH",
			"ELECTRON_RUN_AS_NODE",
			"NODE_OPTIONS",
			"NODE_REPL_EXTERNAL_MODULE":
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (s *Supervisor) probeGoCompanion(ctx context.Context, dir string, expectedPID int) *RuntimeInfo {
	return s.probeGoCompanionWithIdentity(ctx, dir, expectedPID, "")
}

func (s *Supervisor) probeGoCompanionWithIdentity(ctx context.Context, dir string, expectedPID int, expectedRuntimeID string) *RuntimeInfo {
	root, err := os.Lstat(dir)
	if err != nil || !root.IsDir() {
		return nil
	}
	marker, err := os.Lstat(filepath.Join(dir, ".gorca-go-orcad"))
	if err != nil || !marker.Mode().IsRegular() {
		return nil
	}
	meta, err := ReadRuntimeMetadata(dir)
	if err != nil {
		return nil
	}
	if expectedPID != 0 && meta.PID != expectedPID {
		return nil
	}
	if expectedRuntimeID != "" && meta.RuntimeID != expectedRuntimeID {
		return nil
	}
	if meta.PID <= 0 || meta.StartedAt <= 0 || !IsSameLiveProcess(meta.PID, meta.StartedAt) {
		return nil
	}
	if !s.probeAlive(ctx, meta) {
		return nil
	}
	bindHost := "127.0.0.1"
	if ws, ok := meta.FindTransport("websocket"); ok && ws.Endpoint != "" {
		bindHost = ws.Endpoint
	}
	info := &RuntimeInfo{
		UserDataDir: dir,
		Metadata:    meta,
		BindHost:    bindHost,
		BindMode:    s.opts.BindMode,
		PID:         meta.PID,
		StartedAt:   time.UnixMilli(meta.StartedAt),
		Bundled:     true,
		Owned:       false,
	}
	s.mu.Lock()
	s.info = cloneRuntimeInfo(info)
	s.mu.Unlock()
	return info
}
