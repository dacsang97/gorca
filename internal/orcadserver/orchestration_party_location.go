package orcadserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (s *runtimeServer) orchestrationPartyLocation(ctx context.Context, allowOpen bool, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Address    string   `json:"address"`
		MessageIDs []string `json:"messageIds"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Address) == "" {
		return nil, rpcError("invalid_argument", "address is required")
	}
	return s.locateOrchestrationPartyAddress(ctx, strings.TrimSpace(p.Address), p.MessageIDs, allowOpen, 0), nil
}

func (s *runtimeServer) locateOrchestrationPartyAddress(
	ctx context.Context,
	addr string,
	messageIDs []string,
	allowOpen bool,
	depth int,
) map[string]any {
	if depth > 4 || addr == "" {
		return map[string]any{"location": nil}
	}

	locateChat := func(sid string) map[string]any {
		sid = strings.TrimSpace(sid)
		if sid == "" || s.agentSessions == nil {
			return map[string]any{"location": nil, "lost": "chat"}
		}
		s.agentSessions.mu.Lock()
		rec := s.agentSessions.sessions[sid]
		wtID := ""
		retiredBotID := ""
		if rec != nil {
			wtID = rec.threadWorkspaceID()
			if rec.Bot != nil && rec.Bot.Retired && rec.TabClosed {
				retiredBotID = rec.Bot.BotID
			}
		}
		s.agentSessions.mu.Unlock()
		if rec == nil {
			return map[string]any{"location": nil, "lost": "chat"}
		}
		// Follow a retired /clear or reset bot Home Chat to its live replacement when available.
		if retiredBotID != "" {
			if bots, err := s.readBots(ctx); err == nil {
				if _, b := findBot(bots, retiredBotID); b != nil {
					if liveSID := botString(b, "chatSessionId"); liveSID != "" && liveSID != sid {
						return s.locateOrchestrationPartyAddress(ctx, "orca_session_id:"+liveSID, nil, false, depth+1)
					}
				}
			}
		}
		if wtID == "" || s.catalog.state == nil {
			return map[string]any{"location": nil}
		}
		wt, rpcErr := s.catalog.resolveWorktree(ctx, wtID)
		if rpcErr != nil || wt.ArchivedFlag() {
			return map[string]any{"location": nil}
		}
		return map[string]any{
			"location": map[string]any{
				"kind":       "chat",
				"sessionId":  sid,
				"worktreeId": wt.ID,
			},
		}
	}

	switch {
	case strings.HasPrefix(addr, botMailboxPrefix):
		return locateChat(strings.TrimPrefix(addr, botMailboxPrefix))

	case strings.HasPrefix(addr, "chat:"):
		return locateChat(strings.TrimPrefix(addr, "chat:"))

	case strings.HasPrefix(addr, "bot:"):
		target := strings.TrimSpace(strings.TrimPrefix(addr, "bot:"))
		if target == "" {
			return map[string]any{"location": nil, "lost": "chat"}
		}
		bots, err := s.readBots(ctx)
		if err != nil {
			return map[string]any{"location": nil}
		}
		var matched botRecord
		for _, b := range bots {
			id := botString(b, "id")
			name := botString(b, "name")
			slug := botString(b, "slug")
			folderWT := botString(b, "folderWorkspaceId")
			if id == target || folderWT == target || strings.EqualFold(name, target) || (slug != "" && strings.EqualFold(slug, target)) {
				matched = b
				break
			}
		}
		if matched == nil {
			return map[string]any{"location": nil, "lost": "chat"}
		}
		sid := botString(matched, "chatSessionId")
		if sid == "" && allowOpen {
			if out, openErr := s.botsChatOpenHome(ctx, mustJSON(map[string]any{"botId": botString(matched, "id")})); openErr == nil {
				if m, ok := out.(map[string]any); ok {
					sid, _ = m["sessionId"].(string)
				}
			}
		}
		if sid == "" {
			return map[string]any{"location": nil, "lost": "chat"}
		}
		return locateChat(sid)

	case strings.HasPrefix(addr, "dispatch:"):
		did := strings.TrimSpace(strings.TrimPrefix(addr, "dispatch:"))
		if did == "" || s.orchestration == nil {
			return map[string]any{"location": nil}
		}
		var workerSessionID, termHandle string
		found := false
		s.orchestration.mu.Lock()
		if w := s.orchestration.workerLocked(did); w != nil {
			found = true
			workerSessionID = w.WorkerSessionID
			termHandle = w.TerminalHandle
		}
		s.orchestration.mu.Unlock()
		if !found {
			return map[string]any{"location": nil}
		}
		if workerSessionID != "" {
			return locateChat(workerSessionID)
		}
		if termHandle != "" && !strings.HasPrefix(termHandle, "dispatch:") {
			return s.locateOrchestrationPartyAddress(ctx, termHandle, messageIDs, allowOpen, depth+1)
		}
		return map[string]any{"location": nil}
	}

	// Direct structured session ID (`sess_...`).
	if s.agentSessions != nil {
		s.agentSessions.mu.Lock()
		_, isSession := s.agentSessions.sessions[addr]
		s.agentSessions.mu.Unlock()
		if isSession {
			return locateChat(addr)
		}
	}

	// Check if `addr` is a structured worker's synthetic mailbox (`term_<hex>`) or worker ID,
	// or if `messageIDs` identify a structured sender.
	if s.orchestration != nil {
		var workerSessionID string
		s.orchestration.mu.Lock()
		for _, w := range s.orchestration.state.Workers {
			if w == nil {
				continue
			}
			if (w.TerminalHandle == addr || w.ID == addr || w.DispatchID == addr) && w.WorkerSessionID != "" {
				workerSessionID = w.WorkerSessionID
				break
			}
		}
		if workerSessionID == "" && len(messageIDs) > 0 {
			for _, mid := range messageIDs {
				msg := s.orchestration.messageLocked(mid)
				if msg == nil {
					continue
				}
				if msg.DispatchID != "" {
					if w := s.orchestration.workerLocked(msg.DispatchID); w != nil && w.WorkerSessionID != "" {
						workerSessionID = w.WorkerSessionID
						break
					}
				}
				if strings.HasPrefix(msg.From, botMailboxPrefix) {
					workerSessionID = strings.TrimPrefix(msg.From, botMailboxPrefix)
					break
				}
			}
		}
		s.orchestration.mu.Unlock()
		if workerSessionID != "" {
			return locateChat(workerSessionID)
		}
	}

	if s.hasLiveTerminalHandle(ctx, addr) {
		return map[string]any{
			"location": map[string]any{
				"kind":   "terminal",
				"handle": addr,
			},
		}
	}
	return map[string]any{"location": nil, "lost": "terminal"}
}

func (s *runtimeServer) hasLiveTerminalHandle(ctx context.Context, handle string) bool {
	if handle == "" {
		return false
	}
	if s.terminalLiveForTest != nil {
		return s.terminalLiveForTest(handle)
	}
	if s.terminal == nil || !s.terminal.hasLiveHost() {
		return false
	}
	list, err := s.terminal.listSessions(ctx)
	if err != nil {
		return false
	}
	for i := range list.Sessions {
		if list.Sessions[i].IsAlive && list.Sessions[i].SessionID == handle {
			return true
		}
	}
	return false
}

func (s *runtimeServer) orchestrationSessionWorkers(raw json.RawMessage) map[string]any {
	var p struct {
		Session string `json:"session"`
	}
	_ = json.Unmarshal(raw, &p)
	wantSession := strings.TrimPrefix(strings.TrimSpace(p.Session), botMailboxPrefix)
	wantMailbox := ""
	if wantSession != "" {
		wantMailbox = sessionMailbox(wantSession)
	}
	rows := make([]map[string]any, 0)
	if s.orchestration != nil {
		s.orchestration.mu.Lock()
		for _, w := range s.orchestration.state.Workers {
			if w == nil {
				continue
			}
			if wantSession != "" && w.SessionID != wantSession && w.CoordinatorTerminal != wantMailbox && w.CoordinatorTerminal != wantSession {
				continue
			}
			var chatSID any
			if w.WorkerSessionID != "" {
				chatSID = w.WorkerSessionID
			}
			var wtID any
			if w.WorktreeID != "" {
				wtID = w.WorktreeID
			}
			rows = append(rows, map[string]any{
				"id":              w.ID,
				"host":            workerHost(w),
				"dispatchId":      firstNonempty(w.DispatchID, w.ID),
				"chatSessionId":   chatSID,
				"worktreeId":      wtID,
				"agent":           w.Agent,
				"status":          w.Status,
				"terminalHandle":  w.TerminalHandle,
				"workerSessionId": w.WorkerSessionID,
				"createdAt":       w.CreatedAt,
				"updatedAt":       w.UpdatedAt,
			})
		}
		s.orchestration.mu.Unlock()
	}
	return map[string]any{"workers": rows}
}
