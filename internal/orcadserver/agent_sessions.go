package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/text/unicode/norm"
)

// ---------- Detached Persistent Provider Relay Worker (`--agent-relay-worker <dir>`) ----------

type relayLaunchSpec struct {
	SessionID   string            `json:"sessionId"`
	Provider    string            `json:"provider"` // "claude" | "codex"
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Cwd         string            `json:"cwd"`
	Env         map[string]string `json:"env,omitempty"`
	EnvToDelete []string          `json:"envToDelete,omitempty"`
}

type relayWorkerMeta struct {
	SessionID      string `json:"sessionId"`
	RelayPID       int    `json:"relayPid"`
	RelayStartedAt int64  `json:"relayStartedAt"`
	ChildPID       int    `json:"childPid"`
	ChildStartedAt int64  `json:"childStartedAt"`
}

type relayExitRecord struct {
	ExitCode   int   `json:"exitCode"`
	FinishedAt int64 `json:"finishedAt"`
}

// RunAgentRelayWorker executes a detached provider process (`claude` stream-json or `codex app-server`),
// durably spooling stdout NDJSON lines to `<relayDir>/stdout.ndjson` and accepting stdin control frames
// over an owner-only local socket/pipe so active agent turns and pending tool approvals survive `orcad` restarts.
func RunAgentRelayWorker(relayDir string) error {
	rawSpec, err := os.ReadFile(filepath.Join(relayDir, "launch.json"))
	if err != nil {
		return err
	}
	var spec relayLaunchSpec
	if err := json.Unmarshal(rawSpec, &spec); err != nil || spec.Command == "" {
		return errors.New("invalid relay launch.json")
	}

	spoolPath := filepath.Join(relayDir, "stdout.ndjson")
	spoolFile, err := os.OpenFile(spoolPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer spoolFile.Close()
	_ = orcad.RestrictPathOwnerOnly(spoolPath, false)

	childCmd := exec.Command(spec.Command, spec.Args...)
	if spec.Cwd != "" {
		childCmd.Dir = spec.Cwd
	}
	childCmd.Env = buildMergedExecEnv(spec.Env, spec.EnvToDelete)
	orcad.HideConsoleWindow(childCmd)

	stdinPipe, err := childCmd.StdinPipe()
	if err != nil {
		return err
	}
	stdoutPipe, err := childCmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrFile, _ := os.OpenFile(filepath.Join(relayDir, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if stderrFile != nil {
		childCmd.Stderr = stderrFile
		defer stderrFile.Close()
	}

	ln, kind, err := localrpc.Listen(relayDir)
	if err != nil {
		return err
	}
	defer ln.Close()

	if err := childCmd.Start(); err != nil {
		return err
	}

	relayPID := os.Getpid()
	relayStarted, ok := orcad.ProcessStartTimeMS(relayPID)
	if !ok {
		relayStarted = time.Now().UnixMilli()
	}
	childPID := 0
	var childStarted int64
	if childCmd.Process != nil {
		childPID = childCmd.Process.Pid
		if cs, ok2 := orcad.ProcessStartTimeMS(childPID); ok2 {
			childStarted = cs
		}
	}

	runtimeID := "relay_" + spec.SessionID
	auth := "relay_" + hexHexRandom(16)
	rtMeta := orcad.RuntimeMetadata{
		RuntimeID: runtimeID,
		PID:       relayPID,
		AuthToken: auth,
		StartedAt: relayStarted,
		Transports: []orcad.RuntimeTransport{
			{Kind: kind, Endpoint: ln.Addr().String()},
		},
	}
	rtMeta.Transport = &rtMeta.Transports[0]
	if err := publishRuntimeMetadata(relayDir, rtMeta); err != nil {
		_ = childCmd.Process.Kill()
		return err
	}
	defer func() {
		_ = ln.Close()
		removeRuntimeMetadataIfOwned(relayDir, runtimeID)
	}()

	wMeta, _ := json.Marshal(relayWorkerMeta{
		SessionID:      spec.SessionID,
		RelayPID:       relayPID,
		RelayStartedAt: relayStarted,
		ChildPID:       childPID,
		ChildStartedAt: childStarted,
	})
	_ = orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "relay-meta.json"), wMeta)

	var stdinMu sync.Mutex
	var stateMu sync.Mutex
	alive := true
	sleeping := false
	exitCode := 0
	lineCount := 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = localrpc.Serve(ctx, ln, runtimeID, auth, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			switch req.Method {
			case "relay.writeStdin":
				var p struct {
					Line string `json:"line"`
				}
				if json.Unmarshal(req.Params, &p) != nil {
					return nil, rpcError("invalid_argument", "line is required")
				}
				stdinMu.Lock()
				_, wErr := io.WriteString(stdinPipe, strings.TrimRight(p.Line, "\r\n")+"\n")
				stdinMu.Unlock()
				if wErr != nil {
					return nil, rpcError("runtime_error", wErr.Error())
				}
				return map[string]any{"ok": true}, nil
			case "relay.status":
				stateMu.Lock()
				a, ec, lc, sl := alive, exitCode, lineCount, sleeping
				stateMu.Unlock()
				return map[string]any{"alive": a, "exitCode": ec, "lineCount": lc, "sleeping": sl}, nil
			case "relay.sleep":
				stateMu.Lock()
				sleeping = true
				stateMu.Unlock()
				stdinMu.Lock()
				err := stdinPipe.Close()
				stdinMu.Unlock()
				if err != nil && !errors.Is(err, os.ErrClosed) {
					return nil, rpcError("runtime_error", err.Error())
				}
				return map[string]any{"ok": true}, nil
			case "relay.kill":
				stdinMu.Lock()
				_ = stdinPipe.Close()
				stdinMu.Unlock()
				if childCmd.Process != nil {
					_ = childCmd.Process.Kill()
				}
				return map[string]any{"ok": true}, nil
			default:
				return nil, rpcError("method_not_found", req.Method)
			}
		})
	}()

	reader := bufio.NewReaderSize(stdoutPipe, 256<<10)
	for {
		line, rErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				_, _ = spoolFile.Write(append(trimmed, '\n'))
				stateMu.Lock()
				lineCount++
				stateMu.Unlock()
			}
		}
		if rErr != nil {
			break
		}
	}
	_ = spoolFile.Sync()

	waitErr := childCmd.Wait()
	ec := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			ec = exitErr.ExitCode()
		} else {
			ec = 1
		}
	}
	stateMu.Lock()
	alive = false
	exitCode = ec
	stateMu.Unlock()

	exitBytes, _ := json.Marshal(relayExitRecord{
		ExitCode:   ec,
		FinishedAt: time.Now().UnixMilli(),
	})
	_ = orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "exit.json"), exitBytes)
	time.Sleep(150 * time.Millisecond)
	cancel()
	return nil
}

func buildMergedExecEnv(overrides map[string]string, toDelete []string) []string {
	del := make(map[string]bool, len(toDelete))
	for _, k := range toDelete {
		del[strings.ToUpper(k)] = true
	}
	overUpper := make(map[string]bool, len(overrides))
	for k := range overrides {
		overUpper[strings.ToUpper(k)] = true
	}
	var out []string
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		up := strings.ToUpper(k)
		if del[up] || overUpper[up] {
			continue
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func hexHexRandom(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = io.ReadFull(cryptoRandReader{}, b)
	return hex.EncodeToString(b)
}

type cryptoRandReader struct{}

func (cryptoRandReader) Read(p []byte) (int, error) {
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return 0, err
	}
	clean := strings.ReplaceAll(id, "-", "")
	raw, _ := hex.DecodeString(clean)
	n := copy(p, raw)
	for n < len(p) {
		id2, _ := orcad.NewUUIDv4()
		r2, _ := hex.DecodeString(strings.ReplaceAll(id2, "-", ""))
		n += copy(p[n:], r2)
	}
	return len(p), nil
}

// ---------- Durable Structured Agent Session Store & Wire Protocol ----------

type journalCursor struct {
	Epoch    string `json:"epoch"`
	Sequence int    `json:"sequence"`
}

type agentRenderItem struct {
	ID             string          `json:"id"`
	TurnID         string          `json:"turnId,omitempty"`
	Kind           string          `json:"kind"` // "user" | "assistant" | "reasoning" | "tool" | "subagent" | "approval" | "question"
	Role           string          `json:"role,omitempty"`
	Title          string          `json:"title,omitempty"`
	Text           string          `json:"text,omitempty"`
	Streaming      bool            `json:"streaming,omitempty"`
	ToolName       string          `json:"toolName,omitempty"`
	ToolStatus     string          `json:"toolStatus,omitempty"`
	ToolInput      string          `json:"toolInput,omitempty"`
	ToolOutput     string          `json:"toolOutput,omitempty"`
	DiffFilePath   string          `json:"diffFilePath,omitempty"`
	DiffOld        string          `json:"diffOld,omitempty"`
	DiffNew        string          `json:"diffNew,omitempty"`
	SubAgentID     string          `json:"subAgentId,omitempty"`
	SubAgentStatus string          `json:"subAgentStatus,omitempty"`
	RequestID      string          `json:"requestId,omitempty"`
	Revision       int             `json:"revision,omitempty"`
	Options        []string        `json:"options,omitempty"`
	Questions      json.RawMessage `json:"questions,omitempty"`
	Resolution     string          `json:"resolution,omitempty"`
	// BotReply: posted by `bot reply` mid-turn; shown like the agent's text, never the turn's answer.
	BotReply bool `json:"botReply,omitempty"`
	// Seq is the journal write sequence of this row's latest write (agent_sessions_wire.go): the
	// cursor a reconnecting TS client resumes from, and the revision a streamed row carries.
	Seq int `json:"seq,omitempty"`
	// wireHash is what the row last said on the TS wire (0: it has changes not yet sent).
	wireHash uint64
}

type pendingPromptState struct {
	ItemID        string          `json:"itemId"`
	Kind          string          `json:"kind"`     // "approval" | "question"
	Provider      string          `json:"provider"` // "claude" | "codex" | "omp"
	RequestID     string          `json:"requestId"`
	CodexRPCID    json.RawMessage `json:"codexRpcId,omitempty"`
	ToolName      string          `json:"toolName,omitempty"`
	ToolUseID     string          `json:"toolUseId,omitempty"`
	OriginalInput map[string]any  `json:"originalInput,omitempty"`
	Revision      int             `json:"revision"`
	Resolved      bool            `json:"resolved"`
}

type operationReceipt struct {
	OperationID string          `json:"operationId"`
	CallerKey   string          `json:"callerKey"`
	Fingerprint string          `json:"fingerprint"`
	Fence       int             `json:"fence"`
	Cursor      journalCursor   `json:"cursor"`
	Value       json.RawMessage `json:"value"`
	CreatedAt   int64           `json:"createdAt"`
}

type queuedUserMessage struct {
	MessageID string   `json:"messageId"`
	Text      string   `json:"text"`
	Paths     []string `json:"paths,omitempty"`
	State     string   `json:"state"`
	// A bot's mail waiting for its chat's turn: nobody watches it, and its turn answers MailIDs.
	Unattended bool     `json:"unattended,omitempty"`
	MailIDs    []string `json:"mailIds,omitempty"`
	// Automation: a bot automation's run (its text is Orca's, already fenced).
	Automation bool `json:"automation,omitempty"`
	// Group: a group member's turn (its text is Orca's, the room fenced); GroupHandoff: a bot's
	// hand-off started it.
	Group        bool `json:"group,omitempty"`
	GroupHandoff bool `json:"groupHandoff,omitempty"`
	// LookAround: a look-around run's prompt (P12).
	LookAround bool `json:"lookAround,omitempty"`
	session    *persistedAgentSession
}

type agentTurnCompletionReceipt struct {
	TurnID     string              `json:"turnId"`
	Status     string              `json:"status"` // "completed" | "failed" | "cancelled"
	Error      string              `json:"error,omitempty"`
	ExitCode   int                 `json:"exitCode,omitempty"`
	ReplyText  string              `json:"replyText,omitempty"`
	Usage      *AutomationRunUsage `json:"usage,omitempty"`
	FinishedAt int64               `json:"finishedAt"`
}

type persistedAgentSession struct {
	SessionID         string                                `json:"sessionId"`
	WorktreeID        string                                `json:"worktreeId"`
	WorktreePath      string                                `json:"worktreePath"`
	Agent             string                                `json:"agent"`
	Title             string                                `json:"title"`
	Status            string                                `json:"status"` // "idle" | "running" | "error"
	Fence             int                                   `json:"fence"`
	Epoch             string                                `json:"epoch"`
	Sequence          int                                   `json:"sequence"`
	Options           map[string]string                     `json:"options,omitempty"`
	AddDirs           []string                              `json:"addDirs,omitempty"`
	ProviderSessionID string                                `json:"providerSessionId,omitempty"`
	CodexThreadID     string                                `json:"codexThreadId,omitempty"`
	ToolToken         string                                `json:"toolToken,omitempty"`
	ActiveTurnID      string                                `json:"activeTurnId,omitempty"`
	CodexTurnID       string                                `json:"codexTurnId,omitempty"`
	CodexStartTracked bool                                  `json:"codexStartTracked,omitempty"`
	LastClaudeResult  string                                `json:"lastClaudeResult,omitempty"`
	ActiveAssistantID string                                `json:"activeAssistantId,omitempty"`
	LastTurnError     string                                `json:"lastTurnError,omitempty"`
	LastTurnExitCode  int                                   `json:"lastTurnExitCode,omitempty"`
	LastTurnUsage     *AutomationRunUsage                   `json:"lastTurnUsage,omitempty"`
	TurnReceipts      map[string]agentTurnCompletionReceipt `json:"turnReceipts,omitempty"`
	AppliedRelayLines int                                   `json:"appliedRelayLines"`
	AppliedRelayBytes int64                                 `json:"appliedRelayBytes,omitempty"`
	Items             []*agentRenderItem                    `json:"items,omitempty"`
	DetailByItemID    map[string]string                     `json:"detailByItemId,omitempty"`
	PendingPrompts    map[string]*pendingPromptState        `json:"pendingPrompts,omitempty"`
	QueuedMessages    []queuedUserMessage                   `json:"queuedMessages,omitempty"`
	Receipts          map[string]operationReceipt           `json:"receipts,omitempty"`
	// TurnStarts is when each turn was first seen running, for the turn rows of the TS wire.
	TurnStarts      map[string]int64 `json:"turnStarts,omitempty"`
	CreatedAt       int64            `json:"createdAt"`
	UpdatedAt       int64            `json:"updatedAt"`
	AwaitingTurnEnd bool             `json:"awaitingTurnEnd,omitempty"`
	// Bot is set on a bot's chats (bots_chat.go); nil on every other session.
	Bot *botSessionState `json:"bot,omitempty"`

	queuedDispatches int // Protected by agentSessionManager.mu; includes queue handoffs waiting for the turn lock.
}

type sessionStreamSub struct {
	conn      *paired.Connection
	reqID     string
	sessionID string
	// legacy: GOrca's own UI, which reads item/delta/end frames (legacyFramesCapability).
	legacy bool
	// turnItems: the client reads `turn` rows (agent-session.turn-item.v1).
	turnItems bool
	// bases is set when the stream asked for textAppend; guarded by the session's send lock.
	bases *wireTextBases
}

type attachmentUploadState struct {
	uploadID   string
	sessionID  string
	name       string
	byteLength int
	buf        []byte
	expiresAt  time.Time
}

type agentSessionManager struct {
	server        *runtimeServer
	dir           string
	relayRoot     string
	attachmentDir string

	mu          sync.Mutex
	sessions    map[string]*persistedAgentSession
	turnLocks   map[string]*sync.Mutex
	watchers    map[string]context.CancelFunc
	sessionSubs map[*paired.Connection][]*sessionStreamSub
	// sendLocks orders each session's frames: a cursor is allocated and sent under one lock.
	sendLocks map[string]*sync.Mutex
	// wireTurnSent is the turn row each session last sent per turn, so a turn's end is not sent twice.
	wireTurnSent map[string]map[string]string
	statusSubs   map[*paired.Connection][]string
	availSubs    map[*paired.Connection][]string
	uploads      map[string]*attachmentUploadState
	toolTokens   map[string]map[string]string
	// botApprovalTimers: approval timeouts of unattended bot turns; Close stops them (guarded by mu).
	botApprovalTimers []*time.Timer
	// relaySendForTest stands in for the provider relay in tests: it gets each turn as the agent
	// would. Nil in production.
	relaySendForTest func(ctx context.Context, sessionID, agent, binPath, cwd, wtID, modelOpt, effortOpt, permOpt string, addDirs []string, provSessID, msgID, text string, paths []string) error
	// relaySteerForTest stands in for a running provider's steer input in tests: it gets the
	// follow-up exactly as the agent's mid-turn input would. Nil in production.
	relaySteerForTest func(ctx context.Context, sessionID, agent, msgID, text string) error
	dirtySessions     map[string]bool
	dirtyTimers       map[string]*time.Timer
	closed            bool
}

// Close cancels all debounced persistence timers and synchronously flushes any dirty sessions to disk.
func (m *agentSessionManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, tm := range m.botApprovalTimers {
		tm.Stop()
	}
	m.botApprovalTimers = nil
	for id, tm := range m.dirtyTimers {
		if tm != nil {
			tm.Stop()
		}
		delete(m.dirtyTimers, id)
	}
	for id := range m.dirtySessions {
		if rec := m.sessions[id]; rec != nil {
			_ = m.saveSessionLocked(rec)
		}
		delete(m.dirtySessions, id)
	}
}

func (m *agentSessionManager) scheduleDirtySaveLocked(sessionID string) {
	if m.closed {
		if rec := m.sessions[sessionID]; rec != nil {
			_ = m.saveSessionLocked(rec)
		}
		return
	}
	if m.dirtySessions == nil {
		m.dirtySessions = make(map[string]bool)
	}
	if m.dirtyTimers == nil {
		m.dirtyTimers = make(map[string]*time.Timer)
	}
	m.dirtySessions[sessionID] = true
	if m.dirtyTimers[sessionID] != nil {
		return
	}
	m.dirtyTimers[sessionID] = time.AfterFunc(500*time.Millisecond, func() {
		m.mu.Lock()
		delete(m.dirtyTimers, sessionID)
		if m.dirtySessions[sessionID] {
			delete(m.dirtySessions, sessionID)
			if rec := m.sessions[sessionID]; rec != nil {
				_ = m.saveSessionLocked(rec)
			}
		}
		m.mu.Unlock()
	})
}

func relayLineRequiresImmediateFlush(trimmed []byte) bool {
	if bytes.Contains(trimmed, []byte(`"stream_event"`)) ||
		bytes.Contains(trimmed, []byte(`"content_block_delta"`)) ||
		bytes.Contains(trimmed, []byte(`"text_delta"`)) ||
		bytes.Contains(trimmed, []byte(`"thinking_delta"`)) {
		return false
	}
	return true
}

func isValidSafeIdentifier(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (m *agentSessionManager) sessionTurnMutex(sid string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turnLocks == nil {
		m.turnLocks = make(map[string]*sync.Mutex)
	}
	lk := m.turnLocks[sid]
	if lk == nil {
		lk = &sync.Mutex{}
		m.turnLocks[sid] = lk
	}
	return lk
}

func newAgentSessionManager(s *runtimeServer) *agentSessionManager {
	dir := filepath.Join(s.root, "agent-sessions")
	relayRoot := filepath.Join(s.root, "chat-relay")
	attDir := filepath.Join(s.root, "agent-session-attachments")
	_ = orcad.EnsurePrivateDir(dir)
	_ = orcad.EnsurePrivateDir(relayRoot)
	_ = orcad.EnsurePrivateDir(attDir)

	m := &agentSessionManager{
		server:        s,
		dir:           dir,
		relayRoot:     relayRoot,
		attachmentDir: attDir,
		sessions:      make(map[string]*persistedAgentSession),
		turnLocks:     make(map[string]*sync.Mutex),
		watchers:      make(map[string]context.CancelFunc),
		sessionSubs:   make(map[*paired.Connection][]*sessionStreamSub),
		statusSubs:    make(map[*paired.Connection][]string),
		availSubs:     make(map[*paired.Connection][]string),
		uploads:       make(map[string]*attachmentUploadState),
		toolTokens:    make(map[string]map[string]string),
	}
	m.loadPersistedSessions()
	m.importLegacySQLiteSessions()
	m.observeBotSessions()
	return m
}

func (m *agentSessionManager) startRecovery(ctx context.Context) {
	m.mu.Lock()
	var ids []string
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	for _, sid := range ids {
		relayDir := filepath.Join(m.relayRoot, sid)
		// Rebuild state from the existing spool without announcing historical events.
		if spool, err := os.Stat(filepath.Join(relayDir, "stdout.ndjson")); err == nil {
			m.startRelayTailer(ctx, sid, relayDir, spool.Size())
		}
	}
}

func (m *agentSessionManager) loadPersistedSessions() {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(m.dir, ent.Name()))
		if rErr != nil {
			continue
		}
		var rec persistedAgentSession
		if json.Unmarshal(raw, &rec) == nil && isValidSafeIdentifier(rec.SessionID) {
			if rec.Options == nil {
				rec.Options = make(map[string]string)
			}
			if rec.DetailByItemID == nil {
				rec.DetailByItemID = make(map[string]string)
			}
			if rec.PendingPrompts == nil {
				rec.PendingPrompts = make(map[string]*pendingPromptState)
			}
			if rec.TurnReceipts == nil {
				rec.TurnReceipts = make(map[string]agentTurnCompletionReceipt)
			}
			if rec.Receipts == nil {
				rec.Receipts = make(map[string]operationReceipt)
			}
			m.sessions[rec.SessionID] = &rec
			if rec.ToolToken != "" {
				m.toolTokens[rec.ToolToken] = toolTokenEnv(&rec, rec.SessionID, rec.WorktreeID)
			}
		}
	}
}

// importLegacySQLiteSessions reads imported Orca structured sessions from `agent-session-domain.db`
// or `agent-session-journal.db` without mutating the SQLite files, hydrating them into `m.sessions` if not yet migrated.
func (m *agentSessionManager) importLegacySQLiteSessions() {
	for _, dbName := range []string{"agent-session-domain.db", "agent-session-journal.db"} {
		dbPath := filepath.Join(m.server.root, dbName)
		st, err := os.Stat(dbPath)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=busy_timeout(2000)")
		if err != nil {
			continue
		}
		rows, qErr := db.Query("SELECT session_id, record_json FROM agent_session_records LIMIT 500")
		if qErr == nil {
			for rows.Next() {
				var sid, rawJSON string
				if rows.Scan(&sid, &rawJSON) != nil || !isValidSafeIdentifier(sid) || m.sessions[sid] != nil {
					continue
				}
				var parsed struct {
					Agent    string            `json:"agent"`
					Provider string            `json:"provider"`
					Title    string            `json:"title"`
					Options  map[string]string `json:"options"`
					Location struct {
						WorkspaceID string `json:"workspaceId"`
					} `json:"location"`
				}
				_ = json.Unmarshal([]byte(rawJSON), &parsed)
				ag := firstNonempty(parsed.Agent, parsed.Provider, "claude")
				rec := &persistedAgentSession{
					SessionID:      sid,
					WorktreeID:     parsed.Location.WorkspaceID,
					Agent:          ag,
					Title:          firstNonempty(parsed.Title, strings.ToUpper(ag[:1])+ag[1:]),
					Status:         "idle",
					Fence:          1,
					Epoch:          "ep_imported",
					Sequence:       1,
					Options:        parsed.Options,
					DetailByItemID: make(map[string]string),
					PendingPrompts: make(map[string]*pendingPromptState),
					Receipts:       make(map[string]operationReceipt),
					CreatedAt:      time.Now().UnixMilli(),
					UpdatedAt:      time.Now().UnixMilli(),
				}
				if rec.Options == nil {
					rec.Options = make(map[string]string)
				}
				m.sessions[sid] = rec
			}
			_ = rows.Close()
		}
		// Hydrate persisted render items when journal_items table exists.
		for sid, rec := range m.sessions {
			if len(rec.Items) > 0 {
				continue
			}
			iRows, iErr := db.Query("SELECT item_id, wire_json FROM journal_items WHERE session_id = ? ORDER BY rowid ASC LIMIT 500", sid)
			if iErr == nil {
				for iRows.Next() {
					var itemID, wireStr string
					if iRows.Scan(&itemID, &wireStr) == nil && wireStr != "" {
						var it agentRenderItem
						if json.Unmarshal([]byte(wireStr), &it) == nil {
							if it.ID == "" {
								it.ID = itemID
							}
							rec.Items = append(rec.Items, &it)
						}
					}
				}
				_ = iRows.Close()
			}
		}
		_ = db.Close()
	}
}

func (m *agentSessionManager) saveSessionLocked(rec *persistedAgentSession) error {
	if rec == nil || !isValidSafeIdentifier(rec.SessionID) {
		return errors.New("invalid session record")
	}
	path := filepath.Join(m.dir, rec.SessionID+".json")
	if filepath.Dir(path) != m.dir {
		return errors.New("invalid session path")
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(path, b); err != nil {
		return err
	}
	if m.server != nil && m.server.root != "" {
		profile.RecordPostCutoverMutation(m.server.root, "workspace_mutated")
	}
	return nil
}

func (m *agentSessionManager) closeOrDeleteSession(ctx context.Context, sessionID string, removeFromDisk bool) {
	if !isValidSafeIdentifier(sessionID) {
		return
	}
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()

	var cancelWatch context.CancelFunc
	removedSession := false
	m.mu.Lock()
	cancelWatch = m.watchers[sessionID]
	delete(m.watchers, sessionID)
	if rec := m.sessions[sessionID]; rec != nil {
		if rec.ToolToken != "" {
			delete(m.toolTokens, rec.ToolToken)
			rec.ToolToken = ""
		}
		rec.QueuedMessages = nil
		if removeFromDisk {
			delete(m.sessions, sessionID)
			removedSession = true
		} else {
			rec.Status = "idle"
			rec.AwaitingTurnEnd = false
			m.saveSessionLocked(rec)
		}
	}
	m.mu.Unlock()
	if removedSession {
		m.endSessionStreams(sessionID)
	}

	if cancelWatch != nil {
		cancelWatch()
	}
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) == m.relayRoot {
		killRelayAndChild(ctx, relayDir)
		if removeFromDisk {
			_ = os.RemoveAll(relayDir)
		}
	}
	if removeFromDisk {
		sessFile := filepath.Join(m.dir, sessionID+".json")
		if filepath.Dir(sessFile) == m.dir {
			_ = os.Remove(sessFile)
		}
		if m.server != nil && m.server.root != "" {
			profile.RecordPostCutoverMutation(m.server.root, "workspace_mutated")
		}
	}
}

func killRelayAndChild(ctx context.Context, relayDir string) {
	_ = sendRelayStdinOrKill(ctx, relayDir, "", true)
	if rawMeta, err := os.ReadFile(filepath.Join(relayDir, "relay-meta.json")); err == nil {
		var wm relayWorkerMeta
		if json.Unmarshal(rawMeta, &wm) == nil {
			if wm.ChildPID > 0 && wm.ChildStartedAt > 0 && orcad.IsSameLiveProcess(wm.ChildPID, wm.ChildStartedAt) {
				if p, pErr := os.FindProcess(wm.ChildPID); pErr == nil {
					_ = p.Kill()
				}
			}
			if wm.RelayPID > 0 && wm.RelayStartedAt > 0 && orcad.IsSameLiveProcess(wm.RelayPID, wm.RelayStartedAt) {
				if p, pErr := os.FindProcess(wm.RelayPID); pErr == nil {
					_ = p.Kill()
				}
			}
		}
	}
}

type agentSessionSleepFailure struct {
	SessionID string `json:"sessionId"`
	Reason    string `json:"reason"`
}

type agentSessionSleepWorkspaceResult struct {
	StoppedSessionIDs []string                   `json:"stoppedSessionIds"`
	FailedSessionIDs  []string                   `json:"failedSessionIds"`
	Failures          []agentSessionSleepFailure `json:"failures,omitempty"`
}

func (m *agentSessionManager) sleepWorkspace(ctx context.Context, workspaceID string) (agentSessionSleepWorkspaceResult, *orcarpc.RPCError) {
	result := agentSessionSleepWorkspaceResult{StoppedSessionIDs: []string{}, FailedSessionIDs: []string{}}
	if strings.TrimSpace(workspaceID) == "" {
		return result, rpcError("invalid_argument", "workspaceId is required")
	}
	m.mu.Lock()
	var ids []string
	for id, rec := range m.sessions {
		if workspace.WorktreeIDsEqual(rec.WorktreeID, workspaceID) {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		switch stopped, verified := m.sleepWorkspaceSession(ctx, workspaceID, id); {
		case stopped:
			result.StoppedSessionIDs = append(result.StoppedSessionIDs, id)
		case !verified:
			result.FailedSessionIDs = append(result.FailedSessionIDs, id)
			result.Failures = append(result.Failures, agentSessionSleepFailure{SessionID: id, Reason: "stop-unverifiable"})
		}
	}
	return result, nil
}

func (m *agentSessionManager) sleepWorkspaceSession(ctx context.Context, workspaceID, id string) (stopped, verified bool) {
	if !isValidSafeIdentifier(id) || ctx.Err() != nil {
		return false, false
	}
	turnMu := m.sessionTurnMutex(id)
	// Never wait behind a provider launch or an in-flight turn submission.
	if !turnMu.TryLock() {
		return false, false
	}
	defer turnMu.Unlock()

	m.mu.Lock()
	rec := m.sessions[id]
	if rec == nil || !workspace.WorktreeIDsEqual(rec.WorktreeID, workspaceID) {
		m.mu.Unlock()
		return false, true
	}
	if !sessionCanSleep(rec) {
		m.mu.Unlock()
		return false, false
	}
	offset := rec.AppliedRelayBytes
	hasToolToken := rec.ToolToken != ""
	resumable := ((rec.Agent == "claude" || rec.Agent == "omp") && rec.ProviderSessionID != "") ||
		(rec.Agent == "codex" && rec.CodexThreadID != "")
	m.mu.Unlock()

	relayDir := filepath.Join(m.relayRoot, id)
	if st, err := os.Lstat(relayDir); errors.Is(err, os.ErrNotExist) {
		if hasToolToken {
			return false, false
		}
		return true, true
	} else if err != nil || !st.IsDir() {
		return false, false
	}
	spoolPath := filepath.Join(relayDir, "stdout.ndjson")
	if st, err := os.Stat(spoolPath); err != nil || !st.Mode().IsRegular() || st.Size() != offset {
		return false, false
	}
	var worker relayWorkerMeta
	if b, err := os.ReadFile(filepath.Join(relayDir, "relay-meta.json")); err != nil ||
		json.Unmarshal(b, &worker) != nil || worker.SessionID != id ||
		worker.RelayPID <= 0 || worker.RelayStartedAt <= 0 || worker.ChildPID <= 0 {
		return false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !relaySleepExitVerified(relayDir, worker) {
		meta, err := orcad.ReadRuntimeMetadata(relayDir)
		if !resumable || err != nil || meta.RuntimeID != "relay_"+id ||
			meta.PID != worker.RelayPID || meta.StartedAt != worker.RelayStartedAt {
			return false, false
		}
		m.mu.Lock()
		err = m.saveSessionLocked(rec)
		m.mu.Unlock()
		if err != nil {
			return false, false
		}
		cli, err := orcarpc.NewLocalClientFromMetadata(meta)
		if err != nil {
			return false, false
		}
		err = cli.Call(ctx, "relay.sleep", nil, nil)
		_ = cli.Close()
		if err != nil {
			return false, false
		}
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if relaySleepExitVerified(relayDir, worker) {
			m.mu.Lock()
			if m.watchers[id] == nil {
				st, err := os.Stat(spoolPath)
				ok := err == nil && st.Size() == rec.AppliedRelayBytes && sessionCanSleep(rec)
				if ok {
					token := rec.ToolToken
					rec.ToolToken = ""
					if m.saveSessionLocked(rec) != nil {
						rec.ToolToken = token
						ok = false
					} else if token != "" {
						delete(m.toolTokens, token)
					}
				}
				m.mu.Unlock()
				return ok, ok
			}
			m.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return false, false
		case <-ticker.C:
		}
	}
}

func sessionCanSleep(rec *persistedAgentSession) bool {
	return rec.Status == "idle" && !sessionHasUnsettledWork(rec)
}

func sessionHasUnsettledWork(rec *persistedAgentSession) bool {
	if rec.AwaitingTurnEnd || len(rec.QueuedMessages) != 0 || rec.queuedDispatches != 0 {
		return true
	}
	for _, prompt := range rec.PendingPrompts {
		if prompt == nil || !prompt.Resolved {
			return true
		}
	}
	for _, item := range rec.Items {
		if item != nil && item.Streaming {
			return true
		}
	}
	return false
}

func relaySleepExitVerified(relayDir string, worker relayWorkerMeta) bool {
	var exit relayExitRecord
	b, err := os.ReadFile(filepath.Join(relayDir, "exit.json"))
	if err != nil || json.Unmarshal(b, &exit) != nil || exit.FinishedAt < worker.RelayStartedAt {
		return false
	}
	// The worker publishes exit only after reaping the provider. Metadata
	// removal then proves it finished socket teardown, even if its own PID
	// remains visible as an unreaped zombie.
	_, err = os.Lstat(orcad.RuntimeMetadataPath(relayDir))
	return errors.Is(err, os.ErrNotExist) &&
		!orcad.IsSameLiveProcess(worker.ChildPID, worker.ChildStartedAt)
}

// Both home prefixes are accepted in saved overrides, regardless of host OS.
func expandAgentBinaryHome(path string) string {
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func (m *agentSessionManager) resolveAgentBinary(agent string) (string, bool) {
	upper := strings.ToUpper(agent)
	if envOverride := expandAgentBinaryHome(strings.TrimSpace(os.Getenv("GORCA_" + upper + "_BIN"))); envOverride != "" {
		if filepath.IsAbs(envOverride) {
			if resolved := agenthooks.ResolveAbsoluteBinaryOverride(envOverride); resolved != "" {
				return resolved, true
			}
		} else if st, err := os.Stat(envOverride); err == nil && !st.IsDir() {
			return envOverride, true
		}
	}
	// Check profile agent launch settings custom command override!
	if store := m.server.catalog.currentStore(); store != nil {
		if raw, err := store.ReadRawDomain(context.Background(), "settings"); err == nil && len(raw) > 0 {
			var settings map[string]json.RawMessage
			if json.Unmarshal(raw, &settings) == nil {
				var cmdMap map[string]string
				if json.Unmarshal(settings["agentCommandByAgent"], &cmdMap) == nil {
					if custom := expandAgentBinaryHome(strings.TrimSpace(cmdMap[agent])); custom != "" {
						if lp, lErr := exec.LookPath(custom); lErr == nil {
							return lp, true
						}
						if st, sErr := os.Stat(custom); sErr == nil && !st.IsDir() {
							return custom, true
						}
					}
				}
			}
		}
	}
	if lp, err := exec.LookPath(agent); err == nil {
		return lp, true
	}
	return "", false
}

func (m *agentSessionManager) registeredAgentsList() []map[string]any {
	out := make([]map[string]any, 0, 2)
	for _, spec := range []struct {
		id   string
		name string
	}{
		{"claude", "Claude"},
		{"codex", "Codex"},
	} {
		_, avail := m.resolveAgentBinary(spec.id)
		entry := map[string]any{
			"agent":     spec.id,
			"id":        spec.id,
			"name":      spec.name,
			"provider":  spec.id,
			"available": avail,
			"capabilities": map[string]any{
				"planMode":    true,
				"fastMode":    spec.id == "claude",
				"rewind":      true,
				"attachments": true,
				"mcpServers":  true,
			},
		}
		if !avail {
			entry["unavailable"] = map[string]any{
				"reason":  "binary_not_found",
				"message": fmt.Sprintf("%s CLI is not installed on PATH", spec.name),
			}
		}
		out = append(out, entry)
	}
	return out
}

func (m *agentSessionManager) statusSummariesLocked() []map[string]any {
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		s := m.sessions[id]
		out = append(out, map[string]any{
			"sessionId":  s.SessionID,
			"worktreeId": s.WorktreeID,
			"agent":      s.Agent,
			"title":      s.Title,
			"status":     s.Status,
			"fence":      s.Fence,
			"updatedAt":  s.UpdatedAt,
		})
	}
	return out
}

// ---------- Orca Structured Chat History Wire Contract ----------

// Window limits mirroring Orca's agent-session history contract: the chat-open
// window, the default explicit read window, and the paging ceiling.
const (
	journalHistoryInitialLimit = 75
	journalHistoryDefaultLimit = 40
	journalHistoryMaxLimit     = 200
)

// journalBoundedPayload builds an Orca AgentJournalBoundedPayload wire form.
func journalBoundedPayload(head string) map[string]any {
	digest := sha256.Sum256([]byte(head))
	return map[string]any{
		"head":       head,
		"byteLength": len(head),
		"digest":     hex.EncodeToString(digest[:]),
		"truncated":  false,
	}
}

// journalToolInputValue parses a stored tool input JSON document; unparsable or
// absent inputs render as an empty call, never a malformed row.
func journalToolInputValue(raw string) any {
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		return value
	}
	return map[string]any{}
}

// journalPromptResolution maps a stored approval/question answer onto an Orca
// resolution wire form: pending while the prompt is still open, cancelled when
// the turn ended without an answer, resolved with the chosen option otherwise.
func journalPromptResolution(rec *persistedAgentSession, it *agentRenderItem) map[string]any {
	if pp := rec.PendingPrompts[it.ID]; pp != nil && !pp.Resolved {
		return map[string]any{"state": "pending", "selectedOptionId": nil, "resolvedBy": nil, "resolvedAt": nil}
	}
	switch answer := it.Resolution; answer {
	case "", "cancelled":
		return map[string]any{"state": "cancelled", "selectedOptionId": nil, "resolvedBy": nil, "resolvedAt": nil}
	default:
		return map[string]any{"state": "resolved", "selectedOptionId": answer, "resolvedBy": nil, "resolvedAt": rec.UpdatedAt}
	}
}

// journalQuestionsWire parses Claude AskUserQuestion payloads into Orca
// AgentJournalQuestion wire forms, so a phone renders structured questions.
func journalQuestionsWire(itemID string, raw json.RawMessage) []any {
	var questions []struct {
		Question    string `json:"question"`
		Header      string `json:"header"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &questions) != nil {
		return []any{}
	}
	out := make([]any, 0, len(questions))
	for i, q := range questions {
		options := make([]any, 0, len(q.Options))
		for _, o := range q.Options {
			options = append(options, map[string]any{"id": o.Label, "label": o.Label, "description": o.Description})
		}
		entry := map[string]any{
			"id":          fmt.Sprintf("%s:%d", itemID, i),
			"question":    q.Question,
			"multiSelect": q.MultiSelect,
			"options":     options,
		}
		if q.Header != "" {
			entry["header"] = q.Header
		}
		out = append(out, entry)
	}
	return out
}

// journalWireBody maps one render item onto an Orca AgentJournalItemBody wire
// form that paired mobile clients project into transcript rows.
func journalWireBody(rec *persistedAgentSession, it *agentRenderItem) map[string]any {
	switch it.Kind {
	case "user":
		return map[string]any{"kind": "message", "role": "user", "blocks": []any{map[string]any{"type": "text", "text": it.Text}}}
	case "assistant":
		body := map[string]any{"kind": "message", "role": "assistant", "blocks": []any{map[string]any{"type": "text", "text": it.Text}}}
		if it.Streaming {
			body["state"] = "running"
		} else if at := journalReplyEndedAt(rec, it); at > 0 {
			body["completedAt"] = at
		}
		return body
	case "reasoning":
		body := map[string]any{"kind": "message", "role": "reasoning", "blocks": []any{map[string]any{"type": "text", "text": it.Text}}}
		if at := journalReplyEndedAt(rec, it); at > 0 {
			body["completedAt"] = at
		}
		return body
	case "tool":
		state := firstNonempty(it.ToolStatus, "completed")
		if state != "running" && state != "failed" {
			state = "completed"
		}
		inputRaw := it.ToolInput
		if inputRaw == "" && state == "running" {
			// Legacy rows kept the tool input in ToolOutput until its result replaced it.
			inputRaw = it.ToolOutput
		}
		body := map[string]any{
			"kind":  "tool-call",
			"name":  firstNonempty(it.ToolName, "tool"),
			"input": journalToolInputValue(inputRaw),
			"state": state,
		}
		if state != "running" && it.ToolOutput != "" {
			body["output"] = journalBoundedPayload(it.ToolOutput)
		}
		return body
	case "approval", "question":
		options := make([]any, 0, len(it.Options))
		for _, option := range it.Options {
			options = append(options, map[string]any{"id": option, "label": option})
		}
		body := map[string]any{
			"kind":       it.Kind,
			"options":    options,
			"resolution": journalPromptResolution(rec, it),
		}
		if it.Kind == "approval" {
			body["title"] = it.Title
			body["detail"] = nil
			if it.ToolName != "" {
				body["toolName"] = it.ToolName
			}
		} else {
			body["question"] = it.Title
			body["questions"] = journalQuestionsWire(it.ID, it.Questions)
		}
		return body
	default:
		return map[string]any{"kind": "status", "text": strings.TrimSpace(firstNonempty(it.Title, it.Text))}
	}
}

// journalWireItem builds an Orca AgentJournalRenderItem wire form; `sequence`
// is the row's stable 1-based position in the session's item list.
func journalWireItem(rec *persistedAgentSession, it *agentRenderItem, sequence int) map[string]any {
	return map[string]any{
		"itemId":     it.ID,
		"revision":   journalWireRevision(it),
		"observedAt": rec.UpdatedAt,
		"sequence":   sequence,
		"body":       journalWireBody(rec, it),
		"turnScope":  journalWireTurnScope(it),
	}
}

// agentSessionHistoryPageLocked answers an Orca AgentSessionHistoryPage over a
// window of the session items. Item sequences are their stable 1-based
// positions, so `before` windows page without gaps and an unset limit carries
// the default read window, exactly like the Orca journal contract.
func agentSessionHistoryPageLocked(rec *persistedAgentSession, direction string, cursor *journalCursor, limit int) map[string]any {
	total := len(rec.Items)
	if limit <= 0 {
		limit = journalHistoryDefaultLimit
	}
	limit = min(limit, journalHistoryMaxLimit)
	var start, end int
	hasOlder, hasNewer := false, false
	switch direction {
	case "before":
		bound := total
		if cursor != nil {
			bound = min(max(cursor.Sequence-1, 0), total)
		}
		start = max(bound-limit, 0)
		end = bound
		hasOlder = start > 0
		hasNewer = cursor != nil && end < total
	case "after":
		bound := 0
		if cursor != nil {
			bound = min(max(cursor.Sequence, 0), total)
		}
		start = bound
		end = min(start+limit, total)
		hasOlder = start > 0
		hasNewer = end < total
	default:
		direction = "tail"
		start = max(total-limit, 0)
		end = total
		hasOlder = start > 0
	}
	items := make([]any, 0, end-start)
	for i := start; i < end; i++ {
		items = append(items, journalWireItem(rec, rec.Items[i], i+1))
	}
	var oldest, newest any
	if len(items) > 0 {
		oldest = journalCursor{Epoch: rec.Epoch, Sequence: start + 1}
		newest = journalCursor{Epoch: rec.Epoch, Sequence: end}
	}
	// An empty page keeps the request cursor; otherwise the next same-direction
	// request continues from the oldest returned row.
	nextCursor := journalCursor{Epoch: rec.Epoch, Sequence: start + 1}
	if len(items) == 0 && cursor != nil {
		nextCursor = *cursor
	}
	return map[string]any{
		"sessionId":      rec.SessionID,
		"epoch":          rec.Epoch,
		"fence":          rec.Fence,
		"direction":      direction,
		"items":          items,
		"removedItemIds": []string{},
		"submissions":    []any{},
		"window": map[string]any{
			"oldest":     oldest,
			"newest":     newest,
			"nextCursor": nextCursor,
		},
		"liveCursor": journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence},
		"hasOlder":   hasOlder,
		"hasNewer":   hasNewer,
		// The newest turn across the whole journal, the prompts the live agent can still be
		// answered on, and whether it is working: what 1s-cli reads a turn from.
		"latestTurn":          wireLatestTurnLocked(rec),
		"actionablePromptIds": wireActionablePromptIDsLocked(rec),
		"working":             wireWorkingLocked(rec),
	}
}

func (m *agentSessionManager) snapshotEventLocked(rec *persistedAgentSession) map[string]any {
	items := make([]*agentRenderItem, 0, len(rec.Items))
	for _, it := range rec.Items {
		cp := *it
		items = append(items, &cp)
	}
	// The chat-open window bounds the journal rows a phone must project;
	// older rows page in through `agentSession.history` on scroll.
	page := agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit)
	return map[string]any{
		"type":      "snapshot",
		"sessionId": rec.SessionID,
		"fence":     rec.Fence,
		"status":    rec.Status,
		"items":     items,
		"page":      page,
	}
}

func (m *agentSessionManager) broadcastStatusUpdate(sessionID string) {
	type target struct {
		conn  *paired.Connection
		reqID string
	}
	var targets []target
	var summary map[string]any
	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil {
		summary = map[string]any{
			"type": "status",
			"session": map[string]any{
				"sessionId":  rec.SessionID,
				"worktreeId": rec.WorktreeID,
				"agent":      rec.Agent,
				"title":      rec.Title,
				"status":     rec.Status,
				"fence":      rec.Fence,
				"updatedAt":  rec.UpdatedAt,
			},
		}
	}
	for conn, reqIDs := range m.statusSubs {
		for _, rid := range reqIDs {
			targets = append(targets, target{conn: conn, reqID: rid})
		}
	}
	m.mu.Unlock()
	if summary == nil || len(targets) == 0 {
		return
	}
	raw, _ := json.Marshal(summary)
	for _, t := range targets {
		env, _ := json.Marshal(orcarpc.Response{
			ID:        t.reqID,
			OK:        true,
			Streaming: true,
			Result:    raw,
			Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
		})
		_ = t.conn.SendText(t.conn.Context(), env)
	}
}

func (m *agentSessionManager) handleStreamingRPC(ctx context.Context, c *paired.Connection, req localrpc.Request) (bool, error) {
	principal := c.Principal()
	switch req.Method {
	case "agentSession.subscribeAvailability":
		if rpcErr := authorizeCallerForMethod(&principal, req.Method); rpcErr != nil {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		m.mu.Lock()
		first := m.availSubs[c] == nil
		m.availSubs[c] = append(m.availSubs[c], req.ID)
		m.mu.Unlock()
		if first {
			context.AfterFunc(c.Context(), func() {
				m.mu.Lock()
				delete(m.availSubs, c)
				m.mu.Unlock()
			})
		}
		agents := m.registeredAgentsList()
		for _, agent := range agents {
			if agent["available"] == true {
				agent["state"] = "available"
				agent["chatProgram"] = "available"
			} else {
				agent["state"] = "unknown"
				agent["chatProgram"] = "missing"
			}
		}
		payload, _ := json.Marshal(map[string]any{
			"type":   "availability",
			"agents": agents,
		})
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: payload, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)

	case "agentSession.subscribeStatus":
		if rpcErr := authorizeCallerForMethod(&principal, req.Method); rpcErr != nil {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		m.mu.Lock()
		first := m.statusSubs[c] == nil
		m.statusSubs[c] = append(m.statusSubs[c], req.ID)
		summaries := m.statusSummariesLocked()
		m.mu.Unlock()
		if first {
			context.AfterFunc(c.Context(), func() {
				m.mu.Lock()
				delete(m.statusSubs, c)
				m.mu.Unlock()
			})
		}
		payload, _ := json.Marshal(map[string]any{
			"type":     "snapshot",
			"sessions": summaries,
		})
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: payload, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)

	case "agentSession.subscribe":
		if rpcErr := authorizeCallerForMethod(&principal, req.Method); rpcErr != nil {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("invalid_argument", "sessionId is required"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		return true, m.subscribeSession(c, req, p.SessionID)
	case "agentSession.unsubscribe":
		var p struct {
			SessionID      string `json:"sessionId"`
			SubscriptionID string `json:"subscriptionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("invalid_argument", "sessionId is required"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		m.unsubscribeSession(c, p.SessionID, p.SubscriptionID)
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"unsubscribed":true}`), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)
	case "agentSession.subscribeTurnCompletions":
		if rpcErr := authorizeCallerForMethod(&principal, req.Method); rpcErr != nil {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		payload, _ := json.Marshal(map[string]any{"type": "ready"})
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: payload, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)
	}
	return false, nil
}

func mutationRefusal(code, msg string, extra map[string]any) map[string]any {
	ref := map[string]any{
		"code":    code,
		"message": msg,
	}
	for k, v := range extra {
		ref[k] = v
	}
	return map[string]any{
		"ok":      false,
		"refusal": ref,
	}
}

func mutationSuccess(replayed bool, fence int, cur journalCursor, value any) map[string]any {
	return map[string]any{
		"ok":       true,
		"replayed": replayed,
		"fence":    fence,
		"cursor":   cur,
		"value":    value,
	}
}

func callerKeyForPrincipal(principal *paired.Principal) string {
	if principal == nil {
		return "owner"
	}
	return principal.Scope + ":" + principal.DeviceID
}

// checkEnvelopeAndReplay validates `envelope` idempotency and `expectedRuntimeFence` under `m.mu`.
// Returns `(replayPayload, refusalPayload, okToProceed)`.
func (m *agentSessionManager) checkEnvelopeAndReplayLocked(
	rec *persistedAgentSession,
	env orcarpc.AgentSessionMutationEnvelope,
	callerKey string,
	isCreate bool,
) (any, any, bool) {
	if env.ClientOperationID == "" || env.SessionID == "" {
		return nil, mutationRefusal("agent_session_operation_invalid", "envelope.sessionId and clientOperationId are required", nil), false
	}
	if rec != nil {
		rKey := callerKey + "|" + env.ClientOperationID
		if prev, exists := rec.Receipts[rKey]; exists {
			if env.PayloadFingerprint != "" && prev.Fingerprint != "" && env.PayloadFingerprint != prev.Fingerprint {
				return nil, mutationRefusal("agent_session_operation_conflict", "clientOperationId reused with a different payloadFingerprint", nil), false
			}
			var val any
			_ = json.Unmarshal(prev.Value, &val)
			return mutationSuccess(true, prev.Fence, prev.Cursor, val), nil, false
		}
		if !isCreate && env.ExpectedRuntimeFence != nil && *env.ExpectedRuntimeFence != rec.Fence {
			return nil, mutationRefusal("agent_session_checkpoint_stale", "Session runtime fence mismatch", map[string]any{
				"currentFence": rec.Fence,
			}), false
		}
	}
	return nil, nil, true
}

func recordReceiptLocked(rec *persistedAgentSession, env orcarpc.AgentSessionMutationEnvelope, callerKey string, val any) {
	rawVal, _ := json.Marshal(val)
	rKey := callerKey + "|" + env.ClientOperationID
	rec.Receipts[rKey] = operationReceipt{
		OperationID: env.ClientOperationID,
		CallerKey:   callerKey,
		Fingerprint: env.PayloadFingerprint,
		Fence:       rec.Fence,
		Cursor:      journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence},
		Value:       rawVal,
		CreatedAt:   time.Now().UnixMilli(),
	}
}

func (m *agentSessionManager) dispatch(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if strings.HasPrefix(req.Method, "agentSessionAttachment.") {
		return m.dispatchAttachments(principal, req)
	}
	if strings.HasPrefix(req.Method, "agent.") || strings.HasPrefix(req.Method, "aiVault.") || req.Method == "chat.rename" {
		return m.dispatchAgentCLIAndVault(ctx, principal, req)
	}
	if !strings.HasPrefix(req.Method, "agentSession.") {
		return nil, nil, false
	}

	callerKey := callerKeyForPrincipal(principal)
	now := time.Now().UnixMilli()

	switch req.Method {
	case "agentSession.agents":
		return map[string]any{"agents": m.registeredAgentsList()}, nil, true

	case "agentSession.list":
		m.mu.Lock()
		summaries := m.statusSummariesLocked()
		m.mu.Unlock()
		return map[string]any{"sessions": summaries}, nil, true

	case "agentSession.sleepWorkspace":
		var p struct {
			WorkspaceID string `json:"workspaceId"`
			MarkAsleep  bool   `json:"markAsleep"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid workspace sleep parameters"), true
		}
		if p.MarkAsleep {
			return nil, rpcError("invalid_argument", "Chat stop cannot mark the workspace asleep"), true
		}
		result, err := m.sleepWorkspace(ctx, p.WorkspaceID)
		return result, err, true

	case "agentSession.unsubscribe":
		return map[string]any{"unsubscribed": true}, nil, true

	case "agentSession.toolCaller":
		if principal != nil {
			return nil, rpcError("forbidden", "agentSession.toolCaller is only available over local CLI transport"), true
		}
		var p struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		env := m.toolTokens[p.Token]
		m.mu.Unlock()
		return map[string]any{"env": env}, nil, true

	case "agentSession.modelCatalog":
		var p struct {
			Agent string `json:"agent"`
		}
		_ = json.Unmarshal(req.Params, &p)
		agent := firstNonempty(p.Agent, "claude")
		models := defaultModelsForAgent(agent)
		return map[string]any{
			"origin":    "probe",
			"models":    models,
			"fetchedAt": now,
			"fastModeSupport": map[string]any{
				"supported": agent == "claude",
			},
		}, nil, true

	case "agentSession.options":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			return nil, rpcError("invalid_argument", "sessionId is required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		opts := make(map[string]string, len(rec.Options))
		for k, v := range rec.Options {
			opts[k] = v
		}
		ag := rec.Agent
		m.mu.Unlock()
		return map[string]any{
			"current": opts,
			"models":  defaultModelsForAgent(ag),
		}, nil, true

	case "agentSession.history":
		var p struct {
			SessionID    string         `json:"sessionId"`
			Worktree     string         `json:"worktree"`
			Direction    string         `json:"direction"`
			Cursor       *journalCursor `json:"cursor"`
			Limit        int            `json:"limit"`
			FromSequence int            `json:"fromSequence"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.SessionID == "" {
			m.mu.Lock()
			summaries := m.statusSummariesLocked()
			m.mu.Unlock()
			wantWT := strings.TrimPrefix(p.Worktree, "id:")
			if wantWT != "" {
				var filtered []map[string]any
				for _, sm := range summaries {
					if sm["worktreeId"] == wantWT {
						filtered = append(filtered, sm)
					}
				}
				summaries = filtered
			}
			if summaries == nil {
				summaries = []map[string]any{}
			}
			return map[string]any{"ok": true, "sessions": summaries}, nil, true
		}
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		legacyItems := make([]*agentRenderItem, 0, len(rec.Items))
		for _, it := range rec.Items {
			cp := *it
			legacyItems = append(legacyItems, &cp)
		}
		// An out-of-epoch cursor cannot page this journal; answer with Orca's reset
		// shape so a phone reloads from the current tail page.
		if p.Cursor != nil && p.Cursor.Epoch != "" && p.Cursor.Epoch != rec.Epoch {
			page := agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit)
			fence := rec.Fence
			m.mu.Unlock()
			return map[string]any{"ok": false, "reset": "epoch_changed", "page": page, "fence": fence}, nil, true
		}
		page := agentSessionHistoryPageLocked(rec, p.Direction, p.Cursor, p.Limit)
		m.mu.Unlock()
		return map[string]any{"ok": true, "page": page, "items": legacyItems}, nil, true

	case "agentSession.item":
		var p struct {
			SessionID string `json:"sessionId"`
			ItemID    string `json:"itemId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" || p.ItemID == "" {
			return nil, rpcError("invalid_argument", "sessionId and itemId are required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		var found *agentRenderItem
		if rec != nil {
			for _, it := range rec.Items {
				if it.ID == p.ItemID {
					cp := *it
					if full, hasFull := rec.DetailByItemID[p.ItemID]; hasFull {
						cp.ToolOutput = full
					}
					found = &cp
					break
				}
			}
		}
		m.mu.Unlock()
		return map[string]any{"item": found}, nil, true

	case "agentSession.create":
		var p struct {
			Envelope     orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			SessionID    string                               `json:"sessionId"`
			Worktree     string                               `json:"worktree"`
			Agent        string                               `json:"agent"`
			Provider     string                               `json:"provider"`
			Title        string                               `json:"title"`
			Options      map[string]string                    `json:"options"`
			FirstMessage *struct {
				ClientMessageID string          `json:"clientMessageId"`
				Body            json.RawMessage `json:"body"`
			} `json:"firstMessage"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agentSession.create parameters"), true
		}
		sid := firstNonempty(p.Envelope.SessionID, p.SessionID)
		p.Envelope.SessionID = sid
		if sid == "" {
			u, _ := orcad.NewUUIDv4()
			sid = "sess_" + strings.ReplaceAll(u, "-", "")
			p.Envelope.SessionID = sid
			if p.Envelope.ClientOperationID == "" {
				p.Envelope.ClientOperationID = "op_" + sid
			}
		} else if !isValidSafeIdentifier(sid) {
			return nil, rpcError("invalid_argument", "Invalid sessionId format"), true
		}
		agent := strings.ToLower(firstNonempty(p.Agent, p.Provider, "claude"))
		if agent != "claude" && agent != "codex" {
			return mutationRefusal("structured_agent_session_unsupported", "Unsupported structured agent: "+agent, map[string]any{
				"createAttemptRefusedBeforeCommit": true,
			}), nil, true
		}
		wtID := strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:")
		wtPath := ""
		if wtID != "" {
			if wInfo, wErr := m.server.catalog.resolveWorktree(ctx, wtID); wErr == nil {
				wtID = wInfo.ID
				wtPath = wInfo.Path
			} else if st, sErr := os.Stat(wtID); sErr == nil && st.IsDir() {
				wtPath = wtID
			} else {
				return nil, wErr, true
			}
		} else if cwd, cErr := os.Getwd(); cErr == nil {
			wtPath = cwd
		}

		m.mu.Lock()
		existing := m.sessions[sid]
		if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(existing, p.Envelope, callerKey, true); !ok {
			m.mu.Unlock()
			if replay != nil {
				return replay, nil, true
			}
			return refusal, nil, true
		}
		if existing == nil {
			epID, _ := orcad.NewUUIDv4()
			opts := make(map[string]string, len(p.Options))
			for k, v := range p.Options {
				opts[k] = v
			}
			existing = &persistedAgentSession{
				SessionID:      sid,
				WorktreeID:     wtID,
				WorktreePath:   wtPath,
				Agent:          agent,
				Title:          firstNonempty(p.Title, strings.ToUpper(agent[:1])+agent[1:]),
				Status:         "idle",
				Fence:          1,
				Epoch:          "ep_" + epID[:12],
				Sequence:       1,
				Options:        opts,
				Items:          []*agentRenderItem{},
				DetailByItemID: make(map[string]string),
				PendingPrompts: make(map[string]*pendingPromptState),
				Receipts:       make(map[string]operationReceipt),
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			m.sessions[sid] = existing
		}
		cur := journalCursor{Epoch: existing.Epoch, Sequence: existing.Sequence}
		val := map[string]any{
			"sessionId":                   sid,
			"fence":                       existing.Fence,
			"page":                        agentSessionHistoryPageLocked(existing, "tail", nil, 0),
			"unconfirmedClientMessageIds": []string{},
		}
		recordReceiptLocked(existing, p.Envelope, callerKey, val)
		m.saveSessionLocked(existing)
		out := mutationSuccess(false, existing.Fence, cur, val)
		out["sessionId"] = sid
		m.mu.Unlock()

		m.broadcastStatusUpdate(sid)
		if p.FirstMessage != nil && len(p.FirstMessage.Body) > 0 {
			_, _ = m.submitTurn(ctx, sid, p.FirstMessage.Body, "")
		}
		return out, nil, true

	case "agentSession.send":
		var p struct {
			Envelope        orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			SessionID       string                               `json:"sessionId"`
			Body            json.RawMessage                      `json:"body"`
			Text            string                               `json:"text"`
			Prompt          string                               `json:"prompt"`
			ClientMessageID string                               `json:"clientMessageId"`
			Delivery        string                               `json:"delivery"`
			Message         *struct {
				ClientMessageID string          `json:"clientMessageId"`
				Body            json.RawMessage `json:"body"`
			} `json:"message"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agentSession.send parameters"), true
		}
		if p.Envelope.SessionID == "" && p.SessionID != "" {
			p.Envelope.SessionID = p.SessionID
		}
		bodyRaw := p.Body
		if len(bodyRaw) == 0 && p.Message != nil {
			bodyRaw = p.Message.Body
			if p.ClientMessageID == "" {
				p.ClientMessageID = p.Message.ClientMessageID
			}
		}
		if len(bodyRaw) == 0 && firstNonempty(p.Text, p.Prompt) != "" {
			bodyRaw, _ = json.Marshal(firstNonempty(p.Text, p.Prompt))
		}
		queueFollowUps := m.server != nil && m.server.botQueueFollowUps(ctx)
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(rec, p.Envelope, callerKey, false); !ok {
			m.mu.Unlock()
			if replay != nil {
				return replay, nil, true
			}
			return refusal, nil, true
		}
		text, paths := extractSendBodyTextAndPaths(bodyRaw)
		if err := rejectClaudeResetPrompt(rec.Agent, text); err != nil {
			m.mu.Unlock()
			return nil, err, true
		}
		if strings.TrimSpace(text) == "" && len(paths) == 0 {
			m.mu.Unlock()
			return nil, rpcError("invalid_argument", "Message text or attachment is required"), true
		}
		msgID := p.ClientMessageID
		if msgID == "" {
			u, _ := orcad.NewUUIDv4()
			msgID = "msg_" + u[:12]
		}
		if rec.Bot != nil && rec.Bot.Retired {
			m.mu.Unlock()
			return nil, rpcError("bot_chat_closed", "This bot chat is closed; it is kept as history only."), true
		}
		if (rec.Status == "running" || rec.AwaitingTurnEnd) && (p.Delivery == "queue-if-active" || (rec.Bot != nil && queueFollowUps)) {
			rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
				MessageID: msgID,
				Text:      text,
				Paths:     paths,
				State:     "waiting",
			})
			rec.Sequence++
			rec.UpdatedAt = now
			cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
			val := map[string]any{
				"clientMessageId": msgID,
				"queued": map[string]any{
					"messageId": msgID,
					"position":  len(rec.QueuedMessages),
					"state":     "waiting",
				},
			}
			recordReceiptLocked(rec, p.Envelope, callerKey, val)
			m.saveSessionLocked(rec)
			m.mu.Unlock()
			return mutationSuccess(false, rec.Fence, cur, val), nil, true
		}
		m.mu.Unlock()

		val, rpcErr := m.submitTurn(ctx, p.Envelope.SessionID, bodyRaw, msgID)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		m.mu.Lock()
		rec = m.sessions[p.Envelope.SessionID]
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.cancel":
		var p struct {
			Envelope orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid cancel parameters"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(rec, p.Envelope, callerKey, false); !ok {
			m.mu.Unlock()
			if replay != nil {
				return replay, nil, true
			}
			return refusal, nil, true
		}
		agent := rec.Agent
		turnID := rec.ActiveTurnID
		threadID := rec.CodexThreadID
		codexTurnID := rec.CodexTurnID
		rec.Status = "idle"
		rec.AwaitingTurnEnd = false
		rec.QueuedMessages = nil
		markUnresolvedPromptsCancelledLocked(rec)
		for _, it := range rec.Items {
			it.Streaming = false
		}
		if turnID != "" {
			recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
				TurnID:     turnID,
				Status:     "cancelled",
				Error:      "Cancelled",
				ReplyText:  latestAssistantTurnTextLocked(rec, turnID),
				FinishedAt: now,
			})
		}
		rec.Sequence++
		rec.UpdatedAt = now
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		val := map[string]any{"turnId": turnID, "cancelled": true}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()

		relayDir := filepath.Join(m.relayRoot, p.Envelope.SessionID)
		if filepath.Dir(relayDir) == m.relayRoot {
			if agent == "claude" {
				ctrl, _ := json.Marshal(map[string]any{
					"type":       "control_request",
					"request_id": "int_" + hexHexRandom(6),
					"request":    map[string]any{"subtype": "interrupt"},
				})
				_ = sendRelayStdinOrKill(ctx, relayDir, string(ctrl), false)
			} else if agent == "omp" {
				_ = sendRelayStdinOrKill(ctx, relayDir, `{"type":"abort"}`, false)
			} else if codexTurnID != "" {
				interruptCodexTurn(ctx, relayDir, threadID, codexTurnID)
			}
		}
		m.broadcastSessionEvent(p.Envelope.SessionID, map[string]any{"type": "end", "sessionId": p.Envelope.SessionID, "fence": fence})
		m.broadcastStatusUpdate(p.Envelope.SessionID)
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.setOption":
		var p struct {
			Envelope orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			Key      string                               `json:"key"`
			Value    string                               `json:"value"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Key == "" {
			return nil, rpcError("invalid_argument", "key is required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(rec, p.Envelope, callerKey, false); !ok {
			m.mu.Unlock()
			if replay != nil {
				return replay, nil, true
			}
			return refusal, nil, true
		}
		if rec.Bot != nil && p.Key == "permissionMode" && !validBotPermissionModeFor(rec.Agent, p.Value) {
			m.mu.Unlock()
			return nil, rpcError("bot_permission_mode_not_allowed", "Bot chats run in "+botPermissionModesText()+" permission mode for their agent"), true
		}
		if rec.Bot != nil && !validBotOption(rec.Agent, p.Key, p.Value) {
			m.mu.Unlock()
			return nil, rpcError("bot_option_not_allowed", "Bot chats take only model, effort (low, medium, high, xhigh) and an allowed permission mode"), true
		}
		rec.Options[p.Key] = p.Value
		rec.Sequence++
		rec.UpdatedAt = now
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		val := map[string]any{"key": p.Key, "value": p.Value, "options": rec.Options}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.respondToApproval":
		var p struct {
			Envelope         orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			ItemID           string                               `json:"itemId"`
			RequestID        string                               `json:"requestId"`
			ExpectedRevision int                                  `json:"expectedRevision"`
			OptionID         string                               `json:"optionId"`
			Decision         string                               `json:"decision"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid respondToApproval parameters"), true
		}
		itemID := firstNonempty(p.ItemID, p.RequestID)
		optID := firstNonempty(p.OptionID, p.Decision)
		if itemID == "" || optID == "" {
			return nil, rpcError("invalid_argument", "itemId and optionId are required"), true
		}
		return m.resolvePromptResponse(ctx, p.Envelope, callerKey, itemID, p.ExpectedRevision, optID, nil)

	case "agentSession.respondToQuestion":
		var p struct {
			Envelope         orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			ItemID           string                               `json:"itemId"`
			RequestID        string                               `json:"requestId"`
			ExpectedRevision int                                  `json:"expectedRevision"`
			OptionID         string                               `json:"optionId"`
			RawAnswers       json.RawMessage                      `json:"answers"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid respondToQuestion parameters"), true
		}
		itemID := firstNonempty(p.ItemID, p.RequestID)
		if itemID == "" {
			return nil, rpcError("invalid_argument", "itemId is required"), true
		}
		var answers []orcarpc.QuestionAnswer
		if len(p.RawAnswers) > 0 {
			if json.Unmarshal(p.RawAnswers, &answers) != nil {
				var asMap map[string]string
				if json.Unmarshal(p.RawAnswers, &asMap) == nil {
					for q, a := range asMap {
						answers = append(answers, orcarpc.QuestionAnswer{QuestionID: q, OptionIDs: []string{a}})
					}
				}
			}
		}
		return m.resolvePromptResponse(ctx, p.Envelope, callerKey, itemID, p.ExpectedRevision, p.OptionID, answers)

	case "agentSession.rewind":
		var p struct {
			Envelope      orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			ItemID        string                               `json:"itemId"`
			TargetItemID  string                               `json:"targetItemId"`
			ExpectedEpoch string                               `json:"expectedEpoch"`
			Fork          bool                                 `json:"fork"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid rewind parameters"), true
		}
		targetID := firstNonempty(p.ItemID, p.TargetItemID)
		if targetID == "" {
			return nil, rpcError("invalid_argument", "itemId is required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(rec, p.Envelope, callerKey, false); !ok {
			m.mu.Unlock()
			if replay != nil {
				return replay, nil, true
			}
			return refusal, nil, true
		}
		if p.ExpectedEpoch != "" && p.ExpectedEpoch != rec.Epoch {
			m.mu.Unlock()
			return mutationRefusal("agent_session_conflict", "expectedEpoch mismatch", nil), nil, true
		}
		cutIdx := len(rec.Items)
		for i, it := range rec.Items {
			if it.ID == targetID || (it.TurnID != "" && it.TurnID == targetID) {
				cutIdx = i
				break
			}
		}
		if p.Fork {
			forkUUID, _ := orcad.NewUUIDv4()
			forkSID := "sess_" + strings.ReplaceAll(forkUUID, "-", "")
			epID, _ := orcad.NewUUIDv4()
			copiedItems := make([]*agentRenderItem, 0, cutIdx+1)
			end := min(cutIdx+1, len(rec.Items))
			for _, it := range rec.Items[:end] {
				cp := *it
				copiedItems = append(copiedItems, &cp)
			}
			forkRec := &persistedAgentSession{
				SessionID:      forkSID,
				WorktreeID:     rec.WorktreeID,
				WorktreePath:   rec.WorktreePath,
				Agent:          rec.Agent,
				Title:          rec.Title + " (fork)",
				Status:         "idle",
				Fence:          1,
				Epoch:          "ep_" + epID[:12],
				Sequence:       1,
				Options:        rec.Options,
				Items:          copiedItems,
				DetailByItemID: make(map[string]string),
				PendingPrompts: make(map[string]*pendingPromptState),
				Receipts:       make(map[string]operationReceipt),
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			m.sessions[forkSID] = forkRec
			m.saveSessionLocked(forkRec)
			cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
			val := map[string]any{"forkedSessionId": forkSID, "epoch": forkRec.Epoch, "fence": forkRec.Fence}
			recordReceiptLocked(rec, p.Envelope, callerKey, val)
			m.saveSessionLocked(rec)
			fence := rec.Fence
			m.mu.Unlock()
			out := mutationSuccess(false, fence, cur, val)
			out["forkedSessionId"] = forkSID
			return out, nil, true
		}
		rec.Items = rec.Items[:cutIdx]
		epID, _ := orcad.NewUUIDv4()
		rec.Epoch = "ep_" + epID[:12]
		rec.Sequence = 1
		rec.Fence++
		rec.Status = "idle"
		rec.UpdatedAt = now
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		snap := m.snapshotEventLocked(rec)
		val := map[string]any{"epoch": rec.Epoch, "fence": rec.Fence, "page": snap["page"]}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()

		m.broadcastSessionEvent(p.Envelope.SessionID, map[string]any{
			"type":      "reset",
			"sessionId": p.Envelope.SessionID,
			"reset":     "rewind",
			"fence":     fence,
			"items":     snap["items"],
			"page":      snap["page"],
		})
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.rename":
		var p struct {
			SessionID string `json:"sessionId"`
			Title     string `json:"title"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			return nil, rpcError("invalid_argument", "sessionId is required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		rec.Title = strings.TrimSpace(p.Title)
		rec.UpdatedAt = now
		m.saveSessionLocked(rec)
		m.mu.Unlock()
		m.broadcastStatusUpdate(p.SessionID)
		return map[string]any{"ok": true, "title": rec.Title}, nil, true
	}

	return nil, nil, false
}

func (m *agentSessionManager) resolvePromptResponse(
	ctx context.Context,
	env orcarpc.AgentSessionMutationEnvelope,
	callerKey string,
	itemID string,
	expectedRev int,
	optionID string,
	answers []orcarpc.QuestionAnswer,
) (any, *orcarpc.RPCError, bool) {
	m.mu.Lock()
	rec := m.sessions[env.SessionID]
	if rec == nil {
		m.mu.Unlock()
		return nil, rpcError("not_found", "Session not found"), true
	}
	if replay, refusal, ok := m.checkEnvelopeAndReplayLocked(rec, env, callerKey, false); !ok {
		m.mu.Unlock()
		if replay != nil {
			return replay, nil, true
		}
		return refusal, nil, true
	}
	prompt := rec.PendingPrompts[itemID]
	if prompt == nil {
		// Look up by requestId fallback if UI sent item.RequestID!
		for _, cand := range rec.PendingPrompts {
			if cand.RequestID == itemID {
				prompt = cand
				itemID = cand.ItemID
				break
			}
		}
	}
	if prompt == nil {
		m.mu.Unlock()
		return mutationRefusal("agent_session_operation_invalid", "Prompt item not found: "+itemID, nil), nil, true
	}
	if prompt.Resolved {
		m.mu.Unlock()
		return mutationRefusal("agent_session_already_resolved", "Prompt was already resolved", nil), nil, true
	}
	if expectedRev > 0 && expectedRev != prompt.Revision {
		m.mu.Unlock()
		return mutationRefusal("agent_session_item_revision_stale", "Prompt revision mismatch", nil), nil, true
	}

	if prompt.Provider == "omp" && !ompOptionAllowed(optionID) {
		// An approval is answered with one of its options; anything else is not an approval.
		m.mu.Unlock()
		return mutationRefusal("agent_session_operation_invalid", "Answer an approval with allow, allowForSession or deny", nil), nil, true
	}
	prompt.Resolved = true
	prompt.Revision++
	resolution := optionID
	if resolution == "" && len(answers) > 0 {
		if len(answers[0].OptionIDs) > 0 {
			resolution = strings.Join(answers[0].OptionIDs, ",")
		} else {
			resolution = answers[0].Other
		}
	}
	var updatedItem *agentRenderItem
	for _, it := range rec.Items {
		if it.ID == itemID {
			it.Revision = prompt.Revision
			it.Resolution = resolution
			cp := *it
			updatedItem = &cp
			break
		}
	}
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
	val := map[string]any{"itemId": itemID, "revision": prompt.Revision, "resolution": resolution}
	recordReceiptLocked(rec, env, callerKey, val)
	promptCopy := *prompt
	m.saveSessionLocked(rec)
	fence := rec.Fence
	m.mu.Unlock()

	// Relay response to the live provider child!
	relayDir := filepath.Join(m.relayRoot, env.SessionID)
	if promptCopy.Provider == "omp" {
		labels := map[string]string{}
		if raw, ok := promptCopy.OriginalInput["labels"].(map[string]any); ok {
			for k, v := range raw {
				labels[k] = fmt.Sprint(v)
			}
		}
		_ = sendRelayStdinOrKill(ctx, relayDir, ompPromptResolution(promptCopy.RequestID, labels, optionID), false)
	} else if promptCopy.Provider == "claude" {
		var innerResp map[string]any
		lowerOpt := strings.ToLower(optionID)
		if promptCopy.Kind == "question" {
			ansMap := make(map[string]string)
			for _, a := range answers {
				valStr := a.Other
				if len(a.OptionIDs) > 0 {
					valStr = strings.Join(a.OptionIDs, ", ")
				}
				ansMap[a.QuestionID] = valStr
			}
			if len(ansMap) == 0 && optionID != "" {
				ansMap["answer"] = optionID
			}
			upd := make(map[string]any, len(promptCopy.OriginalInput)+1)
			for k, v := range promptCopy.OriginalInput {
				upd[k] = v
			}
			upd["answers"] = ansMap
			innerResp = map[string]any{
				"behavior":     "allow",
				"updatedInput": upd,
				"toolUseID":    promptCopy.ToolUseID,
			}
		} else if lowerOpt == "deny" || lowerOpt == "decline" || lowerOpt == "cancel" {
			innerResp = map[string]any{
				"behavior":  "deny",
				"message":   "User denied this action.",
				"toolUseID": promptCopy.ToolUseID,
			}
		} else {
			upd := promptCopy.OriginalInput
			if upd == nil {
				upd = map[string]any{}
			}
			innerResp = map[string]any{
				"behavior":     "allow",
				"updatedInput": upd,
				"toolUseID":    promptCopy.ToolUseID,
			}
		}
		frame, _ := json.Marshal(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": promptCopy.RequestID,
				"response":   innerResp,
			},
		})
		_ = sendRelayStdinOrKill(ctx, relayDir, string(frame), false)
	} else {
		var resultObj map[string]any
		if promptCopy.Kind == "question" {
			ansObj := make(map[string]any)
			for _, a := range answers {
				vals := a.OptionIDs
				if a.Other != "" {
					vals = append(vals, a.Other)
				}
				ansObj[a.QuestionID] = map[string]any{"answers": vals}
			}
			resultObj = map[string]any{"answers": ansObj}
		} else {
			dec := "accept"
			switch strings.ToLower(optionID) {
			case "allowforsession", "acceptforsession":
				dec = "acceptForSession"
			case "deny", "decline":
				dec = "decline"
			case "cancel":
				dec = "cancel"
			}
			resultObj = map[string]any{"decision": dec}
		}
		rpcID := any(promptCopy.RequestID)
		if len(promptCopy.CodexRPCID) > 0 {
			_ = json.Unmarshal(promptCopy.CodexRPCID, &rpcID)
		}
		frame, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcID,
			"result":  resultObj,
		})
		_ = sendRelayStdinOrKill(ctx, relayDir, string(frame), false)
	}

	if updatedItem != nil {
		m.broadcastSessionEvent(env.SessionID, map[string]any{
			"type":      "item",
			"sessionId": env.SessionID,
			"fence":     fence,
			"item":      updatedItem,
		})
	}
	return mutationSuccess(false, fence, cur, val), nil, true
}

// Reset commands switch Claude's provider session ID mid-stream, invalidating the active turn.
func rejectClaudeResetPrompt(agent, text string) *orcarpc.RPCError {
	if agent != "claude" {
		return nil
	}
	command := strings.TrimSpace(text)
	if i := strings.IndexFunc(command, unicode.IsSpace); i >= 0 {
		command = command[:i]
	}
	switch command {
	case "/clear", "/reset", "/new":
		return rpcError("invalid_argument", "Claude chat reset commands are not available as message prompts; start a new chat instead")
	}
	return nil
}

func (m *agentSessionManager) submitTurn(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string) (map[string]any, *orcarpc.RPCError) {
	if !isValidSafeIdentifier(sessionID) {
		return nil, rpcError("invalid_argument", "Invalid sessionId")
	}
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()
	return m.submitTurnHeld(ctx, sessionID, rawBody, msgID)
}

// submitTurnHeld is submitTurn for a caller that already holds the session's turn mutex (bot mail
// delivery checks the session and submits in one critical section).
func (m *agentSessionManager) submitTurnHeld(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string) (map[string]any, *orcarpc.RPCError) {
	queueFollowUps := m.server != nil && m.server.botQueueFollowUps(ctx)
	// A session whose folder is Orca's (an imported Orca bot chat) is history only: GOrca never
	// starts an agent there.
	m.mu.Lock()
	var importedPath, importedWtID string
	var importedAddDirs []string
	if r := m.sessions[sessionID]; r != nil {
		importedPath, importedWtID, importedAddDirs = r.WorktreePath, r.WorktreeID, slices.Clone(r.AddDirs)
	}
	m.mu.Unlock()
	if m.server != nil && m.server.sessionFolderIsOrcas(importedPath, importedWtID, importedAddDirs) {
		return nil, rpcError("session_read_only_imported", "This chat came from Orca and its folder belongs to Orca; GOrca keeps it as history only.")
	}
	// A bot chat's turn carries Orca's preface (preamble, rules update, first-run rules) ahead of
	// the person's words; the timeline shows only their words.
	var botPreface botTurnPreface
	if m.server != nil {
		botPreface = m.server.botPrefaceForSession(ctx, m, sessionID)
	}

	text, paths := extractSendBodyTextAndPaths(rawBody)
	if msgID == "" {
		u, _ := orcad.NewUUIDv4()
		msgID = "msg_" + u[:12]
	}

	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		return nil, rpcError("not_found", "Session not found")
	}
	if err := rejectClaudeResetPrompt(rec.Agent, text); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if rec.Bot != nil && len(botTurnMail(ctx)) > 0 && !botTurnMailExempt(ctx) && len(recentBotMailTurns(rec.Bot.MailTurnTimes, time.Now())) >= botMailTurnsPerHour {
		// A queued mail turn reaching the loop cap waits like any other mail (checked under the turn mutex).
		m.mu.Unlock()
		return nil, rpcError("bot_mail_turns_capped", "This chat ran too many mail turns in the last hour without a person")
	}
	if rec.Bot != nil && botPreface.skillErr != nil {
		m.mu.Unlock()
		return nil, botsRPCError(botPreface.skillErr)
	}
	if rec.Bot != nil && botPreface.unavailable {
		m.mu.Unlock()
		return nil, rpcError("bot_unavailable", "The bot's record could not be read; try again.")
	}
	if rec.Bot != nil && (rec.Bot.Retired || botPreface.botGone) {
		m.mu.Unlock()
		return nil, rpcError("bot_chat_closed", "This bot chat is closed (replaced by a new Home Chat, or its bot was deleted); it is kept as history only.")
	}
	if rec.Bot != nil && rec.Bot.Stopping {
		// A quiet background turn's relay is stopping: this turn waits for it in the queue.
		rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
			MessageID: msgID, Text: text, Paths: paths, State: "waiting",
			Unattended: botTurnUnattended(ctx), MailIDs: botTurnMail(ctx), Automation: botTurnAutomation(ctx), Group: botTurnGroup(ctx), GroupHandoff: botTurnGroupHandoff(ctx), LookAround: botTurnLookAround(ctx),
		})
		rec.Sequence++
		m.saveSessionLocked(rec)
		m.mu.Unlock()
		return map[string]any{"clientMessageId": msgID, "queued": map[string]any{"messageId": msgID, "position": len(rec.QueuedMessages), "state": "waiting"}}, nil
	}
	if rec.AwaitingTurnEnd {
		if rec.Bot != nil {
			// A person's follow-up to a busy bot joins its running turn by default (steer); with
			// "Queue follow-ups while a bot works" on, or when the turn's relay cannot take mid-turn
			// input, the message waits in order behind it. A follow-up that arrives while a quiet
			// background turn's relay is stopping also waits; it drains when that turn ends.
			if !queueFollowUps && !rec.Bot.Stopping && rec.ActiveTurnID != "" && m.canSteerBotTurn(sessionID) {
				turnID := rec.ActiveTurnID
				steerText := botPreface.wrapFollowUp(text)
				item := &agentRenderItem{ID: msgID, TurnID: turnID, Kind: "user", Role: "user", Text: text}
				rec.Items = append(rec.Items, item)
				rec.Sequence++
				rec.UpdatedAt = time.Now().UnixMilli()
				agent := rec.Agent
				m.saveSessionLocked(rec)
				fence := rec.Fence
				m.mu.Unlock()
				if err := m.writeSteerToRelay(ctx, sessionID, agent, msgID, steerText); err != nil {
					return nil, rpcError("runtime_error", "Could not steer the running turn: "+err.Error())
				}
				m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": item})
				return map[string]any{
					"clientMessageId": msgID,
					"submission": map[string]any{
						"messageId": msgID,
						"turnId":    turnID,
						"steered":   true,
					},
				}, nil
			}
			rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
				MessageID: msgID, Text: text, Paths: paths, State: "waiting",
				Unattended: botTurnUnattended(ctx), MailIDs: botTurnMail(ctx), Automation: botTurnAutomation(ctx),
				Group: botTurnGroup(ctx), GroupHandoff: botTurnGroupHandoff(ctx), LookAround: botTurnLookAround(ctx),
			})
			rec.Sequence++
			m.saveSessionLocked(rec)
			pos := len(rec.QueuedMessages)
			m.mu.Unlock()
			return map[string]any{"clientMessageId": msgID, "queued": map[string]any{"messageId": msgID, "position": pos, "state": "waiting"}}, nil
		}
		m.mu.Unlock()
		return nil, rpcError("conflict", "The previous agent turn has not ended")
	}
	binPath, ok := m.resolveAgentBinary(rec.Agent)
	if !ok {
		m.mu.Unlock()
		return nil, rpcError("provider_unavailable", fmt.Sprintf("%s CLI executable was not found on PATH", rec.Agent))
	}

	turnU, _ := orcad.NewUUIDv4()
	turnID := "turn_" + turnU[:12]
	userItem := &agentRenderItem{
		ID:     msgID,
		TurnID: turnID,
		Kind:   "user",
		Role:   "user",
		Text:   text,
	}
	asstID := "asst_" + turnU[:12]
	asstItem := &agentRenderItem{
		ID:        asstID,
		TurnID:    turnID,
		Kind:      "assistant",
		Role:      "assistant",
		Text:      "",
		Streaming: true,
	}
	rec.Items = append(rec.Items, userItem, asstItem)
	rec.ActiveTurnID = turnID
	rec.CodexStartTracked = rec.Agent == "codex"
	rec.CodexTurnID = ""
	rec.ActiveAssistantID = asstID
	rec.LastTurnError = ""
	rec.LastTurnExitCode = 0
	rec.LastTurnUsage = nil
	rec.Status = "running"
	rec.AwaitingTurnEnd = true
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	if rec.Bot != nil {
		botPreface.applyLocked(rec, turnID, botTurnUnattended(ctx))
		if !botTurnUnattended(ctx) && m.server != nil {
			// The owner is here: the bot's pull request watches start their counts over.
			go m.server.resumeBotPRWatches(context.Background(), rec.Bot.BotID)
		}
		if ids := botTurnMail(ctx); len(ids) > 0 {
			setBotTurnMailLocked(rec.Bot, turnID, ids)
		}
	}
	agent := rec.Agent
	cwd := rec.WorktreePath
	wtID := rec.WorktreeID
	modelOpt := rec.Options["model"]
	effortOpt := rec.Options["effort"]
	permOpt := rec.Options["permissionMode"]
	if rec.Bot != nil {
		// A bot chat's mode comes from its bot's record, re-checked; never from the session's options.
		permOpt = botPreface.permissionMode
		if !validBotPermissionModeFor(agent, permOpt) {
			permOpt = "default"
		}
	}
	addDirs := slices.Clone(rec.AddDirs)
	provSessID := rec.ProviderSessionID
	fence := rec.Fence
	m.saveSessionLocked(rec)
	m.mu.Unlock()

	m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": userItem})
	m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": asstItem})
	m.broadcastStatusUpdate(sessionID)

	send := m.spawnAndSendTurnViaRelay
	if m.relaySendForTest != nil {
		send = m.relaySendForTest
	}
	if err := send(ctx, sessionID, agent, binPath, cwd, wtID, modelOpt, effortOpt, permOpt, addDirs, provSessID, msgID, botPreface.wrap(text), paths); err != nil {
		m.mu.Lock()
		if r := m.sessions[sessionID]; r != nil {
			if r.Bot != nil && botPreface.sentPreamble {
				r.Bot.RulesHash = "" // the agent never got it; the next turn sends it again
			}
			if r.Bot != nil && strings.Contains(err.Error(), "thread/resume") {
				// Codex no longer has this thread: start a fresh one, with the preamble again.
				r.CodexThreadID, r.ProviderSessionID, r.Bot.NeedsPreamble = "", "", true
			}
			if r.Bot != nil {
				forgetBotMailLocked(r.Bot, botTurnMail(ctx))
				delete(r.Bot.TurnMail, turnID)
			}
			r.Status = "error"
			r.AwaitingTurnEnd = false
			r.LastTurnError = "Provider launch error: " + err.Error()
			for _, it := range r.Items {
				if it.ID == asstID {
					it.Streaming = false
					it.Text = "Provider launch error: " + err.Error()
				}
			}
			recordTurnReceiptLocked(r, agentTurnCompletionReceipt{
				TurnID:     turnID,
				Status:     "failed",
				Error:      r.LastTurnError,
				FinishedAt: time.Now().UnixMilli(),
			})
			m.saveSessionLocked(r)
		}
		m.mu.Unlock()
		m.broadcastStatusUpdate(sessionID)
		return nil, rpcError("runtime_error", err.Error())
	}

	return map[string]any{
		"clientMessageId": msgID,
		"submission": map[string]any{
			"messageId": msgID,
			"turnId":    turnID,
		},
	}, nil
}

func (m *agentSessionManager) spawnAndSendTurnViaRelay(
	ctx context.Context,
	sessionID, agent, binPath, cwd, wtID, modelOpt, effortOpt, permOpt string,
	addDirs []string,
	provSessID, msgID, text string,
	paths []string,
) error {
	if !isValidSafeIdentifier(sessionID) {
		return errors.New("invalid sessionId")
	}
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) != m.relayRoot {
		return errors.New("invalid relay path")
	}
	// Reuse an already-live relay worker for this session if still running!
	if localCli, err := orcarpc.ConnectLocal(ctx, relayDir); err == nil {
		var st struct {
			Alive    bool `json:"alive"`
			Sleeping bool `json:"sleeping"`
		}
		if cErr := localCli.Call(ctx, "relay.status", map[string]any{}, &st); cErr == nil && st.Sleeping {
			_ = localCli.Close()
			return errors.New("provider relay is still shutting down")
		} else if cErr == nil && st.Alive {
			_ = localCli.Close()
			if !m.botToolsStale(ctx, sessionID, agent, relayDir) {
				return m.writeTurnInputToRelay(ctx, sessionID, relayDir, agent, msgID, text, paths)
			}
			// Its tools changed since this agent started: start it again (P13), between turns. One
			// that won't stop fails this turn, to be tried again, rather than run beside a new one.
			if !m.stopIdleRelay(ctx, sessionID, relayDir) {
				return errors.New("this chat's tools changed and its agent has not stopped yet; try again in a moment")
			}
		} else {
			_ = localCli.Close()
		}
	}

	// Clean previous finished relay dir & reset applied counts for the new relay run!
	_ = os.RemoveAll(relayDir)
	if err := orcad.EnsurePrivateDir(relayDir); err != nil {
		return err
	}
	spawnTok := "sp_" + hexHexRandom(12)
	toolTok := "tt_" + hexHexRandom(12)
	botSession, readOnly := false, false
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec != nil {
		botSession = rec.Bot != nil
		readOnly = rec.Bot != nil && rec.Bot.LookAround
		if rec.ToolToken != "" {
			delete(m.toolTokens, rec.ToolToken)
		}
		rec.ToolToken = toolTok
		rec.AppliedRelayLines = 0
		rec.AppliedRelayBytes = 0
		m.saveSessionLocked(rec)
	}
	m.toolTokens[toolTok] = toolTokenEnv(rec, sessionID, wtID)
	m.mu.Unlock()

	args := relayAgentArgs(agent, modelOpt, effortOpt, permOpt, addDirs, provSessID, botSession, cwd)
	if botSession && !readOnly && m.server != nil {
		// The bot's own tools (P13), and whether its owner's reach it.
		extra, hash, tErr := m.server.botToolsLaunch(ctx, botIDOf(rec), agent, relayDir, true)
		if tErr != nil {
			return fmt.Errorf("the bot's tools could not be set up: %w", tErr)
		}
		args = withLaunchExtra(agent, args, extra)
		m.mu.Lock()
		if r := m.sessions[sessionID]; r != nil && r.Bot != nil {
			r.Bot.ToolsHash = hash
			m.saveSessionLocked(r)
		}
		m.mu.Unlock()
	}
	if agent == "omp" {
		extra, oErr := m.ompLaunchExtra(relayDir, sessionID)
		if oErr != nil {
			return oErr
		}
		args = append(args, extra...)
	}
	if readOnly {
		if args = lookAroundAgentArgs(agent, modelOpt, effortOpt, provSessID, cwd, m.server.root); args == nil {
			return fmt.Errorf("look around runs on claude bots for now")
		}
	}

	instID := ""
	if ident := m.server.currentIdentity(); ident != nil {
		instID = ident.InstallationID
	}

	childEnv, envToDelete := BuildChildProcessEnv(ChildEnvParams{
		UserDataRoot:      m.server.root,
		LauncherPath:      m.server.cliLauncher,
		InstallationID:    instID,
		RuntimeID:         m.server.id,
		WorktreeID:        wtID,
		StructuredSession: true,
		AgentSessionID:    sessionID,
		SpawnToken:        spawnTok,
		ToolToken:         toolTok,
		ExtraEnv:          spawnExtraEnv(readOnly, m, cwd),
	})

	specBytes, _ := json.Marshal(relayLaunchSpec{
		SessionID:   sessionID,
		Provider:    agent,
		Command:     binPath,
		Args:        args,
		Cwd:         cwd,
		Env:         childEnv,
		EnvToDelete: envToDelete,
	})
	if err := orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "launch.json"), specBytes); err != nil {
		return err
	}

	selfExe, err := m.server.resolveRelayExecutable()
	if err != nil {
		return err
	}
	relayCmd := exec.Command(selfExe, "--agent-relay-worker", relayDir)
	configureDetachedRelayProcess(relayCmd)
	if err := relayCmd.Start(); err != nil {
		return err
	}
	_ = relayCmd.Process.Release()

	// Wait up to 5s for the relay worker's local socket/pipe to come online.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, sErr := os.Stat(orcad.RuntimeMetadataPath(relayDir)); sErr == nil {
			break
		}
		if _, exitErr := os.Stat(filepath.Join(relayDir, "exit.json")); exitErr == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	m.ensureRelayTailer(context.Background(), sessionID, relayDir)
	return m.writeTurnInputToRelay(ctx, sessionID, relayDir, agent, msgID, text, paths)
}

func (m *agentSessionManager) writeTurnInputToRelay(ctx context.Context, sessionID, relayDir, agent, msgID, text string, paths []string) error {
	fullPrompt := text
	for _, p := range paths {
		if p != "" {
			fullPrompt += "\n[Attachment: " + p + "]"
		}
	}
	if agent == "claude" {
		userFrame, _ := json.Marshal(map[string]any{
			"type": "user",
			"message": map[string]any{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": fullPrompt},
				},
			},
			"parent_tool_use_id": nil,
			"uuid":               msgID,
		})
		return sendRelayStdinOrKill(ctx, relayDir, string(userFrame), false)
	}

	if agent == "omp" {
		return sendRelayStdinOrKill(ctx, relayDir, ompPromptFrame(msgID, fullPrompt), false)
	}

	// Each new app-server must attach its own thread before accepting turns.
	initMarker := filepath.Join(relayDir, "codex-initialized.marker")
	_, initErr := os.Stat(initMarker)
	newRelay := errors.Is(initErr, os.ErrNotExist)
	if initErr != nil && !newRelay {
		return initErr
	}
	if newRelay {
		initFrame, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"clientInfo":   map[string]any{"name": "gorca", "version": BuildVersion},
				"capabilities": map[string]any{"experimentalApi": true},
			},
		})
		if err := sendRelayStdinOrKill(ctx, relayDir, string(initFrame), false); err != nil {
			return err
		}
		initNotif, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "initialized",
			"params":  map[string]any{},
		})
		if err := sendRelayStdinOrKill(ctx, relayDir, string(initNotif), false); err != nil {
			return err
		}
	}

	m.mu.Lock()
	rec := m.sessions[sessionID]
	cwd := ""
	threadID := ""
	turnID := ""
	if rec != nil {
		cwd = rec.WorktreePath
		threadID = rec.CodexThreadID
		turnID = rec.ActiveTurnID
	}
	m.mu.Unlock()

	if newRelay || threadID == "" {
		method := "thread/start"
		params := map[string]any{"cwd": cwd}
		if threadID != "" {
			method = "thread/resume"
			params["threadId"] = threadID
		}
		tsFrame, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  method,
			"params":  params,
		})
		if err := sendRelayStdinOrKill(ctx, relayDir, string(tsFrame), false); err != nil {
			return err
		}
		waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			if attached, err := os.ReadFile(initMarker); err == nil && len(attached) > 0 && string(attached) != "ok\n" {
				attachedID := string(attached)
				if threadID != "" && threadID != attachedID {
					return errors.New("codex app-server acknowledged a different thread")
				}
				threadID = attachedID
				break
			}
			select {
			case <-waitCtx.Done():
				return fmt.Errorf("codex app-server did not acknowledge %s: %w", method, waitCtx.Err())
			case <-ticker.C:
			}
		}
	}
	turnFrame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      turnID,
		"method":  "turn/start",
		"params": map[string]any{
			"threadId":            threadID,
			"clientUserMessageId": msgID,
			"input": []map[string]any{
				{"type": "text", "text": fullPrompt},
			},
		},
	})
	return sendRelayStdinOrKill(ctx, relayDir, string(turnFrame), false)
}

func interruptCodexTurn(ctx context.Context, relayDir, threadID, turnID string) {
	ctrl, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      999,
		"method":  "turn/interrupt",
		"params":  map[string]any{"threadId": threadID, "turnId": turnID},
	})
	_ = sendRelayStdinOrKill(ctx, relayDir, string(ctrl), false)
}

func sendRelayStdinOrKill(ctx context.Context, relayDir, line string, alsoKill bool) error {
	cli, err := orcarpc.ConnectLocal(ctx, relayDir)
	if err != nil {
		return err
	}
	defer cli.Close()
	if line != "" {
		if err := cli.Call(ctx, "relay.writeStdin", map[string]any{"line": line}, nil); err != nil {
			return err
		}
	}
	if alsoKill {
		_ = cli.Call(ctx, "relay.kill", map[string]any{}, nil)
	}
	return nil
}

func (m *agentSessionManager) ensureRelayTailer(parentCtx context.Context, sessionID, relayDir string) {
	m.startRelayTailer(parentCtx, sessionID, relayDir, 0)
}

func (m *agentSessionManager) startRelayTailer(parentCtx context.Context, sessionID, relayDir string, replayBytes int64) {
	m.mu.Lock()
	if m.watchers[sessionID] != nil {
		m.mu.Unlock()
		return
	}
	tCtx, cancel := context.WithCancel(parentCtx)
	m.watchers[sessionID] = cancel
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.watchers, sessionID)
			m.mu.Unlock()
		}()
		spoolPath := filepath.Join(relayDir, "stdout.ndjson")
		exitPath := filepath.Join(relayDir, "exit.json")
		metaPath := filepath.Join(relayDir, "relay-meta.json")

		for {
			select {
			case <-tCtx.Done():
				return
			default:
			}
			m.drainRelaySpoolOnce(sessionID, spoolPath, replayBytes)

			if _, err := os.Stat(exitPath); err == nil {
				m.drainRelaySpoolOnce(sessionID, spoolPath, replayBytes)
				m.finalizeExitedRelay(sessionID)
				return
			}
			// Also detect if relay worker died unexpectedly without writing exit.json!
			if rawMeta, err := os.ReadFile(metaPath); err == nil {
				var wm relayWorkerMeta
				if json.Unmarshal(rawMeta, &wm) == nil && wm.RelayPID > 0 && wm.RelayStartedAt > 0 {
					if !orcad.IsSameLiveProcess(wm.RelayPID, wm.RelayStartedAt) {
						m.drainRelaySpoolOnce(sessionID, spoolPath, replayBytes)
						m.finalizeExitedRelay(sessionID)
						return
					}
				}
			}
			time.Sleep(40 * time.Millisecond)
		}
	}()
}

func (m *agentSessionManager) drainRelaySpoolOnce(sessionID, spoolPath string, replayBytes int64) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		return
	}
	offset := rec.AppliedRelayBytes
	agent := rec.Agent
	m.mu.Unlock()

	f, err := os.Open(spoolPath)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= offset {
		return
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return
	}
	rd := bufio.NewReaderSize(f, 64*1024)
	for {
		rawLine, rErr := rd.ReadBytes('\n')
		if len(rawLine) == 0 || rawLine[len(rawLine)-1] != '\n' {
			break
		}
		lineLen := int64(len(rawLine))
		trimmed := bytes.TrimSpace(rawLine)
		flushNow := true
		if len(trimmed) > 0 {
			flushNow = relayLineRequiresImmediateFlush(trimmed)
			live := offset >= replayBytes
			if agent == "claude" {
				m.applyClaudeRelayLine(sessionID, trimmed, live)
			} else if agent == "omp" {
				m.applyOmpRelayLine(sessionID, trimmed, live)
			} else {
				m.applyCodexRelayLine(sessionID, trimmed, live)
			}
		}
		offset += lineLen
		m.mu.Lock()
		if r := m.sessions[sessionID]; r != nil && offset > r.AppliedRelayBytes {
			r.AppliedRelayLines++
			r.AppliedRelayBytes = offset
			if flushNow {
				if tm := m.dirtyTimers[sessionID]; tm != nil {
					tm.Stop()
					delete(m.dirtyTimers, sessionID)
				}
				delete(m.dirtySessions, sessionID)
				_ = m.saveSessionLocked(r)
			} else {
				m.scheduleDirtySaveLocked(sessionID)
			}
		}
		m.mu.Unlock()
		if rErr != nil {
			break
		}
	}
}

func (m *agentSessionManager) dispatchNextQueuedTurnAsync(sessionID string, q queuedUserMessage) {
	go func() {
		defer func() {
			m.mu.Lock()
			q.session.queuedDispatches--
			m.mu.Unlock()
		}()
		atts := make([]map[string]string, 0, len(q.Paths))
		for _, p := range q.Paths {
			if p != "" {
				atts = append(atts, map[string]string{"path": p})
			}
		}
		body, _ := json.Marshal(map[string]any{
			"text":        q.Text,
			"attachments": atts,
		})
		ctx := context.Background()
		if q.Unattended {
			ctx = withBotTurnUnattended(ctx)
		}
		if len(q.MailIDs) > 0 {
			ctx = withBotTurnMail(ctx, q.MailIDs)
		}
		if q.Automation {
			ctx = withBotTurnAutomation(ctx)
		}
		if q.Group {
			ctx = withBotTurnGroup(ctx)
		}
		if q.GroupHandoff {
			ctx = withBotTurnGroupHandoff(ctx)
		}
		if q.LookAround {
			ctx = withBotTurnLookAround(ctx)
		}
		if _, rpcErr := m.submitTurn(ctx, sessionID, body, q.MessageID); rpcErr != nil && len(q.MailIDs) > 0 && m.server != nil {
			m.server.botMailNotDelivered(sessionID, q.MailIDs)
		}
	}()
}

func (m *agentSessionManager) finalizeExitedRelay(sessionID string) {
	var nextQueued *queuedUserMessage
	var fence int
	changed := false

	var exitRec relayExitRecord
	hasExitFile := false
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) == m.relayRoot {
		if rawExit, err := os.ReadFile(filepath.Join(relayDir, "exit.json")); err == nil {
			if json.Unmarshal(rawExit, &exitRec) == nil {
				hasExitFile = true
			}
		}
	}

	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec != nil && rec.Bot != nil && hasExitFile && exitRec.FinishedAt > 0 && exitRec.FinishedAt < rec.Bot.TurnStartedAt {
		// An earlier relay's exit, seen after a newer turn started on a new one: it ends nothing.
		m.mu.Unlock()
		return
	}
	if rec != nil && rec.Bot != nil && rec.Bot.Stopping {
		rec.Bot.Stopping = false // the stopped relay exited: its turn ends below, then the queue
		changed = true
	}
	if rec != nil && rec.ToolToken != "" {
		// The agent process is gone: its tool token speaks for nobody now.
		delete(m.toolTokens, rec.ToolToken)
		rec.ToolToken = ""
		changed = true
	}
	if rec != nil {
		wasAwaiting := rec.AwaitingTurnEnd
		if rec.AwaitingTurnEnd {
			rec.AwaitingTurnEnd = false
			changed = true
		}
		if markUnresolvedPromptsCancelledLocked(rec) {
			changed = true
		}
		if hasExitFile && exitRec.ExitCode != 0 {
			rec.LastTurnExitCode = exitRec.ExitCode
			if rec.LastTurnError == "" {
				rec.LastTurnError = fmt.Sprintf("Agent relay exited unexpectedly (code %d)", exitRec.ExitCode)
			}
			changed = true
		} else if wasAwaiting && rec.LastTurnError == "" {
			code := exitRec.ExitCode
			rec.LastTurnExitCode = code
			rec.LastTurnError = fmt.Sprintf("Agent relay exited unexpectedly before turn completion (code %d)", code)
			changed = true
		}
		if wasAwaiting && rec.ActiveTurnID != "" {
			st := "completed"
			if rec.LastTurnError != "" {
				st = "failed"
			}
			recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
				TurnID:     rec.ActiveTurnID,
				Status:     st,
				Error:      rec.LastTurnError,
				ExitCode:   rec.LastTurnExitCode,
				ReplyText:  latestAssistantTurnTextLocked(rec, rec.ActiveTurnID),
				Usage:      rec.LastTurnUsage,
				FinishedAt: time.Now().UnixMilli(),
			})
			changed = true
		}
		if rec.Status == "running" {
			rec.Status = "idle"
			changed = true
		}
		for _, it := range rec.Items {
			if it.Streaming {
				it.Streaming = false
				changed = true
			}
		}
		if len(rec.QueuedMessages) > 0 {
			q := rec.QueuedMessages[0]
			rec.QueuedMessages = rec.QueuedMessages[1:]
			rec.queuedDispatches++
			q.session = rec
			nextQueued = &q
			changed = true
		}
		if changed {
			rec.Sequence++
			rec.UpdatedAt = time.Now().UnixMilli()
			m.saveSessionLocked(rec)
		}
		fence = rec.Fence
	}
	m.mu.Unlock()

	if changed {
		m.broadcastSessionEvent(sessionID, map[string]any{"type": "end", "sessionId": sessionID, "fence": fence})
		m.broadcastStatusUpdate(sessionID)
	}
	if nextQueued != nil {
		m.dispatchNextQueuedTurnAsync(sessionID, *nextQueued)
	}
}

func markUnresolvedPromptsCancelledLocked(rec *persistedAgentSession) bool {
	if rec == nil || len(rec.PendingPrompts) == 0 {
		return false
	}
	changed := false
	for _, pp := range rec.PendingPrompts {
		if pp != nil && !pp.Resolved {
			pp.Resolved = true
			// The cancelled row is a new revision of the prompt: a client that keeps the highest
			// revision of a row must take it over the pending one.
			pp.Revision++
			changed = true
			for _, it := range rec.Items {
				if it != nil && it.ID == pp.ItemID && it.Resolution == "" {
					it.Resolution = "cancelled"
					it.Revision = pp.Revision
				}
			}
		}
	}
	return changed
}

func latestAssistantTurnTextLocked(rec *persistedAgentSession, turnID string) string {
	if rec == nil {
		return ""
	}
	for i := len(rec.Items) - 1; i >= 0; i-- {
		it := rec.Items[i]
		if it != nil && it.Kind == "assistant" && !it.BotReply && (turnID == "" || it.TurnID == turnID) {
			return it.Text
		}
	}
	return ""
}

func recordTurnReceiptLocked(rec *persistedAgentSession, receipt agentTurnCompletionReceipt) {
	if rec == nil || receipt.TurnID == "" {
		return
	}
	if rec.TurnReceipts == nil {
		rec.TurnReceipts = make(map[string]agentTurnCompletionReceipt)
	}
	// Preserve an earlier explicit cancellation receipt against late exit overwrites.
	if existing, ok := rec.TurnReceipts[receipt.TurnID]; ok && existing.Status == "cancelled" {
		return
	}
	if len(rec.TurnReceipts) >= 64 {
		// Evict oldest receipt to keep session JSON bounded.
		var oldestKey string
		var oldestAt int64
		for k, v := range rec.TurnReceipts {
			if oldestKey == "" || v.FinishedAt < oldestAt {
				oldestKey = k
				oldestAt = v.FinishedAt
			}
		}
		if oldestKey != "" {
			delete(rec.TurnReceipts, oldestKey)
		}
	}
	rec.TurnReceipts[receipt.TurnID] = receipt
	if rec.Bot != nil {
		notifyBotTurnEnded(rec.SessionID, receipt)
	}
}

func (m *agentSessionManager) emitStructuredAgentNotification(worktreeID, sessionID, state string) {
	if worktreeID == "" {
		return
	}
	hash := sha256.Sum256([]byte(sessionID))
	leaf := hex.EncodeToString(hash[:16])
	m.server.emitMobileAgentNotification(worktreeID, "structured-agent-session-"+sessionID+":"+
		leaf[:8]+"-"+leaf[8:12]+"-4"+leaf[13:16]+"-a"+leaf[17:20]+"-"+leaf[20:], state,
		m.structuredAlertRequest(worktreeID, sessionID, state))
}

// structuredAlertRequest is the request Orca words a chat session alert from
// (structured-agent-session-mobile-attention.ts:107-121): workspace labels, the state, the
// chat's agent and its newest assistant prose.
func (m *agentSessionManager) structuredAlertRequest(worktreeID, sessionID, state string) agentNotificationRequest {
	req := agentNotificationRequest{AgentState: state}
	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil {
		req.AgentType = rec.Agent
		for i := len(rec.Items) - 1; i >= 0; i-- {
			if it := rec.Items[i]; it != nil && it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
				req.AgentLastAssistant = it.Text
				break
			}
		}
	}
	m.mu.Unlock()
	req.RepoLabel, req.WorktreeLabel = m.server.notificationWorkspaceLabels(worktreeID, "")
	return req
}

func (m *agentSessionManager) applyClaudeRelayLine(sessionID string, line []byte, live bool) {
	var base struct {
		Type         string   `json:"type"`
		Subtype      string   `json:"subtype"`
		SessionID    string   `json:"session_id"`
		RequestID    string   `json:"request_id"`
		Result       string   `json:"result"`
		UUID         string   `json:"uuid"`
		IsError      bool     `json:"is_error"`
		TotalCostUSD *float64 `json:"total_cost_usd"`
		Usage        *struct {
			InputTokens              *int64 `json:"input_tokens"`
			OutputTokens             *int64 `json:"output_tokens"`
			CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
		Event   json.RawMessage `json:"event"`
		Message json.RawMessage `json:"message"`
		Request json.RawMessage `json:"request"`
	}
	if json.Unmarshal(line, &base) != nil || base.Type == "" {
		return
	}

	switch base.Type {
	case "system":
		if base.Subtype == "compact_boundary" {
			m.markBotNeedsPreamble(sessionID)
		}
		if base.Subtype == "task_notification" && live {
			// Background work finished after its turn: claude starts a turn of its own to report it.
			m.beginBotBackgroundTurn(sessionID)
		}
		if base.SessionID != "" {
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil {
				rec.ProviderSessionID = base.SessionID
				m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
		}

	case "stream_event":
		var ev struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal(base.Event, &ev) == nil && ev.Type == "content_block_delta" && ev.Delta.Text != "" {
			var asstID string
			var fence int
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil {
				asstID = rec.ActiveAssistantID
				for _, it := range rec.Items {
					if it.ID == asstID {
						it.Text += ev.Delta.Text
						it.Streaming = true
						break
					}
				}
				rec.Sequence++
				fence = rec.Fence
				m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "delta",
				"sessionId": sessionID,
				"fence":     fence,
				"itemId":    asstID,
				"delta":     ev.Delta.Text,
			})
		}

	case "assistant":
		var msg struct {
			Content []struct {
				Type     string          `json:"type"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
			} `json:"content"`
		}
		if json.Unmarshal(base.Message, &msg) != nil {
			return
		}
		var emitted []*agentRenderItem
		var fence int
		m.mu.Lock()
		rec := m.sessions[sessionID]
		if rec != nil {
			fence = rec.Fence
			for _, block := range msg.Content {
				switch block.Type {
				case "text":
					if block.Text != "" {
						for _, it := range rec.Items {
							if it.ID == rec.ActiveAssistantID {
								it.Text = block.Text
								cp := *it
								emitted = append(emitted, &cp)
								break
							}
						}
					}
				case "thinking":
					if block.Thinking != "" {
						rItem := &agentRenderItem{
							ID:     "think_" + firstNonempty(block.ID, hexHexRandom(6)),
							TurnID: rec.ActiveTurnID,
							Kind:   "reasoning",
							Title:  "Reasoning",
							Text:   block.Thinking,
						}
						upsertSessionItem(rec, rItem)
						cp := *rItem
						emitted = append(emitted, &cp)
					}
				case "tool_use":
					tid := firstNonempty(block.ID, "tool_"+hexHexRandom(6))
					var inMap map[string]any
					_ = json.Unmarshal(block.Input, &inMap)
					diffPath, _ := inMap["file_path"].(string)
					diffOld, _ := inMap["old_string"].(string)
					diffNew, _ := inMap["new_string"].(string)
					if diffNew == "" {
						diffNew, _ = inMap["content"].(string)
					}
					tItem := &agentRenderItem{
						ID:           tid,
						TurnID:       rec.ActiveTurnID,
						Kind:         "tool",
						ToolName:     firstNonempty(block.Name, "tool"),
						ToolStatus:   "running",
						ToolInput:    string(block.Input),
						ToolOutput:   string(block.Input),
						DiffFilePath: diffPath,
						DiffOld:      diffOld,
						DiffNew:      diffNew,
					}
					rec.DetailByItemID[tid] = string(block.Input)
					upsertSessionItem(rec, tItem)
					cp := *tItem
					emitted = append(emitted, &cp)
				}
			}
			rec.Sequence++
			rec.UpdatedAt = time.Now().UnixMilli()
			m.saveSessionLocked(rec)
		}
		m.mu.Unlock()
		for _, it := range emitted {
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "item",
				"sessionId": sessionID,
				"fence":     fence,
				"item":      it,
			})
		}

	case "user":
		// Tool results echoed back in Claude stream-json
		var msg struct {
			Content []struct {
				Type      string          `json:"type"`
				ToolUseID string          `json:"tool_use_id"`
				Content   json.RawMessage `json:"content"`
			} `json:"content"`
		}
		if json.Unmarshal(base.Message, &msg) != nil {
			return
		}
		var updated []*agentRenderItem
		var fence int
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			fence = rec.Fence
			for _, b := range msg.Content {
				if b.Type == "tool_result" && b.ToolUseID != "" {
					outStr := extractToolResultText(b.Content)
					rec.DetailByItemID[b.ToolUseID] = outStr
					preview := outStr
					if len(preview) > 2048 {
						preview = preview[:2048] + "…"
					}
					for _, it := range rec.Items {
						if it.ID == b.ToolUseID {
							it.ToolStatus = "completed"
							it.ToolOutput = preview
							cp := *it
							updated = append(updated, &cp)
							break
						}
					}
				}
			}
			if len(updated) > 0 {
				rec.Sequence++
				m.saveSessionLocked(rec)
			}
		}
		m.mu.Unlock()
		for _, it := range updated {
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "item",
				"sessionId": sessionID,
				"fence":     fence,
				"item":      it,
			})
		}

	case "control_request":
		var creq struct {
			Subtype   string          `json:"subtype"`
			ToolName  string          `json:"tool_name"`
			ToolUseID string          `json:"tool_use_id"`
			Input     map[string]any  `json:"input"`
			Questions json.RawMessage `json:"questions"`
		}
		if json.Unmarshal(base.Request, &creq) != nil || creq.Subtype != "can_use_tool" || base.RequestID == "" {
			return
		}
		reqID := base.RequestID
		itemID := "prompt_" + reqID
		kind := "approval"
		opts := []string{"allow", "allowForSession", "deny"}
		title := "Approve tool: " + creq.ToolName
		textBytes, _ := json.Marshal(creq.Input)
		var qJSON json.RawMessage
		if creq.ToolName == "AskUserQuestion" {
			kind = "question"
			title = "Question from Claude"
			opts = []string{}
			if rawQ, err := json.Marshal(creq.Input["questions"]); err == nil {
				qJSON = rawQ
			}
		}
		var emitted *agentRenderItem
		var fence int
		var notifyWorktree string
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil && rec.Status == "running" && rec.AwaitingTurnEnd &&
			rec.PendingPrompts[itemID] == nil && (base.SessionID == "" || rec.ProviderSessionID == "" || base.SessionID == rec.ProviderSessionID) {
			if live {
				notifyWorktree = rec.WorktreeID
			}
			fence = rec.Fence
			pItem := &agentRenderItem{
				ID:        itemID,
				TurnID:    rec.ActiveTurnID,
				Kind:      kind,
				Title:     title,
				Text:      string(textBytes),
				ToolName:  creq.ToolName,
				RequestID: reqID,
				Revision:  1,
				Options:   opts,
				Questions: qJSON,
			}
			rec.PendingPrompts[itemID] = &pendingPromptState{
				ItemID:        itemID,
				Kind:          kind,
				Provider:      "claude",
				RequestID:     reqID,
				ToolName:      creq.ToolName,
				ToolUseID:     creq.ToolUseID,
				OriginalInput: creq.Input,
				Revision:      1,
			}
			upsertSessionItem(rec, pItem)
			rec.Sequence++
			m.saveSessionLocked(rec)
			cp := *pItem
			emitted = &cp
		}
		m.mu.Unlock()
		m.emitStructuredAgentNotification(notifyWorktree, sessionID, "waiting")
		if emitted != nil {
			m.onBotPromptOpened(sessionID, emitted.ID)
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "item",
				"sessionId": sessionID,
				"fence":     fence,
				"item":      emitted,
			})
		}

	case "result":
		var finalItem *agentRenderItem
		var nextQueued *queuedUserMessage
		var fence int
		var notifyWorktree string
		m.mu.Lock()
		rec := m.sessions[sessionID]
		if rec == nil || !rec.AwaitingTurnEnd ||
			(base.SessionID != "" && rec.ProviderSessionID != "" && base.SessionID != rec.ProviderSessionID) ||
			(base.UUID != "" && base.UUID == rec.LastClaudeResult) {
			m.mu.Unlock()
			return
		}
		if base.UUID != "" {
			rec.LastClaudeResult = base.UUID
		}
		if live && rec.Status == "running" && base.Subtype == "success" && !base.IsError {
			notifyWorktree = rec.WorktreeID
		}
		if base.SessionID != "" {
			rec.ProviderSessionID = base.SessionID
		}
		for _, it := range rec.Items {
			if it.ID == rec.ActiveAssistantID {
				if it.Text == "" && base.Result != "" {
					it.Text = base.Result
				}
				it.Streaming = false
				cp := *it
				finalItem = &cp
			} else {
				it.Streaming = false
			}
		}
		markUnresolvedPromptsCancelledLocked(rec)
		nowMS := time.Now().UnixMilli()
		if base.Usage != nil || base.TotalCostUSD != nil {
			prov := "claude"
			var modelPtr *string
			if mOpt := strings.TrimSpace(rec.Options["model"]); mOpt != "" {
				modelPtr = &mOpt
			}
			var provSessPtr *string
			if rec.ProviderSessionID != "" {
				ps := rec.ProviderSessionID
				provSessPtr = &ps
			}
			attr := "provider_session_time_window"
			var costSrc *string
			if base.TotalCostUSD != nil {
				cs := "api_equivalent"
				costSrc = &cs
			}
			var inTok, outTok, cacheRead, cacheWrite, totalTok *int64
			var sum int64
			hasTok := false
			if base.Usage != nil {
				inTok = base.Usage.InputTokens
				outTok = base.Usage.OutputTokens
				cacheRead = base.Usage.CacheReadInputTokens
				cacheWrite = base.Usage.CacheCreationInputTokens
				for _, p := range []*int64{inTok, outTok, cacheRead, cacheWrite} {
					if p != nil {
						sum += *p
						hasTok = true
					}
				}
			}
			if hasTok {
				totalTok = &sum
			}
			rec.LastTurnUsage = &AutomationRunUsage{
				Status:              "known",
				Provider:            &prov,
				Model:               modelPtr,
				InputTokens:         inTok,
				OutputTokens:        outTok,
				CacheReadTokens:     cacheRead,
				CacheWriteTokens:    cacheWrite,
				TotalTokens:         totalTok,
				EstimatedCostUSD:    base.TotalCostUSD,
				EstimatedCostSource: costSrc,
				ProviderSessionID:   provSessPtr,
				Attribution:         &attr,
				CollectedAt:         nowMS,
			}
		}
		if base.IsError || (base.Subtype != "" && base.Subtype != "success") {
			rec.LastTurnError = firstNonempty(strings.TrimSpace(base.Result), fmt.Sprintf("Claude turn failed (%s)", firstNonempty(base.Subtype, "error")))
		}
		replyTxt := ""
		if finalItem != nil {
			replyTxt = finalItem.Text
		}
		receiptStatus := "completed"
		if rec.LastTurnError != "" {
			receiptStatus = "failed"
		}
		recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
			TurnID:     rec.ActiveTurnID,
			Status:     receiptStatus,
			Error:      rec.LastTurnError,
			ReplyText:  replyTxt,
			Usage:      rec.LastTurnUsage,
			FinishedAt: nowMS,
		})
		rec.Status = "idle"
		rec.AwaitingTurnEnd = false
		if len(rec.QueuedMessages) > 0 {
			q := rec.QueuedMessages[0]
			rec.QueuedMessages = rec.QueuedMessages[1:]
			rec.queuedDispatches++
			q.session = rec
			nextQueued = &q
		}
		rec.Sequence++
		rec.UpdatedAt = time.Now().UnixMilli()
		fence = rec.Fence
		m.saveSessionLocked(rec)
		m.mu.Unlock()
		if notifyWorktree != "" && !m.botWantsDoneNotification(sessionID) {
			notifyWorktree = ""
		}
		m.emitStructuredAgentNotification(notifyWorktree, sessionID, "done")
		if finalItem != nil {
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "item",
				"sessionId": sessionID,
				"fence":     fence,
				"item":      finalItem,
			})
		}
		m.broadcastSessionEvent(sessionID, map[string]any{
			"type":      "end",
			"sessionId": sessionID,
			"fence":     fence,
		})
		m.broadcastStatusUpdate(sessionID)
		if nextQueued != nil {
			m.dispatchNextQueuedTurnAsync(sessionID, *nextQueued)
		}
	}
}

func (m *agentSessionManager) applyCodexRelayLine(sessionID string, line []byte, live bool) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	// Only the thread attach response can publish readiness for this relay.
	if len(msg.Result) > 0 && msg.Method == "" && string(msg.ID) == "2" {
		var tr struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if json.Unmarshal(msg.Result, &tr) == nil && tr.Thread.ID != "" {
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil && (rec.CodexThreadID == "" || rec.CodexThreadID == tr.Thread.ID) {
				rec.CodexThreadID = tr.Thread.ID
				rec.ProviderSessionID = tr.Thread.ID
				if m.saveSessionLocked(rec) == nil {
					marker := filepath.Join(m.relayRoot, sessionID, "codex-initialized.marker")
					_ = orcad.WritePrivateFileAtomic(marker, []byte(tr.Thread.ID))
				}
			}
			m.mu.Unlock()
		}
		return
	}
	if msg.Method == "" && len(msg.ID) > 0 && msg.ID[0] == '"' {
		var requestID string
		var result struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.ID, &requestID) != nil {
			return
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			m.mu.Lock()
			rec := m.sessions[sessionID]
			rejected := rec != nil && rec.AwaitingTurnEnd && rec.ActiveTurnID == requestID && rec.CodexTurnID == ""
			if rejected {
				if rec.Status == "running" {
					rec.Status = "error"
				}
				rec.AwaitingTurnEnd = false
				rec.LastTurnError = "Codex rejected turn/start: " + strings.TrimSpace(string(msg.Error))
				markUnresolvedPromptsCancelledLocked(rec)
				for _, it := range rec.Items {
					if it.ID == rec.ActiveAssistantID {
						it.Streaming = false
						break
					}
				}
				recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
					TurnID:     rec.ActiveTurnID,
					Status:     "failed",
					Error:      rec.LastTurnError,
					FinishedAt: time.Now().UnixMilli(),
				})
				rec.Sequence++
				rec.UpdatedAt = time.Now().UnixMilli()
				m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
			if rejected {
				m.broadcastStatusUpdate(sessionID)
			}
		} else if json.Unmarshal(msg.Result, &result) == nil && result.Turn.ID != "" {
			var threadToInterrupt string
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil && rec.AwaitingTurnEnd && rec.ActiveTurnID == requestID && rec.CodexTurnID == "" {
				rec.CodexTurnID = result.Turn.ID
				if live && rec.Status == "idle" {
					// Cancel can arrive before the app-server returns its turn ID.
					threadToInterrupt = rec.CodexThreadID
				}
				m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
			if threadToInterrupt != "" {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				interruptCodexTurn(ctx, filepath.Join(m.relayRoot, sessionID), threadToInterrupt, result.Turn.ID)
			}
		}
		return
	}

	switch msg.Method {
	case "thread/compacted":
		m.markBotNeedsPreamble(sessionID)
	case "item/agentMessage/delta":
		var p struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(msg.Params, &p) == nil && p.Delta != "" {
			var asstID string
			var fence int
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil {
				asstID = rec.ActiveAssistantID
				for _, it := range rec.Items {
					if it.ID == asstID {
						it.Text += p.Delta
						it.Streaming = true
						break
					}
				}
				rec.Sequence++
				fence = rec.Fence
				m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "delta",
				"sessionId": sessionID,
				"fence":     fence,
				"itemId":    asstID,
				"delta":     p.Delta,
			})
		}

	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/tool/requestUserInput":
		reqStr := strings.Trim(string(msg.ID), `"`)
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
		}
		if reqStr == "" || reqStr == "null" || json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		kind := "approval"
		opts := []string{"accept", "acceptForSession", "decline"}
		if msg.Method == "item/tool/requestUserInput" {
			kind = "question"
			opts = []string{}
		}
		var emitted *agentRenderItem
		var fence int
		var notifyWorktree string
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil && rec.Status == "running" && rec.AwaitingTurnEnd &&
			(p.ThreadID == "" || p.ThreadID == rec.CodexThreadID) &&
			(p.TurnID == "" || p.TurnID == rec.CodexTurnID) {
			itemID := "codex_prompt_" + rec.ActiveTurnID + "_" + reqStr
			if rec.PendingPrompts[itemID] != nil {
				m.mu.Unlock()
				return
			}
			if live {
				notifyWorktree = rec.WorktreeID
			}
			fence = rec.Fence
			pItem := &agentRenderItem{
				ID:        itemID,
				TurnID:    rec.ActiveTurnID,
				Kind:      kind,
				Title:     "Codex " + kind,
				Text:      string(msg.Params),
				RequestID: reqStr,
				Revision:  1,
				Options:   opts,
			}
			rec.PendingPrompts[itemID] = &pendingPromptState{
				ItemID:     itemID,
				Kind:       kind,
				Provider:   "codex",
				RequestID:  reqStr,
				CodexRPCID: msg.ID,
				Revision:   1,
			}
			upsertSessionItem(rec, pItem)
			rec.Sequence++
			m.saveSessionLocked(rec)
			cp := *pItem
			emitted = &cp
		}
		m.mu.Unlock()
		m.emitStructuredAgentNotification(notifyWorktree, sessionID, "waiting")
		if emitted != nil {
			m.onBotPromptOpened(sessionID, emitted.ID)
			m.broadcastSessionEvent(sessionID, map[string]any{
				"type":      "item",
				"sessionId": sessionID,
				"fence":     fence,
				"item":      emitted,
			})
		}

	case "thread/tokenUsage/updated":
		var p struct {
			ThreadID   string `json:"threadId"`
			TokenUsage struct {
				Last *struct {
					InputTokens           *int64 `json:"inputTokens"`
					CachedInputTokens     *int64 `json:"cachedInputTokens"`
					OutputTokens          *int64 `json:"outputTokens"`
					ReasoningOutputTokens *int64 `json:"reasoningOutputTokens"`
					TotalTokens           *int64 `json:"totalTokens"`
				} `json:"last"`
				Total *struct {
					InputTokens           *int64 `json:"inputTokens"`
					CachedInputTokens     *int64 `json:"cachedInputTokens"`
					OutputTokens          *int64 `json:"outputTokens"`
					ReasoningOutputTokens *int64 `json:"reasoningOutputTokens"`
					TotalTokens           *int64 `json:"totalTokens"`
				} `json:"total"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(msg.Params, &p) == nil {
			src := p.TokenUsage.Last
			if src == nil {
				src = p.TokenUsage.Total
			}
			if src != nil {
				m.mu.Lock()
				if rec := m.sessions[sessionID]; rec != nil && (p.ThreadID == "" || p.ThreadID == rec.CodexThreadID) {
					prov := "codex"
					var modelPtr *string
					if mOpt := strings.TrimSpace(rec.Options["model"]); mOpt != "" {
						modelPtr = &mOpt
					}
					var psPtr *string
					if rec.CodexThreadID != "" {
						ps := rec.CodexThreadID
						psPtr = &ps
					}
					attr := "provider_session_time_window"
					rec.LastTurnUsage = &AutomationRunUsage{
						Status:                "known",
						Provider:              &prov,
						Model:                 modelPtr,
						InputTokens:           src.InputTokens,
						OutputTokens:          src.OutputTokens,
						CacheReadTokens:       src.CachedInputTokens,
						ReasoningOutputTokens: src.ReasoningOutputTokens,
						TotalTokens:           src.TotalTokens,
						ProviderSessionID:     psPtr,
						Attribution:           &attr,
						CollectedAt:           time.Now().UnixMilli(),
					}
					m.saveSessionLocked(rec)
				}
				m.mu.Unlock()
			}
		}

	case "turn/completed":
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
			Turn     struct {
				ID     string          `json:"id"`
				Status string          `json:"status"`
				Error  json.RawMessage `json:"error"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		turnID := firstNonempty(p.Turn.ID, p.TurnID)
		var fence int
		var nextQueued *queuedUserMessage
		var notifyWorktree string
		m.mu.Lock()
		rec := m.sessions[sessionID]
		if rec == nil || !rec.AwaitingTurnEnd || turnID == "" ||
			(p.ThreadID != "" && p.ThreadID != rec.CodexThreadID) ||
			(turnID != rec.CodexTurnID && (rec.CodexStartTracked || rec.CodexTurnID != "")) {
			m.mu.Unlock()
			return
		}
		// Sessions persisted before turn/start correlation can settle, but cannot announce a finish.
		if live && rec.Status == "running" && turnID == rec.CodexTurnID &&
			(p.Turn.Status == "completed" || (p.Turn.ID == "" && p.Turn.Status == "")) {
			notifyWorktree = rec.WorktreeID
		}
		markUnresolvedPromptsCancelledLocked(rec)
		if p.Turn.Status == "failed" || p.Turn.Status == "error" {
			errDetail := strings.TrimSpace(string(p.Turn.Error))
			if errDetail == "" || errDetail == "null" {
				errDetail = "Codex turn failed"
			}
			rec.LastTurnError = errDetail
		}
		rec.Status = "idle"
		rec.AwaitingTurnEnd = false
		for _, it := range rec.Items {
			it.Streaming = false
		}
		rStatus := "completed"
		if rec.LastTurnError != "" {
			rStatus = "failed"
		}
		recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
			TurnID:     rec.ActiveTurnID,
			Status:     rStatus,
			Error:      rec.LastTurnError,
			ReplyText:  latestAssistantTurnTextLocked(rec, rec.ActiveTurnID),
			Usage:      rec.LastTurnUsage,
			FinishedAt: time.Now().UnixMilli(),
		})
		if len(rec.QueuedMessages) > 0 {
			q := rec.QueuedMessages[0]
			rec.QueuedMessages = rec.QueuedMessages[1:]
			rec.queuedDispatches++
			q.session = rec
			nextQueued = &q
		}
		rec.Sequence++
		rec.UpdatedAt = time.Now().UnixMilli()
		fence = rec.Fence
		m.saveSessionLocked(rec)
		m.mu.Unlock()
		if notifyWorktree != "" && !m.botWantsDoneNotification(sessionID) {
			notifyWorktree = ""
		}
		m.emitStructuredAgentNotification(notifyWorktree, sessionID, "done")
		m.broadcastSessionEvent(sessionID, map[string]any{"type": "end", "sessionId": sessionID, "fence": fence})
		m.broadcastStatusUpdate(sessionID)
		if nextQueued != nil {
			m.dispatchNextQueuedTurnAsync(sessionID, *nextQueued)
		}
	}
}

func upsertSessionItem(rec *persistedAgentSession, item *agentRenderItem) {
	for i, existing := range rec.Items {
		if existing.ID == item.ID {
			rec.Items[i] = item
			return
		}
	}
	rec.Items = append(rec.Items, item)
}

func extractToolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}

func extractSendBodyTextAndPaths(raw json.RawMessage) (string, []string) {
	var plain string
	if len(raw) > 0 && json.Unmarshal(raw, &plain) == nil {
		return plain, nil
	}
	var parsed struct {
		Text   string `json:"text"`
		Blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Path string `json:"path"`
		} `json:"blocks"`
		Attachments []struct {
			Path string `json:"path"`
		} `json:"attachments"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return "", nil
	}
	var textParts []string
	var paths []string
	if parsed.Text != "" {
		textParts = append(textParts, parsed.Text)
	}
	for _, b := range parsed.Blocks {
		if b.Type == "text" && b.Text != "" {
			textParts = append(textParts, b.Text)
		} else if b.Path != "" {
			paths = append(paths, b.Path)
		}
	}
	for _, a := range parsed.Attachments {
		if a.Path != "" {
			paths = append(paths, a.Path)
		}
	}
	return strings.Join(textParts, "\n"), paths
}

// defaultModelEfforts are the reasoning levels both CLIs accept (`--effort` and
// `model_reasoning_effort`).
var defaultModelEfforts = []map[string]string{
	{"value": "low", "label": "Low"},
	{"value": "medium", "label": "Medium"},
	{"value": "high", "label": "High"},
}

// defaultModelsForAgent answers Orca AgentSessionModelOption rows; phones spread each row's
// required `efforts` list, so a row without it crashes the chat's model menu.
func defaultModelsForAgent(agent string) []map[string]any {
	if agent == "codex" {
		return []map[string]any{
			{"id": "gpt-5.3-codex", "label": "GPT-5.3 Codex", "isDefault": true, "efforts": defaultModelEfforts},
			{"id": "o4-mini", "label": "o4-mini", "isDefault": false, "efforts": defaultModelEfforts},
		}
	}
	return []map[string]any{
		{"id": "claude-sonnet-4-6", "label": "Claude Sonnet 4.6", "isDefault": true, "efforts": defaultModelEfforts},
		{"id": "claude-opus-4-6", "label": "Claude Opus 4.6", "isDefault": false, "efforts": defaultModelEfforts},
	}
}

// nativeChatDefaults is Orca's NativeChatDefaultSettings: this host's Chat or CLI choice for new
// agents, published in settings.get so a paired phone's New Tab switch starts agents the same way.
type nativeChatDefaults struct {
	AgentDefaultSurface string          `json:"agentDefaultSurface"`
	NativeChatProviders map[string]bool `json:"nativeChatProviders"`
}

// hostNativeChatDefaults reads the host settings; anything but an explicit "chat" surface is the
// terminal, matching Orca's default.
func hostNativeChatDefaults(settings map[string]json.RawMessage) nativeChatDefaults {
	out := nativeChatDefaults{AgentDefaultSurface: "terminal", NativeChatProviders: map[string]bool{}}
	var surface string
	if json.Unmarshal(settings["agentDefaultSurface"], &surface) == nil && surface == "chat" {
		out.AgentDefaultSurface = "chat"
	}
	var providers map[string]any
	if json.Unmarshal(settings["nativeChatProviders"], &providers) == nil {
		for agent, choice := range providers {
			if on, ok := choice.(bool); ok {
				out.NativeChatProviders[agent] = on
			}
		}
	}
	return out
}

// prefersChat applies an explicit per-agent choice over the default surface.
func (d nativeChatDefaults) prefersChat(agent string) bool {
	if on, ok := d.NativeChatProviders[agent]; ok {
		return on
	}
	return d.AgentDefaultSurface == "chat"
}

// ---------- Structured Session Attachments (`agentSessionAttachment.*`) ----------

func (m *agentSessionManager) dispatchAttachments(principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if !strings.HasPrefix(req.Method, "agentSessionAttachment.") {
		return nil, nil, false
	}
	now := time.Now()
	switch req.Method {
	case "agentSessionAttachment.uploadStart":
		var p struct {
			SessionID  string `json:"sessionId"`
			Item       string `json:"item"`
			Name       string `json:"name"`
			ByteLength int    `json:"byteLength"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ByteLength < 0 || p.ByteLength > (50<<20) {
			return nil, rpcError("invalid_argument", "Invalid attachment uploadStart parameters"), true
		}
		id, err := orcad.NewUUIDv4()
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		m.mu.Lock()
		for k, u := range m.uploads {
			if !now.Before(u.expiresAt) {
				delete(m.uploads, k)
			}
		}
		if len(m.uploads) >= 16 {
			m.mu.Unlock()
			return nil, rpcError("runtime_error", "Too many attachment uploads are in progress"), true
		}
		m.uploads[id] = &attachmentUploadState{
			uploadID:   id,
			sessionID:  firstNonempty(p.SessionID, p.Item),
			name:       filepath.Base(firstNonempty(p.Name, "attachment.bin")),
			byteLength: p.ByteLength,
			buf:        make([]byte, 0, min(p.ByteLength, 1<<20)),
			expiresAt:  now.Add(10 * time.Minute),
		}
		m.mu.Unlock()
		return map[string]any{"uploadId": id, "maxChunkBytes": 384 * 1024}, nil, true

	case "agentSessionAttachment.uploadAppend":
		var p struct {
			UploadID      string `json:"uploadId"`
			Offset        *int   `json:"offset"`
			ContentBase64 string `json:"contentBase64"`
			DataBase64    string `json:"dataBase64"`
			ChunkBase64   string `json:"chunkBase64"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.UploadID == "" {
			return nil, rpcError("invalid_argument", "uploadId is required"), true
		}
		chunk, err := base64.StdEncoding.DecodeString(firstNonempty(p.ContentBase64, p.DataBase64, p.ChunkBase64))
		if err != nil {
			return nil, rpcError("invalid_argument", "Invalid base64 chunk"), true
		}
		m.mu.Lock()
		u := m.uploads[p.UploadID]
		if u == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Upload not found"), true
		}
		if (p.Offset != nil && *p.Offset != len(u.buf)) || len(u.buf)+len(chunk) > u.byteLength {
			m.mu.Unlock()
			return nil, rpcError("invalid_argument", "Attachment chunk offset or length mismatch"), true
		}
		u.buf = append(u.buf, chunk...)
		u.expiresAt = now.Add(10 * time.Minute)
		newOff := len(u.buf)
		m.mu.Unlock()
		return map[string]any{"offset": newOff, "receivedBytes": newOff}, nil, true

	case "agentSessionAttachment.uploadCommit":
		var p struct {
			UploadID string `json:"uploadId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.UploadID == "" {
			return nil, rpcError("invalid_argument", "uploadId is required"), true
		}
		m.mu.Lock()
		u := m.uploads[p.UploadID]
		delete(m.uploads, p.UploadID)
		m.mu.Unlock()
		if u == nil {
			return nil, rpcError("not_found", "Upload not found"), true
		}
		if len(u.buf) != u.byteLength {
			return nil, rpcError("invalid_argument", "Incomplete attachment upload"), true
		}
		safeName := sanitizeAgentAttachmentFileName(u.name)
		uploadDir := filepath.Join(m.attachmentDir, u.uploadID)
		if err := orcad.EnsurePrivateDir(uploadDir); err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		dst := filepath.Join(uploadDir, safeName)
		if err := orcad.WritePrivateFileAtomic(dst, u.buf); err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		if m.server != nil && m.server.root != "" {
			profile.RecordPostCutoverMutation(m.server.root, "workspace_mutated")
		}
		att := map[string]any{
			"uploadId":   u.uploadID,
			"path":       dst,
			"name":       safeName,
			"byteLength": len(u.buf),
		}
		return map[string]any{
			"path":       dst,
			"name":       safeName,
			"byteLength": len(u.buf),
			"attachment": att,
		}, nil, true

	case "agentSessionAttachment.uploadAbort":
		var p struct {
			UploadID string `json:"uploadId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		delete(m.uploads, p.UploadID)
		m.mu.Unlock()
		return map[string]any{"aborted": true}, nil, true

	case "agentSessionAttachment.read", "agentSessionAttachment.readTextChunk":
		var p struct {
			Path             string `json:"path"`
			Offset           int64  `json:"offset"`
			Length           int    `json:"length"`
			ExpectedSnapshot string `json:"expectedSnapshot"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Path) == "" {
			return nil, rpcError("invalid_argument", "path is required"), true
		}
		canonDir := m.attachmentDir
		if resolvedDir, eErr := filepath.EvalSymlinks(m.attachmentDir); eErr == nil {
			canonDir = resolvedDir
		}
		canonTarget, eErr := filepath.EvalSymlinks(p.Path)
		if eErr != nil {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, fileFailure(eErr), true
		}
		rel, rErr := filepath.Rel(canonDir, canonTarget)
		if rErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, rpcError("forbidden", "Attachment path must reside inside agent-session-attachments"), true
		}
		baseName := filepath.Base(canonTarget)
		if strings.HasPrefix(baseName, ".upload.part") || strings.Contains(baseName, ".tmp.") {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, rpcError("forbidden", "Temporary attachment upload cannot be read"), true
		}
		root, err := os.OpenRoot(canonDir)
		if err != nil {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, fileFailure(err), true
		}
		defer root.Close()
		lst, lErr := root.Lstat(rel)
		if lErr != nil || !lst.Mode().IsRegular() {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			if lErr != nil {
				return nil, fileFailure(lErr), true
			}
			return nil, rpcError("runtime_error", "not_a_file"), true
		}
		f, err := root.Open(rel)
		if err != nil {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, fileFailure(err), true
		}
		defer f.Close()
		stBefore, err := f.Stat()
		if err != nil || !stBefore.Mode().IsRegular() || stBefore.Size() > (50<<20) {
			if req.Method == "agentSessionAttachment.read" {
				return nil, rpcError("runtime_error", "Not an attachment image"), true
			}
			return nil, rpcError("runtime_error", "Attachment unavailable"), true
		}

		if req.Method == "agentSessionAttachment.readTextChunk" {
			if p.Offset < 0 || p.Length < 1 || p.Length > maxFileRangeReadBytes {
				return nil, rpcError("invalid_argument", "Invalid file read range"), true
			}
			if p.Offset > stBefore.Size() {
				return nil, rpcError("invalid_argument", "Attachment offset is beyond its end"), true
			}
			snapBefore := computeAttachmentStatSnapshot(canonTarget, stBefore)
			if p.ExpectedSnapshot != "" && p.ExpectedSnapshot != snapBefore {
				return nil, rpcError("runtime_error", "Attachment changed. Close it and try again."), true
			}
			take := min(int64(p.Length), stBefore.Size()-p.Offset)
			buf := make([]byte, take)
			n, rErr := f.ReadAt(buf, p.Offset)
			if rErr != nil && !errors.Is(rErr, io.EOF) {
				return nil, fileFailure(rErr), true
			}
			stAfter, sErr := f.Stat()
			if sErr != nil || computeAttachmentStatSnapshot(canonTarget, stAfter) != snapBefore {
				return nil, rpcError("runtime_error", "Attachment changed. Close it and try again."), true
			}
			return map[string]any{
				"snapshot":      snapBefore,
				"size":          stBefore.Size(),
				"contentBase64": base64.StdEncoding.EncodeToString(buf[:n]),
				"bytesRead":     n,
				"eof":           p.Offset+int64(n) >= stBefore.Size(),
			}, nil, true
		}

		var head [512]byte
		nHead, _ := io.ReadFull(f, head[:])
		mime, okImg := verifyImageMime(baseName, head[:nHead], false)
		if !okImg {
			return nil, rpcError("runtime_error", "Not an attachment image"), true
		}
		limit := previewableBinaryByteLimit(principal)
		if stBefore.Size() > limit {
			return nil, rpcError("runtime_error", "file_too_large"), true
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, fileFailure(err), true
		}
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return nil, fileFailure(err), true
		}
		if int64(len(b)) > limit {
			return nil, rpcError("runtime_error", "file_too_large"), true
		}
		return map[string]any{
			"content":  base64.StdEncoding.EncodeToString(b),
			"isBinary": true,
			"isImage":  true,
			"mimeType": mime,
		}, nil, true
	}
	return nil, nil, false
}

func computeAttachmentStatSnapshot(canonTarget string, st fs.FileInfo) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", canonTarget, st.Size(), st.ModTime().UnixNano())))
	return hex.EncodeToString(sum[:])
}

func sanitizeAgentAttachmentFileName(raw string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`))
	var sb strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"/\|?*`, r) {
			sb.WriteByte('_')
			continue
		}
		sb.WriteRune(r)
	}
	cleaned := strings.Trim(sb.String(), ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".upload.part") {
		cleaned = "attachment.bin"
	}
	if len(cleaned) > 200 {
		ext := filepath.Ext(cleaned)
		if len(ext) > 20 {
			ext = ext[:20]
		}
		stem := cleaned[:200-len(ext)]
		cleaned = stem + ext
	}
	return cleaned
}

// ---------- `agent.*` CLI Conversation Surface & `aiVault.*` ----------

func (m *agentSessionManager) dispatchAgentCLIAndVault(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if !strings.HasPrefix(req.Method, "agent.") && !strings.HasPrefix(req.Method, "aiVault.") && req.Method != "chat.rename" {
		return nil, nil, false
	}
	switch req.Method {
	case "agent.list":
		var p struct {
			Worktree string `json:"worktree"`
		}
		_ = json.Unmarshal(req.Params, &p)
		wantWT := strings.TrimPrefix(p.Worktree, "id:")
		m.mu.Lock()
		all := m.statusSummariesLocked()
		m.mu.Unlock()
		var filtered []map[string]any
		for _, s := range all {
			wt, _ := s["worktreeId"].(string)
			if wantWT == "" || wt == wantWT {
				filtered = append(filtered, s)
			}
		}
		if filtered == nil {
			filtered = []map[string]any{}
		}
		return map[string]any{"agents": filtered}, nil, true

	case "agent.show", "agent.read":
		var p struct {
			Agent     string `json:"agent"`
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid := firstNonempty(p.SessionID, p.Agent)
		m.mu.Lock()
		rec := m.sessions[sid]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Agent session not found: "+sid), true
		}
		snap := m.snapshotEventLocked(rec)
		status := rec.Status
		title := rec.Title
		ag := rec.Agent
		m.mu.Unlock()
		return map[string]any{
			"agent": map[string]any{
				"sessionId": sid,
				"agent":     ag,
				"title":     title,
				"status":    status,
				"items":     snap["items"],
			},
		}, nil, true

	case "agent.send":
		var p struct {
			Agent     string `json:"agent"`
			SessionID string `json:"sessionId"`
			Text      string `json:"text"`
			Prompt    string `json:"prompt"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agent.send parameters"), true
		}
		sid := firstNonempty(p.SessionID, p.Agent)
		msg := firstNonempty(p.Text, p.Prompt)
		body, _ := json.Marshal(map[string]any{"text": msg})
		out, rpcErr := m.submitTurn(ctx, sid, body, "")
		return out, rpcErr, true

	case "agent.wait":
		var p struct {
			Agent     string `json:"agent"`
			SessionID string `json:"sessionId"`
			TimeoutMS int    `json:"timeoutMs"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid := firstNonempty(p.SessionID, p.Agent)
		tm := p.TimeoutMS
		if tm <= 0 || tm > 300_000 {
			tm = 30_000
		}
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(tm)*time.Millisecond)
		defer cancel()
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			m.mu.Lock()
			rec := m.sessions[sid]
			status := ""
			if rec != nil {
				status = rec.Status
			}
			m.mu.Unlock()
			if rec == nil {
				return nil, rpcError("not_found", "Agent session not found: "+sid), true
			}
			if status != "running" {
				return map[string]any{"outcome": "done", "status": status, "sessionId": sid}, nil, true
			}
			select {
			case <-waitCtx.Done():
				return map[string]any{"outcome": "timed_out", "status": "running", "sessionId": sid}, nil, true
			case <-ticker.C:
			}
		}

	case "agent.launch", "agent.launchReplay":
		type launchIntent struct {
			Agent             string `json:"agent"`
			Surface           string `json:"surface"`
			NativeChatDefault *bool  `json:"nativeChatDefault"`
			SessionID         string `json:"sessionId"`
			Cwd               string `json:"cwd"`
			Target            struct {
				Worktree string `json:"worktree"`
			} `json:"target"`
			Prompt         json.RawMessage   `json:"prompt"`
			SessionOptions map[string]string `json:"sessionOptions"`
			ChatOptions    map[string]string `json:"chatOptions"`
		}
		var p struct {
			launchIntent
			OperationID string            `json:"operationId"`
			Worktree    string            `json:"worktree"`
			Options     map[string]string `json:"options"`
			Intent      *launchIntent     `json:"intent"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agent.launch parameters"), true
		}

		// Current phones send intent fields at the top level. Older callers
		// send a nested intent or just worktree, agent and a string prompt.
		intent := p.launchIntent
		if p.Intent != nil {
			intent = *p.Intent
		}
		wtSel := firstNonempty(intent.Target.Worktree, p.Worktree)
		ag := firstNonempty(intent.Agent, p.Agent, "claude")
		var prompt struct {
			Text     string `json:"text"`
			Delivery string `json:"delivery"`
		}
		rawPrompt := intent.Prompt
		if len(rawPrompt) == 0 {
			rawPrompt = p.Prompt
		}
		if len(rawPrompt) > 0 {
			if rawPrompt[0] == '"' {
				if err := json.Unmarshal(rawPrompt, &prompt.Text); err != nil {
					return nil, rpcError("invalid_argument", "Invalid agent launch prompt"), true
				}
			} else if err := json.Unmarshal(rawPrompt, &prompt); err != nil {
				return nil, rpcError("invalid_argument", "Invalid agent launch prompt"), true
			}
		}
		promptText := prompt.Text
		promptDelivery := firstNonempty(prompt.Delivery, "submit")
		surface := intent.Surface
		opts := p.Options
		if len(opts) == 0 {
			opts = intent.ChatOptions
		}
		if len(opts) == 0 {
			opts = intent.SessionOptions
		}
		wtClean := strings.TrimPrefix(wtSel, "id:")
		if m.server != nil {
			if resolvedWT, wErr := m.server.catalog.resolveWorktree(ctx, wtClean); wErr == nil && resolvedWT.ID != "" {
				wtClean = resolvedWT.ID
			}
		}

		// A phone sends nativeChatDefault only once its user picks Chat or CLI; an unpicked launch
		// starts each agent the way this host's own setting does, like an Orca host.
		nativeChat := intent.NativeChatDefault != nil && *intent.NativeChatDefault
		if intent.NativeChatDefault == nil && surface == "" && m.server != nil {
			nativeChat = hostNativeChatDefaults(m.server.readSettingsMap(ctx)).prefersChat(ag)
		}
		wantTerminal := surface == "terminal" ||
			(surface != "chat" && !nativeChat) ||
			(ag != "claude" && ag != "codex")

		if wantTerminal && m.server != nil {
			createTabRaw, _ := json.Marshal(map[string]any{
				"worktree": "id:" + wtClean,
				"agent":    ag,
				"cwd":      intent.Cwd,
				"select":   true,
			})
			tabOut, tabErr := m.server.catalog.mutateCreateTerminalTab(ctx, createTabRaw)
			if tabErr != nil {
				return nil, tabErr, true
			}
			tabMap, _ := tabOut.(map[string]any)
			createdTab, _ := tabMap["tab"].(orcarpc.SessionTabItem)
			if strings.TrimSpace(promptText) != "" && createdTab.Terminal != "" && promptDelivery == "submit" && m.server.terminal != nil {
				sendRaw, _ := json.Marshal(map[string]any{
					"terminal": createdTab.Terminal,
					"text":     promptText,
					"enter":    true,
				})
				_, _ = m.server.terminal.dispatch(ctx, principal, localrpc.Request{
					ID:     req.ID + "-prompt",
					Method: "terminal.send",
					Params: sendRaw,
				}, m.server.catalog)
			}
			preferred := "terminal"
			reason := "user_default"
			if surface == "terminal" {
				reason = "requested"
			} else if ag != "claude" && ag != "codex" {
				reason = "agent_without_structured_session"
			}
			resp := map[string]any{
				"outcome": map[string]any{
					"kind":    "terminal",
					"handle":  createdTab.Terminal,
					"paneKey": createdTab.ID + ":" + createdTab.ID,
				},
				"worktreeId": wtClean,
				"receipt": map[string]any{
					"mode":      "terminal",
					"preferred": preferred,
					"reason":    reason,
					"detail":    "Started agent in terminal.",
				},
			}
			if strings.TrimSpace(promptText) != "" {
				resp["prompt"] = map[string]any{
					"delivery": promptDelivery,
					"outcome":  "handed-to-terminal",
				}
			}
			return resp, nil, true
		}

		u, _ := orcad.NewUUIDv4()
		sid := intent.SessionID
		if sid == "" {
			sid = "sess_" + strings.ReplaceAll(u, "-", "")
		}
		opID := firstNonempty(p.OperationID, "op_"+sid)
		msgID := "msg_" + u[:12]
		createParams := map[string]any{
			"envelope": map[string]any{
				"sessionId":         sid,
				"clientOperationId": opID,
			},
			"worktree": wtSel,
			"agent":    ag,
			"options":  opts,
		}
		if strings.TrimSpace(promptText) != "" {
			createParams["firstMessage"] = map[string]any{
				"clientMessageId": msgID,
				"body":            map[string]any{"text": promptText},
			}
		}
		out, rpcErr, _ := m.dispatch(ctx, principal, localrpc.Request{
			ID:     req.ID,
			Method: "agentSession.create",
			Params: mustJSON(createParams),
		})
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		if m.server != nil {
			m.server.broadcastSessionTabsUpdated(wtClean)
			m.server.emitWorktreeRowsChanged()
			m.server.emitAgentListChanged()
		}
		resp := map[string]any{
			"outcome": map[string]any{
				"kind":      "structured",
				"sessionId": sid,
				"handle":    sid,
				"tabId":     sid,
			},
			"worktreeId": wtClean,
			"sessionId":  sid,
			"result":     out,
			"receipt": map[string]any{
				"mode":      "structured",
				"preferred": "structured",
				"reason":    "user_default",
				"detail":    "Started structured chat session.",
			},
		}
		if strings.TrimSpace(promptText) != "" {
			resp["prompt"] = map[string]any{
				"delivery":  promptDelivery,
				"outcome":   "journaled",
				"messageId": msgID,
			}
		}
		return resp, nil, true

	case "aiVault.listSessions", "aiVault.searchSessions":
		var p struct {
			Query string `json:"query"`
			Agent string `json:"agent"`
		}
		_ = json.Unmarshal(req.Params, &p)
		needle := norm.NFC.String(strings.ToLower(strings.TrimSpace(p.Query)))
		m.mu.Lock()
		all := m.statusSummariesLocked()
		m.mu.Unlock()
		var out []map[string]any
		for _, s := range all {
			ag, _ := s["agent"].(string)
			title, _ := s["title"].(string)
			if p.Agent != "" && ag != p.Agent {
				continue
			}
			if needle != "" && !strings.Contains(strings.ToLower(ag), needle) && !strings.Contains(norm.NFC.String(strings.ToLower(title)), needle) {
				continue
			}
			out = append(out, s)
		}
		if out == nil {
			out = []map[string]any{}
		}
		return map[string]any{"sessions": out}, nil, true

	case "aiVault.searchStatus":
		return map[string]any{"ready": true, "indexedSessions": len(m.sessions)}, nil, true

	case "aiVault.getSession":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		var snap map[string]any
		if rec != nil {
			snap = m.snapshotEventLocked(rec)
		}
		m.mu.Unlock()
		if snap == nil {
			return nil, rpcError("not_found", "Vault session not found"), true
		}
		return map[string]any{"session": snap}, nil, true
	}

	return nil, nil, false
}

var _ = slices.Clone[[]string]

// relayAgentArgs is the agent CLI's command line for a structured session. A bot chat never runs
// with permissions bypassed or a full-auto sandbox, whatever mode reaches here, and its claude
// reads only the user's own settings (not the project settings a bot could write in its home).
func relayAgentArgs(agent, modelOpt, effortOpt, permOpt string, addDirs []string, provSessID string, botSession bool, botHome string) []string {
	if botSession {
		if !validBotPermissionModeFor(agent, permOpt) {
			permOpt = "default"
		}
		if !validBotOption(agent, "model", modelOpt) {
			modelOpt = ""
		}
		if !validBotOption(agent, "effort", effortOpt) {
			effortOpt = ""
		}
	}
	var args []string
	if agent == "omp" {
		return ompBotArgs(modelOpt, effortOpt, permOpt, addDirs)
	}
	if agent == "claude" {
		args = []string{
			"--output-format", "stream-json",
			"--verbose",
			"--input-format", "stream-json",
			"--replay-user-messages",
			"--permission-prompt-tool", "stdio",
		}
		if botSession {
			// Only the user's own settings, an explicit mode (never the owner's defaultMode), no
			// allow rules of the bot's own, and no edits to what the agent loads in its home.
			mode := permOpt
			if mode == "fullAccess" {
				mode = "bypassPermissions" // claude's own name for full access
			}
			args = append(args, "--setting-sources", "user", "--settings", botClaudeSettings(botHome), "--permission-mode", mode)
		}
		if modelOpt != "" {
			args = append(args, "--model", modelOpt)
		}
		if effortOpt != "" {
			args = append(args, "--effort", effortOpt)
		}
		if botSession {
			// set above
		} else if permOpt == "yolo" || permOpt == "bypassPermissions" || permOpt == "full-access" {
			args = append(args, "--dangerously-skip-permissions")
		} else if permOpt != "" && permOpt != "default" {
			args = append(args, "--permission-mode", permOpt)
		}
		for _, ad := range addDirs {
			if strings.TrimSpace(ad) != "" {
				args = append(args, "--add-dir", strings.TrimSpace(ad))
			}
		}
		if provSessID != "" {
			args = append(args, "--resume", provSessID)
		}
		return args
	}
	args = []string{}
	if modelOpt != "" {
		args = append(args, "-m", modelOpt)
	}
	if effortOpt != "" {
		args = append(args, "-c", "model_reasoning_effort="+effortOpt)
	}
	if botSession {
		// A bot always asks before leaving its sandbox, and writes only in its workspace.
		args = append(args, "-c", `approval_policy="on-request"`, "-c", `sandbox_mode="workspace-write"`,
			"-c", "sandbox_workspace_write.network_access=false", "-c", "sandbox_workspace_write.writable_roots=[]")
		return append(args, "app-server")
	}
	switch permOpt {
	case "yolo", "bypassPermissions", "full-access":
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	case "auto":
		args = append(args, "--full-auto")
	}
	return append(args, "app-server")
}

// toolTokenEnv is what a session's tool token stands for. A look-around run's token is read-only:
// orcad answers it only for reads (P12).
func toolTokenEnv(rec *persistedAgentSession, sessionID, wtID string) map[string]string {
	env := map[string]string{
		"ORCA_AGENT_SESSION_ID": sessionID,
		"ORCA_WORKSPACE_ID":     wtID,
	}
	if rec != nil && rec.Bot != nil && rec.Bot.LookAround {
		env[readOnlyRunEnv] = "1"
	}
	return env
}

// spawnExtraEnv: a session's own variables; a look-around run also gets a fixed PATH (P12).
func spawnExtraEnv(readOnly bool, m *agentSessionManager, home string) map[string]string {
	env := map[string]string{}
	if readOnly {
		env["PATH"] = lookAroundPATH(m.lookAroundBins(), home)
		// git is not a look's; should anything start it, it finds no repository.
		env["GIT_DIR"] = os.DevNull
		env["GIT_CEILING_DIRECTORIES"] = home
	}
	return env
}

func botIDOf(rec *persistedAgentSession) string {
	if rec == nil || rec.Bot == nil {
		return ""
	}
	return rec.Bot.BotID
}

// botToolsStale: a bot chat whose live agent started with other tools than the bot has now.
func (m *agentSessionManager) botToolsStale(ctx context.Context, sessionID, agent, relayDir string) bool {
	if m.server == nil {
		return false
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	// Only a chat at rest restarts (this runs as its next turn starts): not a look, and not one whose
	// background turn is still being stopped.
	if rec == nil || rec.Bot == nil || rec.Bot.LookAround || rec.Bot.Stopping {
		m.mu.Unlock()
		return false
	}
	botID, applied := rec.Bot.BotID, rec.Bot.ToolsHash
	m.mu.Unlock()
	_, hash, err := m.server.botToolsLaunch(ctx, botID, agent, relayDir, false)
	return err == nil && hash != applied
}

// stopIdleRelay ends a session's live relay between turns: its tailer first (so the exit ends no
// turn), then the relay and its agent, waiting up to 3s for them to go. False: still running.
func (m *agentSessionManager) stopIdleRelay(ctx context.Context, sessionID, relayDir string) bool {
	m.mu.Lock()
	if cancel := m.watchers[sessionID]; cancel != nil {
		cancel()
		delete(m.watchers, sessionID)
	}
	m.mu.Unlock()
	var wm relayWorkerMeta
	if raw, err := os.ReadFile(filepath.Join(relayDir, "relay-meta.json")); err == nil {
		_ = json.Unmarshal(raw, &wm)
	}
	killRelayAndChild(ctx, relayDir)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		relayAlive := wm.RelayPID > 0 && orcad.IsSameLiveProcess(wm.RelayPID, wm.RelayStartedAt)
		childAlive := wm.ChildPID > 0 && orcad.IsSameLiveProcess(wm.ChildPID, wm.ChildStartedAt)
		if !relayAlive && !childAlive {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

// withLaunchExtra adds args to an agent's command line: codex takes its -c options before its
// app-server subcommand.
func withLaunchExtra(agent string, args, extra []string) []string {
	if agent == "codex" && len(args) > 0 && args[len(args)-1] == "app-server" {
		return append(append(args[:len(args)-1:len(args)-1], extra...), "app-server")
	}
	return append(args, extra...)
}
