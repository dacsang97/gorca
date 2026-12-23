package orcadserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	maxRetiredSessionsPerPane = 8
	maxSeenTurnsPerSession    = 32
)

// Match the stable terminal leaf IDs accepted by mobile pane navigation.
var hookNotificationLeafID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type persistedHookConfig struct {
	Version int  `json:"version"`
	Enabled bool `json:"enabled"`
}

type persistedPaneHookBinding struct {
	Version                int             `json:"version"`
	Handle                 string          `json:"handle"`
	IncarnationID          string          `json:"incarnationId"`
	PID                    uint32          `json:"pid"`
	StartedAtMS            int64           `json:"startedAtMs"`
	WorktreeID             string          `json:"worktreeId,omitempty"`
	ProfileInstallationID  string          `json:"profileInstallationId"`
	AuthSHA256             string          `json:"authSha256"`
	Generation             uint64          `json:"generation"`
	HasReceivedEvents      bool            `json:"hasReceivedEvents"`
	FenceComplete          bool            `json:"fenceComplete"`
	ActiveSessionID        string          `json:"activeSessionId,omitempty"`
	RetiredSessionIDs      []string        `json:"retiredSessionIds,omitempty"`
	SeenTurnIDs            []string        `json:"seenTurnIds,omitempty"`
	CurrentTurnID          string          `json:"currentTurnId,omitempty"`
	LastPromptHookStartMS  int64           `json:"lastPromptHookStartMs,omitempty"`
	LastInputHookStartMS   int64           `json:"lastInputHookStartMs,omitempty"`
	CurrentTurnEnded       bool            `json:"currentTurnEnded,omitempty"`
	LastSeq                uint64          `json:"lastSeq,omitempty"`
	CurrentRunGen          uint64          `json:"currentRunGen,omitempty"`
	PiSessionEpoch         uint64          `json:"piSessionEpoch,omitempty"`
	PiSessionPID           int             `json:"piSessionPid,omitempty"`
	LastTurnRuntimeID      string          `json:"lastTurnRuntimeId,omitempty"`
	AgentType              string          `json:"agentType,omitempty"`
	State                  string          `json:"state,omitempty"`
	ToolName               string          `json:"toolName,omitempty"`
	Active                 bool            `json:"active,omitempty"`
	BlockedByApproval      bool            `json:"blockedByApproval,omitempty"`
	StateStartedAtMS       int64           `json:"stateStartedAtMs,omitempty"`
	UpdatedAtMS            int64           `json:"updatedAtMs,omitempty"`
	AgentPID               int             `json:"agentPid,omitempty"`
	AgentPIDStartMS        int64           `json:"agentPidStartMs,omitempty"`
	FirstDerivedTitle      string          `json:"firstDerivedTitle,omitempty"`
	Children               []paneHookChild `json:"children,omitempty"`
	ChildCompletionPending bool            `json:"childCompletionPending,omitempty"`
	CodexTranscriptPath    string          `json:"codexTranscriptPath,omitempty"`
	// AntigravitySubagentParent is the agy conversation that started a helper agent; the
	// helper's hooks fire in this pane under their own conversation ID.
	AntigravitySubagentParent string   `json:"antigravitySubagentParent,omitempty"`
	AntigravityHelpers        []string `json:"antigravityHelpers,omitempty"`
	AntigravityParkedHelpers  []string `json:"antigravityParkedHelpers,omitempty"`
	AntigravitySwarmParked    bool     `json:"antigravitySwarmParked,omitempty"`
	AntigravityHelperHoldMS   int64    `json:"antigravityHelperHoldMs,omitempty"`
	AntigravityHelpersIdleMS  int64    `json:"antigravityHelpersIdleMs,omitempty"`
	// AntigravityCommands holds agy run_command steps that started but have not reported
	// PostToolUse; agy sends it only when a backgrounded command exits.
	AntigravityCommands []string `json:"antigravityCommands,omitempty"`
	// WorkingMode is "monitoring" while a turn stays open only for background commands.
	WorkingMode string `json:"workingMode,omitempty"`
	// LastAssistantMessage is the final reply of the last finished turn. It is cleared when
	// the next turn starts, so it only ever describes a completed turn.
	LastAssistantMessage string `json:"lastAssistantMessage,omitempty"`
	// TurnFailure survives until deferred completion alerts are sent.
	TurnFailure string `json:"turnFailure,omitempty"`
	// TurnToolName and TurnToolInput are the tool the turn is inside, else the last one it
	// used, and its argument preview. Like Orca's row tool fields they outlive the turn end
	// and reset on the next prompt; they only word agent alerts.
	TurnToolName  string `json:"turnToolName,omitempty"`
	TurnToolInput string `json:"turnToolInput,omitempty"`
	// LastTurnEndedAtMS is when a turn_end last finished a turn. Session start also reports
	// "done", so callers that wait for a finished turn must check this, not the state.
	LastTurnEndedAtMS   int64 `json:"lastTurnEndedAtMs,omitempty"`
	LastTurnInterrupted bool  `json:"lastTurnInterrupted,omitempty"`
}

type paneHookBinding struct {
	persistedPaneHookBinding
	ingestMu        sync.Mutex // Orders callbacks, persisted fences, and alerts for this incarnation.
	authHash        [32]byte
	codexChildHooks map[string]int64
}

type liveSessionLookupFunc func(ctx context.Context) ([]ptyhost.Session, error)

// agentHookManager owns host-local hook ingestion, per-pane capability verification,
// replay/incarnation fencing across daemon restarts, and owner-local title projection.
type agentHookManager struct {
	server      *runtimeServer
	root        string
	dir         string
	bindingsDir string
	configPath  string
	startedAtMS int64

	ln         net.Listener
	httpServer *http.Server

	// Optional override for focused unit tests without a live ptyhost child.
	listLiveSessions liveSessionLookupFunc

	adapterMu      sync.Mutex
	repairAdapters func(context.Context) error

	installAdapters func() ([]agenthooks.ProviderStatus, error)
	removeAdapters  func() ([]agenthooks.ProviderStatus, error)
	inspectAdapters func(enabled bool) []agenthooks.ProviderStatus

	mu              sync.Mutex
	enabled         bool
	receiverHealthy bool
	repairCancel    context.CancelFunc
	repairDone      <-chan struct{}
	generation      uint64
	byHandle        map[string]*paneHookBinding
}

func newAgentHookManager(s *runtimeServer, root string) *agentHookManager {
	dir := filepath.Join(root, "agent-hooks")
	suite := agenthooks.NewSuite(dir)
	m := &agentHookManager{
		server:          s,
		root:            root,
		dir:             dir,
		bindingsDir:     filepath.Join(dir, "bindings"),
		configPath:      filepath.Join(dir, "config.json"),
		repairAdapters:  suite.Repair,
		installAdapters: suite.InstallAll,
		removeAdapters:  suite.RemoveAll,
		inspectAdapters: suite.InspectAll,
		generation:      1,
		byHandle:        make(map[string]*paneHookBinding),
	}
	_ = orcad.EnsurePrivateDir(dir)
	_ = orcad.EnsurePrivateDir(m.bindingsDir)
	m.enabled = m.readPersistedEnabled()
	return m
}

func (m *agentHookManager) readPersistedEnabled() bool {
	raw, err := os.ReadFile(m.configPath)
	if err != nil {
		return false
	}
	var cfg persistedHookConfig
	if json.Unmarshal(raw, &cfg) != nil || cfg.Version != agenthooks.ProtocolVersion {
		return false
	}
	return cfg.Enabled
}

func (m *agentHookManager) writePersistedEnabled(enabled bool) error {
	if err := orcad.EnsurePrivateDir(m.dir); err != nil {
		return err
	}
	raw, err := json.Marshal(persistedHookConfig{
		Version: agenthooks.ProtocolVersion,
		Enabled: enabled,
	})
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(m.configPath, raw)
}

// Start binds the loopback-only HTTP receiver (`127.0.0.1:0`), publishes the private
// versioned discovery record, and recovers valid live PTY bindings. If binding fails,
// terminal creation degrades open while hook ingress remains unavailable.
func (m *agentHookManager) Start(ctx context.Context) {
	if m == nil {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		if m.server != nil {
			m.server.logDiag("agent_hooks_unavailable", map[string]any{
				"error": err.Error(),
			})
		}
		return
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !tcpAddr.IP.IsLoopback() || tcpAddr.Port <= 0 {
		_ = ln.Close()
		return
	}
	discURL := "http://127.0.0.1:" + strconv.Itoa(tcpAddr.Port) + agenthooks.HookHTTPPath

	mux := http.NewServeMux()
	mux.HandleFunc(agenthooks.HookHTTPPath, m.handleHTTP)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      3 * time.Second,
		IdleTimeout:       5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	m.mu.Lock()
	m.ln = ln
	m.httpServer = srv
	m.startedAtMS = time.Now().UnixMilli()
	m.receiverHealthy = true
	m.mu.Unlock()

	if err := m.publishDiscovery(discURL); err != nil {
		m.mu.Lock()
		m.receiverHealthy = false
		m.mu.Unlock()
		_ = srv.Close()
		_ = ln.Close()
		return
	}

	m.recoverBindings(ctx)
	go func() {
		_ = srv.Serve(ln)
	}()
	m.startAdapterRepair(ctx)
	go func() {
		<-ctx.Done()
		m.Close()
	}()
}

// Restored bindings can receive events immediately; probing third-party CLIs
// and repairing their files must not hold daemon readiness.
func (m *agentHookManager) startAdapterRepair(ctx context.Context) {
	if !m.adapterMu.TryLock() {
		return // An explicit settings change already owns adapter setup.
	}
	m.mu.Lock()
	if !m.enabled {
		m.mu.Unlock()
		m.adapterMu.Unlock()
		return
	}
	repairCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.repairCancel, m.repairDone = cancel, done
	m.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		defer m.adapterMu.Unlock()
		_ = m.repairAdapters(repairCtx)
	}()
}

func (m *agentHookManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	srv := m.httpServer
	ln := m.ln
	cancel, done := m.repairCancel, m.repairDone
	m.httpServer = nil
	m.ln = nil
	m.receiverHealthy = false
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if done != nil {
		<-done
	}
	m.removeDiscoveryIfOwned()
}

func (m *agentHookManager) installationID() string {
	if m != nil && m.server != nil {
		if ident := m.server.currentIdentity(); ident != nil {
			return ident.InstallationID
		}
	}
	return ""
}

func (m *agentHookManager) serverRuntimeID() string {
	if m != nil && m.server != nil {
		return m.server.id
	}
	return "local"
}

func (m *agentHookManager) helperBinaryPath() string {
	if m == nil || m.server == nil {
		return ""
	}
	if m.server.cliLauncher != "" {
		return m.server.cliLauncher
	}
	if m.server.orcadBinary != "" {
		return m.server.orcadBinary
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func (m *agentHookManager) publishDiscovery(discURL string) error {
	if err := orcad.EnsurePrivateDir(m.dir); err != nil {
		return err
	}
	pid := os.Getpid()
	startedMS, ok := orcad.ProcessStartTimeMS(pid)
	if !ok || startedMS <= 0 {
		startedMS = time.Now().UnixMilli()
	}
	absRoot, err := filepath.Abs(m.root)
	if err != nil {
		absRoot = m.root
	}
	rec := agenthooks.DiscoveryRecord{
		Version:        agenthooks.ProtocolVersion,
		URL:            discURL,
		ProfileRoot:    absRoot,
		InstallationID: m.installationID(),
		RuntimeID:      m.serverRuntimeID(),
		PID:            pid,
		StartedAtMS:    startedMS,
	}
	encoded, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(agenthooks.DiscoveryFilePath(m.root), encoded)
}

func (m *agentHookManager) removeDiscoveryIfOwned() {
	discPath := agenthooks.DiscoveryFilePath(m.root)
	raw, err := os.ReadFile(discPath)
	if err != nil {
		return
	}
	var cur agenthooks.DiscoveryRecord
	if json.Unmarshal(raw, &cur) == nil && cur.RuntimeID == m.serverRuntimeID() {
		_ = os.Remove(discPath)
	}
}

func isSafeTerminalHandle(handle string) bool {
	if !strings.HasPrefix(handle, "term_") || len(handle) < 6 || len(handle) > 96 {
		return false
	}
	for i := 0; i < len(handle); i++ {
		c := handle[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (m *agentHookManager) bindingFilePath(handle string) (string, bool) {
	if !isSafeTerminalHandle(handle) {
		return "", false
	}
	return filepath.Join(m.bindingsDir, handle+".json"), true
}

// PrepareChildBinding mints a fresh pane-scoped capability before PTY spawn when
// hooks are enabled and healthy. If disabled or receiver startup failed, returns
// empty strings so terminal creation fails open.
func (m *agentHookManager) PrepareChildBinding() (authSecret, discoveryPath, helperPath string, generation uint64) {
	if m == nil {
		return "", "", "", 0
	}
	m.mu.Lock()
	enabled := m.enabled && m.receiverHealthy
	gen := m.generation
	m.mu.Unlock()
	if !enabled {
		return "", "", "", 0
	}
	authSecret = "ghk_" + rand.Text() + rand.Text()
	return authSecret, agenthooks.DiscoveryFilePath(m.root), m.helperBinaryPath(), gen
}

// CommitChildBinding binds a freshly spawned PTY incarnation to the capability minted
// by PrepareChildBinding. Only the SHA-256 digest of authSecret is retained.
func (m *agentHookManager) CommitChildBinding(
	handle, incarnationID string,
	pid *uint32,
	startedAtMS int64,
	worktreeID string,
	authSecret string,
	generation uint64,
) {
	if m == nil || authSecret == "" || !isSafeTerminalHandle(handle) || incarnationID == "" {
		return
	}
	hash := sha256.Sum256([]byte(authSecret))
	hashHex := hex.EncodeToString(hash[:])
	var rawPID uint32
	if pid != nil {
		rawPID = *pid
	}

	m.mu.Lock()
	if !m.enabled || m.generation != generation {
		m.mu.Unlock()
		return
	}
	b := &paneHookBinding{
		persistedPaneHookBinding: persistedPaneHookBinding{
			Version:               agenthooks.ProtocolVersion,
			Handle:                handle,
			IncarnationID:         incarnationID,
			PID:                   rawPID,
			StartedAtMS:           startedAtMS,
			WorktreeID:            worktreeID,
			ProfileInstallationID: m.installationID(),
			AuthSHA256:            hashHex,
			Generation:            generation,
			FenceComplete:         true,
		},
		authHash: hash,
	}
	b.ingestMu.Lock()
	m.byHandle[handle] = b
	snap := b.persistedPaneHookBinding
	m.mu.Unlock()

	defer b.ingestMu.Unlock()
	m.persistBinding(snap)
}

func (m *agentHookManager) persistBinding(snap persistedPaneHookBinding) {
	p, ok := m.bindingFilePath(snap.Handle)
	if !ok {
		return
	}
	if err := orcad.EnsurePrivateDir(m.bindingsDir); err != nil {
		return
	}
	if raw, err := json.Marshal(snap); err == nil {
		_ = orcad.WritePrivateFileAtomic(p, raw)
	}
}

// RevokeHandle removes a terminal handle's live binding and persisted fence.
func (m *agentHookManager) RevokeHandle(handle string) {
	if m == nil || !isSafeTerminalHandle(handle) {
		return
	}
	m.mu.Lock()
	delete(m.byHandle, handle)
	m.mu.Unlock()
	if p, ok := m.bindingFilePath(handle); ok {
		_ = os.Remove(p)
	}
}

// PruneDeadHandles removes bindings whose handle is absent from aliveIDs.
func (m *agentHookManager) PruneDeadHandles(aliveIDs map[string]bool) {
	if m == nil {
		return
	}
	var stale []string
	m.mu.Lock()
	for h := range m.byHandle {
		if !aliveIDs[h] {
			stale = append(stale, h)
			delete(m.byHandle, h)
		}
	}
	m.mu.Unlock()
	for _, h := range stale {
		if p, ok := m.bindingFilePath(h); ok {
			_ = os.Remove(p)
		}
	}
	pruneDeadJSONFiles(m.bindingsDir, aliveIDs)
}

func pruneDeadJSONFiles(dir string, aliveIDs map[string]bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, "term_") && strings.HasSuffix(name, ".json") {
			id := strings.TrimSuffix(name, ".json")
			if !aliveIDs[id] {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

func clearAllJSONFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".json") {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}

func (m *agentHookManager) matchesLivePTYSession(sess ptyhost.Session, incarnationID string, pid uint32, startedAtMS int64) bool {
	if !sess.IsAlive || incarnationID == "" || sess.IncarnationID != incarnationID {
		return false
	}
	if pid > 0 && sess.PID != nil && *sess.PID != pid {
		return false
	}
	if pid > 0 && startedAtMS > 0 && m.listLiveSessions == nil {
		if !orcad.IsSameLiveProcess(int(pid), startedAtMS) {
			return false
		}
	}
	return true
}

func (m *agentHookManager) currentLiveSessions(ctx context.Context) ([]ptyhost.Session, error) {
	if m.listLiveSessions != nil {
		return m.listLiveSessions(ctx)
	}
	if m.server != nil && m.server.terminal.hasLiveHost() {
		res, err := m.server.terminal.listSessions(ctx)
		if err != nil {
			return nil, err
		}
		return res.Sessions, nil
	}
	return nil, errors.New("ptyhost unavailable")
}

func (m *agentHookManager) verifyBindingLivePTY(ctx context.Context, handle, incarnationID string, pid uint32, startedAtMS int64) bool {
	sessions, err := m.currentLiveSessions(ctx)
	if err != nil {
		return false
	}
	for _, sess := range sessions {
		if sess.SessionID == handle {
			return m.matchesLivePTYSession(sess, incarnationID, pid, startedAtMS)
		}
	}
	return false
}

// recoverBindings restores persisted pane bindings after an `orcad` restart ONLY when:
// 1. Managed hooks are enabled on this profile,
// 2. Profile installation identity matches (rejecting cross-profile tokens),
// 3. The PTY handle is still live with the exact same IncarnationID and PID, and
// 4. Either no hook events occurred yet or the provider session/turn replay fence is intact.
// Any binding failing these checks is revoked immediately.
func (m *agentHookManager) recoverBindings(ctx context.Context) {
	entries, err := os.ReadDir(m.bindingsDir)
	if err != nil {
		return
	}
	m.mu.Lock()
	enabled := m.enabled
	gen := m.generation
	m.mu.Unlock()

	if !enabled {
		clearAllJSONFiles(m.bindingsDir)
		return
	}

	instID := m.installationID()
	sessions, sErr := m.currentLiveSessions(ctx)
	liveByID := make(map[string]ptyhost.Session, len(sessions))
	if sErr == nil {
		for _, s := range sessions {
			if s.IsAlive {
				liveByID[s.SessionID] = s
			}
		}
	}

	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, "term_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		fullPath := filepath.Join(m.bindingsDir, name)
		raw, rErr := os.ReadFile(fullPath)
		if rErr != nil {
			_ = os.Remove(fullPath)
			continue
		}
		var persisted persistedPaneHookBinding
		if json.Unmarshal(raw, &persisted) != nil ||
			persisted.Version != agenthooks.ProtocolVersion ||
			!isSafeTerminalHandle(persisted.Handle) ||
			persisted.Handle+".json" != name ||
			persisted.IncarnationID == "" {
			_ = os.Remove(fullPath)
			continue
		}
		if instID != "" && persisted.ProfileInstallationID != instID {
			_ = os.Remove(fullPath)
			continue
		}
		hashBytes, hErr := hex.DecodeString(persisted.AuthSHA256)
		if hErr != nil || len(hashBytes) != 32 {
			_ = os.Remove(fullPath)
			continue
		}
		liveSess, alive := liveByID[persisted.Handle]
		if !alive || !m.matchesLivePTYSession(liveSess, persisted.IncarnationID, persisted.PID, persisted.StartedAtMS) {
			_ = os.Remove(fullPath)
			continue
		}
		if !hasRecoverableReplayFence(persisted) {
			_ = os.Remove(fullPath)
			continue
		}
		healed := boundToNestedAgent(persisted)
		if healed {
			// Nothing it holds is the pane's agent's; that agent's next
			// event binds the pane afresh.
			persisted = persistedPaneHookBinding{
				Version: persisted.Version, Handle: persisted.Handle, IncarnationID: persisted.IncarnationID,
				PID: persisted.PID, StartedAtMS: persisted.StartedAtMS, WorktreeID: persisted.WorktreeID,
				ProfileInstallationID: persisted.ProfileInstallationID, AuthSHA256: persisted.AuthSHA256,
				FenceComplete: true,
			}
		}

		var hashArr [32]byte
		copy(hashArr[:], hashBytes)
		persisted.Generation = gen
		m.mu.Lock()
		if m.enabled && m.generation == gen {
			m.byHandle[persisted.Handle] = &paneHookBinding{
				persistedPaneHookBinding: persisted,
				authHash:                 hashArr,
			}
		}
		m.mu.Unlock()
		if healed {
			m.persistBinding(persisted)
		}
	}
}

func hasRecoverableReplayFence(p persistedPaneHookBinding) bool {
	if !p.HasReceivedEvents {
		return true
	}
	if !p.FenceComplete || p.ActiveSessionID == "" {
		return false
	}
	if p.Active && p.CurrentTurnID == "" && p.LastSeq == 0 && p.AgentType != agenthooks.ProviderAntigravity {
		return false
	}
	return true
}

func (m *agentHookManager) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	presentedAuth := strings.TrimSpace(r.Header.Get(agenthooks.AuthHeader))
	if presentedAuth == "" || len(presentedAuth) > 256 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	limited := http.MaxBytesReader(w, r.Body, agenthooks.MaxRequestBodyBytes)
	defer limited.Close()
	body, err := io.ReadAll(limited)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	var ev agenthooks.EventRequest
	if json.Unmarshal(body, &ev) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	status := m.IngestEvent(r.Context(), presentedAuth, ev)
	if status != http.StatusOK && status != http.StatusAccepted {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// IngestEvent authenticates presentedAuth against exactly one live PTY binding,
// enforces session/turn/sequence replay fences, updates normalized status and
// owner-local derived title, and broadcasts meaningful transitions.
func (m *agentHookManager) IngestEvent(ctx context.Context, presentedAuth string, ev agenthooks.EventRequest) int {
	if m == nil || presentedAuth == "" {
		return http.StatusUnauthorized
	}
	if ev.Version != agenthooks.ProtocolVersion ||
		!agenthooks.IsValidProvider(ev.Provider) ||
		!agenthooks.IsValidEventKind(ev.Kind) {
		return http.StatusBadRequest
	}

	presentedHash := sha256.Sum256([]byte(presentedAuth))

	m.mu.Lock()
	if !m.enabled {
		m.mu.Unlock()
		return http.StatusUnauthorized
	}
	gen := m.generation
	var matched *paneHookBinding
	for _, cand := range m.byHandle {
		if subtle.ConstantTimeCompare(cand.authHash[:], presentedHash[:]) == 1 {
			matched = cand
		}
	}
	if matched == nil || matched.Generation != gen {
		m.mu.Unlock()
		return http.StatusUnauthorized
	}
	handle := matched.Handle
	incarnationID := matched.IncarnationID
	pid := matched.PID
	startedAtMS := matched.StartedAtMS
	needsAntigravityTitle := ev.Provider == agenthooks.ProviderAntigravity &&
		ev.TitleSource == "" &&
		ev.AntigravityTranscriptPath != "" &&
		len(ev.AntigravityTranscriptPath) <= 4096 &&
		!ev.AntigravityChild &&
		matched.FirstDerivedTitle == ""
	m.mu.Unlock()

	verifyCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	liveOK := m.verifyBindingLivePTY(verifyCtx, handle, incarnationID, pid, startedAtMS)
	cancel()
	if !liveOK {
		m.RevokeHandle(handle)
		return http.StatusUnauthorized
	}

	if needsAntigravityTitle {
		if prompt := agenthooks.ReadLastUserPromptFromTranscript(ev.AntigravityTranscriptPath); !agenthooks.IsSyntheticPrompt(prompt) {
			ev.TitleSource = agenthooks.TruncateUTF8(prompt, agenthooks.MaxTitleInputBytes)
		}
	}

	matched.ingestMu.Lock()
	defer matched.ingestMu.Unlock()

	m.mu.Lock()
	b := m.byHandle[handle]
	if !m.enabled || b != matched || b.Generation != gen {
		m.mu.Unlock()
		return http.StatusUnauthorized
	}
	accepted, publish, alertState := m.applyEventLocked(b, ev)
	if !accepted {
		m.mu.Unlock()
		return http.StatusAccepted
	}
	snap := b.persistedPaneHookBinding
	m.mu.Unlock()
	m.persistBinding(snap)
	m.publishHookTransition(snap, publish, alertState)
	return http.StatusOK
}

func (m *agentHookManager) publishHookTransition(snap persistedPaneHookBinding, publish bool, alertState string) {
	if m.server != nil && snap.WorktreeID != "" {
		if publish {
			go m.server.broadcastSessionTabsUpdated(snap.WorktreeID)
			m.server.emitWorktreeRowsChanged()
			m.server.emitAgentListChanged()
		}
		if alertState == "done" {
			m.server.titleTurnTracker().noteHookCompletion(snap.Handle)
		}
		if alertState != "" && m.server.mobileNotifications != nil {
			m.server.emitMobileAgentNotification(snap.WorktreeID, m.notificationPaneKey(snap), alertState, m.hookAlertRequest(snap, alertState))
		}
	}
}

// noteTurnTool records the tool a hook names, as Orca's resolveToolState
// (shared/agent-hook-listener/prompt-fields.ts:115-155) does: a new tool replaces the input,
// so an unpreviewable call never shows the previous tool's argument.
func noteTurnTool(b *paneHookBinding, toolName, toolInput string) {
	if toolName == "" {
		return
	}
	b.TurnToolName = toolName
	b.TurnToolInput = agenthooks.NormalizeToolInputPreview(toolInput)
}

// hookAlertRequest is the request Orca's windowless host words a hook alert from
// (terminal-agent-phone-push.ts:71-85): the workspace labels plus the pane's agent row. The
// prompt is left out: with the state present it does not change the wording, and prompts stay
// owner-local here.
func (m *agentHookManager) hookAlertRequest(snap persistedPaneHookBinding, alertState string) agentNotificationRequest {
	tabTitle := ""
	if t := m.server.terminal; t != nil {
		if rec, ok := t.readTerminalTabRecord(snap.Handle); ok && rec.IncarnationID == snap.IncarnationID {
			tabTitle = strings.TrimSpace(rec.Title)
		}
	}
	req := agentNotificationRequest{
		AgentType:          snap.AgentType,
		AgentState:         alertState,
		AgentToolName:      snap.TurnToolName,
		AgentToolInput:     snap.TurnToolInput,
		AgentLastAssistant: snap.LastAssistantMessage,
	}
	if alertState == "done" && snap.TurnFailure != "" {
		req.AgentLastAssistant = snap.TurnFailure
		req.AgentTurnOutcome = "failure"
	}
	req.RepoLabel, req.WorktreeLabel = m.server.notificationWorkspaceLabels(snap.WorktreeID, firstNonempty(tabTitle, snap.AgentType, "workspace"))
	return req
}

func (m *agentHookManager) notificationPaneKey(snap persistedPaneHookBinding) string {
	t := m.server.terminal
	if t == nil {
		return ""
	}
	rec, ok := t.readTerminalTabRecord(snap.Handle)
	if !ok || rec.IncarnationID != snap.IncarnationID || rec.WorktreeID != snap.WorktreeID || rec.TabID == "" {
		// Legacy records without a tab binding may be projected under a different
		// saved tab. Let mobile open the workspace rather than guessing.
		return ""
	}
	return terminalNotificationPaneKey(rec)
}

// terminalNotificationPaneKey is the `tab:leaf` key a mobile alert opens for a terminal
// record, or "" when the record has no stable tab binding.
func terminalNotificationPaneKey(rec orcarpc.TerminalInfo) string {
	if rec.TabID == "" {
		return ""
	}
	tab, leaf := terminalTabIdentity(rec)
	if strings.Contains(tab, ":") || !hookNotificationLeafID.MatchString(leaf) {
		return ""
	}
	return tab + ":" + leaf
}

// paneAgentExcludesProvider reports whether owner, the agent a process is,
// cannot be the reporter of provider's hooks. Pi and omp report for each
// other's processes; their session epochs tell them apart.
func paneAgentExcludesProvider(owner, provider string) bool {
	if !agenthooks.IsValidProvider(owner) || owner == provider {
		return false
	}
	piFamily := func(p string) bool { return p == agenthooks.ProviderPi || p == agenthooks.ProviderOmp }
	return !piFamily(owner) || !piFamily(provider)
}

// hookEventFromNestedAgent reports whether ev comes from an agent that the
// pane's own agent runs below itself, such as `agy acp` started by omp. It
// inherits the pane's hook credentials but does not own the pane.
func hookEventFromNestedAgent(paneRootPID uint32, ev agenthooks.EventRequest) bool {
	return slices.ContainsFunc(paneAgentsAbove(paneRootPID, ev.AgentPID), func(owner string) bool {
		return paneAgentExcludesProvider(owner, ev.Provider)
	})
}

// boundToNestedAgent reports whether a stored binding names an agent that
// only ran below the pane's own: the process it recorded is another agent.
// Builds that did not refuse nested agents wrote such bindings.
func boundToNestedAgent(p persistedPaneHookBinding) bool {
	return p.AgentType != "" && paneAgentExcludesProvider(processAgent(p.AgentPID), p.AgentType)
}

func (m *agentHookManager) applyEventLocked(b *paneHookBinding, ev agenthooks.EventRequest) (accepted, publish bool, alertState string) {
	// Checked only when the event would change whose pane this is: the
	// pane's own agent pays nothing for it.
	if b.AgentType != ev.Provider && hookEventFromNestedAgent(b.PID, ev) {
		return false, false, ""
	}
	sessID := agenthooks.SanitizeOpaqueID(ev.SessionID, agenthooks.MaxOpaqueIDBytes)
	turnID := agenthooks.SanitizeOpaqueID(ev.TurnID, agenthooks.MaxOpaqueIDBytes)
	targetRT := agenthooks.SanitizeOpaqueID(ev.TargetRuntimeID, agenthooks.MaxOpaqueIDBytes)
	toolName := strings.TrimSpace(agenthooks.TruncateUTF8(ev.ToolName, agenthooks.MaxToolNameBytes))
	// Pi-family session IDs can recur on /resume. Compare the visit epoch before
	// admitting child updates, which don't consume the foreground turn sequence.
	piFamily := ev.Provider == agenthooks.ProviderPi || ev.Provider == agenthooks.ProviderOmp
	newPiVisit := false
	if piFamily && b.AgentType == ev.Provider && b.PiSessionEpoch != 0 {
		switch {
		case ev.PiSessionEpoch == 0:
			return false, false, ""
		case ev.AgentPID != b.PiSessionPID:
			if ev.Kind != agenthooks.KindSessionStart && ev.Kind != agenthooks.KindPromptStart {
				return false, false, ""
			}
			if pid, _ := resolvePaneForegroundAgentPID(b.PID, ev.AgentPID); pid == 0 {
				return false, false, ""
			}
			newPiVisit = true
		case ev.PiSessionEpoch < b.PiSessionEpoch:
			return false, false, ""
		case ev.PiSessionEpoch > b.PiSessionEpoch:
			newPiVisit = true
		case sessID != b.ActiveSessionID:
			return false, false, ""
		}
		if newPiVisit && ev.Kind != agenthooks.KindSessionStart && ev.Kind != agenthooks.KindPromptStart && ev.Kind != agenthooks.KindWorking {
			return false, false, ""
		}
	}
	if ev.Kind == agenthooks.KindChildUpdate {
		b.noteDirectCodexChild(ev, sessID)
		return b.applyChildUpdate(ev, sessID)
	}

	if ev.Provider == agenthooks.ProviderAntigravity {
		root := firstNonempty(b.AntigravitySubagentParent, b.ActiveSessionID)
		if ev.AntigravityChild || slices.Contains(b.AntigravityHelpers, sessID) ||
			(root != "" && sessID != "" && sessID != root && !ev.HasUserInput) {
			b.trackAntigravityHelper(sessID, ev)
			return true, false, ""
		}
	}

	// Session retirement and foreground session replacement check.
	providerSwitched := b.AgentType != "" && b.AgentType != ev.Provider
	sessionSwitched := newPiVisit || providerSwitched
	if sessID != "" {
		if slices.Contains(b.RetiredSessionIDs, sessID) && !(newPiVisit && ev.Kind == agenthooks.KindSessionStart) {
			return false, false, ""
		}
		if b.ActiveSessionID != "" && b.ActiveSessionID != sessID {
			sessionSwitched = true
		}
	}

	if !sessionSwitched {
		// Reject delayed callbacks from older run generations or replayed sequence numbers.
		if ev.RunGen > 0 && ev.RunGen < b.CurrentRunGen {
			return false, false, ""
		}
		if ev.Seq > 0 && ev.Seq <= b.LastSeq {
			return false, false, ""
		}
		// Command hooks may omit a turn ID. Do not let a callback launched
		// before the current prompt consume the new turn's state.
		if ev.Kind != agenthooks.KindPromptStart && ev.HookStartedAtMS > 0 &&
			ev.HookStartedAtMS < b.LastPromptHookStartMS && (turnID == "" || turnID != b.CurrentTurnID) {
			return false, false, ""
		}
		// Reject pre-restart queued callbacks arriving after a post-restart prompt started.
		curRT := m.serverRuntimeID()
		isPreRestartCallback := (targetRT != "" && targetRT != curRT) ||
			(ev.HookStartedAtMS > 0 && m.startedAtMS > 0 && ev.HookStartedAtMS < m.startedAtMS)
		if isPreRestartCallback && b.LastTurnRuntimeID == curRT && ev.Kind != agenthooks.KindPromptStart {
			if turnID == "" || turnID != b.CurrentTurnID {
				return false, false, ""
			}
		}
		// Turn-ID replay & reordering fence.
		if turnID != "" {
			seen := slices.Contains(b.SeenTurnIDs, turnID)
			if seen && turnID != b.CurrentTurnID {
				return false, false, ""
			}
			// While an active turn with a known TurnID is in flight, only a new prompt_start
			// can supersede it; an unseen TurnID on turn_end/working is a stale/foreign turn.
			if !seen && b.Active && !b.CurrentTurnEnded && b.CurrentTurnID != "" && ev.Kind != agenthooks.KindPromptStart {
				b.SeenTurnIDs = appendBoundedStrings(b.SeenTurnIDs, turnID, maxSeenTurnsPerSession)
				// Keep CurrentTurnID anchored to the live turn!
				return false, false, ""
			}
		}
	}

	prevActive := b.Active
	prevAgent := b.AgentType
	prevState := b.State
	prevTool := b.ToolName
	prevTitle := b.FirstDerivedTitle
	prevMode := b.WorkingMode
	prevMessage := b.LastAssistantMessage
	hadSession := b.ActiveSessionID != ""
	wasWorking := prevState == "working" || prevState == "waiting" || prevState == "blocked"

	nowMS := time.Now().UnixMilli()
	b.HasReceivedEvents = true

	if sessionSwitched {
		if b.ActiveSessionID != "" && b.ActiveSessionID != sessID {
			b.RetiredSessionIDs = appendBoundedStrings(b.RetiredSessionIDs, b.ActiveSessionID, maxRetiredSessionsPerPane)
		}
		if newPiVisit {
			b.RetiredSessionIDs = slices.DeleteFunc(slices.Clone(b.RetiredSessionIDs), func(id string) bool { return id == sessID })
		}
		b.FirstDerivedTitle = ""
		if providerSwitched {
			b.AgentPID, b.AgentPIDStartMS = 0, 0
		}
		b.PiSessionEpoch, b.PiSessionPID = 0, 0
		b.ActiveSessionID = sessID
		b.SeenTurnIDs = nil
		b.CurrentTurnID = ""
		b.CurrentTurnEnded = false
		b.LastSeq = 0
		b.CurrentRunGen = 0
		b.State = ""
		b.ToolName = ""
		b.Active = false
		b.BlockedByApproval = false
		b.LastPromptHookStartMS = 0
		b.LastInputHookStartMS = 0
		b.AntigravitySubagentParent = ""
		b.resetAntigravityHelpers()
		b.Children = nil
		b.ChildCompletionPending = false
		b.CodexTranscriptPath = ""
		b.codexChildHooks = nil
		b.AntigravityCommands = nil
		b.WorkingMode = ""
		b.LastAssistantMessage = ""
		b.TurnFailure = ""
		b.LastTurnEndedAtMS = 0
		b.LastTurnInterrupted = false
		b.TurnToolName = ""
		b.TurnToolInput = ""
	} else if sessID != "" && b.ActiveSessionID == "" {
		b.ActiveSessionID = sessID
	}
	if piFamily && ev.PiSessionEpoch > 0 {
		b.PiSessionEpoch, b.PiSessionPID = ev.PiSessionEpoch, ev.AgentPID
	}

	newRun := ev.RunGen > b.CurrentRunGen
	if newRun {
		b.CurrentRunGen = ev.RunGen
		b.CurrentTurnEnded = false
	}
	if ev.Seq > b.LastSeq {
		b.LastSeq = ev.Seq
	}
	alreadySeenTurn := turnID != "" && slices.Contains(b.SeenTurnIDs, turnID)
	delayedPromptAfterTurnEnd := ev.Kind == agenthooks.KindPromptStart && alreadySeenTurn && b.CurrentTurnEnded
	newTurn := turnID != "" && !alreadySeenTurn
	if newTurn {
		b.SeenTurnIDs = appendBoundedStrings(b.SeenTurnIDs, turnID, maxSeenTurnsPerSession)
		b.CurrentTurnID = turnID
		b.CurrentTurnEnded = false
		b.BlockedByApproval = false
	}

	if ev.AgentPID > 0 {
		if resolvedPID, startMS := resolvePaneForegroundAgentPID(b.PID, ev.AgentPID); resolvedPID > 0 {
			b.AgentPID = resolvedPID
			b.AgentPIDStartMS = startMS
		}
	}

	if ev.Kind == agenthooks.KindPromptStart || ev.Kind == agenthooks.KindSessionStart ||
		(ev.Provider == agenthooks.ProviderAntigravity && ev.Kind != agenthooks.KindSessionEnd) {
		if derived := agenthooks.DeriveConversationTitle(ev.TitleSource); derived != "" && b.FirstDerivedTitle == "" {
			b.FirstDerivedTitle = derived
		}
	}
	if ev.Provider == agenthooks.ProviderCodex && ev.CodexTranscriptPath != "" && len(ev.CodexTranscriptPath) <= 4096 {
		b.CodexTranscriptPath = ev.CodexTranscriptPath
	}

	if ev.Provider == agenthooks.ProviderAntigravity {
		b.updateAntigravityParent(&ev, toolName, nowMS)
		trackAntigravityBackgroundCommand(b, ev)
	}

	childrenDropped := false
	if ev.Provider == agenthooks.ProviderClaude && (ev.Kind == agenthooks.KindPromptStart || ev.Kind == agenthooks.KindTurnEnd) {
		childrenDropped = b.dropUnstartedChildren()
	}

	switch ev.Kind {
	case agenthooks.KindSessionStart:
		b.AgentType = ev.Provider
		if !b.Active || b.State == "" {
			b.Active = true
			b.State = "done"
			b.ToolName = ""
			b.StateStartedAtMS = nowMS
		}
	case agenthooks.KindPromptStart:
		b.AgentType = ev.Provider
		b.Active = true
		if delayedPromptAfterTurnEnd {
			// Async UserPromptSubmit landed after synchronous Stop for the same prompt_id:
			// keep the derived title captured above without reopening the completed turn!
			break
		}
		b.ChildCompletionPending = false
		if b.State != "working" {
			b.StateStartedAtMS = nowMS
		}
		b.State = "working"
		b.CurrentTurnEnded = false
		b.BlockedByApproval = false
		b.ToolName = ""
		b.WorkingMode = ""
		b.LastAssistantMessage = ""
		b.TurnFailure = ""
		b.TurnToolName = ""
		b.TurnToolInput = ""
		b.LastPromptHookStartMS = ev.HookStartedAtMS
		b.LastTurnRuntimeID = m.serverRuntimeID()
	case agenthooks.KindWorking:
		if b.CurrentTurnEnded && turnID != "" && turnID == b.CurrentTurnID {
			break
		}
		if ev.Provider == agenthooks.ProviderOmp && b.BlockedByApproval {
			break
		}
		// agy sends bookkeeping tool hooks after its final Stop; only PreInvocation reopens the turn.
		if ev.Provider == agenthooks.ProviderAntigravity && b.CurrentTurnEnded {
			break
		}
		b.AgentType = ev.Provider
		b.Active = true
		if b.State != "working" {
			b.StateStartedAtMS = nowMS
		}
		b.State = "working"
		b.ToolName = toolName
		b.WorkingMode = antigravityWorkingMode(b, ev)
		noteTurnTool(b, toolName, ev.ToolInput)
	case agenthooks.KindWaiting, agenthooks.KindBlocked:
		prevNeedsInput := prevState == "waiting" || prevState == "blocked"
		// Omp can ask for approval outside a turn. Its sequence fence still
		// distinguishes new callbacks from replays after a completed run.
		if b.CurrentTurnEnded && (ev.Provider != agenthooks.ProviderOmp || ev.Seq == 0) {
			break
		}
		if ev.HookStartedAtMS > 0 {
			if ev.HookStartedAtMS <= b.LastInputHookStartMS {
				break
			}
			b.LastInputHookStartMS = ev.HookStartedAtMS
		}
		if !prevNeedsInput || sessionSwitched || newRun || newTurn {
			alertState = ev.Kind
		}
		b.AgentType = ev.Provider
		b.Active = true
		if b.State != ev.Kind {
			b.StateStartedAtMS = nowMS
		}
		b.State = ev.Kind
		b.WorkingMode = ""
		if ev.Kind == agenthooks.KindBlocked && ev.Provider == agenthooks.ProviderOmp {
			b.BlockedByApproval = true
		}
		if toolName != "" {
			b.ToolName = toolName
		}
		noteTurnTool(b, toolName, ev.ToolInput)
	case agenthooks.KindTurnEnd:
		// A synchronous Stop can be the first evidence of a Claude prompt.
		// The turn ID fences that finish even before async PromptSubmit arrives.
		identifiedTurn := turnID != "" && (prevActive || !hadSession)
		// Sequenced extensions can emit turn_end on resolving an approval
		// outside any run; run generation zero has no task to finish.
		busyRun := wasWorking && (ev.Seq == 0 || b.CurrentRunGen > 0)
		if !sessionSwitched && !b.CurrentTurnEnded && (identifiedTurn || busyRun) {
			alertState = "done"
			if b.hasOpenChildren() {
				b.ChildCompletionPending = true
				alertState = ""
			}
		}
		if !b.Active && b.AgentType == "" {
			b.AgentType = ev.Provider
		}
		b.Active = true
		if b.State != "done" {
			b.StateStartedAtMS = nowMS
		}
		b.State = "done"
		b.LastTurnEndedAtMS = nowMS
		b.LastTurnInterrupted = ev.Interrupted
		b.CurrentTurnEnded = true
		b.BlockedByApproval = false
		b.ToolName = ""
		b.WorkingMode = ""
		// Only a fully idle Stop is terminal, so helpers and commands are forgotten here.
		b.AntigravityCommands = nil
		b.resetAntigravityHelpers()
		b.LastAssistantMessage = agenthooks.NormalizeAssistantMessage(ev.LastAssistantMessage)
		b.TurnFailure = agenthooks.NormalizeAssistantMessage(ev.TurnFailure)
	case agenthooks.KindSessionEnd:
		b.Active = false
		b.State = ""
		b.ToolName = ""
		b.FirstDerivedTitle = ""
		b.CurrentTurnEnded = true
		b.BlockedByApproval = false
		b.AgentPID = 0
		b.AgentPIDStartMS = 0
		b.WorkingMode = ""
		b.AntigravityCommands = nil
		b.resetAntigravityHelpers()
		b.Children = nil
		b.ChildCompletionPending = false
	}

	if ev.Provider == agenthooks.ProviderAntigravity && sessID != "" &&
		(ev.AntigravityEvent == "PreToolUse" || ev.AntigravityEvent == "PostToolUse") &&
		agenthooks.IsAntigravitySubagentTool(toolName) {
		b.AntigravitySubagentParent = sessID
	}

	b.UpdatedAtMS = nowMS
	b.FenceComplete = b.ActiveSessionID != "" &&
		(!b.Active || b.CurrentTurnID != "" || b.LastSeq > 0 || b.AgentType == agenthooks.ProviderAntigravity)

	publish = childrenDropped ||
		prevActive != b.Active ||
		prevAgent != b.AgentType ||
		prevState != b.State ||
		prevTool != b.ToolName ||
		prevTitle != b.FirstDerivedTitle ||
		prevMode != b.WorkingMode ||
		prevMessage != b.LastAssistantMessage

	if b.ActiveSessionID == "" {
		alertState = ""
	}
	return true, publish, alertState
}

// maxAntigravityCommandsPerPane bounds tracked background commands when agy never reports
// their PostToolUse.
const maxAntigravityCommandsPerPane = 64

// trackAntigravityBackgroundCommand records run_command steps from PreToolUse until their
// PostToolUse. Hooks that agy sends after its final Stop are bookkeeping and change nothing.
func trackAntigravityBackgroundCommand(b *paneHookBinding, ev agenthooks.EventRequest) {
	key := agenthooks.SanitizeOpaqueID(ev.BackgroundCommandKey, 2*agenthooks.MaxOpaqueIDBytes)
	if key == "" || b.CurrentTurnEnded {
		return
	}
	if ev.BackgroundCommandEnded {
		b.AntigravityCommands = slices.DeleteFunc(b.AntigravityCommands, func(k string) bool { return k == key })
		return
	}
	b.AntigravityCommands = appendBoundedStrings(b.AntigravityCommands, key, maxAntigravityCommandsPerPane)
}

// antigravityWorkingMode reports "monitoring" when agy ended the model's turn with
// fullyIdle=false and only background commands keep the pane open. Helper agents hold the
// turn as ordinary work.
func antigravityWorkingMode(b *paneHookBinding, ev agenthooks.EventRequest) string {
	if ev.Provider != agenthooks.ProviderAntigravity || !ev.StopStillBusy {
		return ""
	}
	if b.AntigravitySubagentParent == "" && len(b.AntigravityCommands) > 0 {
		return "monitoring"
	}
	return ""
}

func appendBoundedStrings(slice []string, item string, maxLen int) []string {
	if item == "" || maxLen <= 0 {
		return slice
	}
	filtered := make([]string, 0, len(slice)+1)
	for _, existing := range slice {
		if existing != item {
			filtered = append(filtered, existing)
		}
	}
	filtered = append(filtered, item)
	if len(filtered) > maxLen {
		filtered = filtered[len(filtered)-maxLen:]
	}
	return filtered
}

// liveStatusBindingLocked validates the live owner shared by status and local titles.
func (m *agentHookManager) liveStatusBindingLocked(sess ptyhost.Session) *paneHookBinding {
	if !sess.IsAlive {
		return nil
	}
	if !m.enabled {
		return nil
	}
	b := m.byHandle[sess.SessionID]
	if b == nil || b.Generation != m.generation {
		return nil
	}
	if sess.IncarnationID != "" && b.IncarnationID != sess.IncarnationID {
		delete(m.byHandle, sess.SessionID)
		return nil
	}
	if !b.Active || b.AgentType == "" || !isValidAgentStatusState(b.State) {
		return nil
	}
	if b.AgentPID > 0 {
		if b.AgentPIDStartMS > 0 {
			if !orcad.IsSameLiveProcess(b.AgentPID, b.AgentPIDStartMS) {
				b.Active = false
				b.State = ""
				b.ToolName = ""
				b.AgentPID = 0
				b.AgentPIDStartMS = 0
				return nil
			}
		} else if alive, _ := orcad.ProbeProcessAlive(b.AgentPID); !alive {
			b.Active = false
			b.State = ""
			b.ToolName = ""
			b.AgentPID = 0
			return nil
		}
	}
	if sess.FgPgid > 0 {
		if uint32(sess.FgPgid) == derefUint32(sess.PID) {
			if m.server != nil && m.server.terminal != nil {
				if rec, ok := m.server.terminal.loadDiskRecord(sess.SessionID); ok && terminalAtShellPrompt(sess, rec) {
					return nil
				}
			}
		} else if int(sess.FgPgid) != b.AgentPID {
			if fg := detectForegroundProcessAgent(derefUint32(sess.PID), sess.FgPgid); fg != "" && !agentMatchesProcess(b.AgentType, fg) {
				return nil
			}
		}
	}
	return b
}

// automationTurnReceipt can read a finished turn after its process has exited.
// Retired bindings from another incarnation must not count as this run's result.
func (m *agentHookManager) automationTurnReceipt(handle, incarnation string, sentAt int64) (reply string, interrupted bool, endedAt int64) {
	if m == nil || incarnation == "" {
		return "", false, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.byHandle[handle]
	if b == nil || b.Generation != m.generation || b.IncarnationID != incarnation ||
		b.LastTurnEndedAtMS == 0 || b.LastTurnEndedAtMS < sentAt {
		return "", false, 0
	}
	return b.LastAssistantMessage, b.LastTurnInterrupted, b.LastTurnEndedAtMS
}

// LookupStatus returns the active hook status without any prompt or derived title.
func (m *agentHookManager) LookupStatus(sess ptyhost.Session) *detectedTerminalAgent {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.liveStatusBindingLocked(sess)
	if b == nil {
		return nil
	}
	state, toolName, startedAt := b.State, b.ToolName, b.StateStartedAtMS
	if doneAt := b.antigravityProgramDoneAt(sess.AgentStatus, time.Now().UnixMilli()); doneAt > 0 {
		state, toolName, startedAt = "done", "", doneAt
	}
	if state == "done" || state == "idle" {
		for _, child := range b.Children {
			if child.State == "waiting" || child.State == "working" {
				state, startedAt = child.State, child.Since
				if state == "waiting" {
					break
				}
			}
		}
	}
	return &detectedTerminalAgent{
		AgentType:        b.AgentType,
		State:            state,
		Prompt:           "", // Never expose managed prompt or derived title in shared status.
		ToolName:         toolName,
		StateStartedAtMS: startedAt,
		TurnEndedAtMS:    b.LastTurnEndedAtMS,
		TurnInterrupted:  b.LastTurnInterrupted,
		WorkingMode:      b.WorkingMode,
		Children:         b.Children,
		// Orca publishes the finished turn's reply with its status; the prompt stays private.
		LastAssistantMessage: b.LastAssistantMessage,
	}
}

// LookupLastSessionID returns the last authenticated foreground provider session/conversation ID
// observed on `handle` (even right after the foreground CLI process exits), filtering out synthetic
// fallback IDs (`pi-<pid>`, `omp-<pid>-<epoch>`) that have no corresponding provider transcript.
func (m *agentHookManager) LookupLastSessionID(handle, normAgent string) string {
	if m == nil || handle == "" {
		return ""
	}
	var sid string
	m.mu.Lock()
	if b := m.byHandle[handle]; b != nil {
		sid = strings.TrimSpace(firstNonempty(b.AntigravitySubagentParent, b.ActiveSessionID))
	}
	m.mu.Unlock()
	if sid == "" {
		if p, ok := m.bindingFilePath(handle); ok {
			if raw, err := os.ReadFile(p); err == nil {
				var persisted persistedPaneHookBinding
				if json.Unmarshal(raw, &persisted) == nil {
					sid = strings.TrimSpace(firstNonempty(persisted.AntigravitySubagentParent, persisted.ActiveSessionID))
				}
			}
		}
	}
	if isSyntheticPiFamilySessionID(sid, normAgent) {
		return ""
	}
	return sid
}

func isSyntheticPiFamilySessionID(sid, normAgent string) bool {
	if sid == "" {
		return false
	}
	for _, prefix := range []string{"pi-", "omp-"} {
		if normAgent != "" && normAgent+"-" != prefix {
			continue
		}
		if rest, ok := strings.CutPrefix(sid, prefix); ok && rest != "" {
			allDigitsOrDash := true
			for i := 0; i < len(rest); i++ {
				ch := rest[i]
				if (ch < '0' || ch > '9') && ch != '-' {
					allDigitsOrDash = false
					break
				}
			}
			if allDigitsOrDash {
				return true
			}
		}
	}
	return false
}

// HasVerifiedLiveAgentPID requires an active authenticated Managed Hook binding with a concrete
// non-zero `AgentPID` verified alive against the OS process table (never skipping PID check when `AgentPID == 0`).
func (m *agentHookManager) HasVerifiedLiveAgentPID(sess ptyhost.Session, wantAgent string) bool {
	if m == nil || !sess.IsAlive {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled {
		return false
	}
	b := m.byHandle[sess.SessionID]
	if b == nil || b.Generation != m.generation || !b.Active || b.AgentType != wantAgent || b.AgentPID <= 0 {
		return false
	}
	if sess.IncarnationID != "" && b.IncarnationID != sess.IncarnationID {
		return false
	}
	if b.AgentPIDStartMS > 0 {
		return orcad.IsSameLiveProcess(b.AgentPID, b.AgentPIDStartMS)
	}
	alive, _ := orcad.ProbeProcessAlive(b.AgentPID)
	return alive
}

// LocalTitles returns the owner-local `terminalHandle -> firstDerivedTitle` projection
// verified against currently live PTY incarnations.
func (m *agentHookManager) LocalTitles(ctx context.Context) map[string]string {
	titles, _ := m.LocalProjection(ctx)
	return titles
}

// LocalProjection returns the owner-local `terminalHandle -> firstDerivedTitle` and
// `terminalHandle -> lastAssistantMessage` maps for currently live PTY incarnations. The
// derived title never enters shared status; the reply is also shared with the turn's status.
func (m *agentHookManager) LocalProjection(ctx context.Context) (titles, assistantMessages map[string]string) {
	titles, assistantMessages = map[string]string{}, map[string]string{}
	if m == nil {
		return titles, assistantMessages
	}
	sessions, err := m.currentLiveSessions(ctx)
	if err != nil {
		return titles, assistantMessages
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sess := range sessions {
		b := m.liveStatusBindingLocked(sess)
		if b == nil {
			continue
		}
		if b.FirstDerivedTitle != "" {
			titles[sess.SessionID] = b.FirstDerivedTitle
		}
		if b.LastAssistantMessage != "" {
			assistantMessages[sess.SessionID] = b.LastAssistantMessage
		}
	}
	return titles, assistantMessages
}

// SetEnabled enables or disables managed agent hooks.
// On disable, revokes all live bindings and clears hook status BEFORE attempting
// disk cleanup of provider artifacts, and keeps the feature disabled even if cleanup
// reports an error on a user-edited config.
func (m *agentHookManager) SetEnabled(ctx context.Context, enabled bool) (agenthooks.SetupStatus, error) {
	if m == nil {
		return agenthooks.SetupStatus{}, errors.New("agent hooks unavailable")
	}
	// Give an explicit setting change precedence over background repair.
	m.mu.Lock()
	cancel := m.repairCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.adapterMu.Lock()
	defer m.adapterMu.Unlock()

	var affectedWTs []string
	m.mu.Lock()
	wasEnabled := m.enabled
	m.enabled = enabled
	m.generation++
	if !enabled {
		seenWT := make(map[string]bool)
		for _, b := range m.byHandle {
			if b.WorktreeID != "" && !seenWT[b.WorktreeID] {
				seenWT[b.WorktreeID] = true
				affectedWTs = append(affectedWTs, b.WorktreeID)
			}
		}
		// Revoke all live bindings and clear hook status before disk cleanup.
		m.byHandle = make(map[string]*paneHookBinding)
	}
	m.mu.Unlock()

	if !enabled {
		clearAllJSONFiles(m.bindingsDir)
	}
	saveErr := m.writePersistedEnabled(enabled)

	if m.server != nil {
		for _, wt := range affectedWTs {
			go m.server.broadcastSessionTabsUpdated(wt)
		}
	}

	var providers []agenthooks.ProviderStatus
	var adapterErr error
	if enabled {
		if m.installAdapters != nil {
			providers, adapterErr = m.installAdapters()
		}
	} else {
		if m.removeAdapters != nil {
			providers, adapterErr = m.removeAdapters()
		}
	}
	if len(providers) == 0 && m.inspectAdapters != nil {
		providers = m.inspectAdapters(enabled)
	}

	reopenReq := false
	if enabled && !wasEnabled {
		if sessions, err := m.currentLiveSessions(ctx); err == nil {
			for _, s := range sessions {
				if s.IsAlive {
					reopenReq = true
					break
				}
			}
		}
	}

	notice := ""
	if reopenReq {
		notice = "Reopen existing terminal tabs so running shells receive GOrca hook credentials."
	}
	if adapterErr != nil {
		if notice != "" {
			notice += " "
		}
		notice += adapterErr.Error()
	}

	m.mu.Lock()
	healthy := m.receiverHealthy
	curEnabled := m.enabled
	m.mu.Unlock()

	st := agenthooks.SetupStatus{
		Enabled:        curEnabled,
		ReceiverActive: healthy,
		ReopenRequired: reopenReq,
		Notice:         notice,
		Providers:      providers,
	}
	return st, saveErr
}

// GetStatus inspects current hook enablement, receiver health, and per-provider readiness.
func (m *agentHookManager) GetStatus(ctx context.Context) agenthooks.SetupStatus {
	if m == nil {
		return agenthooks.SetupStatus{}
	}
	m.mu.Lock()
	enabled := m.enabled
	healthy := m.receiverHealthy
	boundCount := len(m.byHandle)
	m.mu.Unlock()

	var providers []agenthooks.ProviderStatus
	if m.inspectAdapters != nil {
		providers = m.inspectAdapters(enabled)
	}

	reopenReq := false
	if enabled {
		if sessions, err := m.currentLiveSessions(ctx); err == nil {
			liveCount := 0
			for _, s := range sessions {
				if s.IsAlive {
					liveCount++
				}
			}
			if liveCount > boundCount {
				reopenReq = true
			}
		}
	}
	notice := ""
	if reopenReq {
		notice = "Some open terminals predate hook setup; reopen them to enable managed hook titles and status."
	}
	return agenthooks.SetupStatus{
		Enabled:        enabled,
		ReceiverActive: healthy,
		ReopenRequired: reopenReq,
		Notice:         notice,
		Providers:      providers,
	}
}

func (s *runtimeServer) dispatchOwnerAgentHooks(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	if s == nil || s.agentHooks == nil {
		return nil, rpcError("runtime_error", "Agent hook service is unavailable")
	}
	switch req.Method {
	case "gorca.agentHooks.localTitles":
		titles, messages := s.agentHooks.LocalProjection(ctx)
		return map[string]any{
			"titles":                titles,
			"lastAssistantMessages": messages,
		}, nil
	case "gorca.agentHooks.getStatus":
		return s.agentHooks.GetStatus(ctx), nil
	case "gorca.agentHooks.setEnabled":
		var p struct {
			Enabled *bool `json:"enabled"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid setEnabled parameters")
		}
		if p.Enabled == nil {
			return nil, rpcError("invalid_argument", "enabled boolean is required")
		}
		st, err := s.agentHooks.SetEnabled(ctx, *p.Enabled)
		if err != nil {
			return nil, rpcError("runtime_error", "Failed to save agent hook configuration")
		}
		return st, nil
	}
	return nil, rpcError("method_not_found", "Unknown owner agentHooks method")
}
