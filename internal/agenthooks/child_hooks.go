package agenthooks

import "strings"

func normalizeClaudeChild(m map[string]any, event, tool, sessionID, childID, runtimeID string, pid int) *EventRequest {
	var state string
	switch event {
	case "SubagentStart", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "ElicitationResult":
		state = "working"
	case "PreToolUse":
		state = "working"
		if strings.EqualFold(tool, "AskUserQuestion") {
			state = "waiting"
		}
	case "PermissionRequest", "Elicitation":
		state = "waiting"
	case "Notification":
		switch readStringField(m, "notification_type", "notificationType") {
		case "permission_prompt", "elicitation_dialog":
			state = "waiting"
		}
	case "SubagentStop", "StopFailure":
		state = "done"
	case "TeammateIdle":
		if childID == "" {
			name := SanitizeOpaqueID(readStringField(m, "teammate_name"), MaxOpaqueIDBytes)
			if name == "" || sessionID == "" {
				return nil
			}
			return &EventRequest{
				Version:           ProtocolVersion,
				Provider:          ProviderClaude,
				Kind:              KindChildUpdate,
				SessionID:         sessionID,
				TargetRuntimeID:   SanitizeOpaqueID(runtimeID, MaxOpaqueIDBytes),
				AgentPID:          pid,
				ChildState:        "idle",
				ChildTeammateName: name,
			}
		}
		state = "idle"
	}
	ev := childHookEvent(ProviderClaude, sessionID, "", childID, state,
		readStringField(m, "agent_type", "agentType"), runtimeID, pid)
	if ev != nil && (state == "working" || state == "waiting") {
		ev.ChildToolActivity = event != "SubagentStart"
	}
	return ev
}

func normalizeCodexChild(m map[string]any, event, tool, sessionID, childID, runtimeID string, pid int, identity codexRolloutIdentity, childPath string) *EventRequest {
	var state string
	switch event {
	case "SubagentStart", "PostToolUse", "PostToolUseFailure":
		state = "working"
	case "PreToolUse":
		state = "working"
		if tool == "request_user_input" || tool == "AskUserQuestion" {
			state = "waiting"
		}
	case "PermissionRequest":
		state = "waiting"
		if codexAutoReviewer(childPath) {
			state = "working"
		}
	case "SubagentStop", "Stop", "Interrupt", "SessionEnd":
		state = "done"
	default:
		return nil
	}
	if childID == "" {
		return nil
	}
	parent := readStringField(m, "parent_session_id", "parentSessionId", "parent_thread_id")
	label := codexAgentPathLabel(readStringField(m, "agent_path"))
	if parent == "" && (sessionID == "" || sessionID == childID) {
		parent = identity.parent
	}
	if label == "" {
		label = identity.label
	}
	if label == "" {
		label = readStringField(m, "agent_nickname", "agent_type", "agentType")
	}
	return childHookEvent(ProviderCodex, sessionID, parent, childID, state, label, runtimeID, pid)
}

func codexAutoReviewer(path string) bool {
	if path == "" {
		return false
	}
	reviewer := scanFileLinesBackward(path, codexChildScanBytes, codexChildScanBytes, func(line string) string {
		if !strings.Contains(line, `"approvals_reviewer"`) {
			return ""
		}
		rec := parseTranscriptRecord(line)
		payload, _ := rec["payload"].(map[string]any)
		if rec["type"] == "event_msg" && payload["type"] == "thread_settings_applied" {
			payload, _ = payload["thread_settings"].(map[string]any)
		} else if rec["type"] != "turn_context" {
			return ""
		}
		switch reviewer := readStringField(payload, "approvals_reviewer"); reviewer {
		case "user", "auto_review", "guardian_subagent":
			return reviewer
		}
		return ""
	})
	return reviewer == "auto_review" || reviewer == "guardian_subagent"
}

func childHookEvent(provider, sessionID, parent, childID, state, label, runtimeID string, pid int) *EventRequest {
	childID = SanitizeOpaqueID(childID, MaxOpaqueIDBytes)
	parent = SanitizeOpaqueID(parent, MaxOpaqueIDBytes)
	if state == "" || childID == "" || (sessionID == "" && parent == "") {
		return nil
	}
	return &EventRequest{
		Version:              ProtocolVersion,
		Provider:             provider,
		Kind:                 KindChildUpdate,
		SessionID:            sessionID,
		TargetRuntimeID:      SanitizeOpaqueID(runtimeID, MaxOpaqueIDBytes),
		AgentPID:             pid,
		ChildID:              childID,
		ChildState:           state,
		ChildLabel:           TruncateUTF8(strings.Join(strings.Fields(label), " "), MaxToolNameBytes),
		ChildParentSessionID: parent,
	}
}
