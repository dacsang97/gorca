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
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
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
	// EnvExact: the child gets Env and nothing inherited from the worker (a look's omp).
	EnvExact bool `json:"envExact,omitempty"`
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
	// Error says why the provider never started.
	Error string `json:"error,omitempty"`
}

// relayOrphanCheck is how often a relay checks that its folder still exists.
const relayOrphanCheck = 2 * time.Second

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
	spoolStat, err := spoolFile.Stat()
	if err != nil {
		return err
	}
	spool := &relaySpool{
		file: spoolFile, size: spoolStat.Size(), mark: markRelayHeld(relayDir),
		wait: relayDiskFullWait, retry: relayDiskFullRetry, limit: relayHeldLimit,
	}

	childCmd := exec.Command(spec.Command, spec.Args...)
	if spec.Cwd != "" {
		childCmd.Dir = spec.Cwd
	}
	if spec.EnvExact {
		childCmd.Env = buildExactEnv(spec.Env)
	} else {
		childCmd.Env = buildMergedExecEnv(spec.Env, spec.EnvToDelete)
	}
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

	// The session manager reads why the worker gave up here; this process
	// has no other voice.
	giveUp := func(err error) error {
		publishRelayExit(relayDir, relayExitRecord{ExitCode: 1, FinishedAt: time.Now().UnixMilli(), Error: chatStartError(err).Error()})
		return err
	}
	ln, kind, err := localrpc.Listen(relayDir)
	if err != nil {
		return giveUp(err)
	}
	defer ln.Close()

	if err := childCmd.Start(); err != nil {
		return giveUp(err)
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

	// Before the relay can be reached: orcad learns from this record that a relay is gone when it
	// left no exit record, so a relay that cannot write it must not run.
	wMeta, _ := json.Marshal(relayWorkerMeta{
		SessionID:      spec.SessionID,
		RelayPID:       relayPID,
		RelayStartedAt: relayStarted,
		ChildPID:       childPID,
		ChildStartedAt: childStarted,
	})
	if err := orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "relay-meta.json"), wMeta); err != nil {
		_ = childCmd.Process.Kill()
		return giveUp(err)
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

	var stdinMu sync.Mutex
	var stateMu sync.Mutex
	alive := true
	sleeping := false
	exitCode := 0
	lineCount := 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exitRecorded := make(chan struct{})
	stopSpool := make(chan struct{})
	endSpool := sync.OnceFunc(func() { close(stopSpool) })
	go spool.retryUntil(ctx.Done())

	// Once its folder is deleted no orcad can reach this relay again: end the
	// provider instead of leaving both running for good.
	var orphaned atomic.Bool
	go func() {
		ticker := time.NewTicker(relayOrphanCheck)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if _, err := os.Stat(relayDir); errors.Is(err, os.ErrNotExist) {
				orphaned.Store(true)
				endSpool()
				_ = childCmd.Process.Kill()
				_ = stdoutPipe.Close() // a grandchild may still hold the other end
				return
			}
		}
	}()

	go func() {
		_ = localrpc.Serve(ctx, ln, runtimeID, auth, func(callCtx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			switch req.Method {
			case "relay.writeStdin":
				var p struct {
					Line string `json:"line"`
					// Partial writes the text as it is: the line continues in the next call.
					Partial bool `json:"partial"`
				}
				if json.Unmarshal(req.Params, &p) != nil {
					return nil, rpcError("invalid_argument", "line is required")
				}
				text := p.Line
				if !p.Partial {
					text = strings.TrimRight(text, "\r\n") + "\n"
				}
				stdinMu.Lock()
				_, wErr := io.WriteString(stdinPipe, text)
				stdinMu.Unlock()
				if wErr != nil {
					// The provider can close stdin before Wait has reaped it and
					// published its diagnostics. A live provider can also stop
					// reading without exiting, so only wait a bounded grace.
					grace := time.NewTimer(time.Second)
					defer grace.Stop()
					select {
					case <-exitRecorded:
					case <-callCtx.Done():
					case <-grace.C:
					}
					return nil, rpcError("runtime_error", wErr.Error())
				}
				return map[string]any{"ok": true}, nil
			case "relay.status":
				stateMu.Lock()
				a, ec, lc, sl := alive, exitCode, lineCount, sleeping
				stateMu.Unlock()
				return map[string]any{"alive": a, "exitCode": ec, "lineCount": lc, "sleeping": sl}, nil
			case "relay.readHeld":
				var p relayHeldParams
				if json.Unmarshal(req.Params, &p) != nil {
					return nil, rpcError("invalid_argument", "offset is required")
				}
				return relayHeldLines{Data: spool.readHeld(p.Offset, relayHeldChunk)}, nil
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
				endSpool()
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

	var spoolErr error
	reader := bufio.NewReaderSize(stdoutPipe, 256<<10)
	for {
		line, rErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				if spoolErr = spool.writeLine(append(trimmed, '\n'), stopSpool); spoolErr != nil {
					// Nothing the provider says from here on would reach the chat.
					_ = childCmd.Process.Kill()
					_ = stdoutPipe.Close() // a grandchild may still hold the other end
					break
				}
				stateMu.Lock()
				lineCount++
				stateMu.Unlock()
			}
		}
		if rErr != nil {
			break
		}
	}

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

	// The exit record tells orcad that no more lines come.
	if spoolErr == nil {
		spoolErr = spool.finish(stopSpool)
	}
	_ = spoolFile.Sync()
	if orphaned.Load() {
		return nil // writing the exit record would create the folder again
	}

	exit := relayExitRecord{ExitCode: ec, FinishedAt: time.Now().UnixMilli()}
	if spoolErr != nil && !errors.Is(spoolErr, errRelaySpoolStopped) {
		exit.Error = chatStartError(spoolErr).Error()
	}
	publishRelayExit(relayDir, exit)
	close(exitRecorded)
	time.Sleep(150 * time.Millisecond)
	cancel()
	return nil
}

// buildExactEnv is env as a process environment, sorted, with nothing else.
func buildExactEnv(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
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

// pendingPromptState is an approval or question the chat's driver waits on.
type pendingPromptState struct {
	Provider, ToolName string
	OriginalInput      map[string]any
	// ToolCallID and InputOK are kept for a look around's approvals: the call the provider asked
	// about, and whether the tool's input arrived as a JSON object.
	ToolCallID string `json:"toolCallId,omitempty"`
	InputOK    bool   `json:"inputOk,omitempty"`
	ItemID     string `json:"itemId"`
	Kind       string `json:"kind"`
	RequestID  string `json:"requestId"`
	Revision   int    `json:"revision"`
	Resolved   bool   `json:"resolved"`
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
	Unattended bool                       `json:"unattended,omitempty"`
	MailIDs    []string                   `json:"mailIds,omitempty"`
	MailExempt bool                       `json:"mailExempt,omitempty"`
	From       *orcarpc.ChatMessageSource `json:"from,omitempty"`
	// Automation: a bot automation's run (its text is Orca's, already fenced).
	Automation    bool                       `json:"automation,omitempty"`
	AutomationRun *orcarpc.ChatAutomationRun `json:"automationRun,omitempty"`
	TookOver      *botTakeOverNotice         `json:"tookOver,omitempty"`
	// Group: a group member's turn (its text is Orca's, the room fenced); GroupHandoff: a bot's
	// hand-off started it.
	Group        bool `json:"group,omitempty"`
	GroupHandoff bool `json:"groupHandoff,omitempty"`
	// LookAround: a look-around run's prompt (P12).
	LookAround bool `json:"lookAround,omitempty"`
	// Kickoff: Orca's first turn to a bot it just created.
	Kickoff    bool `json:"kickoff,omitempty"`
	CardAnswer bool `json:"cardAnswer,omitempty"`
	// Owner: a person's own message, whose picked bots its turn describes.
	Owner bool `json:"owner,omitempty"`
	// Options are the picks the message was sent with, applied when its turn starts.
	Options map[string]string `json:"options,omitempty"`
	session *persistedAgentSession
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

// lastTurnOutcome is the agent state a chat at rest reports for its newest finished turn, and
// when that turn ended: "done", "failed", or "" for a cancelled turn or a chat that ran none.
func lastTurnOutcome(rec *persistedAgentSession) (state string, at int64) {
	var last agentTurnCompletionReceipt
	for _, r := range rec.TurnReceipts {
		if r.FinishedAt > last.FinishedAt {
			last = r
		}
	}
	switch last.Status {
	case "completed":
		return "done", last.FinishedAt
	case "failed":
		return "failed", last.FinishedAt
	}
	return "", 0
}

// sessionSchema is the stored form of a chat. Records of an earlier schema
// are converted when they load.
const sessionSchema = 2

type persistedAgentSession struct {
	Schema       int    `json:"schema,omitempty"`
	SessionID    string `json:"sessionId"`
	WorktreeID   string `json:"worktreeId"`
	WorktreePath string `json:"worktreePath"`
	// Closing the tab doesn't delete the conversation or its workspace identity.
	TabClosed bool `json:"tabClosed,omitempty"`
	// Reopened tabs receive a new identity while the conversation ID is unchanged.
	TabID string `json:"tabId,omitempty"`
	// WorkspaceRemoved is permanent even if a new checkout reuses WorktreeID.
	WorkspaceRemoved bool   `json:"workspaceRemoved,omitempty"`
	Agent            string `json:"agent"`
	Title            string `json:"title"`
	// TitleFrom says who named the chat: "" (the agent's label), "prompt",
	// "provider", "terminal" (the tab it continued from) or "user".
	TitleFrom string `json:"titleFrom,omitempty"`
	// MailTurnTimes: when recent bot replies woke this chat, cleared by its user's message (loop
	// cap; a bot's chat keeps its own in Bot). MailCapNotedAt: when a full cap was last told.
	MailTurnTimes  []int64           `json:"mailTurnTimes,omitempty"`
	MailCapNotedAt int64             `json:"mailCapNotedAt,omitempty"`
	Status         string            `json:"status"` // "idle" | "running"
	Fence          int               `json:"fence"`
	Epoch          string            `json:"epoch"`
	Sequence       int               `json:"sequence"`
	Options        map[string]string `json:"options,omitempty"`
	AddDirs        []string          `json:"addDirs,omitempty"`
	// ProviderSessionID is the agent's own conversation, which a new
	// process resumes.
	ProviderSessionID string `json:"providerSessionId,omitempty"`
	// A journal rewind does not truncate the provider's transcript.
	RewoundProviderID string `json:"rewoundProviderId,omitempty"`
	// DriverState is the protocol state of the live provider process.
	DriverState json.RawMessage `json:"driverState,omitempty"`
	// Catalog is what the live conversation last reported of its models.
	Catalog *agentwire.Catalog `json:"catalog,omitempty"`
	// ContextUsage is the live conversation's last context reading;
	// ContextSeq numbers readings so a reader keeps only the newest.
	ContextUsage *sessionContextUsage `json:"contextUsage,omitempty"`
	ContextSeq   int64                `json:"contextSeq,omitempty"`
	// StagedTarget is the agent the chat switches to with its next message.
	StagedTarget *stagedChatTarget `json:"stagedTarget,omitempty"`
	// Handoff is what the last agent switch still owes the agent it brought in.
	Handoff      *chatHandoff `json:"handoff,omitempty"`
	ToolToken    string       `json:"toolToken,omitempty"`
	ActiveTurnID string       `json:"activeTurnId,omitempty"`
	// Stopping says the user asked the running turn to stop.
	Stopping          bool                                  `json:"stopping,omitempty"`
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
	CreatedAt         int64                                 `json:"createdAt"`
	UpdatedAt         int64                                 `json:"updatedAt"`
	AwaitingTurnEnd   bool                                  `json:"awaitingTurnEnd,omitempty"`
	// Bot is set on a bot's chats (bots_chat.go); nil on every other session.
	Bot *botSessionState `json:"bot,omitempty"`
	// WorkerDispatchID and WorkerTerminal are set on structured chat workers (`orchestration_structured_workers.go`).
	WorkerDispatchID string `json:"workerDispatchId,omitempty"`
	WorkerTerminal   string `json:"workerTerminal,omitempty"`
	// ForkedFrom names the chat and reply this chat was forked from (agent_session_fork.go).
	ForkedFrom *sessionForkOrigin `json:"forkedFrom,omitempty"`
	// NativeFork is the provider's own copy a forked chat's first turn asks for, until the
	// provider has made it or failed to (agent_session_fork_native.go).
	NativeFork *nativeForkSource `json:"nativeFork,omitempty"`

	queuedDispatches int                  // Protected by agentSessionManager.mu; includes queue handoffs waiting for the turn lock.
	manager          *agentSessionManager // Back-pointer for lock-free sender enrichment on wire serialization.
}

type attachmentUploadState struct {
	owner      string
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
	itemUploads   map[string]itemUpload

	// relayTurnForTest, when set, takes a turn's options and turn in place of a provider.
	relayTurnForTest  func(sessionID string, opts agentwire.Options, turn agentwire.Turn) error
	relaySendForTest  func(ctx context.Context, sessionID, agent, binPath, cwd, wtID, modelOpt, effortOpt, permOpt string, addDirs []string, provSessID, msgID, text string, paths []string) error
	botApprovalTimers []*time.Timer
	catalogs          *modelCatalogs
	// permissionSync orders the changes of bots' permission modes sent to live
	// processes. Taken before a driver's lock and mu.
	permissionSync sync.Mutex
	botSenders     atomic.Pointer[map[string]botSenderIdentity]

	// relayGate is held for reading while relay lines are applied, and for writing by an update
	// that hands the chats over. Taken before every other lock here.
	relayGate sync.RWMutex

	mu sync.Mutex
	// updating: the chats are being handed over to the next gorcad (agent_sessions_update.go).
	updating      bool
	sessions      map[string]*persistedAgentSession
	turnLocks     map[string]*sync.Mutex
	watchers      map[string]*relayWatcher
	drivers       map[string]*liveDriver
	batches       map[string]*sessionBatch
	sessionSubs   map[*paired.Connection][]*sessionStreamSub
	statusSubs    map[*paired.Connection][]string
	availSubs     map[*paired.Connection][]string
	uploads       map[string]*attachmentUploadState
	toolTokens    map[string]map[string]string
	dirtySessions map[string]bool
	dirtyTimers   map[string]*time.Timer
	unsaved       map[string]*unsavedChat
	closed        bool

	writeSessionForTest func(path string, data []byte) error
	unsavedPaceForTest  *unsavedPace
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
	for id, b := range m.batches {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(m.batches, id)
	}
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
	for id := range m.unsaved {
		if rec := m.sessions[id]; rec != nil && m.chatUnsavedLocked(id) {
			_ = m.saveSessionLocked(rec)
		}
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
		catalogs:      newModelCatalogs(s.root),
		sessions:      make(map[string]*persistedAgentSession),
		turnLocks:     make(map[string]*sync.Mutex),
		watchers:      make(map[string]*relayWatcher),
		drivers:       make(map[string]*liveDriver),
		batches:       make(map[string]*sessionBatch),
		sessionSubs:   make(map[*paired.Connection][]*sessionStreamSub),
		statusSubs:    make(map[*paired.Connection][]string),
		availSubs:     make(map[*paired.Connection][]string),
		uploads:       make(map[string]*attachmentUploadState),
		toolTokens:    make(map[string]map[string]string),
	}
	m.loadPersistedSessions()
	m.importLegacySQLiteSessions()
	m.observeBotSessions()
	// Read ahead of the first agent lookup, which would otherwise wait on the shell.
	go loginShellEnv.get()
	return m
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
			if rec.Schema < sessionSchema {
				migrateStoredSession(raw, &rec)
			}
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
			rec.manager = m
			m.sessions[rec.SessionID] = &rec
			if rec.ToolToken != "" {
				m.toolTokens[rec.ToolToken] = toolTokenEnv(&rec, rec.SessionID, rec.WorktreeID)
			}
		}
	}
}

// migrateStoredSession converts a chat stored before sessionSchema 2, whose
// rows kept prompt options as bare ids, Claude's raw question list, and a
// running tool's input in its output field, and whose Codex thread had its
// own field.
func migrateStoredSession(raw []byte, rec *persistedAgentSession) {
	var old struct {
		CodexThreadID string `json:"codexThreadId"`
		Items         []struct {
			Options   []string `json:"options"`
			Questions []struct {
				Question    string `json:"question"`
				Header      string `json:"header"`
				MultiSelect bool   `json:"multiSelect"`
				Options     []struct {
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"questions"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &old)
	if rec.ProviderSessionID == "" {
		rec.ProviderSessionID = old.CodexThreadID
	}
	for i, it := range rec.Items {
		if it == nil || i >= len(old.Items) {
			continue
		}
		for _, id := range old.Items[i].Options {
			it.Choices = append(it.Choices, agentPromptOption{ID: id, Label: id})
		}
		for n, q := range old.Items[i].Questions {
			ask := agentPromptQuestion{ID: fmt.Sprintf("%s:%d", it.ID, n), Header: q.Header, Text: q.Question, Multi: q.MultiSelect}
			for _, o := range q.Options {
				ask.Options = append(ask.Options, agentPromptOption{ID: o.Label, Label: o.Label, Description: o.Description})
			}
			it.Asks = append(it.Asks, ask)
		}
		if it.Kind == rowTool && it.ToolInput == "" && it.ToolStatus == "running" {
			it.ToolInput, it.ToolOutput = it.ToolOutput, ""
		}
	}
	// A chat that already holds a conversation keeps the name it has.
	if len(rec.Items) > 0 {
		rec.TitleFrom = "user"
	}
	rec.Schema = sessionSchema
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
				rec.manager = m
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
	// A caller that kept the record across an unlock must not write back a
	// chat that was deleted meanwhile.
	if m.sessions[rec.SessionID] != rec {
		return errors.New("session is gone")
	}
	path := filepath.Join(m.dir, rec.SessionID+".json")
	if filepath.Dir(path) != m.dir {
		return errors.New("invalid session path")
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	err = m.writeSessionFile(path, b)
	m.noteSaveLocked(rec, err)
	if err != nil {
		return err
	}
	if m.server != nil && m.server.root != "" {
		profile.RecordPostCutoverMutation(m.server.root, "workspace_mutated")
	}
	return nil
}

func (m *agentSessionManager) writeSessionFile(path string, data []byte) error {
	if m.writeSessionForTest != nil {
		return m.writeSessionForTest(path, data)
	}
	return orcad.WritePrivateFileAtomic(path, data)
}

func (m *agentSessionManager) closeOrDeleteSession(ctx context.Context, sessionID string, removeFromDisk bool) {
	if !isValidSafeIdentifier(sessionID) {
		return
	}
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()

	// The reader stops first: the process's end must not read as a failed turn.
	m.stopRelayTailer(sessionID)
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) == m.relayRoot {
		killRelayAndChild(ctx, relayDir)
		if removeFromDisk {
			removeRelayDir(relayDir)
		}
	}

	var fx reduceEffects
	var closed *persistedAgentSession
	m.mu.Lock()
	delete(m.drivers, sessionID)
	if rec := m.sessions[sessionID]; rec != nil {
		if rec.ToolToken != "" {
			delete(m.toolTokens, rec.ToolToken)
			rec.ToolToken = ""
		}
		rec.DriverState = nil
		if len(rec.QueuedMessages) > 0 {
			rec.QueuedMessages = nil
			m.markQueueDirtyLocked(sessionID)
		}
		if removeFromDisk {
			m.endStreamsLocked(sessionID)
			delete(m.batches, sessionID)
			delete(m.sessions, sessionID)
		} else {
			if rec.AwaitingTurnEnd {
				m.finishTurnLocked(rec, agentwire.Cancelled, "", nil, false, &fx)
			}
			m.settleLocked(rec, fx)
			closed = rec
		}
	}
	m.mu.Unlock()
	if closed != nil {
		m.afterReduce(closed, fx)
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
	resumable := rec.ProviderSessionID != ""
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
	if st, err := os.Stat(spoolPath); err != nil || !st.Mode().IsRegular() || st.Size() > offset {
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
	for !relaySleepExitVerified(relayDir, worker) {
		select {
		case <-ctx.Done():
			return false, false
		case <-ticker.C:
		}
	}

	// The worker has stopped writing. Sleep already owns turnMu, so take
	// over the final drain rather than waiting for the tailer to acquire it.
	m.stopRelayTailer(id)
	m.drainRelaySpoolOnce(id, spoolPath, 0)
	m.finalizeExitedRelay(id)

	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := os.Stat(spoolPath)
	if err != nil || st.Size() > rec.AppliedRelayBytes || !sessionCanSleep(rec) {
		return false, false
	}
	token := rec.ToolToken
	rec.ToolToken = ""
	if m.saveSessionLocked(rec) != nil {
		rec.ToolToken = token
		return false, false
	}
	if token != "" {
		delete(m.toolTokens, token)
	}
	return true, true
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

// registeredAgentsList names the agents that can run a chat on this host
// and whether each one's CLI is installed.
func (m *agentSessionManager) registeredAgentsList() []map[string]any {
	out := make([]map[string]any, 0, len(chatAgents))
	for i := range chatAgents {
		spec := &chatAgents[i]
		_, avail := m.resolveAgentBinary(spec.id)
		permissions := make([]string, 0, len(spec.permissions))
		for _, p := range spec.permissions {
			permissions = append(permissions, string(p))
		}
		entry := map[string]any{
			"agent":     spec.id,
			"id":        spec.id,
			"name":      spec.label,
			"provider":  spec.id,
			"available": avail,
			"capabilities": map[string]any{
				"fastMode":        spec.fast,
				"rewind":          true,
				"attachments":     true,
				"fork":            forkCapability,
				"permissionModes": permissions,
			},
		}
		if !avail {
			entry["unavailable"] = map[string]any{
				"reason":  "binary_not_found",
				"message": fmt.Sprintf("%s wasn't found on this computer.", spec.label),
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
			"worktreeId": s.threadWorkspaceID(),
			"agent":      s.Agent,
			"title":      s.Title,
			"status":     s.Status,
			"fence":      s.Fence,
			"updatedAt":  s.UpdatedAt,
			"tabClosed":  s.TabClosed,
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
				"worktreeId": rec.threadWorkspaceID(),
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
			SessionID    string `json:"sessionId"`
			Capabilities struct {
				TextAppend int `json:"textAppend"`
			} `json:"capabilities"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("invalid_argument", "sessionId is required"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		m.mu.Lock()
		rec := m.sessions[p.SessionID]
		if rec == nil {
			m.mu.Unlock()
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("not_found", "Agent session not found"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		first := m.sessionSubs[c] == nil
		// The snapshot is queued under the lock, ahead of any batch built after it.
		send := func(payload []byte) error { return c.SendText(c.Context(), payload) }
		sub := newSessionStreamSub(send, req.ID, p.SessionID, p.Capabilities.TextAppend == 1)
		m.sessionSubs[c] = append(m.sessionSubs[c], sub)
		snap := m.snapshotEventLocked(rec)
		sub.openWith(rec, snap["page"].(map[string]any))
		sub.enqueue(m.streamEnvelope(req.ID, snap))
		m.mu.Unlock()
		if first {
			context.AfterFunc(c.Context(), func() {
				m.mu.Lock()
				m.removeStreamsLocked(c, "", "")
				m.mu.Unlock()
			})
		}
		return true, nil
	case "agentSession.unsubscribe":
		var p struct {
			SessionID string `json:"sessionId"`
			// SubscriptionID is the id of the request that opened the one
			// stream to end; without it all of the chat's streams end.
			SubscriptionID string `json:"subscriptionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.SessionID != "" {
			m.mu.Lock()
			m.removeStreamsLocked(c, p.SessionID, p.SubscriptionID)
			m.mu.Unlock()
		}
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

// terminalConversation is an agent conversation a terminal hands to a chat.
type terminalConversation struct {
	spec              *chatAgent
	providerSessionID string
	title             string
	worktreeID        string
}

// resolveTerminalConversation finds the conversation the agent in a terminal
// last reported through its hooks, or the refusal saying why a chat cannot take it.
func (m *agentSessionManager) resolveTerminalConversation(ctx context.Context, handle string) (*terminalConversation, map[string]any, *orcarpc.RPCError) {
	s := m.server
	if !isSafeTerminalHandle(handle) || s == nil || s.terminal == nil {
		return nil, nil, rpcError("terminal_not_found", "Terminal not found")
	}
	rec, rpcErr := s.terminal.lookupLiveRecord(ctx, handle)
	if rpcErr == nil && s.orchestration != nil && s.orchestration.hasRunningWorkerTerminal(handle) {
		return nil, mutationRefusal("agent_session_operation_invalid", "This terminal still has an open worker task.", map[string]any{
			"createAttemptRefusedBeforeCommit": true,
			"details":                          map[string]string{"reason": "workerTaskOpen"},
		}), nil
	}
	if rpcErr != nil {
		// An agent that quit with its terminal still left a conversation to resume.
		var saved bool
		if rec, saved = s.terminal.loadDiskRecord(handle); !saved {
			return nil, nil, rpcErr
		}
	}
	agent := normalizeAgentSlug(firstNonempty(rec.AgentIdentity, rec.LaunchAgent))
	spec := chatAgentFor(agent)
	if spec == nil {
		return nil, mutationRefusal("structured_agent_session_unsupported", "This terminal's agent can't continue in chat.", map[string]any{
			"createAttemptRefusedBeforeCommit": true,
		}), nil
	}
	providerSessionID := s.agentHooks.LookupLastSessionID(handle, agent)
	if providerSessionID == "" {
		return nil, mutationRefusal("agent_session_identity_required", spec.label+" hasn't saved this conversation yet. Try again after it replies.", map[string]any{
			"createAttemptRefusedBeforeCommit": true,
		}), nil
	}
	title := rec.CustomTitle
	if title == "" {
		title = s.agentHooks.LocalTitles(ctx)[handle]
	}
	if title == "" && rec.Title != "Terminal" {
		title = rec.Title
	}
	return &terminalConversation{
		spec:              spec,
		providerSessionID: providerSessionID,
		title:             strings.TrimSpace(title),
		worktreeID:        rec.WorktreeID,
	}, nil, nil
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

// mutationReplyLocked returns a replay or refusal, or nil to proceed with the mutation.
// Check receipts before the fence: a retry can arrive after the fence has advanced.
func mutationReplyLocked(rec *persistedAgentSession, env orcarpc.AgentSessionMutationEnvelope, callerKey string, isCreate bool) map[string]any {
	if env.ClientOperationID == "" || env.SessionID == "" {
		return mutationRefusal("agent_session_operation_invalid", "envelope.sessionId and clientOperationId are required", nil)
	}
	if rec == nil {
		return nil
	}
	if prev, exists := rec.Receipts[callerKey+"|"+env.ClientOperationID]; exists {
		if env.PayloadFingerprint != "" && prev.Fingerprint != "" && env.PayloadFingerprint != prev.Fingerprint {
			return mutationRefusal("agent_session_operation_conflict", "clientOperationId reused with a different payloadFingerprint", nil)
		}
		var val any
		_ = json.Unmarshal(prev.Value, &val)
		return mutationSuccess(true, prev.Fence, prev.Cursor, val)
	}
	if !isCreate && env.ExpectedRuntimeFence != nil && *env.ExpectedRuntimeFence != rec.Fence {
		return mutationRefusal("agent_session_checkpoint_stale", "Session runtime fence mismatch", map[string]any{
			"currentFence": rec.Fence,
		})
	}
	return nil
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

	case "agentSession.reveal":
		return m.revealSession(ctx, req.Params)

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
		// Streams end with their connection here; a stream's own request is
		// answered where the connection is known.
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
			Agent          string `json:"agent"`
			WaitForListing bool   `json:"waitForListing"`
			Relist         bool   `json:"relist"`
		}
		_ = json.Unmarshal(req.Params, &p)
		spec := chatAgentFor(firstNonempty(p.Agent, "claude"))
		if spec == nil {
			return map[string]any{"origin": "unknown", "models": []any{}}, nil, true
		}
		return m.modelCatalogResult(spec, p.WaitForListing, p.Relist), nil, true

	case "agentSession.options":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" {
			return nil, rpcError("invalid_argument", "sessionId is required"), true
		}
		out, rpcErr := m.sessionOptionsResult(p.SessionID)
		return out, rpcErr, true

	case "agentSession.history":
		var p struct {
			TerminalFork bool           `json:"terminalFork"`
			SessionID    string         `json:"sessionId"`
			Worktree     string         `json:"worktree"`
			Direction    string         `json:"direction"`
			Cursor       *journalCursor `json:"cursor"`
			Limit        int            `json:"limit"`
			FromSequence int            `json:"fromSequence"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.TerminalFork {
			fork, err := m.terminalForkSource(p.SessionID)
			if err != nil {
				return nil, err, true
			}
			return map[string]any{"ok": true, "terminalFork": fork}, nil, true
		}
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
		rec.manager = m
		// An out-of-epoch cursor cannot page this journal; answer with Orca's reset
		// shape so a phone reloads from the current tail page.
		if p.Cursor != nil && p.Cursor.Epoch != "" && p.Cursor.Epoch != rec.Epoch {
			page := agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit)
			fence := rec.Fence
			m.mu.Unlock()
			return map[string]any{"ok": false, "reset": "epoch_changed", "page": page, "fence": fence}, nil, true
		}
		stored := storedItemsLocked(rec)
		page := agentSessionHistoryPageLocked(rec, p.Direction, p.Cursor, p.Limit)
		m.mu.Unlock()
		return map[string]any{"ok": true, "page": page, "items": stored}, nil, true

	case "agentSession.item":
		var p struct {
			SessionID string `json:"sessionId"`
			ItemID    string `json:"itemId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SessionID == "" || p.ItemID == "" {
			return nil, rpcError("invalid_argument", "sessionId and itemId are required"), true
		}
		// The whole row, where a page carried only the head of its output.
		var found any
		m.mu.Lock()
		if rec := m.sessions[p.SessionID]; rec != nil {
			rec.manager = m
			for i, it := range rec.Items {
				if it.ID == p.ItemID {
					if item := journalWireItem(rec, it, i+1, true); item != nil {
						found = item
					}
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
			// ResumeFrom continues the conversation an agent holds in a terminal.
			ResumeFrom *struct {
				Terminal string `json:"terminal"`
			} `json:"resumeFrom"`
			// ForkFrom opens a new chat of a bot through one of its replies.
			ForkFrom *agentSessionForkFrom `json:"forkFrom"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agentSession.create parameters"), true
		}
		if p.ForkFrom != nil {
			if p.ResumeFrom != nil || p.FirstMessage != nil {
				return nil, rpcError("invalid_argument", "A fork takes no resumeFrom or firstMessage"), true
			}
			p.Envelope.SessionID = firstNonempty(p.Envelope.SessionID, p.SessionID)
			out, rpcErr := m.createFork(ctx, p.Envelope, callerKey, *p.ForkFrom, p.Worktree, firstNonempty(p.Agent, p.Provider), p.Title)
			return out, rpcErr, true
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
		spec := chatAgentFor(agent)
		var resume *terminalConversation
		if p.ResumeFrom != nil {
			conv, refusal, rpcErr := m.resolveTerminalConversation(ctx, strings.TrimSpace(p.ResumeFrom.Terminal))
			if rpcErr != nil {
				return nil, rpcErr, true
			}
			if refusal != nil {
				return refusal, nil, true
			}
			// The terminal decides whose conversation this is, not the caller.
			resume, spec, agent = conv, conv.spec, conv.spec.id
			if strings.TrimSpace(p.Worktree) == "" {
				p.Worktree = conv.worktreeID
			}
			if strings.TrimSpace(p.Title) == "" {
				p.Title = conv.title
			}
		}
		if spec == nil {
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

		// A path selector for a registered bot home opens a side chat. Resolve
		// ownership from the profile before the first message reaches the agent.
		var bot *botSessionState
		if resume == nil && strings.HasPrefix(p.Worktree, "path:") && strings.HasPrefix(wtID, "folder:") {
			b, err := m.server.botForLaunch(ctx, wtID, wtPath, agent)
			if err != nil {
				return nil, botsRPCError(err), true
			}
			if b != nil {
				bot = &botSessionState{BotID: botString(b, "id")}
				p.Title = firstNonempty(p.Title, botString(b, "name"))
				p.Options = map[string]string{"permissionMode": m.server.resolveBotRuntimePermissionMode(ctx, b)}
				if l := readBotLaunch(b); !l.empty() {
					if l.Model != "" {
						p.Options["model"] = l.Model
					}
					for k, v := range l.Options {
						if v != "" {
							p.Options[k] = v
						}
					}
				}
			}
		}
		m.mu.Lock()
		existing := m.sessions[sid]
		if reply := mutationReplyLocked(existing, p.Envelope, callerKey, true); reply != nil {
			m.mu.Unlock()
			return reply, nil, true
		}
		if existing == nil && resume != nil {
			// Two chats resuming one conversation would write over each other.
			for _, other := range m.sessions {
				if other.Agent == agent && other.ProviderSessionID == resume.providerSessionID {
					m.mu.Unlock()
					return mutationRefusal("agent_session_conflict", "Another chat is already holding this conversation.", map[string]any{
						"createAttemptRefusedBeforeCommit": true,
					}), nil, true
				}
			}
		}
		if existing == nil {
			epID, _ := orcad.NewUUIDv4()
			opts := make(map[string]string, len(p.Options))
			for k, v := range p.Options {
				if v != "" {
					opts[k] = v
				}
			}
			titleFrom := ""
			if strings.TrimSpace(p.Title) != "" {
				titleFrom = "user"
				if resume != nil {
					titleFrom = "terminal"
				}
			}
			existing = &persistedAgentSession{
				Bot:            bot,
				Schema:         sessionSchema,
				SessionID:      sid,
				WorktreeID:     wtID,
				WorktreePath:   wtPath,
				Agent:          agent,
				Title:          firstNonempty(strings.TrimSpace(p.Title), spec.label),
				TitleFrom:      titleFrom,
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
			if resume != nil {
				existing.ProviderSessionID = resume.providerSessionID
				m.noteChatLocked(existing, "", "Continued from the terminal. Earlier messages stay in "+spec.label+"'s own history.")
			}
		}
		cur := journalCursor{Epoch: existing.Epoch, Sequence: existing.Sequence}
		val := map[string]any{
			"sessionId":                   sid,
			"agent":                       existing.Agent,
			"title":                       existing.Title,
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
			if _, rpcErr := m.submitTurn(ctx, sid, p.FirstMessage.Body, p.FirstMessage.ClientMessageID); rpcErr != nil {
				// The chat exists; say in it why its opening message did not
				// run, and keep what the user wrote within reach.
				why := rpcErr.Message
				if text, _ := extractSendBodyTextAndPaths(p.FirstMessage.Body); strings.TrimSpace(text) != "" {
					why += "\n\nNot sent: " + strings.TrimSpace(text)
				}
				m.mu.Lock()
				if rec := m.sessions[sid]; rec != nil {
					m.noteChatLocked(rec, "error", why)
				}
				m.mu.Unlock()
			}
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
			Options         map[string]string                    `json:"options"`
			Selection       map[string]string                    `json:"selection"`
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
		// Held from the busy check to the admission: a turn another sender is starting, a bot
		// reply's wake among them, queues this message instead of refusing it.
		turnMu := m.sessionTurnMutex(p.Envelope.SessionID)
		turnMu.Lock()
		defer turnMu.Unlock()
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		rec.manager = m
		if reply := mutationReplyLocked(rec, p.Envelope, callerKey, false); reply != nil {
			m.mu.Unlock()
			return reply, nil, true
		}
		text, paths := extractSendBodyTextAndPaths(bodyRaw)
		if err := rejectClaudeResetPrompt(nextTurnAgent(rec), text); err != nil {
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
		// The picks a message carries apply from its turn on.
		picks := make(map[string]string, len(p.Options)+len(p.Selection))
		for _, sent := range []map[string]string{p.Options, p.Selection} {
			for key, value := range sent {
				if rec.Bot != nil && !validBotOption(key, value) {
					m.mu.Unlock()
					return nil, rpcError("bot_option_not_allowed", "Unsupported bot option"), true
				}
				picks[key] = value
			}
		}
		// A message sent while the agent works waits for the turn to end:
		// these agents take no message into a running turn here.
		if rec.Status == "running" || rec.AwaitingTurnEnd || rec.queuedDispatches > 0 {
			rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
				MessageID: msgID,
				Text:      text,
				Paths:     paths,
				State:     "waiting",
				Options:   picks,
				Owner:     true,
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
			m.markQueueDirtyLocked(rec.SessionID)
			m.publishLocked(rec.SessionID)
			m.saveSessionLocked(rec)
			m.mu.Unlock()
			return mutationSuccess(false, rec.Fence, cur, val), nil, true
		}
		var keepBotID, keepBotAgent string
		if rec.Bot != nil && rec.Bot.GroupID == "" && !rec.Bot.LookAround {
			keepBotID, keepBotAgent = rec.Bot.BotID, rec.Agent
		}
		for key, value := range picks {
			setSessionOption(rec, key, value)
			if rec.Bot != nil && key == "model" {
				rec.Bot.ModelPickedAt = time.Now().UnixNano()
			}
		}
		m.mu.Unlock()
		if keepBotID != "" && m.server != nil && len(picks) > 0 {
			m.server.keepSessionPicksOnBotAsync(ctx, keepBotID, keepBotAgent, picks)
		}

		val, rpcErr := m.submitTurnHeld(withOwnerMessage(ctx), p.Envelope.SessionID, bodyRaw, msgID)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		m.mu.Lock()
		rec = m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		rec.manager = m
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.cancel":
		var p struct {
			Envelope orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			// Prompt dismisses one open approval or question, leaving the turn running.
			Prompt *struct {
				ItemID           string `json:"itemId"`
				ExpectedRevision int    `json:"expectedRevision"`
			} `json:"prompt"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid cancel parameters"), true
		}
		if p.Prompt != nil && p.Prompt.ItemID != "" {
			return m.resolvePromptResponse(ctx, p.Envelope, callerKey, p.Prompt.ItemID, p.Prompt.ExpectedRevision, "", nil, true)
		}
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		rec.manager = m
		if reply := mutationReplyLocked(rec, p.Envelope, callerKey, false); reply != nil {
			m.mu.Unlock()
			return reply, nil, true
		}
		m.mu.Unlock()

		turnID, cancelled := m.cancelTurn(ctx, p.Envelope.SessionID)
		m.mu.Lock()
		if m.sessions[p.Envelope.SessionID] != rec {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		val := map[string]any{"turnId": turnID, "cancelled": cancelled}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.queuedMessageDelete":
		var p struct {
			Envelope  orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			MessageID string                               `json:"messageId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.MessageID == "" {
			return nil, rpcError("invalid_argument", "messageId is required"), true
		}
		m.mu.Lock()
		rec := m.sessions[p.Envelope.SessionID]
		if rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		rec.manager = m
		var discarded []string
		val := map[string]any{"deleted": false, "messageId": p.MessageID, "disposition": "missing"}
		for i, q := range rec.QueuedMessages {
			if q.MessageID == p.MessageID {
				if rec.Bot != nil {
					discarded = q.MailIDs
				}
				rec.QueuedMessages = append(rec.QueuedMessages[:i], rec.QueuedMessages[i+1:]...)
				val = map[string]any{"deleted": true, "messageId": p.MessageID}
				rec.Sequence++
				rec.UpdatedAt = now
				m.markQueueDirtyLocked(rec.SessionID)
				m.publishLocked(rec.SessionID)
				m.saveSessionLocked(rec)
				break
			}
		}
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		fence := rec.Fence
		m.mu.Unlock()
		if len(discarded) > 0 {
			m.server.settleBotMail(p.Envelope.SessionID, discarded, "cancelled", "", false)
		}
		return mutationSuccess(false, fence, cur, val), nil, true

	case "agentSession.setTargetSelection":
		out, rpcErr := m.setTargetSelection(req.Params, callerKey)
		return out, rpcErr, true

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
		rec.manager = m
		if reply := mutationReplyLocked(rec, p.Envelope, callerKey, false); reply != nil {
			m.mu.Unlock()
			return reply, nil, true
		}
		if rec.Bot != nil && p.Key == "permissionMode" && !validBotPermissionMode(p.Value) {
			m.mu.Unlock()
			return nil, rpcError("bot_permission_mode_not_allowed", "Bot chats run in default, acceptEdits or plan permission mode"), true
		}
		if rec.Bot != nil && !validBotOption(p.Key, p.Value) {
			m.mu.Unlock()
			return nil, rpcError("bot_option_not_allowed", "Bot chats take only model, effort (low, medium, high, xhigh), fast mode and an allowed permission mode"), true
		}
		// The pick takes effect with the next turn, when the driver compares
		// it with what its process runs under.
		setSessionOption(rec, p.Key, p.Value)
		var keepBotID, keepBotAgent string
		if rec.Bot != nil {
			if p.Key == "model" {
				rec.Bot.ModelPickedAt = time.Now().UnixNano()
			}
			if rec.Bot.GroupID == "" && !rec.Bot.LookAround {
				keepBotID, keepBotAgent = rec.Bot.BotID, rec.Agent
			}
		}
		rec.Sequence++
		rec.UpdatedAt = now
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		val := map[string]any{"key": p.Key, "value": p.Value, "options": rec.Options}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		fence := rec.Fence
		m.mu.Unlock()
		if keepBotID != "" && m.server != nil {
			m.server.keepSessionPicksOnBotAsync(ctx, keepBotID, keepBotAgent, map[string]string{p.Key: p.Value})
		}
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
		return m.resolvePromptResponse(ctx, p.Envelope, callerKey, itemID, p.ExpectedRevision, optID, nil, false)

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
		return m.resolvePromptResponse(ctx, p.Envelope, callerKey, itemID, p.ExpectedRevision, p.OptionID, answers, false)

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
		rec.manager = m
		if reply := mutationReplyLocked(rec, p.Envelope, callerKey, false); reply != nil {
			m.mu.Unlock()
			return reply, nil, true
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
		if rec.AwaitingTurnEnd {
			m.mu.Unlock()
			return mutationRefusal("agent_session_conflict", "Stop the running turn before rewinding", nil), nil, true
		}
		if cutIdx < len(rec.Items) && orcarpc.TerminalForkPrefix(rec.Agent) != "" {
			rec.RewoundProviderID = rec.ProviderSessionID
		}
		rec.Items = rec.Items[:cutIdx]
		epID, _ := orcad.NewUUIDv4()
		rec.Epoch = "ep_" + epID[:12]
		rec.Sequence = 1
		rec.Fence++
		rec.Status = "idle"
		rec.UpdatedAt = now
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		val := map[string]any{"epoch": rec.Epoch, "fence": rec.Fence, "page": agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit)}
		recordReceiptLocked(rec, p.Envelope, callerKey, val)
		m.saveSessionLocked(rec)
		m.resetStreamsLocked(rec, "epoch_changed")
		fence := rec.Fence
		m.mu.Unlock()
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
		rec.manager = m
		rec.Title = strings.TrimSpace(p.Title)
		rec.TitleFrom = "user"
		rec.UpdatedAt = now
		m.saveSessionLocked(rec)
		m.mu.Unlock()
		m.broadcastStatusUpdate(p.SessionID)
		return map[string]any{"ok": true, "title": rec.Title}, nil, true
	}

	return nil, nil, false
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
			if it := rec.Items[i]; it != nil && it.Kind == rowAssistant && it.ParentID == "" && strings.TrimSpace(it.Text) != "" {
				req.AgentLastAssistant = orcarpc.PlainBotMentions(visibleChatText(rec, it))
				break
			}
		}
	}
	m.mu.Unlock()
	req.RepoLabel, req.WorktreeLabel = m.server.notificationWorkspaceLabels(worktreeID, "")
	return req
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
			owner:      attachmentOwner(principal),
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
		if u == nil || u.owner != attachmentOwner(principal) {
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
		if u == nil || u.owner != attachmentOwner(principal) {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Upload not found"), true
		}
		delete(m.uploads, p.UploadID)
		m.mu.Unlock()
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
		if u.sessionID != "" {
			m.rememberItemUpload(dst, u)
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
		if u := m.uploads[p.UploadID]; u != nil && u.owner == attachmentOwner(principal) {
			delete(m.uploads, p.UploadID)
		}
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
	case "agent.list", "agent.show", "agent.read":
		result, err := m.chatConversation(req)
		return result, err, true

	case "agent.send":
		var p struct {
			ID        string `json:"id"`
			Agent     string `json:"agent"`
			SessionID string `json:"sessionId"`
			Text      string `json:"text"`
			Prompt    string `json:"prompt"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agent.send parameters"), true
		}
		sid := firstNonempty(p.SessionID, p.ID, p.Agent)
		msg := firstNonempty(p.Text, p.Prompt)
		body, _ := json.Marshal(map[string]any{"text": msg})
		id, err := orcad.NewUUIDv4()
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		out, rpcErr := m.submitTurnWithReceipt(ctx, sid, body, "orca_send_"+id, true)
		return out, rpcErr, true

	case "agent.wait":
		var p struct {
			Agent     string `json:"agent"`
			SessionID string `json:"sessionId"`
			RequestID string `json:"requestId"`
			TimeoutMS int    `json:"timeoutMs"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid := firstNonempty(p.SessionID, p.Agent)
		if p.RequestID != "" {
			if p.TimeoutMS < 0 || p.TimeoutMS > 600000 {
				return nil, rpcError("invalid_argument", "Invalid agent wait timeout"), true
			}
			if p.TimeoutMS == 0 {
				p.TimeoutMS = 60000
			}
			return m.waitForAgentSend(ctx, p.RequestID, time.Duration(p.TimeoutMS)*time.Millisecond), nil, true
		}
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
			chatAgentFor(ag) == nil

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
			} else if chatAgentFor(ag) == nil {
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
			Limit int    `json:"limit"`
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
		// The summaries are ordered by session ID; retain that order for ties.
		sort.SliceStable(out, func(i, j int) bool {
			return out[i]["updatedAt"].(int64) > out[j]["updatedAt"].(int64)
		})
		if p.Limit > 0 && len(out) > p.Limit {
			out = out[:p.Limit]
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
		if !validStoredBotPermissionMode(permOpt) {
			permOpt = "default"
		}
		if !validBotOption("model", modelOpt) {
			modelOpt = ""
		}
		if !validBotOption("effort", effortOpt) {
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
			"--include-partial-messages",
			"--input-format", "stream-json",
			"--replay-user-messages",
			"--permission-prompt-tool", "stdio",
		}
		if botSession {
			// Only the user's own settings, an explicit mode (never the owner's defaultMode), no
			// allow rules of the bot's own, and no edits to what the agent loads in its home.
			mode := botRuntimeWireMode("claude", permOpt)
			if mode == botFullAccess || mode == "own" {
				mode = "default" // with --dangerously-skip-permissions below for full-access; the deny rules still hold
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
			if permOpt == botFullAccess {
				args = append(args, "--dangerously-skip-permissions")
			}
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
	if botSession && permOpt == botFullAccess {
		// The owner chose Full access: no approvals and no sandbox, as an owner's own chat.
		args = append(args, "-c", `approval_policy="never"`, "-c", `sandbox_mode="danger-full-access"`)
		return append(args, "app-server")
	}
	if botSession {
		// A bot asks before leaving its sandbox, and writes only in its workspace.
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
		// gh talks to github.com only.
		env["GH_HOST"] = "github.com"
	}
	return env
}

// lookAroundScrubEnv: variables a look's gh must not see (another host's token, a repo or server
// that names another host). They are removed from env and returned, to be deleted from the
// inherited environment too.
func lookAroundScrubEnv(env map[string]string) []string {
	names := []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_REPO", "GITHUB_SERVER_URL"}
	for k := range env {
		for _, n := range names {
			if strings.EqualFold(k, n) {
				delete(env, k)
			}
		}
	}
	return names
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

// withLaunchExtra adds args to an agent's command line: codex takes its -c options before its
// app-server subcommand.
func withLaunchExtra(agent string, args, extra []string) []string {
	if agent == "codex" && len(args) > 0 && args[len(args)-1] == "app-server" {
		return append(append(args[:len(args)-1:len(args)-1], extra...), "app-server")
	}
	return append(args, extra...)
}
