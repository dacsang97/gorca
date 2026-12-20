package agenthooks

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const maxHookStdinBytes = 256 * 1024

// RunCLIHelper handles `<bin> --gorca-agent-hook <provider>` for Codex, Claude Code, and
// Antigravity command hooks. It drains stdin safely, emits `{}` for Claude on every path so
// tool and permission hooks never block, and posts normalized status to the verified
// loopback receiver when running inside an enabled GOrca pane. Antigravity's managed script
// prints agy's hook decision itself before invoking the helper.
func RunCLIHelper(provider string, stdin io.Reader, stdout io.Writer) int {
	prov := strings.ToLower(strings.TrimSpace(provider))
	needsClaudeJSON := prov == ProviderClaude

	// Always read up to maxHookStdinBytes and drain any trailing bytes so callers never see EPIPE.
	rawPayload := readAndDrainStdin(stdin, maxHookStdinBytes)
	if needsClaudeJSON && stdout != nil {
		_, _ = io.WriteString(stdout, "{}\n")
	}

	if prov != ProviderCodex && prov != ProviderClaude && prov != ProviderAntigravity {
		return 0
	}
	// Ignore background job workers or foreign IDE wrappers that inherit pane env.
	if os.Getenv("CLAUDE_JOB_DIR") != "" || os.Getenv("DEVIN_PROJECT_DIR") != "" {
		return 0
	}
	auth := strings.TrimSpace(os.Getenv(EnvHookAuth))
	discPath := strings.TrimSpace(os.Getenv(EnvHookDiscovery))
	// agy can invoke hooks without stdin; those events still report status.
	if auth == "" || discPath == "" || (len(rawPayload) == 0 && prov != ProviderAntigravity) {
		return 0
	}

	hookStartedAtMS := time.Now().UnixMilli()
	if startMS, ok := orcad.ProcessStartTimeMS(os.Getpid()); ok && startMS > 0 {
		hookStartedAtMS = startMS
	}

	disc, err := ReadVerifiedDiscoveryFile(discPath)
	if err != nil || disc == nil {
		return 0
	}

	agentPID := resolveParentAgentPID()
	var ev *EventRequest
	switch prov {
	case ProviderCodex:
		ev = NormalizeCodexPayload(rawPayload, disc.RuntimeID, agentPID)
	case ProviderClaude:
		ev = NormalizeClaudePayload(rawPayload, disc.RuntimeID, agentPID)
	case ProviderAntigravity:
		ev = NormalizeAntigravityPayload(os.Getenv(EnvAntigravityEvent), rawPayload, disc.RuntimeID, agentPID)
	}
	if ev == nil {
		return 0
	}
	ev.HookStartedAtMS = hookStartedAtMS

	_ = PostEvent(context.Background(), disc.URL, auth, *ev, 1200*time.Millisecond)
	return 0
}

// PostEvent sends an authenticated EventRequest to the local loopback receiver.
func PostEvent(ctx context.Context, targetURL, auth string, ev EventRequest, timeout time.Duration) error {
	if err := ValidateLoopbackHookURL(targetURL); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = 1200 * time.Millisecond
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(AuthHeader, auth)

	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:             nil, // Never route loopback hook traffic through HTTP_PROXY.
			DisableKeepAlives: true,
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}

func resolveParentAgentPID() int {
	if raw := strings.TrimSpace(os.Getenv("GORCA_HOOK_PPID")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 1 {
			return v
		}
	}
	return 0
}

func readAndDrainStdin(r io.Reader, limit int64) []byte {
	if r == nil {
		return nil
	}
	head, _ := io.ReadAll(io.LimitReader(r, limit))
	// Drain up to an extra 2 MiB so larger transcripts/inputs don't trigger SIGPIPE in the caller.
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 2*1024*1024))
	return head
}

// NormalizeCodexPayload maps a Codex command-hook stdin JSON payload to a bounded EventRequest.
// Child events are isolated from foreground transitions; irrelevant events return nil.
func NormalizeCodexPayload(raw []byte, targetRuntimeID string, agentPID int) *EventRequest {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return nil
	}

	sessionID := SanitizeOpaqueID(readStringField(m, "session_id", "sessionId", "thread_id"), MaxOpaqueIDBytes)
	turnID := SanitizeOpaqueID(readStringField(m, "turn_id", "turnId"), MaxOpaqueIDBytes)
	toolName := TruncateUTF8(strings.TrimSpace(readStringField(m, "tool_name", "name")), MaxToolNameBytes)
	eventName := readStringField(m, "hook_event_name", "event_name", "event")
	childID := readStringField(m, "agent_id", "agentId")
	transcriptPath := readStringField(m, "transcript_path", "transcriptPath")
	rolloutID := childID
	if rolloutID == "" {
		rolloutID = sessionID
	}
	childPath := trustedCodexRolloutPath(transcriptPath, rolloutID)
	var identity codexRolloutIdentity
	if childPath != "" {
		var ok bool
		identity, ok = readCodexRolloutIdentity(childPath, rolloutID)
		if !ok {
			childPath = ""
		}
	}
	// An older Codex may omit agent_id. A verified thread_spawn header still identifies
	// this as descendant activity, never a new foreground session.
	if childID == "" && identity.parent != "" {
		childID = rolloutID
	}
	if childID != "" || eventName == "SubagentStart" || eventName == "SubagentStop" {
		return normalizeCodexChild(m, eventName, toolName, sessionID, childID, targetRuntimeID, agentPID, identity, childPath)
	}

	var kind string
	var titleSource string
	switch eventName {
	case "SessionStart":
		kind = KindSessionStart
	case "UserPromptSubmit":
		prompt := extractPromptString(m)
		if shouldIgnoreSyntheticPrompt(prompt) {
			return nil
		}
		kind = KindPromptStart
		titleSource = TruncateUTF8(prompt, MaxTitleInputBytes)
	case "PreToolUse":
		if toolName == "request_user_input" || toolName == "AskUserQuestion" {
			kind = KindWaiting
		} else {
			kind = KindWorking
		}
	case "PostToolUse":
		kind = KindWorking
	case "PermissionRequest":
		kind = KindWaiting
	case "Stop", "Interrupt":
		kind = KindTurnEnd
	case "SessionEnd":
		kind = KindSessionEnd
	default:
		return nil
	}

	ev := &EventRequest{
		Version:             ProtocolVersion,
		Provider:            ProviderCodex,
		Kind:                kind,
		TitleSource:         titleSource,
		SessionID:           sessionID,
		TurnID:              turnID,
		TargetRuntimeID:     SanitizeOpaqueID(targetRuntimeID, MaxOpaqueIDBytes),
		ToolName:            toolName,
		AgentPID:            agentPID,
		CodexTranscriptPath: transcriptPath,
		Interrupted:         eventName == "Interrupt",
	}
	switch eventName {
	case "PreToolUse", "PermissionRequest", "PostToolUse":
		// Orca's extractCodexToolFields (codex-tool-fields.ts:19-24) tries each input field.
		for _, key := range []string{"tool_input", "input", "arguments"} {
			if ev.ToolInput = DeriveToolInputPreview(toolName, m[key]); ev.ToolInput != "" {
				break
			}
		}
	}
	if eventName == "Stop" {
		// Codex reports its final reply only on Stop.
		msg, _ := m["last_assistant_message"].(string)
		ev.LastAssistantMessage = NormalizeAssistantMessage(msg)
	}
	return ev
}

// NormalizeClaudePayload maps a Claude Code command-hook stdin JSON payload to a bounded EventRequest.
// Child events are isolated from foreground transitions; irrelevant events return nil.
func NormalizeClaudePayload(raw []byte, targetRuntimeID string, agentPID int) *EventRequest {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return nil
	}
	sessionID := SanitizeOpaqueID(readStringField(m, "session_id", "sessionId"), MaxOpaqueIDBytes)
	turnID := SanitizeOpaqueID(readStringField(m, "prompt_id", "promptId", "turn_id"), MaxOpaqueIDBytes)
	toolName := TruncateUTF8(strings.TrimSpace(readStringField(m, "tool_name", "toolName")), MaxToolNameBytes)
	eventName := readStringField(m, "hook_event_name", "event_name", "event")
	childID := readStringField(m, "agent_id", "agentId")
	// Claude subagents share the foreground session_id but carry a separate agent_id.
	if childID != "" || eventName == "SubagentStart" || eventName == "SubagentStop" || eventName == "TeammateIdle" {
		return normalizeClaudeChild(m, eventName, toolName, sessionID, childID, targetRuntimeID, agentPID)
	}

	var kind string
	var titleSource string
	switch eventName {
	case "SessionStart":
		kind = KindSessionStart
	case "UserPromptSubmit":
		prompt := extractPromptString(m)
		if shouldIgnoreSyntheticPrompt(prompt) {
			return nil
		}
		kind = KindPromptStart
		titleSource = TruncateUTF8(prompt, MaxTitleInputBytes)
	case "PreToolUse":
		if strings.EqualFold(toolName, "AskUserQuestion") {
			kind = KindBlocked
		} else {
			kind = KindWorking
		}
	case "PostToolUse", "PostToolUseFailure", "PostToolBatch":
		kind = KindWorking
	case "PermissionRequest":
		kind = KindBlocked
	case "Elicitation":
		kind = KindWaiting
	case "ElicitationResult":
		kind = KindWorking
	case "Notification":
		notifType := readStringField(m, "notification_type", "notificationType")
		switch notifType {
		case "permission_prompt":
			kind = KindBlocked
		case "elicitation_dialog":
			kind = KindWaiting
		default:
			return nil
		}
	case "PostCompact":
		if readStringField(m, "trigger") != "manual" {
			return nil
		}
		kind = KindTurnEnd
	case "Stop", "StopFailure":
		kind = KindTurnEnd
	case "SessionEnd":
		kind = KindSessionEnd
	default:
		return nil
	}

	ev := &EventRequest{
		Version:         ProtocolVersion,
		Provider:        ProviderClaude,
		Kind:            kind,
		TitleSource:     titleSource,
		SessionID:       sessionID,
		TurnID:          turnID,
		TargetRuntimeID: SanitizeOpaqueID(targetRuntimeID, MaxOpaqueIDBytes),
		ToolName:        toolName,
		AgentPID:        agentPID,
	}
	switch eventName {
	case "PreToolUse", "PostToolUse", "PermissionRequest":
		// Orca's extractClaudeToolFields (claude-tool-fields.ts:22-38).
		ev.ToolInput = DeriveToolInputPreview(toolName, m["tool_input"])
	}
	switch eventName {
	case "Stop":
		// Claude's Stop carries the final reply; older builds only have it in the transcript.
		msg, _ := m["last_assistant_message"].(string)
		if strings.TrimSpace(msg) == "" {
			path, _ := m["transcript_path"].(string)
			msg = ReadLastAssistantFromTranscript(path)
		}
		ev.LastAssistantMessage = NormalizeAssistantMessage(msg)
	case "StopFailure":
		// Use the failure's own text, not an older reply from the transcript.
		ev.TurnFailure = NormalizeAssistantMessage(readStringField(m, "last_assistant_message", "error_details", "error"))
	}
	return ev
}

func readStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func extractPromptString(m map[string]any) string {
	for _, key := range []string{"prompt", "user_prompt", "userPrompt", "initial_prompt", "initialPrompt", "user_message"} {
		v, ok := m[key]
		if !ok || v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if arr, ok := v.([]any); ok {
			var parts []string
			for _, item := range arr {
				switch elem := item.(type) {
				case string:
					if strings.TrimSpace(elem) != "" {
						parts = append(parts, strings.TrimSpace(elem))
					}
				case map[string]any:
					if txt, ok := elem["text"].(string); ok && strings.TrimSpace(txt) != "" {
						parts = append(parts, strings.TrimSpace(txt))
					}
				}
			}
			if joined := strings.Join(parts, " "); strings.TrimSpace(joined) != "" {
				return strings.TrimSpace(joined)
			}
		}
	}
	return ""
}

func shouldIgnoreSyntheticPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	return trimmed != "" && IsSyntheticPrompt(trimmed)
}
