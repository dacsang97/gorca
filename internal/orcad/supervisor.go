package orcad

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	Shared   bool
}

func (e *ConfigurationError) Error() string {
	return fmt.Sprintf("orcad exited with configuration error (code %d): %s", e.ExitCode, strings.TrimSpace(e.Stderr))
}

// Readiness describes the JSON line emitted by `orcad --json`.
type Readiness struct {
	Type               string       `json:"type"`
	SchemaVersion      int          `json:"schemaVersion"`
	RuntimeID          string       `json:"runtimeId"`
	Endpoint           string       `json:"endpoint"`
	BoundEndpoint      string       `json:"boundEndpoint"`
	AdvertisedEndpoint string       `json:"advertisedEndpoint"`
	Health             *OrcadHealth `json:"health,omitempty"`
}

type TerminalDaemonHealth struct {
	State             string `json:"state"`
	OwnsFreshSessions bool   `json:"ownsFreshSessions"`
	PID               int    `json:"pid,omitempty"`
	EntryPath         string `json:"entryPath,omitempty"`
	ProtocolVersion   int    `json:"protocolVersion,omitempty"`
}

type OrcadHealth struct {
	PID            int                   `json:"pid"`
	BuildVersion   string                `json:"buildVersion"`
	BuildHash      string                `json:"buildHash,omitempty"`
	NodeVersion    string                `json:"nodeVersion,omitempty"`
	TerminalDaemon *TerminalDaemonHealth `json:"terminalDaemon,omitempty"`
}

// RuntimeInfo captures the live connection parameters for an attached or detached native Go orcad.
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
	UserDataDir           string
	AttachOnly            bool
	GoCompanion           string // optional explicit path to native Go `orcad` binary
	RequireSignedManifest bool   // true in packaged MyGo builds (`gorca-native-manifest.json` required)
	ResourceDirs          []string
	BindMode              BindMode
	ResolveHelpers        func(context.Context) (NativeOrcadBundle, error)
	ExplicitBindIP        string
	StartupTimeout        time.Duration
	Probe                 ProbeFunc
	Logger                func(format string, args ...any)
}

type runtimeUpdateKey struct{}

type runtimeUpdateLease struct {
	supervisor *Supervisor
	gate       chan struct{}
	active     bool
}

// BeginRuntimeUpdate reserves the start gate across a runtime update and rollback.
// Starts using the returned context may run while the reservation is active.
func (s *Supervisor) BeginRuntimeUpdate(ctx context.Context) (context.Context, func(), error) {
	if !s.CanRestart() {
		return nil, nil, errors.New("orcad: cannot update an attach-only runtime")
	}
	select {
	case s.startGate <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-s.startGate
		return nil, nil, err
	}
	lease := &runtimeUpdateLease{supervisor: s, gate: make(chan struct{}, 1), active: true}
	lease.gate <- struct{}{}
	release := func() {
		<-lease.gate
		defer func() { lease.gate <- struct{}{} }()
		if lease.active {
			lease.active = false
			<-s.startGate
		}
	}
	return context.WithValue(ctx, runtimeUpdateKey{}, lease), release, nil
}

func (s *Supervisor) acquireStartGate(ctx context.Context) (func(), error) {
	if lease, ok := ctx.Value(runtimeUpdateKey{}).(*runtimeUpdateLease); ok && lease.supervisor == s {
		select {
		case <-lease.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if lease.active {
			if err := ctx.Err(); err != nil {
				lease.gate <- struct{}{}
				return nil, err
			}
			return func() { lease.gate <- struct{}{} }, nil
		}
		lease.gate <- struct{}{}
	}
	select {
	case s.startGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-s.startGate
			return nil, err
		}
		return func() { <-s.startGate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Supervisor attaches to an already-running native Go `orcad` or spawns a detached zero-Node Go `orcad` companion.
type Supervisor struct {
	opts      SupervisorOptions
	startGate chan struct{}

	mu       sync.Mutex
	info     *RuntimeInfo
	pending  *RuntimeMetadata // a launch canceled before it confirmed exit
	exited   <-chan error
	orcadBin string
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
	return &Supervisor{opts: opts, startGate: make(chan struct{}, 1)}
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

// Start attaches to an already-running native Go `orcad` if reachable, otherwise launches the bundled native Go `orcad`.
// Never falls back to Node.js, Bun, Electron, or remote runtime downloads.
func (s *Supervisor) Start(ctx context.Context) (*RuntimeInfo, error) {
	return s.startWithImage(ctx, "")
}

// StartRuntimeImage starts an incumbent packaged runtime again after a failed update.
func (s *Supervisor) StartRuntimeImage(ctx context.Context, digest string) (*RuntimeInfo, error) {
	if !s.managesRuntimeImages() || !validRuntimeImageDigest(digest) {
		return nil, errors.New("orcad: previous verified runtime image is unavailable")
	}
	return s.startWithImage(ctx, digest)
}

func (s *Supervisor) startWithImage(ctx context.Context, digest string) (*RuntimeInfo, error) {
	absDir, err := s.profilePath()
	if err != nil {
		return nil, err
	}
	if s.opts.AttachOnly {
		return s.awaitAttachedRuntime(ctx, absDir)
	}

	// Wait for an in-flight launch before probing again. An unready runtime
	// has no metadata yet, so parallel callers would each try to spawn it.
	release, err := s.acquireStartGate(ctx)
	if err != nil {
		if pid, _ := findLiveOrcadHolder(absDir); pid > 0 {
			return nil, fmt.Errorf("%w: wait for ongoing runtime startup (owner PID %d): %w", ErrInstanceLockHeld, pid, err)
		}
		return nil, err
	}
	defer release()
	startupCtx, cancel := context.WithTimeout(ctx, s.opts.StartupTimeout)
	defer cancel()
	info, err := s.startGoCompanion(startupCtx, absDir, digest)
	if errors.Is(err, ErrInstanceLockHeld) {
		return nil, fmt.Errorf("%w: %w", ErrRuntimeExitUnconfirmed, err)
	}
	return info, err
}

func (s *Supervisor) profilePath() (string, error) {
	userDataDir := strings.TrimSpace(s.opts.UserDataDir)
	if userDataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("orcad: resolve home dir: %w", err)
		}
		userDataDir = filepath.Join(home, ".gorca", "orcad-profile")
	}
	return filepath.Abs(userDataDir)
}

func (s *Supervisor) awaitAttachedRuntime(ctx context.Context, dir string) (*RuntimeInfo, error) {
	if !filepath.IsAbs(dir) || s.opts.Probe == nil {
		return nil, errors.New("orcad: attach-only mode requires an absolute candidate profile and a runtime probe")
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.StartupTimeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("orcad: no verified Go runtime in candidate profile: %w", err)
		}
		if info := s.probeGoCompanion(ctx, dir, 0); info != nil {
			return info, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("orcad: no verified Go runtime in candidate profile: %w", ctx.Err())
		case <-ticker.C:
		}
	}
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
	if t, ok := meta.FindTransport("unix"); ok {
		_, err := os.Stat(t.Endpoint)
		return err == nil
	}
	return true
}

// CanRestart reports whether this supervisor can change the runtime's bind mode.
func (s *Supervisor) CanRestart() bool { return s != nil && !s.opts.AttachOnly }

// RestartWithBindMode gracefully stops the detached Go `orcad` for this profile (leaving detached Rust PTYs alive)
// and relaunches it with the new BindMode.
func (s *Supervisor) RestartWithBindMode(ctx context.Context, mode BindMode) (*RuntimeInfo, error) {
	if !s.CanRestart() {
		return nil, errors.New("orcad: cannot restart an attach-only runtime")
	}
	if err := s.ShutdownRuntime(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.opts.BindMode = mode
	s.mu.Unlock()
	return s.Start(ctx)
}

// OrcadBinary returns the executable path of the currently managed orcad binary, if known.
func (s *Supervisor) OrcadBinary() string {
	s.mu.Lock()
	bin := s.orcadBin
	s.mu.Unlock()
	if bin != "" {
		return bin
	}
	return s.opts.GoCompanion
}

// ShutdownRuntime requests an explicit managed stop of the profile's Go `orcad` daemon (preserving detached live PTYs)
// and waits for the incumbent `orcad` process to exit before returning.
func (s *Supervisor) ShutdownRuntime(ctx context.Context) error {
	release, err := s.acquireStartGate(ctx)
	if err != nil {
		return err
	}
	defer release()
	dir, err := s.profilePath()
	if err != nil {
		return err
	}
	if err := CompleteManagedStop(ctx, dir, defaultStopTimeout); err != nil {
		return err
	}
	s.mu.Lock()
	s.info = nil
	s.mu.Unlock()
	return nil
}

func isExactLiveRuntime(pid int, startedAt int64) bool {
	actual, ok := ProcessStartTimeMS(pid)
	return ok && startedAt > 0 && actual == startedAt
}

// UnconfirmedRuntime returns only a process launched by this supervisor.
// It may still be starting and have neither an endpoint nor a runtime ID.
func (s *Supervisor) UnconfirmedRuntime() *RuntimeMetadata {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return nil
	}
	if !isExactLiveRuntime(s.pending.PID, s.pending.StartedAt) {
		s.pending = nil
		return nil
	}
	target := *s.pending
	return &target
}

// ForceStopRuntime stops only the specified runtime incarnation, preserving PTY
// descendants. It never relies on a PID without its recorded start time.
func (s *Supervisor) ForceStopRuntime(ctx context.Context, expected *RuntimeMetadata) error {
	if !s.CanRestart() || expected == nil || expected.PID <= 1 || expected.PID == os.Getpid() || expected.StartedAt <= 0 {
		return errors.New("orcad: force stop requires a verified runtime identity")
	}
	release, err := s.acquireStartGate(ctx)
	if err != nil {
		return err
	}
	defer release()
	if !isExactLiveRuntime(expected.PID, expected.StartedAt) {
		if alive, _ := ProbeProcessAlive(expected.PID); alive {
			return errors.New("orcad: runtime PID has a different or unverifiable identity")
		}
		return nil
	}
	dir, err := s.profilePath()
	if err != nil {
		return err
	}
	s.mu.Lock()
	info := s.info
	pending := s.pending != nil && s.pending.PID == expected.PID && s.pending.StartedAt == expected.StartedAt
	matches := info != nil && info.Metadata != nil && info.Metadata.PID == expected.PID &&
		info.Metadata.RuntimeID == expected.RuntimeID && info.Metadata.StartedAt == expected.StartedAt
	s.mu.Unlock()
	if expected.RuntimeID == "" {
		// A canceled launch can be stuck before creating even its lock.
		// Never accept a bare PID/start tuple supplied by the caller.
		matches = pending
	} else if meta, err := ReadRuntimeMetadata(dir); err == nil && meta.PID == expected.PID {
		if meta.RuntimeID != expected.RuntimeID || meta.StartedAt != expected.StartedAt {
			return errors.New("orcad: runtime identity changed before force stop")
		}
		// For a cold start that never connected, verify the on-disk
		// incumbent against the profile lock as well as its metadata.
		if !matches {
			holder, start := liveOrcadLockHolder(dir)
			matches = holder == expected.PID && start == expected.StartedAt
		}
	}
	if !matches {
		return errors.New("orcad: cannot verify expected runtime for force stop")
	}
	if !isExactLiveRuntime(expected.PID, expected.StartedAt) {
		return errors.New("orcad: runtime identity changed before force stop")
	}
	requestGracefulProcessStop(ctx, expected.PID, expected.StartedAt, true)
	grace := time.NewTimer(500 * time.Millisecond)
	defer grace.Stop()
	deadline := time.NewTimer(defaultStopTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !isExactLiveRuntime(expected.PID, expected.StartedAt) {
			if alive, _ := ProbeProcessAlive(expected.PID); alive {
				return errors.New("orcad: runtime identity became unverifiable during force stop")
			}
			s.mu.Lock()
			if pending {
				s.pending = nil
			}
			if s.info != nil && s.info.Metadata != nil && s.info.Metadata.PID == expected.PID && s.info.Metadata.StartedAt == expected.StartedAt {
				s.info = nil
			}
			s.mu.Unlock()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("%w: force stop pid %d", ErrRuntimeExitUnconfirmed, expected.PID)
		case <-grace.C:
			if err := ctx.Err(); err != nil {
				return err
			}
			if !isExactLiveRuntime(expected.PID, expected.StartedAt) {
				continue
			}
			if !forceTerminateVerifiedProcess(expected.PID, expected.StartedAt) && isExactLiveRuntime(expected.PID, expected.StartedAt) {
				return fmt.Errorf("orcad: failed to force stop runtime pid %d", expected.PID)
			}
		case <-ticker.C:
		}
	}
}

func cloneRuntimeInfo(info *RuntimeInfo) *RuntimeInfo {
	if info == nil {
		return nil
	}
	cp := *info
	if info.Metadata != nil {
		meta := *info.Metadata
		cp.Metadata = &meta
	}
	return &cp
}

// Info returns the current RuntimeInfo snapshot, or nil if not started.
func (s *Supervisor) Info() *RuntimeInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneRuntimeInfo(s.info)
}

// Exited returns a channel that receives once if the launched orcad process exits.
func (s *Supervisor) Exited() <-chan error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

// Stop detaches the UI without signaling the runtime or its workers.
func (s *Supervisor) Stop() error {
	s.mu.Lock()
	s.info = nil
	s.exited = nil
	s.mu.Unlock()
	return nil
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
