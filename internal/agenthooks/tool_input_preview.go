package agenthooks

import (
	"strings"
	"unicode/utf8"
)

// MaxToolInputRunes bounds the one-line tool input preview (Orca's
// AGENT_STATUS_TOOL_INPUT_MAX_LENGTH, agent-status-field-normalization.ts:8).
const MaxToolInputRunes = 160

// toolInputKeysByTool names, per tool, the argument that best previews a call. It is
// Orca's TOOL_INPUT_KEYS_BY_TOOL (shared/agent-hook-listener/tool-input-preview.ts:3-75).
var toolInputKeysByTool = map[string][]string{
	"Read":                       {"file_path", "filePath", "path"},
	"Write":                      {"file_path", "filePath", "path"},
	"Create":                     {"file_path", "filePath", "path"},
	"Edit":                       {"file_path", "filePath", "path"},
	"Execute":                    {"command"},
	"MultiEdit":                  {"file_path", "filePath", "path"},
	"NotebookEdit":               {"notebook_path", "file_path", "filePath", "path"},
	"Bash":                       {"command"},
	"Glob":                       {"pattern"},
	"Grep":                       {"pattern"},
	"WebFetch":                   {"url"},
	"WebSearch":                  {"query"},
	"FetchUrl":                   {"url"},
	"read_file":                  {"file_path", "path"},
	"write_file":                 {"file_path", "path"},
	"read_many_files":            {"file_path", "paths", "path"},
	"edit_file":                  {"file_path", "path"},
	"replace":                    {"file_path", "path"},
	"run_shell_command":          {"command"},
	"run_command":                {"CommandLine", "command", "cmd"},
	"glob":                       {"pattern"},
	"search_file_content":        {"pattern"},
	"web_fetch":                  {"url"},
	"google_web_search":          {"query"},
	"exec_command":               {"cmd", "command"},
	"shell_command":              {"cmd", "command"},
	"run_terminal_cmd":           {"command"},
	"run_terminal_command":       {"command"},
	"search_replace":             {"file_path", "path", "filePath"},
	"write_to_file":              {"TargetFile", "path", "file_path"},
	"execute_code":               {"code", "command", "cmd"},
	"apply_patch":                {"path", "file_path"},
	"view_image":                 {"path", "file_path"},
	"AskUser":                    {"question", "prompt", "message"},
	"ask_user":                   {"question", "prompt", "message"},
	"AskUserQuestion":            {"questions", "question", "prompt", "message"},
	"ask_user_question":          {"questions", "question", "prompt", "message"},
	"bash":                       {"command"},
	"powershell":                 {"command"},
	"create":                     {"path", "file_path"},
	"read":                       {"path", "file_path"},
	"write":                      {"path", "file_path"},
	"edit":                       {"path", "file_path"},
	"view":                       {"path", "file_path"},
	"grep":                       {"pattern"},
	"web_search":                 {"query"},
	"fetch_content":              {"url"},
	"terminal":                   {"command"},
	"patch":                      {"path", "file_path"},
	"search_files":               {"query", "pattern", "path"},
	"browser_navigate":           {"url"},
	"browser_click":              {"target", "selector", "text"},
	"browser_type":               {"text", "target", "selector"},
	"session_search":             {"query"},
	"skill_manage":               {"action", "name", "file_path"},
	"Skill":                      {"skill"},
	"skill":                      {"skill"},
	"activate_skill":             {"name"},
	"delegate_task":              {"task", "prompt", "description"},
	"view_file":                  {"AbsolutePath", "path", "file_path"},
	"replace_file_content":       {"TargetFile", "path", "file_path"},
	"multi_replace_file_content": {"TargetFile", "path", "file_path"},
	"list_dir":                   {"DirectoryPath", "path"},
	"find_by_name":               {"SearchDirectory", "Pattern", "query"},
	"grep_search":                {"SearchPath", "Query", "query", "pattern"},
	"search_web":                 {"query"},
	"read_url_content":           {"Url", "url"},
	"manage_task":                {"TaskId", "Action"},
	"schedule":                   {"Prompt", "DurationSeconds", "CronExpression"},
	"ask_question":               {"question", "questions"},
	"ask_permission":             {"Action", "Target", "Reason"},
	"spawn_subagent":             {"prompt", "description", "subagent_type"},
	"open_page":                  {"url"},
}

// fallbackToolInputKeys is Orca's FALLBACK_TOOL_INPUT_KEYS (tool-input-preview.ts:77-101).
var fallbackToolInputKeys = []string{
	"command", "cmd", "code", "query", "pattern", "url", "path", "file_path", "filePath",
	"target", "selector", "text", "action", "name", "description", "CommandLine",
	"AbsolutePath", "TargetFile", "DirectoryPath", "SearchPath", "Query", "Url", "Prompt",
}

// ToolInputKeysByTool returns a copy of the per-tool preview keys, for the Pi-family
// extension, which previews tool input before it leaves the agent process.
func ToolInputKeysByTool() map[string][]string {
	out := make(map[string][]string, len(toolInputKeysByTool))
	for k, v := range toolInputKeysByTool {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// DeriveToolInputPreview picks the argument that previews a tool call, as Orca's
// deriveToolInputPreview (tool-input-preview.ts:103-126): a string input is its own
// preview; otherwise the tool's first non-blank listed string argument.
func DeriveToolInputPreview(toolName string, input any) string {
	if s, ok := input.(string); ok {
		return NormalizeToolInputPreview(s)
	}
	record, ok := input.(map[string]any)
	if !ok || toolName == "" {
		return ""
	}
	preview := previewFromKeys(record, toolInputKeysByTool[toolName])
	if preview != "" || toolName != "apply_patch" {
		return preview
	}
	command, _ := record["command"].(string)
	envelope := strings.TrimSpace(command)
	if !strings.HasPrefix(envelope, "*** Begin Patch") {
		return ""
	}
	body, _, complete := strings.Cut(envelope, "*** End Patch")
	if !complete {
		return ""
	}
	for line := range strings.SplitSeq(body, "\n") {
		if header, path, ok := strings.Cut(line, " File:"); ok {
			switch header {
			case "*** Add", "*** Update", "*** Delete":
				return NormalizeToolInputPreview(path)
			}
		}
	}
	return ""
}

// DeriveFallbackToolInputPreview previews a call from common argument names when the tool
// is unknown (Orca's deriveFallbackToolInputPreview, tool-input-preview.ts:128-143).
func DeriveFallbackToolInputPreview(input any) string {
	if s, ok := input.(string); ok {
		return NormalizeToolInputPreview(s)
	}
	record, ok := input.(map[string]any)
	if !ok {
		return ""
	}
	return previewFromKeys(record, fallbackToolInputKeys)
}

func previewFromKeys(record map[string]any, keys []string) string {
	for _, key := range keys {
		if s, ok := record[key].(string); ok && strings.TrimSpace(s) != "" {
			return NormalizeToolInputPreview(s)
		}
	}
	return ""
}

// NormalizeToolInputPreview folds a preview to one line and caps it, as Orca's
// normalizeSingleLinePreview (agent-status-field-normalization.ts:51-88): trim, turn each
// run of line breaks into one space, and cut at MaxToolInputRunes.
func NormalizeToolInputPreview(s string) string {
	s = strings.TrimLeftFunc(s, isECMATrimSpace)
	var b strings.Builder
	runes := 0
	lineRun := false
	for i := 0; i < len(s) && runes < MaxToolInputRunes; {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '\r' || r == '\n' || r == '\u2028' || r == '\u2029' {
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			if !lineRun {
				b.WriteByte(' ')
				runes++
			}
			lineRun = true
			continue
		}
		b.WriteRune(r)
		runes++
		lineRun = false
	}
	if runes < MaxToolInputRunes {
		return strings.TrimRightFunc(b.String(), isECMATrimSpace)
	}
	return b.String()
}

// isECMATrimSpace reports the characters JavaScript's String.prototype.trim and the `\s`
// regex class treat as white space.
func isECMATrimSpace(r rune) bool {
	switch {
	case r == ' ', r >= '\t' && r <= '\r', r == 0xa0, r == 0x1680, r >= 0x2000 && r <= 0x200a,
		r == 0x2028, r == 0x2029, r == 0x202f, r == 0x205f, r == 0x3000, r == 0xfeff:
		return true
	}
	return false
}
