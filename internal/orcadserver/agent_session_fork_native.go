package orcadserver

// The provider's own copy of a forked chat's conversation. A fork keeps its portable copy (the
// excerpt its first turn owes, agent_session_fork.go) and, where the agent can, also asks the
// agent for its own copy of the source conversation through the chosen turn:
//
//   - Codex forks the source thread through the chosen turn (thread/fork with lastTurnId).
//   - Claude resumes the source transcript at the reply's last entry into a new session
//     (--resume --fork-session --resume-session-at).
//   - OMP copies the whole conversation (ACP session/fork), so only while the chosen turn is still
//     the source's last one.
//
// The copy is made as the forked chat's first turn starts, never by resuming the source itself. If
// it cannot be made, that turn carries the excerpt instead, so the chat always starts with the
// conversation through the chosen reply, and nothing after it.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// nativeForkSource is what a forked chat's agent copies from, as the fork found it.
type nativeForkSource struct {
	Agent string `json:"agent"`
	// SourceSessionID is the source chat; ProviderSessionID its agent's conversation.
	SourceSessionID   string `json:"sourceSessionId"`
	ProviderSessionID string `json:"providerSessionId"`
	// SourceTurnID is the chosen turn's row in the source chat.
	SourceTurnID string `json:"sourceTurnId"`
	// ProviderTurnID is Codex's id of the chosen turn.
	ProviderTurnID string `json:"providerTurnId,omitempty"`
	// MessageID is the API id of Claude's last top-level message in the chosen turn.
	MessageID string `json:"messageId,omitempty"`
	// Tried says a turn already asked for the copy, at TriedAt; a later one owes the excerpt.
	Tried   bool  `json:"tried,omitempty"`
	TriedAt int64 `json:"triedAt,omitempty"`
}

// forkCopyWait bounds how long a source chat's next turn waits for an OMP copy of it to be made.
const forkCopyWait = 30 * time.Second

// nativeForkSourceLocked is what the agent of src can copy through the rows of turn, nil when it
// cannot: the conversation must be the source agent's own, settled, and reach the turn.
func nativeForkSourceLocked(src *persistedAgentSession, turn string, rows []*agentRenderItem) *nativeForkSource {
	if src.ProviderSessionID == "" || src.Handoff != nil || src.StagedTarget != nil || !isValidSafeIdentifier(src.ProviderSessionID) {
		return nil
	}
	nf := &nativeForkSource{Agent: src.Agent, SourceSessionID: src.SessionID, ProviderSessionID: src.ProviderSessionID, SourceTurnID: turn}
	switch src.Agent {
	case "codex":
		for _, row := range rows {
			// Only a turn of the thread the chat holds now: an earlier thread's turn names nothing in it.
			if row.ID == turn && row.Kind == rowTurn && row.ProviderThreadID == src.ProviderSessionID {
				nf.ProviderTurnID = row.ProviderTurnID
			}
		}
		if nf.ProviderTurnID == "" {
			return nil
		}
	case "claude":
		// The turn's last top-level row must be a message: a turn that ended on a tool call would be
		// cut before it.
		for _, row := range rows {
			if row.TurnID == turn && row.ParentID == "" && (row.Kind == rowAssistant || row.Kind == rowTool) {
				nf.MessageID = claudeMessageIDOf(row.ID)
			}
		}
		if nf.MessageID == "" {
			return nil
		}
	case "omp":
	default:
		return nil
	}
	return nf
}

// claudeMessageIDOf is the API message id a Claude row's id names ("block:<id>:<n>").
func claudeMessageIDOf(rowID string) string {
	rest, ok := strings.CutPrefix(rowID, "block:msg_")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, ":")
	if !ok || id == "" {
		return ""
	}
	return "msg_" + id
}

// claimNativeForkLocked is the copy the turn about to start asks the agent for, nil when the turn
// carries the excerpt instead. A command opens no copy: its turn never settles the hand-off.
func (m *agentSessionManager) claimNativeForkLocked(rec *persistedAgentSession, text string) *agentwire.Fork {
	nf, h := rec.NativeFork, rec.Handoff
	if nf == nil || nf.Tried || h == nil || !h.Fork || !h.ExcerptOwed || rec.ProviderSessionID != "" || nf.Agent != rec.Agent || strings.HasPrefix(text, "/") {
		return nil
	}
	fork := &agentwire.Fork{SessionID: nf.ProviderSessionID}
	switch nf.Agent {
	case "codex":
		fork.ThroughTurnID = nf.ProviderTurnID
	case "claude":
		// The transcript entry is read outside the lock, as the process starts (resolveClaudeFork).
	case "omp":
		if !m.forkTipHoldsLocked(nf) {
			return nil
		}
	default:
		return nil
	}
	nf.Tried, nf.TriedAt = true, time.Now().UnixMilli()
	m.markStateDirtyLocked(rec.SessionID)
	return fork
}

// forkCopyPendingLocked says an OMP copy of the source chat is being made: its conversation must
// not gain a turn until the copy has it, or the copy would hold that turn too.
func (m *agentSessionManager) forkCopyPendingLocked(sourceID string) bool {
	since := time.Now().Add(-forkCopyWait).UnixMilli()
	for _, s := range m.sessions {
		if nf := s.NativeFork; nf != nil && nf.Tried && nf.Agent == "omp" && nf.SourceSessionID == sourceID && s.AwaitingTurnEnd && nf.TriedAt > since {
			return true
		}
	}
	return false
}

// releaseForkSourceLocked starts the source chat's first waiting turn once no copy of it is
// being made.
func (m *agentSessionManager) releaseForkSourceLocked(sourceID string) {
	src := m.sessions[sourceID]
	if src == nil || src.AwaitingTurnEnd || len(src.QueuedMessages) == 0 || (src.Bot != nil && src.Bot.Stopping) || m.forkCopyPendingLocked(sourceID) {
		return
	}
	head := src.QueuedMessages[0]
	src.QueuedMessages = src.QueuedMessages[1:]
	src.queuedDispatches++
	head.session = src
	m.markQueueDirtyLocked(sourceID)
	m.dispatchNextQueuedTurnAsync(sourceID, head)
}

// holdForForkCopyLocked releases the source's waiting turn once the copy's wait is over, if
// nothing settled it sooner.
func (m *agentSessionManager) holdForForkCopyLocked(sourceID string) {
	time.AfterFunc(forkCopyWait, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.releaseForkSourceLocked(sourceID)
	})
}

// forkTipHoldsLocked says the source's conversation still ends with the chosen turn, so a copy of
// the whole of it holds nothing after that turn.
func (m *agentSessionManager) forkTipHoldsLocked(nf *nativeForkSource) bool {
	src := m.sessions[nf.SourceSessionID]
	if src == nil || src.ProviderSessionID != nf.ProviderSessionID || src.Agent != nf.Agent || src.Handoff != nil {
		return false
	}
	if src.AwaitingTurnEnd && src.ActiveTurnID != nf.SourceTurnID {
		return false
	}
	at := slicesIndexOf(src.Items, nf.SourceTurnID)
	if at < 0 {
		return false
	}
	for _, row := range src.Items[at+1:] {
		if row.Kind == rowUser || (row.Kind == rowTurn && row.ID != nf.SourceTurnID) {
			return false
		}
	}
	return len(src.QueuedMessages) == 0
}

// settleNativeForkLocked ends a forked chat's wait for its agent's copy.
func (m *agentSessionManager) settleNativeForkLocked(rec *persistedAgentSession) {
	if nf := rec.NativeFork; nf != nil {
		rec.NativeFork = nil
		m.markStateDirtyLocked(rec.SessionID)
		if nf.Tried && nf.Agent == "omp" {
			m.releaseForkSourceLocked(nf.SourceSessionID)
		}
	}
}

// resolveClaudeFork finds the transcript entry Claude's copy ends at. Without it the turn starts a
// new conversation that carries the excerpt.
func (m *agentSessionManager) resolveClaudeFork(sessionID string, opts *agentwire.Options, turn *agentwire.Turn) {
	if opts.Fork == nil || opts.ResumeID != "" {
		return
	}
	m.mu.Lock()
	var messageID string
	if rec := m.sessions[sessionID]; rec != nil && rec.NativeFork != nil {
		messageID = rec.NativeFork.MessageID
	}
	m.mu.Unlock()
	if entry := claudeTranscriptEntry(opts.Fork.SessionID, messageID); entry != "" {
		opts.Fork.ThroughMessageID = entry
		return
	}
	opts.Fork = nil
	if turn.ForkFallback != "" {
		turn.Text = strings.TrimSpace(turn.ForkFallback + "\n\n" + turn.Text)
	}
	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil {
		m.settleNativeForkLocked(rec)
		m.saveSessionLocked(rec)
	}
	m.mu.Unlock()
}

// claudeTranscriptEntry is the uuid of the last main-chain entry of Claude's message messageID in
// the saved conversation sessionID, empty when there is none.
func claudeTranscriptEntry(sessionID, messageID string) string {
	if messageID == "" || !isValidSafeIdentifier(sessionID) {
		return ""
	}
	root := strings.TrimSpace(loginShellEnv.get()["CLAUDE_CONFIG_DIR"])
	if root == "" {
		root = strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	}
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		root = filepath.Join(home, ".claude")
	}
	paths, _ := filepath.Glob(filepath.Join(root, "projects", "*", sessionID+".jsonl"))
	if len(paths) != 1 {
		return ""
	}
	f, err := os.Open(paths[0])
	if err != nil {
		return ""
	}
	defer f.Close()
	var found string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var e struct {
			Type        string `json:"type"`
			UUID        string `json:"uuid"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				ID string `json:"id"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue // a torn line, as Claude's own reader skips it
		}
		if e.Type == "assistant" && !e.IsSidechain && e.Message.ID == messageID && e.UUID != "" {
			found = e.UUID
		}
	}
	if sc.Err() != nil {
		return "" // a line too long to read could be a later entry of the message
	}
	return found
}
