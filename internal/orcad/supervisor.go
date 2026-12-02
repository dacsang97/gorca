package orcad

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// ExitCodeConfiguration matches orcad's EX_CONFIG (78): never restart-spin on config/lock/permission errors.
	ExitCodeConfiguration = 78

	defaultStartupTimeout = 15 * time.Second
	defaultStopTimeout    = 5 * time.Second
)

// BindMode controls how supervised orcad binds its WebSocket listener.
type BindMode string

const (
	// BindModeAuto prefers local Tailscale IPv4 (100.64.0.0/10) with --refuse-public,
	// falling back to 127.0.0.1 when Tailscale is unavailable.
	BindModeAuto     BindMode = "auto"
	BindModeLoopback BindMode = "loopback"
	BindModeLAN      BindMode = "lan"
)

// ConfigurationError signals a non-retryable orcad configuration or lock failure (exit 78).
type ConfigurationError struct {
	ExitCode int
	Stderr   string
	Shared   bool // true if orcad_data_root_shared detected
}

func (e *ConfigurationError) Error() string {
	return fmt.Sprintf("orcad exited with configuration error (code %d): %s", e.ExitCode, strings.TrimSpace(e.Stderr))
}

// Readiness describes the JSON line emitted by `orcad.js --json`.
type Readiness struct {
	Type               string         `json:"type"`
	SchemaVersion      int            `json:"schemaVersion"`
	RuntimeID          string         `json:"runtimeId"`
	Endpoint           string         `json:"endpoint"`
	BoundEndpoint      string         `json:"boundEndpoint"`
	AdvertisedEndpoint string         `json:"advertisedEndpoint"`
	Health             *OrcadHealth   `json:"health,omitempty"`
}

type OrcadHealth struct {
	PID          int    `json:"pid"`
	BuildVersion string `json:"buildVersion"`
	BuildHash    string `json:"buildHash"`
	NodeVersion  string `json:"nodeVersion"`
}

// RuntimeInfo captures the live connection parameters for either an attached or supervised orcad.
type RuntimeInfo struct {
	UserDataDir string
	Metadata    *RuntimeMetadata
	Readiness   *Readiness
	Owned       bool
	Bundled     bool
	BindHost    string
	BindMode    BindMode
	PID         int
	StartedAt   time.Time
}

// ProbeFunc tests whether a discovered RuntimeMetadata corresponds to a live, responsive orcad.
type ProbeFunc func(ctx context.Context, meta *RuntimeMetadata) error

type SupervisorOptions struct {
	UserDataDir      string
	ResourceDirs     []string
	BindMode         BindMode
	ExplicitBindIP   string
	StartupTimeout   time.Duration
	Probe            ProbeFunc
	AutoDownload     bool
	DownloadCacheDir string
	ReleaseRepo      string
	ReleaseTag       string
	Logger           func(format string, args ...any)
}

// Supervisor attaches to an already-running orcad or spawns and manages a zero-Electron orcad child.
type Supervisor struct {
	opts SupervisorOptions

	mu     sync.Mutex
	cmd    *exec.Cmd
	info   *RuntimeInfo
	exited chan error
}

func NewSupervisor(opts SupervisorOptions) *Supervisor {
	if opts.BindMode == "" {
		opts.BindMode = BindModeAuto
	}
	if opts.StartupTimeout <= 0 {
		opts.StartupTimeout = defaultStartupTimeout
	}
	if opts.Logger == nil {
		opts.Logger = func(string, ...any) {}
	}
	return &Supervisor{opts: opts}
}

// ResolveBindTarget computes the literal --bind host and whether --refuse-public should be passed.
func ResolveBindTarget(mode BindMode, explicitIP string, tailscaleDetector func() string) (host string, refusePublic bool) {
	if explicitIP != "" {
		return explicitIP, mode != BindModeLAN
	}
	switch mode {
	case BindModeLAN:
		return "0.0.0.0", false
	case BindModeLoopback:
		return "127.0.0.1", true
	default: // BindModeAuto (Tailscale-first)
		if tailscaleDetector == nil {
			tailscaleDetector = DetectTailscaleIPv4
		}
		if tsIP := tailscaleDetector(); tsIP != "" {
			return tsIP, true
		}
		return "127.0.0.1", true
	}
}

// Start attaches to an already-running orcad if reachable, otherwise spawns bundled/dev orcad.js --json.
func (s *Supervisor) Start(ctx context.Context) (*RuntimeInfo, error) {
	userDataDir := s.opts.UserDataDir
	if userDataDir == "" {
		var err error
		userDataDir, err = ResolveUserDataDir()
		if err != nil {
			return nil, err
		}
	}
	if err := EnsurePrivateDir(userDataDir); err != nil {
		return nil, fmt.Errorf("orcad: ensure userDataDir: %w", err)
	}

	// 1. Try attaching to an already-running orcad first.
	if meta, err := ReadRuntimeMetadata(userDataDir); err == nil {
		if s.probeAlive(ctx, meta) {
			info := &RuntimeInfo{
				UserDataDir: userDataDir,
				Metadata:    meta,
				Owned:       false,
				BindMode:    s.opts.BindMode,
				PID:         meta.PID,
				StartedAt:   time.Now(),
			}
			if ws, ok := meta.FindTransport("websocket"); ok {
				info.BindHost = ws.Endpoint
			}
			s.mu.Lock()
			s.info = info
			s.mu.Unlock()
			s.opts.Logger("orcad: attached to existing runtime pid=%d runtimeId=%s", meta.PID, meta.RuntimeID)
			return info, nil
		}
	}

	// 2. Spawn zero-Electron orcad sidecar.
	return s.spawnLocked(ctx, userDataDir, s.opts.BindMode)
}

func (s *Supervisor) probeAlive(ctx context.Context, meta *RuntimeMetadata) bool {
	if meta == nil || meta.PID <= 0 {
		return false
	}
	if s.opts.Probe != nil {
		pctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		return s.opts.Probe(pctx, meta) == nil
	}
	// Fallback without RPC probe: check if local unix socket exists.
	if t, ok := meta.FindTransport("unix"); ok {
		_, err := os.Stat(t.Endpoint)
		return err == nil
	}
	return false
}

func (s *Supervisor) spawnLocked(ctx context.Context, userDataDir string, mode BindMode) (*RuntimeInfo, error) {
	paths, err := ResolveBundledOrcad(s.opts.ResourceDirs...)
	if err != nil && s.opts.AutoDownload && s.opts.DownloadCacheDir != "" {
		s.opts.Logger("orcad: local runtime not found; downloading release from GitHub...")
		dlCtx, dlCancel := context.WithTimeout(ctx, 5*time.Minute)
		paths, err = DownloadOrcad(dlCtx, DownloadOptions{
			CacheDir: s.opts.DownloadCacheDir,
			Repo:     s.opts.ReleaseRepo,
			Tag:      s.opts.ReleaseTag,
			Logger:   s.opts.Logger,
		})
		dlCancel()
	}
	if err != nil {
		return nil, err
	}
	bindHost, refusePublic := ResolveBindTarget(mode, s.opts.ExplicitBindIP, DetectTailscaleIPv4)
	args := []string{
		paths.OrcadJS,
		"--json",
		"--no-pairing",
		"--bind", bindHost,
	}
	if refusePublic {
		args = append(args, "--refuse-public")
	}

	cmd := exec.Command(paths.NodeBinary, args...)
	cmd.Env = buildOrcadEnv(os.Environ(), userDataDir)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("orcad: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("orcad: stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("orcad: start %s: %w", paths.NodeBinary, err)
	}

	var stderrMu sync.Mutex
	var stderrBuf strings.Builder
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			stderrMu.Lock()
			if stderrBuf.Len() < 16*1024 {
				stderrBuf.WriteString(line)
				stderrBuf.WriteByte('\n')
			}
			stderrMu.Unlock()
		}
	}()

	readyCh := make(chan Readiness, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var r Readiness
			if err := json.Unmarshal([]byte(line), &r); err == nil && r.Type == "orca_server_ready" {
				select {
				case readyCh <- r:
				default:
				}
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()

	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	timer := time.NewTimer(s.opts.StartupTimeout)
	defer timer.Stop()

	var readiness Readiness
	select {
	case readiness = <-readyCh:
	case waitErr := <-exited:
		stderrMu.Lock()
		errText := stderrBuf.String()
		stderrMu.Unlock()
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == ExitCodeConfiguration {
			return nil, &ConfigurationError{
				ExitCode: exitErr.ExitCode(),
				Stderr:   errText,
				Shared:   strings.Contains(errText, "orcad_data_root_shared"),
			}
		}
		return nil, fmt.Errorf("orcad exited before ready (%v): %s", waitErr, strings.TrimSpace(errText))
	case <-timer.C:
		_ = signalTerminate(cmd.Process)
		return nil, fmt.Errorf("orcad startup timed out after %s", s.opts.StartupTimeout)
	case <-ctx.Done():
		_ = signalTerminate(cmd.Process)
		return nil, ctx.Err()
	}

	// Read orca-runtime.json (poll briefly in case file rename raced with stdout flush).
	var meta *RuntimeMetadata
	deadline := time.Now().Add(3 * time.Second)
	for {
		var rerr error
		meta, rerr = ReadRuntimeMetadata(userDataDir)
		if rerr == nil && meta.RuntimeID == readiness.RuntimeID {
			break
		}
		if time.Now().After(deadline) {
			if rerr != nil {
				_ = signalTerminate(cmd.Process)
				return nil, fmt.Errorf("orcad ready but runtime metadata unreadable: %w", rerr)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	info := &RuntimeInfo{
		UserDataDir: userDataDir,
		Metadata:    meta,
		Readiness:   &readiness,
		Owned:       true,
		Bundled:     paths.Bundled,
		BindHost:    bindHost,
		BindMode:    mode,
		PID:         cmd.Process.Pid,
		StartedAt:   time.Now(),
	}
	s.mu.Lock()
	s.cmd = cmd
	s.info = info
	s.exited = exited
	s.mu.Unlock()
	s.opts.Logger("orcad: supervised pid=%d bind=%s runtimeId=%s", info.PID, bindHost, meta.RuntimeID)
	return info, nil
}

// RestartWithBindMode stops a Gorca-owned orcad and restarts it with a new BindMode.
// Detached PTY daemons survive restart cleanly.
func (s *Supervisor) RestartWithBindMode(ctx context.Context, mode BindMode) (*RuntimeInfo, error) {
	s.mu.Lock()
	info := s.info
	s.mu.Unlock()
	if info != nil && !info.Owned {
		return nil, errors.New("orcad: cannot restart an externally attached orcad instance")
	}
	userDataDir := s.opts.UserDataDir
	if info != nil && info.UserDataDir != "" {
		userDataDir = info.UserDataDir
	}
	if err := s.Stop(); err != nil {
		return nil, err
	}
	s.opts.BindMode = mode
	return s.spawnLocked(ctx, userDataDir, mode)
}

// Info returns the current RuntimeInfo snapshot, or nil if not started.
func (s *Supervisor) Info() *RuntimeInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.info == nil {
		return nil
	}
	cp := *s.info
	return &cp
}

// Exited returns a channel that receives once if a Gorca-owned orcad process exits.
func (s *Supervisor) Exited() <-chan error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

// Stop terminates a Gorca-owned orcad cleanly. If Gorca attached to a pre-existing orcad, Stop is a no-op.
func (s *Supervisor) Stop() error {
	s.mu.Lock()
	cmd := s.cmd
	info := s.info
	exited := s.exited
	s.cmd = nil
	s.info = nil
	s.exited = nil
	s.mu.Unlock()

	if cmd == nil || cmd.Process == nil || info == nil || !info.Owned {
		return nil
	}
	_ = signalTerminate(cmd.Process)
	select {
	case <-exited:
		return nil
	case <-time.After(defaultStopTimeout):
		_ = cmd.Process.Kill()
		<-exited
		return nil
	}
}

// buildOrcadEnv propagates BOTH ORCA_USER_DATA and ORCA_USER_DATA_PATH plus ORCA_DISABLE_BROWSER_PROVIDER=1.
func buildOrcadEnv(base []string, userDataDir string) []string {
	filtered := make([]string, 0, len(base)+4)
	for _, kv := range base {
		if strings.HasPrefix(kv, "ORCA_USER_DATA=") ||
			strings.HasPrefix(kv, "ORCA_USER_DATA_PATH=") ||
			strings.HasPrefix(kv, "ORCA_DISABLE_BROWSER_PROVIDER=") {
			continue
		}
		filtered = append(filtered, kv)
	}
	filtered = append(filtered,
		"ORCA_USER_DATA="+userDataDir,
		"ORCA_USER_DATA_PATH="+userDataDir,
		"ORCA_DISABLE_BROWSER_PROVIDER=1",
	)
	return filtered
}
