package orcadserver

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func validTerminalForkID(agent, id string) bool {
	if agent == "pi" {
		// Pi binds the transcript file rather than a conversation UUID.
		return filepath.IsAbs(id) && filepath.Clean(id) == id && filepath.Ext(id) == ".jsonl" &&
			strings.IndexFunc(id, unicode.IsControl) < 0
	}
	return isValidSafeIdentifier(id)
}

func (m *agentSessionManager) terminalForkSource(id string) (*orcarpc.ChatTerminalFork, *orcarpc.RPCError) {
	if m == nil {
		return nil, rpcError("runtime_error", "Chat host unavailable")
	}
	m.mu.Lock()
	f, err := m.terminalForkSnapshotLocked(id)
	m.mu.Unlock()
	if err != nil || f.Agent != "pi" {
		return f, err
	}
	f.TranscriptID = piForkTranscriptID(f.ProviderSessionID)
	if f.TranscriptID == "" {
		return nil, rpcError("invalid_argument", "The saved Pi conversation is missing or invalid")
	}
	return f, nil
}

func piForkTranscriptID(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	var header struct{ Type, ID string }
	if !lines.Scan() || json.Unmarshal(lines.Bytes(), &header) != nil || header.Type != "session" || !isValidSafeIdentifier(header.ID) {
		return ""
	}
	return header.ID
}

func terminalForkRefusal(r *persistedAgentSession) string {
	if r == nil || r.TabClosed || r.threadWorkspaceID() == "" || r.Bot != nil || r.Handoff != nil || r.StagedTarget != nil ||
		r.Epoch == "" || orcarpc.TerminalForkPrefix(r.Agent) == "" || !validTerminalForkID(r.Agent, r.ProviderSessionID) {
		return "This chat does not have an open, copyable agent conversation"
	}
	if r.RewoundProviderID == r.ProviderSessionID {
		return "The terminal copy would include messages removed by rewind"
	}
	if !hasAnyUserTurnLocked(r) {
		return "This chat has no saved user messages to copy"
	}
	return ""
}

func (m *agentSessionManager) terminalForkSnapshotLocked(id string) (*orcarpc.ChatTerminalFork, *orcarpc.RPCError) {
	r := m.sessions[id]
	if reason := terminalForkRefusal(r); reason != "" {
		return nil, rpcError("invalid_argument", reason)
	}
	f := &orcarpc.ChatTerminalFork{
		SessionID: r.SessionID, TabID: r.tabID(), WorktreeID: r.WorktreeID,
		Agent: r.Agent, ProviderSessionID: r.ProviderSessionID, Epoch: r.Epoch,
	}
	for _, q := range r.QueuedMessages {
		f.Queue = append(f.Queue, q.MessageID)
	}
	return f, nil
}

// Re-read under the session lock at launch, never trusting client-supplied command text.
func (m *agentSessionManager) terminalForkLaunch(wt string, want *orcarpc.ChatTerminalFork) (orcarpc.TerminalCreateParams, *orcarpc.RPCError) {
	f, err := m.terminalForkSource(want.SessionID)
	if err != nil {
		return orcarpc.TerminalCreateParams{}, err
	}
	if f.SessionID != want.SessionID || f.TabID != want.TabID || f.WorktreeID != want.WorktreeID ||
		strings.TrimPrefix(wt, "id:") != f.WorktreeID || f.Agent != want.Agent || f.Epoch != want.Epoch ||
		f.ProviderSessionID != want.ProviderSessionID || f.TranscriptID != want.TranscriptID || !slices.Equal(f.Queue, want.Queue) {
		return orcarpc.TerminalCreateParams{}, rpcError("invalid_argument", "The source chat or its queue changed; try again")
	}
	shell, kind := ResolvePTYStartupShell("")
	return orcarpc.TerminalCreateParams{
		Worktree: "id:" + f.WorktreeID, LaunchAgent: f.Agent, Title: f.Agent,
		Shell: shell, Command: orcarpc.TerminalForkPrefix(f.Agent) + QuoteStartupArg(f.ProviderSessionID, kind),
	}, nil
}
