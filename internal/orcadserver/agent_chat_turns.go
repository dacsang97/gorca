package orcadserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire/claude"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ---------- Chat turns: provider processes, their drivers and the rows they produce ----------

// liveDriver is the protocol driver of a chat's provider process. Its lock
// orders before the manager's and is held across the frames a call writes,
// so frames reach the provider in the order the driver produced them.
type liveDriver struct {
	mu       sync.Mutex
	drv      agentwire.Driver
	relayDir string
}

// relayWatcher is the goroutine reading a relay's spool.
type relayWatcher struct {
	cancel context.CancelFunc
	done   chan struct{}
}

const (
	// cancelGrace is how long a provider gets to confirm a stop before its
	// process is ended.
	cancelGrace = 5 * time.Second
	// relayStartTimeout bounds the wait for a new relay worker to serve its socket.
	relayStartTimeout = 5 * time.Second
	relayWriteTimeout = 3 * time.Second
	// stderrTailBytes is how much of a provider's stderr explains its exit.
	stderrTailBytes = 4096
	// turnImageLimit bounds one attached picture sent inline to a provider.
	turnImageLimit = 20 << 20
)

var errNoProvider = errors.New("the agent process is not running")

// drive runs fn on the chat's driver and writes the frames it returns.
func (m *agentSessionManager) drive(ctx context.Context, sessionID string, fn func(agentwire.Driver) []string) error {
	m.mu.Lock()
	ld := m.drivers[sessionID]
	m.mu.Unlock()
	if ld == nil {
		return errNoProvider
	}
	ld.mu.Lock()
	defer ld.mu.Unlock()
	frames := fn(ld.drv)
	state, _ := ld.drv.State()
	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil && m.drivers[sessionID] == ld {
		// Stored before the frames go out: a daemon that restarts right
		// after must know what its provider was asked.
		rec.DriverState = state
		if m.noteTurnModeLocked(rec, ld.drv) {
			rec.Sequence++
			m.markStateDirtyLocked(sessionID)
			m.publishLocked(sessionID)
		}
		_ = m.saveSessionLocked(rec)
	}
	m.mu.Unlock()
	return writeRelayFrames(ctx, ld.relayDir, frames)
}

// relayStdinChunk bounds one write to a relay worker, whose socket takes
// frames of at most orcarpc.MaxLocalFrameBytes once JSON-escaped.
const relayStdinChunk = 256 << 10

// writeRelayFrames writes lines to the provider's stdin through its relay worker.
func writeRelayFrames(ctx context.Context, relayDir string, frames []string) error {
	if len(frames) == 0 {
		return nil
	}
	cli, err := orcarpc.ConnectLocal(ctx, relayDir)
	if err != nil {
		return err
	}
	defer cli.Close()
	for _, frame := range frames {
		// A frame carrying a picture is longer than one write may be.
		for len(frame) > relayStdinChunk {
			part := clipUTF8(frame, relayStdinChunk)
			if err := cli.Call(ctx, "relay.writeStdin", map[string]any{"line": part, "partial": true}, nil); err != nil {
				return err
			}
			frame = frame[len(part):]
		}
		if err := cli.Call(ctx, "relay.writeStdin", map[string]any{"line": frame}, nil); err != nil {
			return err
		}
	}
	return nil
}

// relayStatus asks a relay worker whether its provider runs.
func relayStatus(ctx context.Context, relayDir string) (alive, sleeping bool) {
	cli, err := orcarpc.ConnectLocal(ctx, relayDir)
	if err != nil {
		return false, false
	}
	defer cli.Close()
	var st struct {
		Alive    bool `json:"alive"`
		Sleeping bool `json:"sleeping"`
	}
	if cli.Call(ctx, "relay.status", map[string]any{}, &st) != nil {
		return false, false
	}
	return st.Alive, st.Sleeping
}

// removeRelayDir deletes the folder of a relay that was just killed. Windows
// refuses to delete files a process holds open, and a killed one lets go of
// them only a moment later.
func removeRelayDir(relayDir string) {
	deadline := time.Now().Add(2 * time.Second)
	for os.RemoveAll(relayDir) != nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

func killRelayAndChild(ctx context.Context, relayDir string) {
	if cli, err := orcarpc.ConnectLocal(ctx, relayDir); err == nil {
		_ = cli.Call(ctx, "relay.kill", map[string]any{}, nil)
		_ = cli.Close()
	}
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

// relayExited reports whether the relay of relayDir has finished.
func relayExited(relayDir string) bool {
	if _, err := os.Stat(filepath.Join(relayDir, "exit.json")); err == nil || relayState(relayDir) == relayStateEnded {
		return true
	}
	rawMeta, err := os.ReadFile(filepath.Join(relayDir, "relay-meta.json"))
	if err != nil {
		return false
	}
	var wm relayWorkerMeta
	return json.Unmarshal(rawMeta, &wm) == nil && wm.RelayPID > 0 && wm.RelayStartedAt > 0 &&
		!orcad.IsSameLiveProcess(wm.RelayPID, wm.RelayStartedAt)
}

// inlineImageMime is the type a provider reads the picture at path as, by
// its name; "" for a file none reads inline.
func inlineImageMime(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return ""
}

// turnBody is a message submitTurn takes: its text and the paths it carries.
func turnBody(text string, paths []string) json.RawMessage {
	atts := make([]map[string]string, 0, len(paths))
	for _, p := range paths {
		if p != "" {
			atts = append(atts, map[string]string{"path": p})
		}
	}
	body, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
	return body
}

// turnAttachments splits a message's attachments into pictures a provider
// reads inline and other files, which the message names in its text. Only
// uploaded attachments are read here: any other path is left to the agent
// and its own permission to open files.
func (m *agentSessionManager) turnAttachments(paths []string) (images []agentwire.Image, files []string) {
	uploads := m.attachmentDir
	if resolved, err := filepath.EvalSymlinks(uploads); err == nil {
		uploads = resolved
	}
	root, rootErr := os.OpenRoot(uploads)
	if rootErr == nil {
		defer root.Close()
	}
	for _, path := range paths {
		mime := inlineImageMime(path)
		if mime != "" && rootErr == nil {
			if data := readUploadedAttachment(root, uploads, path); len(data) > 0 {
				images = append(images, agentwire.Image{Path: path, MimeType: mime, Data: data})
				continue
			}
		}
		files = append(files, path)
	}
	return images, files
}

// readUploadedAttachment reads path when it is a regular file of at most
// turnImageLimit bytes inside the uploads folder.
func readUploadedAttachment(root *os.Root, uploads, path string) []byte {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	rel, err := filepath.Rel(uploads, target)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, sErr := f.Stat(); sErr != nil || !st.Mode().IsRegular() || st.Size() > turnImageLimit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, turnImageLimit+1))
	if err != nil || len(data) > turnImageLimit {
		return nil
	}
	return data
}

// chatTitleFromPrompt names a chat after the message that opened it.
func chatTitleFromPrompt(text string) string {
	line := strings.TrimSpace(orcarpc.PlainBotMentions(text))
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	const limit = 60
	if utf8.RuneCountInString(line) > limit {
		runes := []rune(line)
		line = strings.TrimSpace(string(runes[:limit])) + "…"
	}
	return line
}

// Reset commands switch Claude's provider session ID mid-stream, invalidating the active turn.
func rejectClaudeResetPrompt(agent, text string) *orcarpc.RPCError {
	if agent != "claude" {
		return nil
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	switch words[0] {
	case "/clear", "/reset", "/new":
		return rpcError("invalid_argument", "Claude chat reset commands are not available as message prompts; start a new chat instead")
	}
	return nil
}

// submitTurn records a user message as a new turn and hands it to the
// chat's agent. Once the turn is recorded a start failure ends that turn in
// the timeline instead of failing the call.
func (m *agentSessionManager) submitTurn(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string) (map[string]any, *orcarpc.RPCError) {
	return m.submitTurnWithReceipt(ctx, sessionID, rawBody, msgID, false)
}

// submitTurnWithReceipt is submitTurn; with trackSend the user's message
// also keeps an admission record that `agent.wait` follows to this turn.
func (m *agentSessionManager) submitTurnWithReceipt(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string, trackSend bool) (map[string]any, *orcarpc.RPCError) {
	if !isValidSafeIdentifier(sessionID) {
		return nil, rpcError("invalid_argument", "Invalid sessionId")
	}
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()

	return m.admitTurnHeld(ctx, sessionID, rawBody, msgID, trackSend)
}

func (m *agentSessionManager) submitTurnHeld(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string) (map[string]any, *orcarpc.RPCError) {
	return m.admitTurnHeld(ctx, sessionID, rawBody, msgID, false)
}

func (m *agentSessionManager) admitTurnHeld(ctx context.Context, sessionID string, rawBody json.RawMessage, msgID string, trackSend bool) (map[string]any, *orcarpc.RPCError) {
	// A session whose folder is Orca's (an imported Orca bot chat) is history only: GOrca never
	// starts an agent there.
	m.mu.Lock()
	if rpcErr := m.refuseDuringUpdateLocked(); rpcErr != nil {
		m.mu.Unlock()
		return nil, rpcErr
	}
	var importedPath, importedWtID string
	var importedAddDirs []string
	if r := m.sessions[sessionID]; r != nil {
		importedPath, importedWtID, importedAddDirs = r.WorktreePath, r.WorktreeID, slices.Clone(r.AddDirs)
	}
	m.mu.Unlock()
	if m.server != nil && m.server.sessionFolderIsOrcas(importedPath, importedWtID, importedAddDirs) {
		return nil, rpcError("session_read_only_imported", "This chat came from Orca and its folder belongs to Orca; GOrca keeps it as history only.")
	}
	var botPreface botTurnPreface
	text, paths := extractSendBodyTextAndPaths(rawBody)
	if msgID == "" {
		u, _ := orcad.NewUUIDv4()
		msgID = "msg_" + u[:12]
	}

	turnU, _ := orcad.NewUUIDv4()
	turnID := "turn_" + turnU[:12]
	now := time.Now().UnixMilli()

	var (
		rec      *persistedAgentSession
		spec     *chatAgent
		binPath  string
		switched bool
	)
	var mentionContext string
	if ownerMessage(ctx) && m.server != nil {
		mentionContext = m.server.botMentionContext(ctx, sessionID, text)
	}
	// A bot chat left on an agent its bot no longer uses moves before anything is built for the turn.
	if rpcErr := m.followBotAgentHeld(ctx, sessionID); rpcErr != nil {
		return nil, rpcErr
	}
	for {
		var staged *stagedChatTarget
		var rpcErr *orcarpc.RPCError
		if spec, binPath, staged, rpcErr = m.turnAgent(sessionID, text, len(botTurnMail(ctx)) > 0); rpcErr != nil {
			return nil, rpcErr
		}
		// Build the bot instructions for the staged agent, including on a retry
		// if the owner changed the pick during lookup.
		if m.server != nil {
			botPreface = m.server.botPrefaceForSession(ctx, m, sessionID)
		}
		if staged != nil {
			// The agent the chat leaves owes no work: its process ends
			// before the chat changes hands.
			m.retireRelay(ctx, sessionID, filepath.Join(m.relayRoot, sessionID))
		}
		m.mu.Lock()
		if rec = m.sessions[sessionID]; rec == nil {
			m.mu.Unlock()
			return nil, rpcError("not_found", "Session not found")
		}
		if rec.StagedTarget == staged {
			if staged != nil {
				m.commitSwitchLocked(rec, staged, spec, now)
				switched = true
				if rec.Bot != nil {
					rec.Bot.AgentFollowed = botPreface.botAgent // the owner's pick stands until the bot's agent changes
				}
			}
			break
		}
		// The pick changed while its agent was looked up.
		m.mu.Unlock()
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
	if rpcErr := m.refuseUnsavableLocked(rec); rpcErr != nil {
		m.mu.Unlock()
		return nil, rpcErr
	}
	if rec.Bot != nil && rec.Bot.Dispatching != nil && rec.Bot.Dispatching.MessageID == msgID {
		rec.Bot.Dispatching = nil
	}
	forkHold := m.forkCopyPendingLocked(sessionID)
	if (rec.Bot != nil && rec.Bot.Stopping) || forkHold {
		// A quiet background turn's relay is stopping, or a copy of this chat is being made: this
		// turn waits in the queue.
		if forkHold {
			m.holdForForkCopyLocked(sessionID)
		}
		rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{
			MessageID: msgID, Text: text, Paths: paths, State: "waiting",
			AutomationRun: botTurnRun(ctx), TookOver: botTurnTakeOver(ctx),
			CardAnswer: botCardAnswer(ctx),
			Unattended: botTurnUnattended(ctx), MailIDs: botTurnMail(ctx), MailExempt: botTurnMailExempt(ctx), From: botTurnMailSource(ctx), Automation: botTurnAutomation(ctx), Group: botTurnGroup(ctx), GroupHandoff: botTurnGroupHandoff(ctx), LookAround: botTurnLookAround(ctx), Kickoff: botTurnKickoff(ctx), Owner: ownerMessage(ctx),
		})
		rec.Sequence++
		m.saveSessionLocked(rec)
		position := len(rec.QueuedMessages)
		m.mu.Unlock()
		return map[string]any{"clientMessageId": msgID, "queued": map[string]any{"messageId": msgID, "position": position, "state": "waiting"}}, nil
	}
	// Read before the message joins the rows it would otherwise quote.
	handoff := claimHandoffLocked(rec, turnID, text)
	var autoNotesPreamble string
	if rec.Bot != nil && !botTurnUnattended(ctx) {
		autoNotesPreamble = m.claimAutomationResultNotesLocked(sessionID, rec, msgID)
	}
	// A forked chat's first turn asks its agent for its own copy, the excerpt held in reserve.
	fork := m.claimNativeForkLocked(rec, text)
	userItem := &agentRenderItem{ID: msgID, TurnID: turnID, Kind: rowUser, Text: text, Images: paths, From: botTurnMailSource(ctx), ObservedAt: now}
	if rec.Bot != nil && botTurnKickoff(ctx) {
		userItem.Origin = botCreatedOrigin
	}
	if rec.Bot != nil && botCardAnswer(ctx) {
		userItem.Origin = "card-answer"
	}
	if run := botTurnRun(ctx); run != nil {
		userItem.AutomationRun, userItem.Origin = run, "automation-run"
	}
	if notice := botTurnTakeOver(ctx); notice != nil {
		userItem.TookOver, userItem.Origin = notice, "took-over"
	}
	if trackSend {
		hash := sha256.Sum256([]byte(text))
		userItem.SendReceipt = &agentChatAdmission{SessionID: sessionID, OperationID: msgID, Fingerprint: hex.EncodeToString(hash[:]), Epoch: rec.Epoch, Fence: rec.Fence}
	}
	rec.Items = append(rec.Items, userItem,
		&agentRenderItem{ID: turnID, Kind: rowTurn, StartedAt: now, ObservedAt: now},
	)
	titleChanged := false
	if rec.TitleFrom == "" && userItem.From == nil && userItem.Origin == "" {
		if title := chatTitleFromPrompt(text); title != "" {
			rec.Title, rec.TitleFrom, titleChanged = title, "prompt", true
		}
	}
	rec.ActiveTurnID = turnID
	rec.LastTurnError = ""
	rec.LastTurnExitCode = 0
	rec.LastTurnUsage = nil
	rec.Status = "running"
	rec.AwaitingTurnEnd = true
	rec.Stopping = false
	rec.Sequence++
	rec.UpdatedAt = now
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
	if rec.Bot == nil {
		switch {
		case ownerMessage(ctx):
			rec.MailTurnTimes = nil // the user is here: the loop cap starts over
		case len(botTurnMail(ctx)) > 0:
			rec.MailTurnTimes = append(recentBotMailTurns(rec.MailTurnTimes, time.Now()), now)
		}
	}
	opts := chatOptions(rec)
	opts.Fork = fork
	if rec.Bot != nil {
		// The bot's mode as this turn starts; syncBotPermission carries a later change into it.
		opts.BotMode = botPreface.permissionMode
		if !validStoredBotPermissionMode(opts.BotMode) {
			opts.BotMode = "default"
		}
		rec.Bot.TurnPermissionMode = opts.BotMode
		if rec.Bot.LookAround {
			// A look around only reads, whatever the bot may do in its own chats.
			opts.BotMode = "default"
			rec.Bot.TurnPermissionMode = ""
		}
		opts.Permission = botWirePermission(rec.Agent, opts.BotMode)
	} else if rec.WorkerDispatchID != "" {
		opts.BotMode = strings.TrimSpace(rec.Options["permissionMode"])
		if !validStoredBotPermissionMode(opts.BotMode) {
			opts.BotMode = "default"
		}
		opts.Permission = botWirePermission(rec.Agent, opts.BotMode)
	}

	wtID := rec.WorktreeID
	m.markDirtyLocked(sessionID, msgID)
	m.markDirtyLocked(sessionID, turnID)
	m.publishLocked(sessionID)
	_ = m.saveSessionLocked(rec)
	m.mu.Unlock()
	m.broadcastStatusUpdate(sessionID)
	if (titleChanged || switched) && m.server != nil {
		m.server.broadcastSessionTabsUpdated(wtID)
	}

	images, files := m.turnAttachments(paths)
	prompt := botPreface.wrap(text)
	if mentionContext != "" {
		// After the words, so that a provider's transcript still opens with them.
		prompt += "\n\n" + mentionContext
	}
	for _, file := range files {
		prompt += "\n\n[Attached file: " + file + "]"
	}
	prompt = strings.TrimSpace(prompt)
	var fallback string
	if autoNotesPreamble != "" {
		// Unread automation result notes ride along once, ahead of the person's words.
		prompt = autoNotesPreamble + "\n\n" + prompt
	}
	if handoff != "" && fork != nil {
		fallback = handoff // only if the agent cannot make its copy
	} else if handoff != "" {
		// Only the provider reads the excerpt; the user's row keeps what was typed.
		prompt = handoff + "\n\n" + prompt
	}
	turn := agentwire.Turn{MessageID: msgID, Text: prompt, Images: images, ForkFallback: fallback}
	if spec.id == "claude" {
		m.resolveClaudeFork(sessionID, &opts, &turn)
	}
	var err error
	if send := m.relayTurnForTest; send != nil {
		err = send(sessionID, opts, turn)
	} else if send := m.relaySendForTest; send != nil {
		err = send(ctx, sessionID, spec.id, binPath, opts.Cwd, wtID, opts.Model, opts.Effort, opts.BotMode, opts.AddDirs, opts.ResumeID, msgID, prompt, paths)
	} else {
		err = m.startTurn(ctx, sessionID, spec, binPath, opts, wtID, turn)
	}
	if err != nil {
		m.mu.Lock()
		if rec.Bot != nil {
			if strings.Contains(err.Error(), "thread/resume") {
				rec.ProviderSessionID = ""
				rec.Bot.NeedsPreamble = true
			}
			rec.Bot.SkillsHash, rec.Bot.BoundProject = botPreface.previousSkillsHash, botPreface.previousProject
			if botPreface.personTurn {
				rec.Bot.Questions = botPreface.previousQuestions
			}
			if botPreface.sentPreamble {
				rec.Bot.RulesHash = ""
			}
			forgetBotMailLocked(rec.Bot, botTurnMail(ctx))
			delete(rec.Bot.TurnMail, turnID)
		}
		m.mu.Unlock()

		// A provider that died on start explains itself better than the failed write.
		if relayExited(filepath.Join(m.relayRoot, sessionID)) {
			m.finalizeExitedRelay(sessionID)
		}
		err = chatStartError(err)
		m.failTurn(sessionID, turnID, fmt.Sprintf("%s couldn't start: %s", spec.label, err.Error()))
		if opts.BotMode != "" {
			return nil, rpcError("provider_error", err.Error())
		}
	} else {
		m.mu.Lock()
		stopping := rec.Stopping && rec.AwaitingTurnEnd && rec.ActiveTurnID == turnID
		botID := botIDOf(rec)
		m.mu.Unlock()
		if stopping {
			// A stop that arrived while the provider was starting.
			_ = m.drive(ctx, sessionID, func(d agentwire.Driver) []string { return d.Interrupt() })
		}
		if botID != "" && m.server != nil {
			// A mode picked while the provider was starting found no process to tell.
			m.server.syncBotPermission(ctx, botID, sessionID)
		}
	}

	result := map[string]any{
		"clientMessageId": msgID,
		"submission": map[string]any{
			"messageId": msgID,
			"turnId":    turnID,
		},
	}
	if userItem.SendReceipt != nil {
		result["status"] = "accepted"
		result["receipt"] = map[string]any{"v": 1, "kind": "chat", "orcaSessionId": sessionID, "requestId": msgID, "delivery": "admitted_submitted", "chat": userItem.SendReceipt}
	}
	return result, nil
}

// startTurn writes the turn to the chat's running provider, or starts one.
func (m *agentSessionManager) startTurn(
	ctx context.Context, sessionID string, spec *chatAgent, binPath string,
	opts agentwire.Options, wtID string, turn agentwire.Turn,
) error {
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) != m.relayRoot {
		return errors.New("invalid relay path")
	}
	m.mu.Lock()
	ld := m.drivers[sessionID]
	m.mu.Unlock()
	if ld != nil {
		alive, sleeping := relayStatus(ctx, relayDir)
		if sleeping {
			return errors.New("its previous process is still shutting down")
		}
		ld.mu.Lock()
		stale := ld.drv.Stale(opts)
		ld.mu.Unlock()
		// A copy is made only as a process starts.
		if alive && !stale && opts.Fork == nil && !m.botToolsStale(ctx, sessionID, spec.id, relayDir) {
			return m.drive(ctx, sessionID, func(d agentwire.Driver) []string { return d.Turn(turn, opts) })
		}
	}
	m.retireRelay(ctx, sessionID, relayDir)
	return m.spawnRelay(ctx, sessionID, spec, binPath, opts, wtID, relayDir, turn)
}

// retireRelay ends a chat's provider process and clears its relay folder.
// The spool reader stops first, so the old process's exit cannot settle the
// turn a new one is about to take.
func (m *agentSessionManager) retireRelay(ctx context.Context, sessionID, relayDir string) {
	m.stopRelayTailer(sessionID)
	if _, err := os.Lstat(relayDir); err == nil {
		killRelayAndChild(ctx, relayDir)
		deadline := time.Now().Add(2 * time.Second)
		for !relayExited(relayDir) && time.Now().Before(deadline) {
			if _, err := os.Stat(orcad.RuntimeMetadataPath(relayDir)); errors.Is(err, os.ErrNotExist) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		removeRelayDir(relayDir)
	}
	m.mu.Lock()
	delete(m.drivers, sessionID)
	if rec := m.sessions[sessionID]; rec != nil {
		rec.DriverState = nil
		rec.AppliedRelayLines = 0
		rec.AppliedRelayBytes = 0
	}
	m.mu.Unlock()
}

// spawnRelay starts a detached relay worker running the agent, and hands
// its driver the handshake and the turn.
func (m *agentSessionManager) spawnRelay(
	ctx context.Context, sessionID string, spec *chatAgent, binPath string,
	opts agentwire.Options, wtID, relayDir string, turn agentwire.Turn,
) error {
	if err := orcad.EnsurePrivateDir(relayDir); err != nil {
		return err
	}
	drv := spec.newDriver()
	launch := drv.Launch(opts)

	spawnTok := "sp_" + hexHexRandom(12)
	toolTok := "tt_" + hexHexRandom(12)
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec != nil {
		if rec.ToolToken != "" {
			delete(m.toolTokens, rec.ToolToken)
		}
		rec.ToolToken = toolTok
		_ = m.saveSessionLocked(rec)
	}
	readOnly := rec != nil && rec.Bot != nil && rec.Bot.LookAround
	botID := botIDOf(rec)
	m.toolTokens[toolTok] = toolTokenEnv(rec, sessionID, wtID)
	m.mu.Unlock()
	var look *lookLaunched
	if readOnly {
		if opts.BotMode == "" {
			return errors.New("a look around runs only as a bot chat")
		}
		// A look never resumes: whatever session an agent holds is not one it may reopen.
		opts.ResumeID = ""
	}
	if opts.BotMode != "" {
		agent := spec.id
		args := launch.Args
		if agent == "claude" || agent == "codex" || agent == "omp" {
			args = relayAgentArgs(agent, opts.Model, opts.Effort, opts.BotMode, opts.AddDirs, opts.ResumeID, true, opts.Cwd)
		}
		// A bot's worker runs in a bot mode too, but is no bot: it has no tools of its own to set up.
		if botID != "" && !readOnly && m.server != nil {
			// The bot's own tools (P13), and whether its owner's reach it.
			toolSpec, tErr := m.server.botToolsLaunchSpec(ctx, botID, agent, relayDir, true)
			if tErr != nil {
				return fmt.Errorf("the bot's tools could not be set up: %w", tErr)
			}
			args = withLaunchExtra(agent, args, toolSpec.Args)
			if len(toolSpec.Env) > 0 {
				if launch.Env == nil {
					launch.Env = map[string]string{}
				}
				for k, v := range toolSpec.Env {
					launch.Env[k] = v
				}
			}
			if len(toolSpec.ACPServers) > 0 {
				opts.McpServers = toolSpec.ACPServers
			}
			m.mu.Lock()
			if r := m.sessions[sessionID]; r != nil && r.Bot != nil {
				r.Bot.ToolsHash = toolSpec.Hash
				m.saveSessionLocked(r)
			}
			m.mu.Unlock()
		}
		if agent == "omp" && !readOnly {
			extra, oErr := m.ompLaunchExtra(relayDir)
			if oErr != nil {
				return oErr
			}
			args = append(args, extra...)
		}
		if agent == "claude" {
			args = append(args, claude.ForkArgs(opts)...)
			if opts.Permission != agentwire.PermissionFullAccess && claudeTakesBypassLater(ctx, binPath) {
				args = append(args, claudeBypassLaterFlag)
			}
		}
		if readOnly {
			l, lErr := m.lookAroundLaunch(agent, binPath, opts, relayDir)
			if lErr != nil {
				return lErr
			}
			look, args = &l, l.Args
		}
		launch.Args = args
	}
	// The provider starts from what the user's terminal would give it.
	extraEnv := chatChildShellEnv(loginShellEnv.get())
	for k, v := range launch.Env {
		extraEnv[k] = v
	}
	var lookScrub []string
	if readOnly {
		lookScrub = lookAroundScrubEnv(extraEnv)
	}
	for k, v := range spawnExtraEnv(readOnly, m, opts.Cwd) {
		extraEnv[k] = v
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
		ExtraEnv:          extraEnv,
	})

	exactEnv := false
	if look != nil && look.IsolatedEnv {
		// The agent gets only the variables a look needs, and a PATH of orcad's own folder.
		childEnv = lookAroundIsolatedEnv(childEnv, look.PathDir, look.Home)
		exactEnv = true
	}
	specBytes, _ := json.Marshal(relayLaunchSpec{
		SessionID:   sessionID,
		Provider:    spec.id,
		Command:     binPath,
		Args:        launch.Args,
		Cwd:         opts.Cwd,
		Env:         childEnv,
		EnvToDelete: append(envToDelete, lookScrub...),
		EnvExact:    exactEnv,
	})
	if err := orcad.WritePrivateFileAtomic(filepath.Join(relayDir, "launch.json"), specBytes); err != nil {
		return err
	}
	if err := prepareRelayForFullDisk(relayDir); err != nil {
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
	// Detaching the relay lets it survive an update, but while we are its
	// parent we must still reap it when the provider exits.
	workerGone := make(chan struct{})
	go func() {
		_ = relayCmd.Wait()
		close(workerGone)
	}()

	// No driver and no reader are installed for a worker that never came
	// up: nothing would ever tell them it is gone.
	ready := false
	deadline := time.NewTimer(relayStartTimeout)
	defer deadline.Stop()
	for waiting := true; waiting && !ready; {
		if _, sErr := os.Stat(orcad.RuntimeMetadataPath(relayDir)); sErr == nil {
			ready = true
			break
		}
		select {
		case <-workerGone:
			waiting = false
		case <-deadline.C:
			waiting = false
		case <-time.After(25 * time.Millisecond):
		}
	}
	if !ready {
		why := "the agent process did not start in time"
		if exit, ok := readRelayExit(relayDir); ok && exit.Error != "" {
			why = exit.Error
		}
		killRelayAndChild(ctx, relayDir)
		if relayCmd.Process != nil {
			_ = relayCmd.Process.Kill()
		}
		return errors.New(why)
	}

	ld := &liveDriver{drv: drv, relayDir: relayDir}
	m.mu.Lock()
	m.drivers[sessionID] = ld
	m.mu.Unlock()
	m.startRelayTailer(context.Background(), sessionID, relayDir, 0)
	return m.drive(ctx, sessionID, func(d agentwire.Driver) []string {
		return append(d.Start(opts), d.Turn(turn, opts)...)
	})
}

func (m *agentSessionManager) ensureRelayTailer(parentCtx context.Context, sessionID, relayDir string) {
	m.startRelayTailer(parentCtx, sessionID, relayDir, 0)
}

// startRelayTailer follows a relay's spool until the relay ends. Lines
// before replayBytes are history from before this manager started: they
// rebuild state without announcing anything.
func (m *agentSessionManager) startRelayTailer(parentCtx context.Context, sessionID, relayDir string, replayBytes int64) {
	m.mu.Lock()
	if m.watchers[sessionID] != nil {
		m.mu.Unlock()
		return
	}
	tCtx, cancel := context.WithCancel(parentCtx)
	watcher := &relayWatcher{cancel: cancel, done: make(chan struct{})}
	m.watchers[sessionID] = watcher
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			if m.watchers[sessionID] == watcher {
				delete(m.watchers, sessionID)
			}
			m.mu.Unlock()
			close(watcher.done)
		}()
		spoolPath := filepath.Join(relayDir, "stdout.ndjson")
		for {
			select {
			case <-tCtx.Done():
				return
			default:
			}
			if m.followRelayOnce(tCtx, sessionID, relayDir, spoolPath, replayBytes) {
				return
			}
			select {
			case <-tCtx.Done():
				return
			case <-time.After(relayPollDelay(relayDir)):
			}
		}
	}()
}

// relayPollDelay is the pause between two looks at a relay's output. Lines it holds in memory take
// a call each time, so those are asked for less often.
func relayPollDelay(relayDir string) time.Duration {
	if relayHoldsLines(relayDir) {
		return 250 * time.Millisecond
	}
	return 25 * time.Millisecond
}

// followRelayOnce applies what the relay wrote since the last look and settles the chat once the
// relay ended, which it reports. During an update it leaves both to the next gorcad.
func (m *agentSessionManager) followRelayOnce(ctx context.Context, sessionID, relayDir, spoolPath string, replayBytes int64) (ended bool) {
	m.relayGate.RLock()
	defer m.relayGate.RUnlock()
	m.mu.Lock()
	updating := m.updating
	m.mu.Unlock()
	if updating {
		return false
	}
	m.drainRelaySpoolOnce(sessionID, spoolPath, replayBytes)
	return relayExited(relayDir) && m.tryFinalizeRelayFromTailer(ctx, sessionID, spoolPath, replayBytes)
}

// Finalize only outside turn admission. The old relay can exit after a new
// turn is recorded but before startTurn retires it; that exit must not settle
// the new turn. Never block on the lock: retirement waits for this tailer.
func (m *agentSessionManager) tryFinalizeRelayFromTailer(ctx context.Context, sessionID, spoolPath string, replayBytes int64) bool {
	turnMu := m.sessionTurnMutex(sessionID)
	if !turnMu.TryLock() {
		return false
	}
	defer turnMu.Unlock()
	if ctx.Err() == nil {
		m.drainRelaySpoolOnce(sessionID, spoolPath, replayBytes)
		m.finalizeExitedRelay(sessionID)
	}
	return true
}

// stopRelayTailer stops the chat's spool reader and waits for it.
func (m *agentSessionManager) stopRelayTailer(sessionID string) {
	m.mu.Lock()
	watcher := m.watchers[sessionID]
	delete(m.watchers, sessionID)
	m.mu.Unlock()
	if watcher != nil {
		watcher.cancel()
		<-watcher.done
	}
}

// drainRelaySpoolOnce applies the lines a relay wrote since the last look: those in its file, then
// those it holds in memory because the file could not take them.
func (m *agentSessionManager) drainRelaySpoolOnce(sessionID, spoolPath string, replayBytes int64) {
	offset, ok := m.appliedRelayBytes(sessionID)
	if !ok {
		return
	}
	if f, err := os.Open(spoolPath); err == nil {
		if st, sErr := f.Stat(); sErr == nil && st.Size() > offset {
			if _, sErr = f.Seek(offset, io.SeekStart); sErr == nil {
				offset = m.applyRelayLines(sessionID, f, offset, replayBytes)
			}
		}
		_ = f.Close()
	}

	relayDir := filepath.Dir(spoolPath)
	if !relayHoldsLines(relayDir) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
	defer cancel()
	cli, err := orcarpc.ConnectLocal(ctx, relayDir)
	if err != nil {
		return
	}
	defer cli.Close()
	m.applyRelayLines(sessionID, &relayHeldReader{ctx: context.Background(), cli: cli, offset: offset}, offset, replayBytes)
}

func (m *agentSessionManager) appliedRelayBytes(sessionID string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sessionID]
	if rec == nil {
		return 0, false
	}
	return rec.AppliedRelayBytes, true
}

// applyRelayLines applies the whole lines of r, which starts at offset of the relay's output, and
// returns the offset after them.
func (m *agentSessionManager) applyRelayLines(sessionID string, r io.Reader, offset, replayBytes int64) int64 {
	rd := bufio.NewReaderSize(r, 64*1024)
	for {
		rawLine, rErr := rd.ReadBytes('\n')
		if len(rawLine) == 0 || rawLine[len(rawLine)-1] != '\n' {
			return offset
		}
		live := offset >= replayBytes
		offset += int64(len(rawLine))
		m.applyRelayLine(sessionID, bytes.TrimSpace(rawLine), offset, live)
		if rErr != nil {
			return offset
		}
	}
}

// applyRelayLine gives one provider line to the chat's driver, writes the
// driver's replies and stores what the line changed, together with the
// spool offset and the driver's state so a restart resumes from all three.
func (m *agentSessionManager) applyRelayLine(sessionID string, line []byte, endOffset int64, live bool) {
	m.mu.Lock()
	ld := m.drivers[sessionID]
	m.mu.Unlock()
	var events []agentwire.Event
	var state []byte
	var writeErr error
	held := ld != nil && len(line) > 0
	if held {
		// Held until the state is stored below, so a concurrent drive
		// cannot have its newer state overwritten by this older one.
		ld.mu.Lock()
		var out []string
		events, out = ld.drv.Apply(line)
		for _, ev := range events {
			if ev.Kind == agentwire.BackgroundStarted && live {
				m.beginBotBackgroundTurn(sessionID)
			}
		}
		state, _ = ld.drv.State()
		if len(out) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
			writeErr = writeRelayFrames(ctx, ld.relayDir, out)
			cancel()
		}
	}

	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || endOffset <= rec.AppliedRelayBytes {
		m.mu.Unlock()
		if held {
			ld.mu.Unlock()
		}
		return
	}
	rec.AppliedRelayLines++
	rec.AppliedRelayBytes = endOffset
	if state != nil && m.drivers[sessionID] == ld {
		rec.DriverState = state
	}
	fx := m.reduceEventsLocked(rec, events, live)
	if held && m.drivers[sessionID] == ld && m.noteTurnModeLocked(rec, ld.drv) {
		m.markStateDirtyLocked(sessionID)
		fx.changed, fx.urgent = true, true
	}
	if writeErr != nil && rec.AwaitingTurnEnd {
		// The provider waits for a frame it never got; its turn cannot end.
		label := rec.Agent
		if spec := chatAgentFor(rec.Agent); spec != nil {
			label = spec.label
		}
		m.finishTurnLocked(rec, agentwire.Failed, fmt.Sprintf("GOrca lost contact with %s: %s", label, writeErr.Error()), nil, live, &fx)
		fx.retire = true
	}
	m.settleLocked(rec, fx)
	m.mu.Unlock()
	if held {
		// Released before the effects, which may call the driver again.
		ld.mu.Unlock()
	}
	m.afterReduce(rec, fx)
}

// reduceEffects is what applying driver events asks of the manager once the
// rows are stored.
type reduceEffects struct {
	botPrompts []string
	changed    bool
	// urgent publishes and saves now; otherwise both are batched.
	urgent        bool
	statusChanged bool
	tabsChanged   bool
	// notify is the attention state to announce: "waiting" or "done".
	notify     string
	nextQueued *queuedUserMessage
	// dismiss are provider requests nobody can answer, to be declined.
	dismiss []string
	// retire ends the provider process, which can no longer be talked to.
	retire bool
	// lookViolation: a look around's tool ran without orcad's allow; the look ends.
	lookViolation string
}

// rowByID finds a row from the end, where live rows are.
func rowByID(rec *persistedAgentSession, id string) *agentRenderItem {
	for i := len(rec.Items) - 1; i >= 0; i-- {
		if rec.Items[i].ID == id {
			return rec.Items[i]
		}
	}
	return nil
}

// storedToolOutput bounds the output a chat keeps for one tool call.
func storedToolOutput(output string) string {
	if len(output) <= toolOutputStoreLimit {
		return output
	}
	return clipUTF8(output, toolOutputStoreLimit) + "\n… output truncated"
}

// reduceEventsLocked stores what a provider's events mean as rows of the
// running turn.
func (m *agentSessionManager) reduceEventsLocked(rec *persistedAgentSession, events []agentwire.Event, live bool) reduceEffects {
	var fx reduceEffects
	now := time.Now().UnixMilli()
	sid := rec.SessionID
	touch := func(it *agentRenderItem) {
		it.ObservedAt = now
		m.markDirtyLocked(sid, it.ID)
		fx.changed = true
	}
	for _, ev := range events {
		switch ev.Kind {
		case agentwire.ContextCompacted:
			if rec.Bot != nil {
				rec.Bot.NeedsPreamble = true
				fx.urgent = true
			}
		case agentwire.SessionBound:
			if ev.ProviderSessionID != "" && rec.ProviderSessionID != ev.ProviderSessionID {
				rec.ProviderSessionID = ev.ProviderSessionID
				fx.urgent = true
			}
			if ev.ProviderSessionID != "" && acceptHandoffLocked(rec) {
				m.settleNativeForkLocked(rec) // the copy, or the excerpt, reached the agent
				fx.urgent = true
			}

		case agentwire.SessionLost:
			if rec.Bot != nil {
				rec.Bot.NeedsPreamble = true
			}
			rec.ProviderSessionID = ""
			m.settleNativeForkLocked(rec) // the next turn carries the excerpt
			fx.urgent = true

		case agentwire.ForkFailed:
			// The agent started a new conversation and the turn carried the excerpt instead.
			m.settleNativeForkLocked(rec)
			fx.urgent = true

		case agentwire.TurnBound:
			if it := rowByID(rec, rec.ActiveTurnID); it != nil && it.Kind == rowTurn && ev.ProviderTurnID != "" && it.ProviderTurnID != ev.ProviderTurnID {
				it.ProviderTurnID, it.ProviderThreadID = ev.ProviderTurnID, rec.ProviderSessionID
				m.markStateDirtyLocked(sid)
			}

		case agentwire.TextDelta:
			if ev.Text == "" || ev.ItemID == "" || !rec.AwaitingTurnEnd {
				continue
			}
			it := rowByID(rec, ev.ItemID)
			if it == nil {
				kind := rowAssistant
				if ev.Channel == agentwire.ChannelReasoning {
					kind = rowReasoning
				}
				it = &agentRenderItem{ID: ev.ItemID, TurnID: rec.ActiveTurnID, Kind: kind, StartedAt: now}
				rec.Items = append(rec.Items, it)
				// A new row shows at once; its growth is batched.
				fx.urgent = true
			}
			it.Text += ev.Text
			it.Streaming = true
			it.CompletedAt = 0
			touch(it)

		case agentwire.ItemUpsert:
			if ev.Item == nil || ev.Item.ID == "" {
				continue
			}
			if m.upsertRowLocked(rec, ev.Item, now, touch) {
				fx.urgent = true
			}
			if why := lookToolViolationLocked(rec, ev.Item); why != "" && fx.lookViolation == "" {
				fx.lookViolation = why
			}

		case agentwire.PromptOpened:
			p := ev.Prompt
			if p == nil || p.RequestID == "" {
				continue
			}
			if !rec.AwaitingTurnEnd || rec.Stopping {
				// Asked outside a turn or of a turn being stopped: nobody is
				// there to answer.
				fx.dismiss = append(fx.dismiss, p.RequestID)
				continue
			}
			itemID := "prompt_" + p.RequestID
			if rec.PendingPrompts[itemID] != nil {
				continue
			}
			it := &agentRenderItem{
				ID: itemID, TurnID: rec.ActiveTurnID, Kind: rowApproval, Title: p.Title, Detail: p.Detail,
				ToolName: p.ToolName, RequestID: p.RequestID, Revision: 1,
			}
			for _, o := range p.Options {
				it.Choices = append(it.Choices, agentPromptOption{ID: o.ID, Label: o.Label, Intent: string(o.Intent)})
			}
			if p.Kind == agentwire.PromptQuestion {
				it.Kind = rowQuestion
				for _, q := range p.Questions {
					ask := agentPromptQuestion{
						ID: q.ID, Header: q.Header, Text: q.Text, Multi: q.Multi,
						FreeText: q.FreeText, Multiline: q.Multiline, Initial: q.Initial,
					}
					for _, o := range q.Options {
						ask.Options = append(ask.Options, agentPromptOption{ID: o.ID, Label: o.Label, Description: o.Description})
					}
					it.Asks = append(it.Asks, ask)
				}
			}
			rec.Items = append(rec.Items, it)
			if rec.Bot != nil {
				// Also one asked while no gorcad ran: it still needs its answer or its timeout.
				fx.botPrompts = append(fx.botPrompts, itemID)
			}
			rec.PendingPrompts[itemID] = &pendingPromptState{ItemID: itemID, Kind: it.Kind, RequestID: p.RequestID, Revision: 1}
			if rec.Bot != nil && rec.Bot.LookAround {
				pr := rec.PendingPrompts[itemID]
				pr.Provider = rec.Agent
				pr.ToolName = p.ToolName
				pr.ToolCallID = p.ToolCallID
				pr.InputOK = json.Unmarshal(p.Input, &pr.OriginalInput) == nil && pr.OriginalInput != nil
			}
			touch(it)
			fx.urgent = true
			fx.statusChanged = true
			if live {
				fx.notify = "waiting"
			}

		case agentwire.PromptClosed:
			for _, pp := range rec.PendingPrompts {
				if pp.RequestID != ev.RequestID || pp.Resolved {
					continue
				}
				pp.Resolved = true
				if it := rowByID(rec, pp.ItemID); it != nil && it.Resolution == "" {
					it.Resolution = "cancelled"
					it.Revision++
					pp.Revision = it.Revision
					touch(it)
				}
				fx.urgent = true
				fx.statusChanged = true
			}

		case agentwire.TurnEnded:
			if rec.Bot != nil && rec.AwaitingTurnEnd && ev.Text != "" && latestAssistantTurnTextLocked(rec, rec.ActiveTurnID) == "" {
				item := &agentRenderItem{ID: "asst_" + rec.ActiveTurnID, TurnID: rec.ActiveTurnID, Kind: rowAssistant, Text: ev.Text}
				rec.Items = append(rec.Items, item)
				touch(item)
			}
			if !rec.AwaitingTurnEnd {
				continue
			}
			outcome := ev.Outcome
			if outcome != agentwire.Failed {
				// The provider ran the turn, so it has what the turn carried.
				acceptHandoffLocked(rec)
			}
			if rec.Stopping && outcome == agentwire.Failed {
				// A provider that errors out of a stop was stopped.
				outcome = agentwire.Cancelled
			}
			m.finishTurnLocked(rec, outcome, ev.Error, ev.Usage, live, &fx)

		case agentwire.CatalogChanged:
			if ev.Catalog != nil {
				rec.Catalog = ev.Catalog
				m.catalogs.noteLive(rec.Agent, *ev.Catalog)
				fx.changed = true
			}

		case agentwire.ContextUsageChanged:
			if noteContextUsageLocked(rec, ev.Context, now) {
				m.markStateDirtyLocked(sid)
				fx.changed = true
			}

		case agentwire.TitleChanged:
			if title := strings.TrimSpace(ev.Text); title != "" && rec.TitleFrom != "user" && rec.Title != title {
				rec.Title, rec.TitleFrom = title, "provider"
				fx.tabsChanged = true
				fx.statusChanged = true
				fx.changed = true
			}
		}
	}
	return fx
}

// upsertRowLocked stores a driver's row. It reports whether the change
// should reach readers at once: a new row, or one that changed state.
func (m *agentSessionManager) upsertRowLocked(rec *persistedAgentSession, item *agentwire.Item, now int64, touch func(*agentRenderItem)) bool {
	it := rowByID(rec, item.ID)
	isNew := it == nil
	if isNew {
		if !rec.AwaitingTurnEnd {
			return false
		}
		it = &agentRenderItem{ID: item.ID, TurnID: rec.ActiveTurnID, StartedAt: now}
		rec.Items = append(rec.Items, it)
	}
	it.ParentID = item.ParentID
	prevStatus := it.ToolStatus
	wasStreaming := it.Streaming
	switch item.Kind {
	case agentwire.ItemAssistant, agentwire.ItemReasoning:
		it.Kind = rowAssistant
		if item.Kind == agentwire.ItemReasoning {
			it.Kind = rowReasoning
		}
		it.Text = item.Text
		it.Streaming = item.Streaming
		if !item.Streaming && it.CompletedAt == 0 {
			it.CompletedAt = now
		}
	case agentwire.ItemTool:
		it.Kind = rowTool
		if tool := item.Tool; tool != nil {
			it.ToolName = tool.Name
			it.ToolStatus = string(tool.Status)
			if len(tool.Input) > 0 {
				it.ToolInput = string(tool.Input)
			}
			it.ToolOutput = storedToolOutput(tool.Output)
			it.ExitCode = tool.ExitCode
			for n, d := range tool.Diffs {
				m.upsertDiffRowLocked(rec, it, n, d, now, touch)
			}
		}
	case agentwire.ItemPlan:
		it.Kind = rowPlan
		it.Plan = it.Plan[:0]
		for _, entry := range item.Plan {
			it.Plan = append(it.Plan, agentPlanEntry{Text: entry.Text, Status: string(entry.Status)})
		}
	default:
		it.Kind = rowNotice
		it.Text = item.Text
		it.Tone = string(item.Tone)
	}
	touch(it)
	return isNew || prevStatus != it.ToolStatus || wasStreaming != it.Streaming
}

// upsertDiffRowLocked stores one file a tool changed as the diff row beside
// the tool's.
func (m *agentSessionManager) upsertDiffRowLocked(rec *persistedAgentSession, tool *agentRenderItem, n int, d agentwire.Diff, now int64, touch func(*agentRenderItem)) {
	patch := d.Patch
	if patch == "" {
		patch = linediff.Unified(d.Path, d.Old, d.New)
	}
	if patch == "" {
		return
	}
	id := fmt.Sprintf("%s#diff%d", tool.ID, n)
	it := rowByID(rec, id)
	if it == nil {
		it = &agentRenderItem{ID: id, TurnID: tool.TurnID, Kind: rowDiff, ParentID: tool.ID, StartedAt: now}
		rec.Items = append(rec.Items, it)
	} else if it.Path == d.Path && it.Patch == patch {
		return
	}
	it.Path = d.Path
	it.Patch = storedToolOutput(patch)
	touch(it)
}

// appendNoticeLocked adds a line about the turn to the timeline.
func (m *agentSessionManager) appendNoticeLocked(rec *persistedAgentSession, turnID, tone, text string, now int64) *agentRenderItem {
	it := &agentRenderItem{
		ID: "notice_" + hexHexRandom(8), TurnID: turnID, Kind: rowNotice, Tone: tone, Text: text,
		StartedAt: now, ObservedAt: now,
	}
	rec.Items = append(rec.Items, it)
	m.markDirtyLocked(rec.SessionID, it.ID)
	return it
}

// finishTurnLocked settles the running turn: its rows stop growing, its
// open prompts are withdrawn, a failure is written into the timeline, and
// the next waiting message, if any, is taken off the queue.
func (m *agentSessionManager) finishTurnLocked(
	rec *persistedAgentSession, outcome agentwire.Outcome, errText string, usage *agentwire.Usage, live bool, fx *reduceEffects,
) {
	now := time.Now().UnixMilli()
	sid := rec.SessionID
	turnID := rec.ActiveTurnID
	errText = strings.TrimSpace(errText)
	alreadyToldWhy := false
	wasStopping := rec.Stopping
	if nf := rec.NativeFork; nf != nil && nf.Tried {
		// The turn that asked for the copy is over; a later one carries the excerpt.
		m.settleNativeForkLocked(rec)
	}
	for i := len(rec.Items) - 1; i >= 0; i-- {
		it := rec.Items[i]
		if it.TurnID != turnID {
			continue
		}
		// A provider may close its assistant item before the turn. Only now can
		// a quiet result become a direct-chat notice rather than a hidden row.
		changed := rec.Bot != nil && it.Kind == rowAssistant && isQuietBotReply(it.Text)
		if it.Streaming {
			it.Streaming = false
			it.CompletedAt = now
			changed = true
		}
		if it.Kind == rowTool && it.ToolStatus == "running" {
			it.ToolStatus = "completed"
			if outcome != agentwire.Completed {
				it.ToolStatus = "failed"
			}
			changed = true
		}
		if it.Kind == rowNotice && it.Tone == "error" && it.Text == errText {
			alreadyToldWhy = true
		}
		if changed {
			it.ObservedAt = now
			m.markDirtyLocked(sid, it.ID)
		}
	}
	for _, pp := range rec.PendingPrompts {
		if pp.Resolved {
			continue
		}
		pp.Resolved = true
		if it := rowByID(rec, pp.ItemID); it != nil && it.Resolution == "" {
			it.Resolution = "cancelled"
			it.Revision++
			pp.Revision = it.Revision
			it.ObservedAt = now
			m.markDirtyLocked(sid, it.ID)
		}
	}

	receipt := agentTurnCompletionReceipt{TurnID: turnID, Status: "completed", FinishedAt: now}
	turnOutcome := "success"
	switch outcome {
	case agentwire.Failed:
		if errText == "" {
			errText = "The turn failed."
		}
		if !alreadyToldWhy {
			m.appendNoticeLocked(rec, turnID, "error", errText, now)
		}
		rec.LastTurnError = errText
		receipt.Status, receipt.Error = "failed", errText
		turnOutcome = "failure"
	case agentwire.Cancelled:
		receipt.Status, receipt.Error = "cancelled", "Cancelled"
		turnOutcome = "cancellation"
	}
	if usage != nil {
		rec.LastTurnUsage = turnUsage(rec, usage, now)
	}
	receipt.ExitCode = rec.LastTurnExitCode
	receipt.ReplyText = latestAssistantTurnTextLocked(rec, turnID)
	receipt.Usage = rec.LastTurnUsage
	recordTurnReceiptLocked(rec, receipt)

	if turn := rowByID(rec, turnID); turn != nil && turn.Kind == rowTurn {
		turn.Outcome = turnOutcome
		turn.CompletedAt = now
		turn.ObservedAt = now
		m.markDirtyLocked(sid, turn.ID)
	}
	rec.Status = "idle"
	rec.AwaitingTurnEnd = false
	rec.Stopping = false
	if rec.Bot != nil {
		rec.Bot.Stopping = false
	}
	// The messages behind the turn of a chat that cannot be saved wait until it can (watchUnsaved).
	if len(rec.QueuedMessages) > 0 && !m.chatUnsavedLocked(sid) {
		q := takeQueuedTurnLocked(rec)
		fx.nextQueued = &q
		m.markQueueDirtyLocked(sid)
	}
	fx.changed = true
	fx.urgent = true
	fx.statusChanged = true
	// A turn the user stopped needs no announcement, however it ended.
	if live && outcome == agentwire.Completed && !wasStopping && (rec.Bot == nil || !isQuietBotReply(receipt.ReplyText)) {
		fx.notify = "done"
	}
}

// turnUsage records what a turn consumed in the form automation runs report.
func turnUsage(rec *persistedAgentSession, usage *agentwire.Usage, now int64) *AutomationRunUsage {
	provider := rec.Agent
	attribution := "provider_session_time_window"
	out := &AutomationRunUsage{
		Status:                "known",
		Provider:              &provider,
		InputTokens:           usage.InputTokens,
		OutputTokens:          usage.OutputTokens,
		CacheReadTokens:       usage.CacheReadTokens,
		CacheWriteTokens:      usage.CacheWriteTokens,
		ReasoningOutputTokens: usage.ReasoningTokens,
		TotalTokens:           usage.TotalTokens,
		EstimatedCostUSD:      usage.CostUSD,
		Attribution:           &attribution,
		CollectedAt:           now,
	}
	if model := strings.TrimSpace(rec.Options["model"]); model != "" {
		out.Model = &model
	}
	if rec.ProviderSessionID != "" {
		id := rec.ProviderSessionID
		out.ProviderSessionID = &id
	}
	if usage.CostUSD != nil {
		source := "api_equivalent"
		out.EstimatedCostSource = &source
	}
	if out.TotalTokens == nil {
		var sum int64
		known := false
		for _, part := range []*int64{usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, usage.CacheWriteTokens} {
			if part != nil {
				sum += *part
				known = true
			}
		}
		if known {
			out.TotalTokens = &sum
		}
	}
	return out
}

// settleLocked stores and publishes what a reduction changed.
func (m *agentSessionManager) settleLocked(rec *persistedAgentSession, fx reduceEffects) {
	sid := rec.SessionID
	if fx.changed {
		rec.Sequence++
		rec.UpdatedAt = time.Now().UnixMilli()
	}
	if fx.urgent {
		m.publishLocked(sid)
		if tm := m.dirtyTimers[sid]; tm != nil {
			tm.Stop()
			delete(m.dirtyTimers, sid)
		}
		delete(m.dirtySessions, sid)
		_ = m.saveSessionLocked(rec)
		return
	}
	if fx.changed {
		m.publishSoonLocked(sid)
	}
	m.scheduleDirtySaveLocked(sid)
}

// afterReduce runs what a reduction asked for that must not hold the lock.
func (m *agentSessionManager) afterReduce(rec *persistedAgentSession, fx reduceEffects) {
	sid := rec.SessionID
	if fx.lookViolation != "" {
		m.endLookForViolation(sid, fx.lookViolation)
	}
	for _, id := range fx.botPrompts {
		m.onBotPromptOpened(sid, id)
		m.onWorkerPromptOpened(sid, id)
	}
	if fx.statusChanged {
		m.clearWorkerPromptBlocked(sid)
	}
	switch fx.notify {
	case "done":
		if !m.botWantsDoneNotification(sid) {
			fx.notify = ""
		}
	case "waiting":
		if !m.botWantsPermissionNotification(sid) {
			fx.notify = ""
		}
	case "error":
		if !m.botWantsFailureNotification(sid) {
			fx.notify = ""
		}
	}
	if fx.statusChanged {
		m.broadcastStatusUpdate(sid)
	}
	if fx.notify != "" || fx.tabsChanged {
		m.mu.Lock()
		workspaceID, workspaceRemoved := rec.WorktreeID, rec.WorkspaceRemoved
		m.mu.Unlock()
		if !workspaceRemoved {
			if fx.notify != "" {
				m.emitStructuredAgentNotification(workspaceID, sid, fx.notify)
			}
			if fx.tabsChanged && m.server != nil {
				m.server.broadcastSessionTabsUpdated(workspaceID)
			}
		}
	}
	for _, requestID := range fx.dismiss {
		ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
		_ = m.drive(ctx, sid, func(d agentwire.Driver) []string {
			return d.Answer(agentwire.Answer{RequestID: requestID, Cancelled: true})
		})
		cancel()
	}
	if relayDir := filepath.Join(m.relayRoot, sid); fx.retire && filepath.Dir(relayDir) == m.relayRoot {
		// Its reader sees the exit and settles what is left.
		ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
		killRelayAndChild(ctx, relayDir)
		cancel()
	}
	if fx.nextQueued != nil {
		m.dispatchNextQueuedTurnAsync(sid, *fx.nextQueued)
	}
}

// failTurn ends the turn as failed, when it is still the running one.
func (m *agentSessionManager) failTurn(sessionID, turnID, reason string) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || !rec.AwaitingTurnEnd || rec.ActiveTurnID != turnID {
		m.mu.Unlock()
		return
	}
	var fx reduceEffects
	outcome := agentwire.Failed
	if rec.Stopping {
		outcome = agentwire.Cancelled
	}
	m.finishTurnLocked(rec, outcome, reason, nil, true, &fx)
	m.settleLocked(rec, fx)
	m.mu.Unlock()
	m.afterReduce(rec, fx)
}

// noteChatLocked writes a line into the chat outside any turn and shows it.
func (m *agentSessionManager) noteChatLocked(rec *persistedAgentSession, tone, text string) {
	now := time.Now().UnixMilli()
	m.appendNoticeLocked(rec, "", tone, text, now)
	rec.Sequence++
	rec.UpdatedAt = now
	m.publishLocked(rec.SessionID)
	_ = m.saveSessionLocked(rec)
}

// Caller holds m.mu and has checked that a message is waiting.
func takeQueuedTurnLocked(rec *persistedAgentSession) queuedUserMessage {
	q := rec.QueuedMessages[0]
	rec.QueuedMessages = rec.QueuedMessages[1:]
	rec.queuedDispatches++
	if rec.Bot != nil {
		rec.Bot.Dispatching = &q
	}
	q.session = rec
	return q
}

// dispatchNextQueuedTurnAsync starts the turn of a message that waited for
// the previous turn to end.
func (m *agentSessionManager) dispatchNextQueuedTurnAsync(sessionID string, q queuedUserMessage) {
	go func() {
		body := turnBody(q.Text, q.Paths)
		m.mu.Lock()
		// The picks a waiting message was sent with apply from its own turn.
		if m.sessions[sessionID] == q.session {
			for key, value := range q.Options {
				setSessionOption(q.session, key, value)
			}
		}
		m.mu.Unlock()
		ctx := context.Background()
		if q.Unattended {
			ctx = withBotTurnUnattended(ctx)
		}
		if len(q.MailIDs) > 0 {
			ctx = withBotTurnMail(ctx, q.MailIDs)
		}
		if q.MailExempt {
			ctx = withBotTurnMailExempt(ctx)
		}
		if q.From != nil {
			ctx = withBotTurnMailSource(ctx, q.From)
		}
		if q.Automation {
			ctx = withBotTurnAutomation(ctx)
			if q.AutomationRun != nil {
				ctx = withBotTurnRun(ctx, q.AutomationRun)
			}
		}
		if q.TookOver != nil {
			ctx = withBotTurnTakeOver(ctx, q.TookOver)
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
		if q.Kickoff {
			ctx = withBotTurnKickoff(ctx)
		}
		if q.CardAnswer {
			ctx = withBotCardAnswer(ctx)
		}
		if q.Owner {
			ctx = withOwnerMessage(ctx)
		}
		_, rpcErr := m.submitTurn(ctx, sessionID, body, q.MessageID)
		// A full disk keeps the message waiting: it runs once the chat can be saved.
		noRoom := rpcErr != nil && rpcErr.Code == diskFullCode
		if rpcErr != nil && !noRoom && len(q.MailIDs) > 0 && m.server != nil {
			m.server.botMailNotDelivered(sessionID, q.MailIDs)
		}

		var next *queuedUserMessage
		m.mu.Lock()
		rec := q.session
		rec.queuedDispatches--
		if m.sessions[sessionID] == rec && !sessionWorking(rec) {
			// A turn that already ended published itself while this handoff
			// still counted as work: tell readers the chat is at rest.
			m.markQueueDirtyLocked(sessionID)
			m.publishLocked(sessionID)
		}
		if rpcErr != nil && m.sessions[sessionID] == rec {
			if rec.Bot != nil && rec.Bot.Dispatching != nil && rec.Bot.Dispatching.MessageID == q.MessageID {
				rec.Bot.Dispatching = nil
			}
			if noRoom {
				rec.QueuedMessages = append([]queuedUserMessage{q}, rec.QueuedMessages...)
				if !m.chatUnsavedLocked(sessionID) {
					next = m.takeHeldQueueLocked(rec) // it was saved meanwhile
				}
				m.markQueueDirtyLocked(sessionID)
				m.publishLocked(sessionID)
				_ = m.saveSessionLocked(rec)
				m.mu.Unlock()
				if next != nil {
					m.dispatchNextQueuedTurnAsync(sessionID, *next)
				}
				return
			}
			// No turn was recorded, so no turn end will take the next
			// waiting message: say why this one was dropped and move on.
			if q.AutomationRun == nil || !m.noteRunNotStartedLocked(rec, q.AutomationRun, q.Text, rpcErr.Message) {
				m.noteChatLocked(rec, "error", rpcErr.Message)
			}
			if !rec.AwaitingTurnEnd && rec.queuedDispatches == 0 && len(rec.QueuedMessages) > 0 {
				head := takeQueuedTurnLocked(rec)
				next = &head
				m.markQueueDirtyLocked(sessionID)
				m.publishLocked(sessionID)
			}
			_ = m.saveSessionLocked(rec)
		}
		m.mu.Unlock()
		if next != nil {
			m.dispatchNextQueuedTurnAsync(sessionID, *next)
		}
	}()
}

// stderrTail reads the end of a provider's stderr, with secrets redacted.
func stderrTail(relayDir string) string {
	f, err := os.Open(filepath.Join(relayDir, "stderr.log"))
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, sErr := f.Stat(); sErr == nil && st.Size() > stderrTailBytes {
		_, _ = f.Seek(-stderrTailBytes, io.SeekEnd)
	}
	raw, _ := io.ReadAll(io.LimitReader(f, stderrTailBytes))
	return cleanProviderError(string(raw))
}

func cleanProviderError(text string) string {
	// Strip terminal formatting before redaction so color codes cannot split a secret.
	plain := ansiEscapePattern.ReplaceAllString(strings.ToValidUTF8(text, ""), "")
	return strings.TrimSpace(orcarpc.RedactSecrets(plain))
}

// finalizeExitedRelay settles a chat whose provider process ended: the
// driver says what the exit means for an unfinished turn, and a turn it
// leaves open fails with the provider's last words.
func (m *agentSessionManager) finalizeExitedRelay(sessionID string) {
	var exitRec relayExitRecord
	relayDir := filepath.Join(m.relayRoot, sessionID)
	tail := ""
	if filepath.Dir(relayDir) == m.relayRoot {
		exitRec, _ = readRelayExit(relayDir)
		tail = stderrTail(relayDir)
	}

	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil && rec.Bot != nil {
		if exitRec.FinishedAt > 0 && exitRec.FinishedAt < rec.Bot.TurnStartedAt {
			m.mu.Unlock()
			return
		}
		delete(m.toolTokens, rec.ToolToken)
		rec.ToolToken = ""
		_ = m.saveSessionLocked(rec)
	}
	ld := m.drivers[sessionID]
	delete(m.drivers, sessionID)
	m.mu.Unlock()
	var events []agentwire.Event
	if ld != nil {
		ld.mu.Lock()
		events = ld.drv.Exited(firstNonempty(exitRec.Error, tail))
		ld.mu.Unlock()
	}
	if tail == "" && exitRec.Error == "" {
		// The provider left no words: its exit code is all there is to go on.
		for i := range events {
			if events[i].Kind == agentwire.TurnEnded && events[i].Outcome == agentwire.Failed && events[i].Error != "" {
				events[i].Error = fmt.Sprintf("%s (exit code %d).", strings.TrimSuffix(events[i].Error, "."), exitRec.ExitCode)
			}
		}
	}

	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		return
	}
	rec.DriverState = nil
	if rec.AwaitingTurnEnd {
		rec.LastTurnExitCode = exitRec.ExitCode
	}
	fx := m.reduceEventsLocked(rec, events, true)
	if rec.AwaitingTurnEnd {
		label := rec.Agent
		if spec := chatAgentFor(rec.Agent); spec != nil {
			label = spec.label
		}
		reason := fmt.Sprintf("%s exited before the turn finished (exit code %d).", label, exitRec.ExitCode)
		if why := firstNonempty(exitRec.Error, lastLines(tail, 6)); why != "" {
			reason = fmt.Sprintf("%s exited before the turn finished: %s", label, why)
		}
		outcome := agentwire.Failed
		if rec.Stopping {
			outcome = agentwire.Cancelled
		}
		m.finishTurnLocked(rec, outcome, reason, nil, true, &fx)
	}
	// Rows of a turn that ended before the exit can still read as live.
	for _, it := range rec.Items {
		if it.Streaming {
			it.Streaming = false
			it.CompletedAt = time.Now().UnixMilli()
			m.markDirtyLocked(sessionID, it.ID)
			fx.changed, fx.urgent = true, true
		}
	}
	if rec.Status == "running" {
		rec.Status = "idle"
		fx.changed, fx.urgent, fx.statusChanged = true, true, true
	}
	m.settleLocked(rec, fx)
	m.mu.Unlock()
	m.afterReduce(rec, fx)
}

// lastLines keeps the last n non-empty lines of text.
func lastLines(text string, n int) string {
	var kept []string
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0 && len(kept) < n; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			kept = append([]string{line}, kept...)
		}
	}
	return strings.Join(kept, "\n")
}

func latestAssistantTurnTextLocked(rec *persistedAgentSession, turnID string) string {
	if rec == nil {
		return ""
	}
	for i := len(rec.Items) - 1; i >= 0; i-- {
		it := rec.Items[i]
		if it != nil && it.Kind == rowAssistant && !it.BotReply && it.ParentID == "" && (turnID == "" || it.TurnID == turnID) {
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
	if rec.WorkerDispatchID != "" {
		notifyWorkerTurnEnded(rec.SessionID, receipt)
	}
}

// cancelTurn asks the chat's agent to stop its running turn. The turn ends
// when the provider confirms; one that does not within cancelGrace loses
// its process.
func (m *agentSessionManager) cancelTurn(ctx context.Context, sessionID string) (turnID string, cancelled bool) {
	return m.stopTurn(ctx, sessionID, "", false)
}

// stopTurn is cancelTurn for the turn named only, when only is set. keepQueue leaves the messages
// waiting behind the turn to run after it.
func (m *agentSessionManager) stopTurn(ctx context.Context, sessionID, only string, keepQueue bool) (turnID string, cancelled bool) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || !rec.AwaitingTurnEnd || (only != "" && rec.ActiveTurnID != only) {
		m.mu.Unlock()
		return "", false
	}
	turnID = rec.ActiveTurnID
	rec.Stopping = true
	var discarded []queuedUserMessage
	if rec.Bot != nil && !keepQueue {
		discarded = rec.QueuedMessages
	}
	if len(rec.QueuedMessages) > 0 && !keepQueue {
		rec.QueuedMessages = nil
		m.markQueueDirtyLocked(sessionID)
	}
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	m.publishLocked(sessionID)
	_ = m.saveSessionLocked(rec)
	m.mu.Unlock()
	for _, q := range discarded {
		if len(q.MailIDs) > 0 {
			m.server.settleBotMail(sessionID, q.MailIDs, "cancelled", "", false)
		}
	}

	_ = m.drive(ctx, sessionID, func(d agentwire.Driver) []string {
		// Checked under the driver's lock, which a later turn's frames
		// also wait for: the stop cannot land on a turn that came after.
		if !m.turnStopping(sessionID, turnID) {
			return nil
		}
		return d.Interrupt()
	})
	time.AfterFunc(cancelGrace, func() { m.forceEndTurn(sessionID, turnID) })
	m.broadcastStatusUpdate(sessionID)
	return turnID, true
}

// turnStopping reports whether turnID is still the chat's running turn and
// was asked to stop.
func (m *agentSessionManager) turnStopping(sessionID, turnID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sessionID]
	// During an update the next gorcad ends the turn: it sets the stop's deadline again.
	return !m.updating && rec != nil && rec.AwaitingTurnEnd && rec.Stopping && rec.ActiveTurnID == turnID
}

// forceEndTurn ends the process of a turn that ignored its stop.
func (m *agentSessionManager) forceEndTurn(sessionID, turnID string) {
	// No later turn can start, and take the relay, while this holds.
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()
	if !m.turnStopping(sessionID, turnID) {
		return
	}
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) == m.relayRoot {
		ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
		killRelayAndChild(ctx, relayDir)
		cancel()
	}
	m.finalizeExitedRelay(sessionID)
}

// questionAnswersFromPacked reads the packed answer older clients send for
// a question: a group of answers, one typed answer, or a lone option id.
func questionAnswersFromPacked(asks []agentPromptQuestion, packed string) []orcarpc.QuestionAnswer {
	if rest, grouped := strings.CutPrefix(packed, "question-group:"); grouped {
		var answers []orcarpc.QuestionAnswer
		if json.Unmarshal([]byte(strings.ReplaceAll(rest, "%25", "%")), &answers) == nil {
			return answers
		}
		return nil
	}
	if len(asks) != 1 {
		return nil
	}
	ask := asks[0]
	for _, option := range ask.Options {
		if option.ID == packed {
			return []orcarpc.QuestionAnswer{{QuestionID: ask.ID, OptionIDs: []string{packed}}}
		}
	}
	if rawID, rawText, ok := strings.Cut(packed, ":"); ok {
		id, idErr := url.QueryUnescape(rawID)
		text, textErr := url.QueryUnescape(rawText)
		if idErr == nil && textErr == nil && id == ask.ID {
			return []orcarpc.QuestionAnswer{{QuestionID: ask.ID, OptionIDs: []string{}, Other: text}}
		}
	}
	return []orcarpc.QuestionAnswer{{QuestionID: ask.ID, OptionIDs: []string{}, Other: packed}}
}

// resolvePromptResponse stores the answer to an open approval or question
// and hands it to the provider waiting on it.
func (m *agentSessionManager) resolvePromptResponse(
	ctx context.Context,
	env orcarpc.AgentSessionMutationEnvelope,
	callerKey string,
	itemID string,
	expectedRev int,
	optionID string,
	answers []orcarpc.QuestionAnswer,
	dismissed bool,
) (any, *orcarpc.RPCError, bool) {
	m.mu.Lock()
	rec := m.sessions[env.SessionID]
	if rec == nil {
		m.mu.Unlock()
		return nil, rpcError("not_found", "Session not found"), true
	}
	if reply := mutationReplyLocked(rec, env, callerKey, false); reply != nil {
		m.mu.Unlock()
		return reply, nil, true
	}
	prompt := rec.PendingPrompts[itemID]
	if prompt == nil {
		// A client may name the provider's request instead of the row.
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
	it := rowByID(rec, itemID)
	if it == nil {
		m.mu.Unlock()
		return mutationRefusal("agent_session_operation_invalid", "Prompt item not found: "+itemID, nil), nil, true
	}
	if !dismissed && rec.Bot != nil && rec.Agent == "omp" && prompt.Kind != rowQuestion && !slices.ContainsFunc(it.Choices, func(choice agentPromptOption) bool { return choice.ID == optionID && optionID != "" }) {
		m.mu.Unlock()
		return mutationRefusal("agent_session_operation_invalid", "Invalid approval option", nil), nil, true
	}
	if !dismissed && prompt.Kind == rowQuestion && len(answers) == 0 {
		answers = questionAnswersFromPacked(it.Asks, optionID)
	}

	now := time.Now().UnixMilli()
	prompt.Resolved = true
	prompt.Revision++
	answer := agentwire.Answer{RequestID: prompt.RequestID, Cancelled: dismissed}
	resolution := "cancelled"
	switch {
	case dismissed:
	case prompt.Kind == rowQuestion:
		var said []string
		for _, a := range answers {
			answer.Answers = append(answer.Answers, agentwire.QuestionAnswer{QuestionID: a.QuestionID, OptionIDs: a.OptionIDs, Text: a.Other})
			said = append(said, strings.Join(append(append([]string{}, a.OptionIDs...), a.Other), ", "))
		}
		it.Answers = answers
		resolution = firstNonempty(strings.Trim(strings.Join(said, "; "), ", "), "answered")
	default:
		if rec.Bot != nil && rec.Bot.LookAround && optionID == "allow" {
			answer.UpdatedInput, _ = json.Marshal(prompt.OriginalInput)
		}
		answer.OptionID = optionID
		resolution = optionID
	}
	it.Resolution = resolution
	it.Revision = prompt.Revision
	it.CompletedAt = now
	it.ObservedAt = now
	rec.Sequence++
	rec.UpdatedAt = now
	cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
	val := map[string]any{"itemId": itemID, "revision": prompt.Revision, "resolution": resolution}
	recordReceiptLocked(rec, env, callerKey, val)
	m.markDirtyLocked(env.SessionID, itemID)
	m.publishLocked(env.SessionID)
	_ = m.saveSessionLocked(rec)
	fence := rec.Fence
	m.mu.Unlock()

	_ = m.drive(ctx, env.SessionID, func(d agentwire.Driver) []string { return d.Answer(answer) })
	m.broadcastStatusUpdate(env.SessionID)
	return mutationSuccess(false, fence, cur, val), nil, true
}

// startRecovery reattaches to the provider processes that outlived the
// previous manager. A relay whose driver state was saved keeps running; one
// from a build that kept none is ended, as its protocol state is unknown.
// Relays of deleted chats end too, and those an update left on the old build
// end once their chat is at rest.
func (m *agentSessionManager) startRecovery(ctx context.Context) {
	m.endOrphanedRelays(ctx)
	builtAt := m.relayBuiltAt()
	updated := m.takeUpdateHandover()
	var outdated []string
	m.mu.Lock()
	var ids []string
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	for _, sid := range ids {
		relayDir := filepath.Join(m.relayRoot, sid)
		spool, err := os.Stat(filepath.Join(relayDir, "stdout.ndjson"))
		if err != nil {
			m.settleOrphanedTurn(sid)
			continue
		}
		m.mu.Lock()
		rec := m.sessions[sid]
		spec := chatAgentFor(rec.Agent)
		state := rec.DriverState
		m.mu.Unlock()
		if spec != nil && len(state) > 0 {
			drv := spec.newDriver()
			if drv.Restore(state) == nil {
				m.mu.Lock()
				m.drivers[sid] = &liveDriver{drv: drv, relayDir: relayDir}
				stopping, turnID := rec.Stopping && rec.AwaitingTurnEnd, rec.ActiveTurnID
				m.mu.Unlock()
				replayBytes := spool.Size()
				if updated {
					replayBytes = 0 // an update's gap is seconds long: what ended in it is news
				}
				m.startRelayTailer(ctx, sid, relayDir, replayBytes)
				if relayOutdated(relayDir, builtAt) {
					outdated = append(outdated, sid)
				}
				if stopping {
					// The stop's deadline was a timer of the daemon that went away.
					time.AfterFunc(cancelGrace, func() { m.forceEndTurn(sid, turnID) })
				}
				continue
			}
		}
		if !relayExited(relayDir) {
			killCtx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
			killRelayAndChild(killCtx, relayDir)
			cancel()
		}
		m.settleOrphanedTurn(sid)
	}
	if len(outdated) > 0 {
		m.server.botWork.Add(1)
		go func() {
			defer m.server.botWork.Done()
			m.retireOutdatedRelays(ctx, outdated)
		}()
	}
}

// endOrphanedRelays ends relays whose chat no longer exists. Nothing else
// would: every other path reaches a relay through its chat.
func (m *agentSessionManager) endOrphanedRelays(ctx context.Context) {
	entries, err := os.ReadDir(m.relayRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !isValidSafeIdentifier(entry.Name()) {
			continue
		}
		m.mu.Lock()
		known := m.sessions[entry.Name()] != nil
		m.mu.Unlock()
		if known {
			continue
		}
		relayDir := filepath.Join(m.relayRoot, entry.Name())
		killCtx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
		killRelayAndChild(killCtx, relayDir)
		cancel()
		removeRelayDir(relayDir)
	}
}

// relayBuiltAt is when the gorcad that new relays run was written, in Unix ms,
// or 0 when unknown.
func (m *agentSessionManager) relayBuiltAt() int64 {
	exe, err := m.server.resolveRelayExecutable()
	if err != nil {
		return 0
	}
	st, err := os.Stat(exe)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixMilli()
}

// relayOutdated reports whether gorcad was replaced after the relay started.
// An update writes the new build to the same path, so the path cannot tell.
func relayOutdated(relayDir string, builtAt int64) bool {
	raw, err := os.ReadFile(filepath.Join(relayDir, "relay-meta.json"))
	var wm relayWorkerMeta
	return err == nil && json.Unmarshal(raw, &wm) == nil && wm.RelayStartedAt > 0 && wm.RelayStartedAt < builtAt
}

// retireOutdatedRelays ends the relays an update left running on the old
// build. Each chat's next turn starts its agent again on the new one and
// resumes the conversation.
func (m *agentSessionManager) retireOutdatedRelays(ctx context.Context, ids []string) {
	for _, sid := range ids {
		// The reader may still be applying what the agent wrote meanwhile.
		for range 100 {
			if m.retireOutdatedRelay(ctx, sid) {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}

// retireOutdatedRelay ends one chat's relay if the chat is at rest and can be
// resumed. It returns false while that cannot be decided yet.
func (m *agentSessionManager) retireOutdatedRelay(ctx context.Context, sid string) bool {
	turnMu := m.sessionTurnMutex(sid)
	if !turnMu.TryLock() {
		return false
	}
	defer turnMu.Unlock()
	relayDir := filepath.Join(m.relayRoot, sid)
	spool, err := os.Stat(filepath.Join(relayDir, "stdout.ndjson"))
	if err != nil {
		return true
	}
	m.mu.Lock()
	rec := m.sessions[sid]
	if rec != nil && (rec.AppliedRelayBytes < spool.Size() || relayHoldsLines(relayDir)) {
		m.mu.Unlock()
		return false
	}
	atRest := rec != nil && rec.ProviderSessionID != "" && sessionCanSleep(rec) && (rec.Bot == nil || !rec.Bot.Stopping)
	m.mu.Unlock()
	if !atRest {
		return true
	}
	m.retireRelay(ctx, sid, relayDir)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.toolTokens, rec.ToolToken)
	rec.ToolToken = ""
	_ = m.saveSessionLocked(rec)
	return true
}

// settleOrphanedTurn ends a turn that no provider process will finish.
func (m *agentSessionManager) settleOrphanedTurn(sessionID string) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || !rec.AwaitingTurnEnd {
		m.mu.Unlock()
		return
	}
	turnID := rec.ActiveTurnID
	m.mu.Unlock()
	m.failTurn(sessionID, turnID, "GOrca restarted while this turn was running. Send the message again to continue.")
}

// appendBotRequestCard appends an outgoing bot-request status card to the sending chat's journal.
func (m *agentSessionManager) appendBotRequestCard(sessionID string, card *orcarpc.ChatBotRequest) {
	if m == nil || sessionID == "" || card == nil {
		return
	}
	now := time.Now().UnixMilli()
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		return
	}
	cp := *card
	it := &agentRenderItem{
		ID:         fmt.Sprintf("botreq_%d_%d", now, len(rec.Items)+1),
		TurnID:     rec.ActiveTurnID,
		Kind:       rowBotRequest,
		BotRequest: &cp,
		ObservedAt: now,
	}
	rec.Items = append(rec.Items, it)
	rec.Sequence++
	rec.UpdatedAt = now
	m.markDirtyLocked(sessionID, it.ID)
	m.publishSoonLocked(sessionID)
	_ = m.saveSessionLocked(rec)
	m.mu.Unlock()
}
