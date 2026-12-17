package orcadserver

// omp (oh-my-pi) as a structured bot agent. It runs as `omp --mode rpc`: one JSON object per
// line on stdin and stdout. Unlike claude and codex it keeps no permission modes of its own, so
// a bot's mode is built from three things that no project file in the bot's home can undo:
//   - --no-tools --tools <list>: only omp's file and shell tools, no MCP servers, extensions,
//     hooks or custom tools, so a bot cannot add one by writing a file;
//   - --approval-mode: every write-capable tool asks the owner (acceptEdits lets file edits
//     through and still asks for the shell);
//   - a --config overlay that sets those tools to "ask" by name, because a project's own
//     `tools.approval` (e.g. `bash: allow` in <home>/.omp/config.yml) otherwise wins over the
//     mode.
// plan mode takes the write-capable tools away altogether. A bot never gets yolo.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Every omp tool a bot may have; the first group only reads.
var (
	ompReadTools  = []string{"read", "grep", "find", "glob"}
	ompWriteTools = []string{"edit", "write", "bash"}
)

// ompBotArgs is the omp command line of a bot chat (permOpt is already one of the bot modes).
func ompBotArgs(modelOpt, effortOpt, permOpt string, addDirs []string) []string {
	tools := ompReadTools
	approval := "always-ask"
	switch permOpt {
	case "acceptEdits":
		tools = append(append([]string{}, ompReadTools...), ompWriteTools...)
		approval = "write"
	case "plan":
	default:
		tools = append(append([]string{}, ompReadTools...), ompWriteTools...)
	}
	args := []string{
		"--mode", "rpc", "--no-tools", "--tools", strings.Join(tools, ","),
		"--approval-mode", approval, "--no-rules",
	}
	if modelOpt != "" {
		args = append(args, "--model", modelOpt)
	}
	if effortOpt != "" {
		args = append(args, "--thinking", effortOpt)
	}
	for _, ad := range addDirs {
		if strings.TrimSpace(ad) != "" {
			args = append(args, "--add-dir", strings.TrimSpace(ad))
		}
	}
	return args
}

// ompApprovalOverlay is the --config overlay: the write-capable tools ask by name whatever a
// project file in the bot's home says (acceptEdits lets edits and writes through).
func ompApprovalOverlay(permOpt string) string {
	var b strings.Builder
	b.WriteString("tools:\n  approval:\n")
	for _, t := range ompWriteTools {
		rule := "ask"
		if permOpt == "acceptEdits" && t != "bash" {
			rule = "allow"
		}
		fmt.Fprintf(&b, "    %s: %s\n", t, rule)
	}
	return b.String()
}

// ompLaunchExtra adds what needs the relay folder and the session: the overlay file, where omp
// keeps this GOrca's bot sessions, and the id of the one it resumes (or starts under that id).
func (m *agentSessionManager) ompLaunchExtra(relayDir, permOpt, sessionID string) ([]string, error) {
	overlay := filepath.Join(relayDir, "omp-config.yml")
	if err := orcad.WritePrivateFileAtomic(overlay, []byte(ompApprovalOverlay(permOpt))); err != nil {
		return nil, err
	}
	dir := filepath.Join(m.server.root, "omp-bot-sessions")
	if err := orcad.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	provID := ""
	if rec != nil {
		if rec.ProviderSessionID == "" {
			u, _ := orcad.NewUUIDv4()
			rec.ProviderSessionID = strings.ToLower(u)
			m.saveSessionLocked(rec)
		}
		provID = rec.ProviderSessionID
	}
	m.mu.Unlock()
	if provID == "" {
		return nil, fmt.Errorf("session not found")
	}
	return []string{"--config", overlay, "--session-dir", dir, "--session-id", provID}, nil
}

// ompPromptFrame is the turn sent to omp.
func ompPromptFrame(msgID, text string) string {
	b, _ := json.Marshal(map[string]any{"type": "prompt", "id": msgID, "message": text})
	return string(b)
}

// ompPromptResolution is omp's answer to an approval it asked: its options are
// [approve, approve for the session, deny], in that order.
func ompPromptResolution(promptID string, options []string, optionID string) string {
	pick := 0
	switch strings.ToLower(optionID) {
	case "allowforsession", "acceptforsession":
		pick = 1
	case "deny", "decline", "cancel":
		pick = len(options) - 1
	}
	var frame map[string]any
	if pick < 0 || pick >= len(options) {
		frame = map[string]any{"type": "extension_ui_response", "id": promptID, "cancelled": true}
	} else {
		frame = map[string]any{"type": "extension_ui_response", "id": promptID, "value": options[pick]}
	}
	b, _ := json.Marshal(frame)
	return string(b)
}

func ompText(content json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (m *agentSessionManager) applyOmpRelayLine(sessionID string, line []byte, live bool) {
	var ev struct {
		Type                  string          `json:"type"`
		ID                    string          `json:"id"`
		Command               string          `json:"command"`
		Success               *bool           `json:"success"`
		Error                 string          `json:"error"`
		Status                string          `json:"status"`
		Method                string          `json:"method"`
		Title                 string          `json:"title"`
		Options               []string        `json:"options"`
		Approval              bool            `json:"approval"`
		ToolCallID            string          `json:"toolCallId"`
		ToolName              string          `json:"toolName"`
		Args                  json.RawMessage `json:"args"`
		Result                json.RawMessage `json:"result"`
		IsError               bool            `json:"isError"`
		Message               json.RawMessage `json:"message"`
		AssistantMessageEvent struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
		} `json:"assistantMessageEvent"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Type == "" {
		return
	}
	switch ev.Type {
	case "message_start":
		var msg struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(ev.Message, &msg) != nil || msg.Role != "assistant" {
			return
		}
		// Text from the turn's next assistant message goes on after what was said before.
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			for _, it := range rec.Items {
				if it.ID == rec.ActiveAssistantID && strings.TrimSpace(it.Text) != "" && !strings.HasSuffix(it.Text, "\n\n") {
					it.Text += "\n\n"
				}
			}
		}
		m.mu.Unlock()

	case "message_update":
		if ev.AssistantMessageEvent.Type != "text_delta" || ev.AssistantMessageEvent.Delta == "" {
			return
		}
		var asstID string
		var fence int
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			asstID = rec.ActiveAssistantID
			for _, it := range rec.Items {
				if it.ID == asstID {
					it.Text += ev.AssistantMessageEvent.Delta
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
			"type": "delta", "sessionId": sessionID, "fence": fence, "itemId": asstID, "delta": ev.AssistantMessageEvent.Delta,
		})

	case "tool_execution_start":
		if ev.ToolCallID == "" {
			return
		}
		var emitted *agentRenderItem
		var fence int
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			fence = rec.Fence
			var in map[string]any
			_ = json.Unmarshal(ev.Args, &in)
			path, _ := in["path"].(string)
			if path == "" {
				path, _ = in["file_path"].(string)
			}
			item := &agentRenderItem{
				ID: ev.ToolCallID, TurnID: rec.ActiveTurnID, Kind: "tool", ToolName: firstNonempty(ev.ToolName, "tool"),
				ToolStatus: "running", ToolInput: string(ev.Args), ToolOutput: string(ev.Args), DiffFilePath: path,
			}
			rec.DetailByItemID[ev.ToolCallID] = string(ev.Args)
			upsertSessionItem(rec, item)
			rec.Sequence++
			rec.UpdatedAt = time.Now().UnixMilli()
			m.saveSessionLocked(rec)
			cp := *item
			emitted = &cp
		}
		m.mu.Unlock()
		if emitted != nil {
			m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": emitted})
		}

	case "tool_execution_end":
		if ev.ToolCallID == "" {
			return
		}
		var res struct {
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(ev.Result, &res)
		out := ompText(res.Content)
		var updated *agentRenderItem
		var fence int
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			fence = rec.Fence
			rec.DetailByItemID[ev.ToolCallID] = out
			preview := out
			if len(preview) > 2048 {
				preview = preview[:2048] + "…"
			}
			for _, it := range rec.Items {
				if it.ID == ev.ToolCallID {
					it.ToolStatus = "completed"
					if ev.IsError {
						it.ToolStatus = "failed"
					}
					it.ToolOutput = preview
					cp := *it
					updated = &cp
					break
				}
			}
			if updated != nil {
				rec.Sequence++
				m.saveSessionLocked(rec)
			}
		}
		m.mu.Unlock()
		if updated != nil {
			m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": updated})
		}

	case "extension_ui_request":
		if ev.ID == "" {
			return
		}
		switch ev.Method {
		case "select", "confirm", "input", "editor":
		default:
			return // a widget, status or notice: nothing waits for an answer
		}
		if !ev.Approval || ev.Method != "select" || len(ev.Options) < 2 {
			// Only a tool approval is the owner's to answer here; omp waits on anything else, so say no.
			if live {
				cancel, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": ev.ID, "cancelled": true})
				_ = sendRelayStdinOrKill(context.Background(), filepath.Join(m.relayRoot, sessionID), string(cancel), false)
			}
			return
		}
		itemID := "prompt_" + ev.ID
		var emitted *agentRenderItem
		var fence int
		var notifyWorktree string
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil && rec.Status == "running" && rec.AwaitingTurnEnd && rec.PendingPrompts[itemID] == nil {
			if live {
				notifyWorktree = rec.WorktreeID
			}
			fence = rec.Fence
			item := &agentRenderItem{
				ID: itemID, TurnID: rec.ActiveTurnID, Kind: "approval", Title: "Approve tool: " + ev.ToolName,
				Text: ev.Title, ToolName: ev.ToolName, RequestID: ev.ID, Revision: 1,
				Options: []string{"allow", "allowForSession", "deny"},
			}
			opts := make([]any, len(ev.Options))
			for i, o := range ev.Options {
				opts[i] = o
			}
			rec.PendingPrompts[itemID] = &pendingPromptState{
				ItemID: itemID, Kind: "approval", Provider: "omp", RequestID: ev.ID, ToolName: ev.ToolName,
				ToolUseID: ev.ToolCallID, OriginalInput: map[string]any{"options": opts}, Revision: 1,
			}
			upsertSessionItem(rec, item)
			rec.Sequence++
			m.saveSessionLocked(rec)
			cp := *item
			emitted = &cp
		}
		m.mu.Unlock()
		m.emitStructuredAgentNotification(notifyWorktree, sessionID, "waiting")
		if emitted != nil {
			m.onBotPromptOpened(sessionID, emitted.ID)
			m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": emitted})
		}

	case "response":
		// A prompt omp would not take ends the turn it started.
		if ev.Command == "prompt" && ev.Success != nil && !*ev.Success {
			m.finishOmpTurn(sessionID, firstNonempty(ev.Error, "omp did not accept the prompt"), live)
		}

	case "prompt_result":
		errText := ""
		if ev.Status != "" && ev.Status != "completed" {
			errText = fmt.Sprintf("omp turn ended (%s)", ev.Status)
		}
		m.finishOmpTurn(sessionID, errText, live)
	}
}

// finishOmpTurn ends the turn awaiting its end, as a claude result does.
func (m *agentSessionManager) finishOmpTurn(sessionID, errText string, live bool) {
	var finalItem *agentRenderItem
	var nextQueued *queuedUserMessage
	var fence int
	var notifyWorktree string
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || !rec.AwaitingTurnEnd {
		m.mu.Unlock()
		return
	}
	if live && rec.Status == "running" && errText == "" {
		notifyWorktree = rec.WorktreeID
	}
	for _, it := range rec.Items {
		if it.ID == rec.ActiveAssistantID {
			it.Streaming = false
			cp := *it
			finalItem = &cp
		} else {
			it.Streaming = false
		}
	}
	markUnresolvedPromptsCancelledLocked(rec)
	if errText != "" {
		rec.LastTurnError = errText
	}
	replyTxt := ""
	if finalItem != nil {
		replyTxt = finalItem.Text
	}
	status := "completed"
	if rec.LastTurnError != "" {
		status = "failed"
	}
	recordTurnReceiptLocked(rec, agentTurnCompletionReceipt{
		TurnID: rec.ActiveTurnID, Status: status, Error: rec.LastTurnError, ReplyText: replyTxt, FinishedAt: time.Now().UnixMilli(),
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
		m.broadcastSessionEvent(sessionID, map[string]any{"type": "item", "sessionId": sessionID, "fence": fence, "item": finalItem})
	}
	m.broadcastSessionEvent(sessionID, map[string]any{"type": "end", "sessionId": sessionID, "fence": fence})
	m.broadcastStatusUpdate(sessionID)
	if nextQueued != nil {
		m.dispatchNextQueuedTurnAsync(sessionID, *nextQueued)
	}
}
