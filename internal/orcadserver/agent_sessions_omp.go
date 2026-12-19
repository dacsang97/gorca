package orcadserver

// omp (oh-my-pi) as a structured bot agent. It runs as `omp --mode rpc`: one JSON object per
// line on stdin and stdout. omp has no permission modes like claude's, so a bot's mode is built
// from launch flags and an operator-layer overlay that a file the bot writes cannot override
// (checked against omp 19.7.1 with a hostile project .omp/config.yml, see the live test):
//   - --no-tools --tools <list>: only omp's file and shell tools, no MCP servers, extensions,
//     hooks or custom tools, and --no-skills --no-context-files: nothing the bot wrote in SOUL.md,
//     skills/ or AGENTS.md is loaded by omp itself. The soul and allowed skill text arrive
//     quoted in each turn. Launch-time --skill sources cannot be revoked on an existing relay;
//   - --approval-mode always-ask;
//   - a --config overlay: tools.approval.<tool> is "prompt" for every tool, and the top-level
//     `bash.patterns` has a first `match: "*"` prompt rule, because a bash pattern that allows a
//     command is a tool policy that beats both the mode and tools.approval.
// The overlay is the layer above the project's; a project file can only tighten it. This is a
// claim about omp 19.7.1's config layering, kept honest by the live test (GORCA_LIVE_OMP=1).
// omp's read also takes URLs and internal schemes, and edit and write reach any path the owner
// can, not just the bot's home, and omp has no path scoping for approvals (a path pattern on
// read allowed everything in a test). So every tool call asks the owner, reads and fetches
// included; acceptEdits is the same as default for an omp bot; plan mode takes the
// write-capable tools away but its reads still ask. A bot never gets yolo or auto-approve.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Every omp tool a bot may have; the first group only reads (and fetches: omp's read takes URLs
// and internal schemes, and it asks for those too).
var (
	ompReadTools  = []string{"read", "grep", "find", "glob"}
	ompWriteTools = []string{"edit", "write", "bash"}
)

// ompBotArgs is the omp command line of a bot chat (permOpt is already one of the bot modes).
// Values are joined to their flag with "=" and checked, so none can become a flag of its own.
func ompBotArgs(modelOpt, effortOpt, permOpt string, addDirs []string) []string {
	tools := append([]string{}, ompReadTools...)
	if permOpt != "plan" {
		tools = append(tools, ompWriteTools...)
	}
	args := []string{
		"--mode", "rpc", "--no-tools", "--tools", strings.Join(tools, ","),
		"--approval-mode", "always-ask", "--no-rules", "--no-skills", "--no-context-files",
	}
	if validBotOption("omp", "model", modelOpt) && modelOpt != "" {
		args = append(args, "--model="+modelOpt)
	}
	if validBotOption("omp", "effort", effortOpt) && effortOpt != "" {
		args = append(args, "--thinking="+effortOpt)
	}
	for _, ad := range addDirs {
		if ad = strings.TrimSpace(ad); ad != "" {
			args = append(args, "--add-dir="+ad)
		}
	}
	return args
}

// ompApprovalOverlay is the --config overlay: every tool prompts by name, and bash's first
// pattern prompts for every command (`bash.patterns` is a top-level omp key, not part of
// tools.approval).
func ompApprovalOverlay() string {
	var b strings.Builder
	b.WriteString("tools:\n  approval:\n")
	for _, t := range append(append([]string{}, ompReadTools...), ompWriteTools...) {
		fmt.Fprintf(&b, "    %s: prompt\n", t)
	}
	b.WriteString("bash:\n  patterns:\n    - match: \"*\"\n      approval: prompt\n")
	return b.String()
}

// ompLaunchExtra adds what needs the relay folder and the session: the overlay file, where omp
// keeps this GOrca's bot sessions, and the id of the one it resumes (or starts under that id).
func (m *agentSessionManager) ompLaunchExtra(relayDir, sessionID string) ([]string, error) {
	overlay := filepath.Join(relayDir, "omp-config.yml")
	if err := orcad.WritePrivateFileAtomic(overlay, []byte(ompApprovalOverlay())); err != nil {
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

// ompApprovalLabels maps what the owner can answer (allow, allowForSession, deny) to omp's own
// option labels, by what each says; an option that is none of them is not offered.
func ompApprovalLabels(options []string) map[string]string {
	out := map[string]string{}
	for _, o := range options {
		l := strings.ToLower(strings.TrimSpace(o))
		switch {
		case l == "deny" || strings.HasPrefix(l, "deny "):
			out["deny"] = o
		case strings.HasPrefix(l, "approve") && strings.Contains(l, "for this session"):
			out["allowForSession"] = o
		case l == "approve" || strings.HasPrefix(l, "approve "):
			out["allow"] = o
		}
	}
	return out
}

// ompPromptResolution is omp's answer to an approval it asked. Only a plain allow (or
// allowForSession, when omp offered it) approves; anything else is a deny, or a cancel when omp
// offered no deny.
func ompPromptResolution(promptID string, labels map[string]string, optionID string) string {
	kind := "deny"
	switch strings.ToLower(optionID) {
	case "allow", "accept", "approve":
		kind = "allow"
	case "allowforsession", "acceptforsession":
		kind = "allowForSession"
	}
	label := labels[kind]
	if label == "" {
		label = labels["deny"]
	}
	frame := map[string]any{"type": "extension_ui_response", "id": promptID, "cancelled": true}
	if label != "" {
		frame = map[string]any{"type": "extension_ui_response", "id": promptID, "value": label}
	}
	b, _ := json.Marshal(frame)
	return string(b)
}

// ompTitleTool is the tool in an omp approval title ("Allow tool: bash\nCommand: ...").
func ompTitleTool(title string) string {
	first, _, _ := strings.Cut(title, "\n")
	if _, tool, ok := strings.Cut(first, "Allow tool:"); ok {
		return strings.TrimSpace(tool)
	}
	return "tool"
}

// ompOptionAllowed: the answers an omp approval takes.
func ompOptionAllowed(optionID string) bool {
	switch strings.ToLower(optionID) {
	case "allow", "accept", "approve", "allowforsession", "acceptforsession", "deny", "decline", "cancel":
		return true
	}
	return false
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
		labels := ompApprovalLabels(ev.Options)
		if labels["allow"] == "" || labels["deny"] == "" {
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
			// omp's request names no tool: it is the one that started this call, else the title's.
			toolName := ev.ToolName
			for _, it := range rec.Items {
				if toolName == "" && it.ID == ev.ToolCallID {
					toolName = it.ToolName
				}
			}
			if toolName == "" {
				toolName = ompTitleTool(ev.Title)
			}
			offered := []string{"allow"}
			stored := map[string]any{"allow": labels["allow"], "deny": labels["deny"]}
			if labels["allowForSession"] != "" {
				offered = append(offered, "allowForSession")
				stored["allowForSession"] = labels["allowForSession"]
			}
			offered = append(offered, "deny")
			item := &agentRenderItem{
				ID: itemID, TurnID: rec.ActiveTurnID, Kind: "approval", Title: "Approve tool: " + toolName,
				Text: ev.Title, ToolName: toolName, RequestID: ev.ID, Revision: 1, Options: offered,
			}
			rec.PendingPrompts[itemID] = &pendingPromptState{
				ItemID: itemID, Kind: "approval", Provider: "omp", RequestID: ev.ID, ToolName: toolName,
				ToolUseID: ev.ToolCallID, OriginalInput: map[string]any{"labels": stored}, Revision: 1,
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
