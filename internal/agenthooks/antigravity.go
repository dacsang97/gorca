package agenthooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Antigravity CLI (`agy`) reads command hooks from `~/.gemini/config/hooks.json`, where each
// top-level key names a hook bundle mapping event names to hook definitions. GOrca owns one
// bundle so Orca's and the user's bundles stay untouched.
const (
	antigravityHookBundleName = "gorca-status"

	// EnvAntigravityEvent tells the managed script which agy event invoked it; agy payloads do
	// not reliably name their own event.
	EnvAntigravityEvent = "GORCA_ANTIGRAVITY_EVENT"

	// This status hook must defer to other hooks and agy's permission policy. "ask"
	// requests a separate tool approval and can prevent agy's own question picker from opening.
	AntigravityPreToolUseDecision = `{"decision":"allow"}`
	// An empty Stop decision lets the turn end normally.
	AntigravityStopDecision = `{"decision":""}`

	antigravityHookTimeoutSeconds = 10
)

type antigravityEventSpec struct {
	Name string
	// Tool events use the matcher/hooks schema; the others are direct command definitions.
	Tool bool
}

var antigravityManagedEvents = []antigravityEventSpec{
	{Name: "PreInvocation"},
	{Name: "PostInvocation"},
	{Name: "Stop"},
	{Name: "PreToolUse", Tool: true},
	{Name: "PostToolUse", Tool: true},
}

func antigravityHooksJSONPath(homeDir string) string {
	return filepath.Join(homeDir, ".gemini", "config", "hooks.json")
}

func antigravityManagedScriptPath(homeDir, goos string) string {
	return managedScriptPath(homeDir, goos, ProviderAntigravity)
}

// AntigravityHookDecision returns the stdout a hook must print for an agy event so agy never
// stalls or denies a tool because of GOrca.
func AntigravityHookDecision(eventName string) string {
	switch eventName {
	case "Stop":
		return AntigravityStopDecision
	case "PreToolUse":
		return AntigravityPreToolUseDecision
	}
	return "{}"
}

func quotePosixShellArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BuildAntigravityHookCommand returns the command stored for one agy event. agy tokenizes hook
// commands into argv, so the shell itself is the executable. A missing script drains stdin and
// still returns the neutral PreToolUse decision.
func BuildAntigravityHookCommand(eventName string) string {
	script := `"$HOME/.gorca/agent-hooks/` + ProviderAntigravity + `-hook.sh"`
	fallback := "cat >/dev/null 2>&1 || true"
	if eventName == "PreToolUse" {
		fallback = "printf '%s\\n' " + quotePosixShellArg(AntigravityPreToolUseDecision) + "; " + fallback
	}
	inner := `GORCA_HOOK_PPID="${PPID:-}"; export GORCA_HOOK_PPID; ` +
		`if [ -f ` + script + ` ] && [ -r ` + script + ` ]; then ` +
		EnvAntigravityEvent + `=` + eventName + ` /bin/sh ` + script + `; else ` + fallback + `; fi`
	return "/bin/sh -c " + quotePosixShellArg(inner)
}

func buildAntigravityScriptContent() string {
	lines := []string{
		"#!/bin/sh",
		"# " + managedScriptMarker,
		// Answer agy first and always exit 0 so no later failure can block or deny it.
		`case "${` + EnvAntigravityEvent + `:-}" in`,
		`  Stop) printf '%s\n' '` + AntigravityStopDecision + `' ;;`,
		`  PreToolUse) printf '%s\n' '` + AntigravityPreToolUseDecision + `' ;;`,
		`  *) printf '{}\n' ;;`,
		`esac`,
		`GORCA_HOOK_PPID="${GORCA_HOOK_PPID:-${PPID:-}}"`,
		`export GORCA_HOOK_PPID`,
		`if [ -z "${GORCA_AGENT_HOOK_AUTH:-}" ] || [ -z "${GORCA_AGENT_HOOK_DISCOVERY:-}" ]; then`,
		`  cat >/dev/null 2>&1 || true`,
		`  exit 0`,
		`fi`,
		`if [ -n "${GORCA_AGENT_HOOK_HELPER:-}" ] && [ -x "${GORCA_AGENT_HOOK_HELPER}" ]; then`,
		`  "${GORCA_AGENT_HOOK_HELPER}" --gorca-agent-hook ` + ProviderAntigravity + ` >/dev/null 2>&1 || true`,
		`  exit 0`,
		`fi`,
		`ORCA_CLI_COMMAND="${GORCA_CLI_COMMAND:-${ORCA_CLI_COMMAND:-}}"`,
		`if [ -n "${ORCA_CLI_COMMAND:-}" ] && [ -x "${ORCA_CLI_COMMAND}" ]; then`,
		`  "${ORCA_CLI_COMMAND}" --gorca-agent-hook ` + ProviderAntigravity + ` >/dev/null 2>&1 || true`,
		`  exit 0`,
		`fi`,
		`cat >/dev/null 2>&1 || true`,
		`exit 0`,
	}
	return StampManagedArtifact(strings.Join(lines, "\n"), "#")
}

func buildAntigravityDefinition(homeDir, goos string, spec antigravityEventSpec) (json.RawMessage, error) {
	handler := map[string]any{
		"type":    "command",
		"command": antigravityHookCommand(homeDir, goos, spec.Name),
		"timeout": antigravityHookTimeoutSeconds,
	}
	if spec.Tool {
		return marshalJSONNoEscapeCompact(map[string]any{
			"matcher": "*",
			"hooks":   []any{handler},
		})
	}
	return marshalJSONNoEscapeCompact(handler)
}

// stripGorcaAntigravityDefinitions removes GOrca's handlers from one event's definitions,
// keeping user handlers that share a matcher group.
func stripGorcaAntigravityDefinitions(defs []json.RawMessage) (kept []json.RawMessage, removed bool) {
	for _, raw := range defs {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) == nil {
			var cmd string
			if json.Unmarshal(obj["command"], &cmd) == nil && isGorcaAntigravityCommand(cmd) {
				removed = true
				continue
			}
			if _, nested := obj["hooks"]; nested {
				cleaned, keep, r := stripManagedCommandFromGroup(raw, isGorcaAntigravityCommand)
				if len(r) > 0 {
					removed = true
				}
				if keep {
					kept = append(kept, cleaned)
				}
				continue
			}
		}
		kept = append(kept, raw)
	}
	return kept, removed
}

func parseHooksJSONTop(previous []byte, existed bool) (map[string]json.RawMessage, error) {
	top := make(map[string]json.RawMessage)
	trimmed := strings.TrimPrefix(strings.TrimSpace(string(previous)), "\ufeff")
	if existed && trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &top); err != nil || top == nil {
			return nil, fmt.Errorf("could not parse Antigravity hooks.json: %w", err)
		}
	}
	return top, nil
}

func readAntigravityBundle(top map[string]json.RawMessage) map[string][]json.RawMessage {
	bundle := make(map[string][]json.RawMessage)
	raw, ok := top[antigravityHookBundleName]
	if !ok {
		return bundle
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return bundle
	}
	for event, defsRaw := range obj {
		var defs []json.RawMessage
		if json.Unmarshal(defsRaw, &defs) == nil {
			bundle[event] = defs
		}
	}
	return bundle
}

func sameJSONValue(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ca, err1 := marshalJSONNoEscapeCompact(va)
	cb, err2 := marshalJSONNoEscapeCompact(vb)
	return err1 == nil && err2 == nil && string(ca) == string(cb)
}

func writeAntigravityBundle(top map[string]json.RawMessage, bundle map[string][]json.RawMessage) ([]byte, error) {
	if len(bundle) == 0 {
		delete(top, antigravityHookBundleName)
	} else {
		raw, err := marshalJSONNoEscapeCompact(bundle)
		if err != nil {
			return nil, err
		}
		top[antigravityHookBundleName] = raw
	}
	return marshalJSONNoEscapeIndent(top)
}

// InstallAntigravityHooks writes GOrca's managed hook script and merges GOrca's bundle into
// `~/.gemini/config/hooks.json`, preserving every other bundle and any user handler inside it.
// Re-running is a no-op when the file already holds the current entries.
func InstallAntigravityHooks(homeDir, goos string, backupStore *pristineBackupStore) error {
	for _, art := range antigravityManagedArtifacts(homeDir, goos) {
		if err := WriteOwnedArtifact(art.Path, []byte(art.Content), managedScriptMarker, art.Perm); err != nil {
			return err
		}
	}
	configPath := antigravityHooksJSONPath(homeDir)
	return MutateSharedConfigAtomically(configPath, true, func(previous []byte, existed bool) ([]byte, bool, error) {
		top, err := parseHooksJSONTop(previous, existed)
		if err != nil {
			return nil, false, err
		}
		bundle := readAntigravityBundle(top)
		hadGorca := false
		for event, defs := range bundle {
			kept, removed := stripGorcaAntigravityDefinitions(defs)
			if removed {
				hadGorca = true
			}
			if len(kept) == 0 {
				delete(bundle, event)
			} else {
				bundle[event] = kept
			}
		}
		for _, spec := range antigravityManagedEvents {
			def, err := buildAntigravityDefinition(homeDir, goos, spec)
			if err != nil {
				return nil, false, err
			}
			bundle[spec.Name] = append(bundle[spec.Name], def)
		}
		next, err := writeAntigravityBundle(top, bundle)
		if err != nil {
			return nil, false, err
		}
		if existed && sameJSONValue(previous, next) {
			return previous, false, nil
		}
		if existed && !hadGorca && backupStore != nil {
			backupStore.recordPreInstall(configPath, previous)
		}
		return next, true, nil
	})
}

// RemoveAntigravityHooks strips only GOrca's handlers from `~/.gemini/config/hooks.json` and
// deletes GOrca's unmodified managed script.
func RemoveAntigravityHooks(homeDir, goos string, backupStore *pristineBackupStore) error {
	configPath := antigravityHooksJSONPath(homeDir)
	cfgErr := MutateSharedConfigAtomically(configPath, false, func(previous []byte, existed bool) ([]byte, bool, error) {
		if !existed || strings.TrimSpace(string(previous)) == "" {
			return previous, false, nil
		}
		top, err := parseHooksJSONTop(previous, existed)
		if err != nil {
			return nil, false, err
		}
		if _, ok := top[antigravityHookBundleName]; !ok {
			return previous, false, nil
		}
		bundle := readAntigravityBundle(top)
		changed := false
		for event, defs := range bundle {
			kept, removed := stripGorcaAntigravityDefinitions(defs)
			if removed {
				changed = true
			}
			if len(kept) == 0 {
				delete(bundle, event)
			} else {
				bundle[event] = kept
			}
		}
		if !changed {
			return previous, false, nil
		}
		next, err := writeAntigravityBundle(top, bundle)
		if err != nil {
			return nil, false, err
		}
		if backupStore != nil {
			if orig, ok := backupStore.restoreIfEquivalent(configPath, next); ok {
				return orig, true, nil
			}
		}
		return next, true, nil
	})
	errs := []error{cfgErr}
	for _, art := range antigravityManagedArtifacts(homeDir, goos) {
		errs = append(errs, RemoveOwnedArtifact(art.Path, managedScriptMarker))
	}
	return errors.Join(errs...)
}

// InspectAntigravityStatus reports agy hook readiness without mutating disk state.
func InspectAntigravityStatus(homeDir, goos string, enabled bool) ProviderStatus {
	configPath := antigravityHooksJSONPath(homeDir)
	st, ok := inspectProviderPreflight(ProviderAntigravity, homeDir, configPath, enabled)
	if !ok {
		return st
	}
	for _, art := range antigravityManagedArtifacts(homeDir, goos) {
		if okArt, detail := inspectManagedRegularArtifact(
			art.Path,
			managedScriptMarker,
			"GOrca Antigravity hook script is not installed yet.",
			"Refused customized Antigravity hook script; revert or remove it manually.",
		); !okArt {
			st.State = "error"
			st.Detail = detail
			return st
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		st.State = "error"
		st.Detail = "Antigravity hooks.json has not been configured yet."
		return st
	}
	top, err := parseHooksJSONTop(raw, true)
	if err != nil {
		st.State = "error"
		st.Detail = "Could not parse Antigravity hooks.json."
		return st
	}
	bundle := readAntigravityBundle(top)
	var missing []string
	for _, spec := range antigravityManagedEvents {
		want := antigravityHookCommand(homeDir, goos, spec.Name)
		found := false
		for _, def := range bundle[spec.Name] {
			var obj struct {
				Command string `json:"command"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			}
			if json.Unmarshal(def, &obj) != nil {
				continue
			}
			if obj.Command == want {
				found = true
			}
			for _, h := range obj.Hooks {
				if h.Command == want {
					found = true
				}
			}
		}
		if !found {
			missing = append(missing, spec.Name)
		}
	}
	if len(missing) > 0 {
		st.State = "error"
		st.Detail = "Missing GOrca Antigravity hook entries: " + strings.Join(missing, ", ")
		return st
	}
	st.State = "ready"
	return st
}

func isAntigravityFeedbackTool(toolName string) bool {
	return toolName == "ask_question" || toolName == "ask_permission"
}

// NormalizeAntigravityPayload maps one agy hook invocation to a bounded EventRequest:
// PreInvocation opens a turn, tool and invocation events keep it working, a feedback tool
// waits on the user, and Stop ends the turn unless agy reports helpers still running.
// The prompt and the final assistant text fall back to the transcript, as in Orca.
func NormalizeAntigravityPayload(eventName string, raw []byte, targetRuntimeID string, agentPID int) *EventRequest {
	m := map[string]any{}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if json.Unmarshal(raw, &m) != nil || m == nil {
			m = map[string]any{}
		}
	}
	if strings.TrimSpace(eventName) == "" {
		eventName = readStringField(m, "hook_event_name", "event_name")
	}
	var toolName string
	var toolArgs map[string]any
	var toolInputSource any
	if tc, ok := m["toolCall"].(map[string]any); ok {
		toolName = readStringField(tc, "name", "toolName", "tool_name")
		toolArgs, _ = tc["args"].(map[string]any)
		toolInputSource = tc["args"]
	}
	toolName = TruncateUTF8(strings.TrimSpace(toolName), MaxToolNameBytes)
	userInput := readStringField(
		m,
		"lastUserInput",
		"last_user_input",
		"prompt",
		"user_prompt",
		"userPrompt",
		"initial_prompt",
		"initialPrompt",
		"user_message",
	)
	conversationID := SanitizeOpaqueID(readStringField(m, "conversationId", "conversation_id"), MaxOpaqueIDBytes)
	transcriptPath := readStringField(m, "transcriptPath", "transcript_path")
	parentID := readStringField(m, "parentConversationId", "parent_conversation_id")
	rootID := readStringField(m, "rootConversationId", "root_conversation_id")
	reason := strings.ToLower(readStringField(m, "terminationReason", "termination_reason"))

	var kind string
	stopStillBusy := false
	switch eventName {
	case "PreInvocation":
		kind = KindPromptStart
	case "PostInvocation", "PostToolUse":
		kind = KindWorking
	case "PreToolUse":
		kind = KindWorking
		if isAntigravityFeedbackTool(toolName) {
			kind = KindWaiting
		}
	case "Stop":
		kind = KindTurnEnd
		if v, ok := m["fullyIdle"].(bool); ok && !v {
			stopStillBusy = true
		} else if v, ok := m["fully_idle"].(bool); ok && !v {
			stopStillBusy = true
		}
		if stopStillBusy {
			kind = KindWorking
		}
	default:
		return nil
	}

	ev := &EventRequest{
		Version:          ProtocolVersion,
		Provider:         ProviderAntigravity,
		Kind:             kind,
		SessionID:        conversationID,
		TargetRuntimeID:  SanitizeOpaqueID(targetRuntimeID, MaxOpaqueIDBytes),
		ToolName:         toolName,
		AgentPID:         agentPID,
		HasUserInput:     userInput != "",
		StopStillBusy:    stopStillBusy,
		AntigravityEvent: eventName,
		AntigravityChild: parentID != "" && parentID != conversationID ||
			rootID != "" && conversationID != "" && rootID != conversationID,
		AntigravityFailed: reason == "error" || reason == "user_canceled" || readStringField(m, "error") != "",
	}
	if transcriptPath != "" && len(transcriptPath) <= 4096 {
		ev.AntigravityTranscriptPath = transcriptPath
	}
	if !ev.AntigravityChild {
		prompt := extractAntigravityUserRequest(userInput)
		if prompt == "" && kind == KindPromptStart {
			prompt = ReadLastUserPromptFromTranscript(transcriptPath)
		}
		if !IsSyntheticPrompt(prompt) {
			ev.TitleSource = TruncateUTF8(prompt, MaxTitleInputBytes)
		}
	}
	if eventName == "PreToolUse" || eventName == "PostToolUse" {
		// Orca's extractAntigravityToolFields (antigravity-tool-fields.ts:31-41).
		ev.ToolInput = DeriveToolInputPreview(toolName, toolInputSource)
		if ev.ToolInput == "" {
			ev.ToolInput = DeriveFallbackToolInputPreview(toolInputSource)
		}
	}
	if eventName == "Stop" && !stopStillBusy {
		msg := readStringField(m, "last_assistant_message")
		if msg == "" {
			msg = ReadLastAssistantFromTranscript(transcriptPath)
		}
		ev.LastAssistantMessage = NormalizeAssistantMessage(msg)
	}
	ev.BackgroundCommandKey = antigravityBackgroundCommandKey(eventName, toolName, conversationID, m["stepIdx"], toolArgs)
	ev.BackgroundCommandEnded = ev.BackgroundCommandKey != "" && eventName == "PostToolUse"
	return ev
}

// antigravityBackgroundCommandKey names a run_command step whose PostToolUse may arrive only
// when the command exits. Daemons are never expected to exit, so they are not tracked.
func antigravityBackgroundCommandKey(eventName, toolName, conversationID string, stepIdx any, args map[string]any) string {
	if toolName != "run_command" || conversationID == "" || (eventName != "PreToolUse" && eventName != "PostToolUse") {
		return ""
	}
	step, ok := stepIdx.(float64)
	if !ok {
		return ""
	}
	if eventName == "PreToolUse" {
		if daemon, ok := args["IsDaemon"].(bool); ok && daemon {
			return ""
		}
	}
	return conversationID + ":" + strconv.FormatFloat(step, 'f', -1, 64)
}

// IsAntigravitySubagentTool reports agy tools that start or message a helper agent, whose
// hooks then fire inside the parent pane under their own conversation ID.
func IsAntigravitySubagentTool(toolName string) bool {
	switch toolName {
	case "invoke_subagent", "send_message", "manage_subagents", "swarm", "swarm_wait", "post_message", "read_board", "run_workflow":
		return true
	}
	return false
}
