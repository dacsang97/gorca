// Package agenthooks defines the versioned local hook protocol, discovery file
// verification, command-hook helpers, and provider config adapters for GOrca.
package agenthooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	// ProtocolVersion identifies the host-local hook wire and discovery schema.
	ProtocolVersion = 1

	// HookHTTPPath is the sole loopback HTTP route accepted by the receiver.
	HookHTTPPath = "/v1/hook"

	// AuthHeader carries the pane-scoped capability to the loopback receiver.
	AuthHeader = "X-Gorca-Hook-Auth"

	// Environment variable names injected into Gorca PTYs when hooks are enabled.
	// Deliberately free of KEY/TOKEN/SECRET/PASSWORD substrings so subprocess env
	// scrubbers (e.g. Claude Code CLAUDE_CODE_SUBPROCESS_ENV_SCRUB) retain them.
	EnvHookAuth      = "GORCA_AGENT_HOOK_AUTH"
	EnvHookDiscovery = "GORCA_AGENT_HOOK_DISCOVERY"
	EnvHookHelper    = "GORCA_AGENT_HOOK_HELPER"
	EnvPiOwnerPID    = "GORCA_PI_STATUS_OWNED"
	EnvOmpOwnerPID   = "GORCA_OMP_STATUS_OWNED"

	MaxRequestBodyBytes = 64 * 1024
	MaxTitleInputBytes  = 512
	MaxOpaqueIDBytes    = 128
	MaxToolNameBytes    = 64
	// MaxAssistantMessageRunes bounds the final assistant text carried by a turn-end event
	// (Orca's AGENT_STATUS_ASSISTANT_MESSAGE_MAX_LENGTH).
	MaxAssistantMessageRunes = 8000
	MaxDerivedTitleRune      = 56
)

// Supported managed hook providers.
const (
	ProviderCodex  = "codex"
	ProviderClaude = "claude"
	ProviderPi     = "pi"
	ProviderOmp    = "omp"
	// ProviderAntigravity is Antigravity CLI, launched as `agy`.
	ProviderAntigravity = "antigravity"
)

// Normalized lifecycle event kinds.
const (
	KindSessionStart = "session_start"
	KindChildUpdate  = "child_update"
	KindPromptStart  = "prompt_start"
	KindWorking      = "working"
	KindWaiting      = "waiting"
	KindBlocked      = "blocked"
	KindTurnEnd      = "turn_end"
	KindSessionEnd   = "session_end"
)

// SupportedProviders lists all allowlisted managed hook providers in UI display order.
var SupportedProviders = []string{
	ProviderCodex,
	ProviderClaude,
	ProviderPi,
	ProviderOmp,
	ProviderAntigravity,
}

// IsValidProvider reports whether p is an allowlisted managed hook provider.
func IsValidProvider(p string) bool {
	switch p {
	case ProviderCodex, ProviderClaude, ProviderPi, ProviderOmp, ProviderAntigravity:
		return true
	}
	return false
}

// IsValidEventKind reports whether k is a valid normalized hook event kind.
func IsValidEventKind(k string) bool {
	switch k {
	case KindSessionStart, KindPromptStart, KindWorking, KindWaiting, KindBlocked, KindTurnEnd, KindSessionEnd, KindChildUpdate:
		return true
	}
	return false
}

// DiscoveryRecord is published atomically at `<profileRoot>/agent-hooks/receiver.json` (mode 0600)
// so open PTYs can locate the current loopback receiver across `orcad` restarts.
type DiscoveryRecord struct {
	Version        int    `json:"version"`
	URL            string `json:"url"`
	ProfileRoot    string `json:"profileRoot"`
	InstallationID string `json:"installationId"`
	RuntimeID      string `json:"runtimeId"`
	PID            int    `json:"pid"`
	StartedAtMS    int64  `json:"startedAtMs"`
}

// EventRequest is the bounded, versioned event sent to the loopback receiver.
type EventRequest struct {
	Version              int    `json:"version"`
	Provider             string `json:"provider"`
	Kind                 string `json:"kind"`
	TitleSource          string `json:"titleSource,omitempty"`
	SessionID            string `json:"sessionId,omitempty"`
	TurnID               string `json:"turnId,omitempty"`
	Seq                  uint64 `json:"seq,omitempty"`
	RunGen               uint64 `json:"runGen,omitempty"`
	PiSessionEpoch       uint64 `json:"piSessionEpoch,omitempty"`
	TargetRuntimeID      string `json:"targetRuntimeId,omitempty"`
	HookStartedAtMS      int64  `json:"hookStartedAtMs,omitempty"`
	ToolName             string `json:"toolName,omitempty"`
	AgentPID             int    `json:"agentPid,omitempty"`
	ChildID              string `json:"childId,omitempty"`
	ChildState           string `json:"childState,omitempty"`
	ChildLabel           string `json:"childLabel,omitempty"`
	ChildParentSessionID string `json:"childParentSessionId,omitempty"`
	CodexTranscriptPath  string `json:"codexTranscriptPath,omitempty"`
	ChildTeammateName    string `json:"childTeammateName,omitempty"`
	// ChildToolActivity marks a Claude child update taken from a tool hook. It does not prove
	// that a SubagentStop will follow: built-in helpers such as web-fetch send only tool hooks.
	ChildToolActivity bool `json:"childToolActivity,omitempty"`
	// HasUserInput marks an Antigravity event that carries the user's input, which is how a
	// top-level conversation is told apart from a helper agent running inside the same pane.
	HasUserInput bool `json:"hasUserInput,omitempty"`
	// StopStillBusy marks an Antigravity Stop that agy reported with helpers or background
	// commands still running, so the turn stays open.
	StopStillBusy             bool   `json:"stopStillBusy,omitempty"`
	AntigravityEvent          string `json:"antigravityEvent,omitempty"`
	AntigravityChild          bool   `json:"antigravityChild,omitempty"`
	AntigravityFailed         bool   `json:"antigravityFailed,omitempty"`
	AntigravityTranscriptPath string `json:"antigravityTranscriptPath,omitempty"`
	// BackgroundCommandKey identifies an Antigravity run_command step
	// (`conversationId:stepIdx`). PreToolUse opens it and PostToolUse closes it; agy sends
	// that PostToolUse only when a backgrounded command exits.
	BackgroundCommandKey string `json:"backgroundCommandKey,omitempty"`
	// BackgroundCommandEnded marks the PostToolUse that closes BackgroundCommandKey.
	BackgroundCommandEnded bool `json:"backgroundCommandEnded,omitempty"`
	// LastAssistantMessage is the agent's final reply for a finished turn, normalized by
	// NormalizeAssistantMessage. Like Orca, it is published with the turn's done status.
	LastAssistantMessage string `json:"lastAssistantMessage,omitempty"`
	Interrupted          bool   `json:"interrupted,omitempty"`
	// TurnFailure is a hook diagnostic for completion alerts, not an assistant reply.
	TurnFailure string `json:"turnFailure,omitempty"`
	// ToolInput previews the arguments of the ToolName call (DeriveToolInputPreview). It only
	// feeds the agent alert body ("Using Bash: npm test"), as Orca's agentToolInput does.
	ToolInput string `json:"toolInput,omitempty"`
}

// ProviderStatus reports the per-agent installation and readiness state for Settings UI.
type ProviderStatus struct {
	Provider    string `json:"provider"`
	DisplayName string `json:"displayName"`
	State       string `json:"state"` // "ready" | "not_installed" | "unsupported" | "approval_required" | "disabled" | "error"
	Version     string `json:"version,omitempty"`
	BinaryPath  string `json:"binaryPath,omitempty"`
	ConfigPath  string `json:"configPath,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// SetupStatus is returned over the owner-local RPC for Settings UI.
type SetupStatus struct {
	Enabled        bool             `json:"enabled"`
	ReceiverActive bool             `json:"receiverActive"`
	ReopenRequired bool             `json:"reopenRequired"`
	Notice         string           `json:"notice,omitempty"`
	Providers      []ProviderStatus `json:"providers"`
}

// DiscoveryFilePath returns the private receiver discovery file path inside a profile root.
func DiscoveryFilePath(profileRoot string) string {
	return filepath.Join(profileRoot, "agent-hooks", "receiver.json")
}

// ValidateLoopbackHookURL verifies rawURL targets `http://127.0.0.1:<port>/v1/hook`.
func ValidateLoopbackHookURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("agenthooks: malformed receiver url")
	}
	if u.Scheme != "http" || u.Path != HookHTTPPath || u.RawQuery != "" || u.User != nil {
		return errors.New("agenthooks: invalid receiver url shape")
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil || host != "127.0.0.1" {
		return errors.New("agenthooks: receiver url must target 127.0.0.1")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return errors.New("agenthooks: invalid receiver port")
	}
	return nil
}

// ReadVerifiedDiscoveryFile validates private same-user file/dir ownership and modes,
// parses the versioned receiver record, and confirms the owning `orcad` process is live.
func ReadVerifiedDiscoveryFile(path string) (*DiscoveryRecord, error) {
	clean := strings.TrimSpace(path)
	if clean == "" || !filepath.IsAbs(clean) {
		return nil, errors.New("agenthooks: discovery path must be absolute")
	}
	if err := validatePrivateDiscoveryFile(clean); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return nil, err
	}
	if len(raw) > 8192 {
		return nil, errors.New("agenthooks: discovery file exceeds maximum size")
	}
	var rec DiscoveryRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("agenthooks: parse discovery file: %w", err)
	}
	if rec.Version != ProtocolVersion {
		return nil, fmt.Errorf("agenthooks: unsupported discovery version %d", rec.Version)
	}
	if err := ValidateLoopbackHookURL(rec.URL); err != nil {
		return nil, err
	}
	if rec.RuntimeID == "" || rec.PID <= 0 || rec.StartedAtMS <= 0 {
		return nil, errors.New("agenthooks: incomplete discovery metadata")
	}
	if !orcad.IsSameLiveProcess(rec.PID, rec.StartedAtMS) {
		return nil, errors.New("agenthooks: receiver owner process is no longer live")
	}
	return &rec, nil
}

// TruncateUTF8 bounds s to at most maxBytes of valid UTF-8 without splitting multi-byte
// codepoints, stripping NUL and non-whitespace control characters.
func TruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && width == 1 {
			i++
			continue
		}
		i += width
		if r == 0 || (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') {
			continue
		}
		var enc [utf8.UTFMax]byte
		n := utf8.EncodeRune(enc[:], r)
		if b.Len()+n > maxBytes {
			break
		}
		b.Write(enc[:n])
	}
	return b.String()
}

// SanitizeOpaqueID bounds an untrusted session/turn identifier to printable single-line UTF-8.
// Returned IDs are used strictly as in-memory/JSON map keys and never concatenated into file paths.
func SanitizeOpaqueID(s string, maxBytes int) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || maxBytes <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), maxBytes))
	for i := 0; i < len(trimmed); {
		r, width := utf8.DecodeRuneInString(trimmed[i:])
		if r == utf8.RuneError && width == 1 {
			return ""
		}
		i += width
		if unicode.IsControl(r) {
			return ""
		}
		var enc [utf8.UTFMax]byte
		n := utf8.EncodeRune(enc[:], r)
		if b.Len()+n > maxBytes {
			break
		}
		b.Write(enc[:n])
	}
	return b.String()
}

// IsSyntheticPrompt reports whether raw is a synthetic harness-injected envelope
// (compact summary, local command wrapper, or task notification) rather than a user prompt.
func IsSyntheticPrompt(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	return strings.HasPrefix(s, "<local-command-") ||
		strings.HasPrefix(s, "<command-name>") ||
		strings.HasPrefix(s, "<task-notification>") ||
		strings.HasPrefix(s, "This session is being continued from a previous conversation")
}

// DeriveConversationTitle derives a concise, single-line conversation title from bounded
// prompt or session-name text without retaining full prompt bodies.
func DeriveConversationTitle(raw string) string {
	bounded := strings.TrimSpace(TruncateUTF8(raw, MaxTitleInputBytes))
	if IsSyntheticPrompt(bounded) {
		return ""
	}
	if n := strings.IndexAny(bounded, "\n\r.!?;。！？；"); n >= 0 {
		bounded = bounded[:n]
	}
	var clean strings.Builder
	clean.Grow(len(bounded))
	for _, r := range bounded {
		if unicode.IsControl(r) || r == '\u200b' || r == '\ufeff' {
			clean.WriteByte(' ')
			continue
		}
		clean.WriteRune(r)
	}
	collapsed := strings.Join(strings.Fields(clean.String()), " ")
	if collapsed == "" {
		return ""
	}
	runes := []rune(collapsed)
	if len(runes) > MaxDerivedTitleRune {
		return strings.TrimSpace(string(runes[:MaxDerivedTitleRune-1])) + "…"
	}
	return collapsed
}
