package orcarpc

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// MaxLocalFrameBytes matches Orca's local NDJSON transport limit (1 MiB).
const MaxLocalFrameBytes = 1 << 20

// ExpectedRuntimeSource carries runtime source fence fields (`{sourceId, runtimeId}`).
type ExpectedRuntimeSource struct {
	SourceID  string `json:"sourceId,omitempty"`
	RuntimeID string `json:"runtimeId,omitempty"`
}

// Request matches ref/orca/src/main/runtime/rpc/core.ts RpcRequest.
type Request struct {
	ID                    string                 `json:"id"`
	AuthToken             string                 `json:"authToken,omitempty"`
	Method                string                 `json:"method"`
	Params                any                    `json:"params,omitempty"`
	ExecutionHost         any                    `json:"executionHost,omitempty"`
	ExpectedRuntimeSource *ExpectedRuntimeSource `json:"expectedRuntimeSource,omitempty"`
}

// EnvelopeMeta carries runtime identity metadata from Orca.
type EnvelopeMeta struct {
	RuntimeID string `json:"runtimeId"`
}

// RPCError matches ref/orca/src/main/runtime/rpc/core.ts RpcFailure.error.
type RPCError struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("orca rpc error [%s]: %s", e.Code, RedactSecrets(e.Message))
}

// Response matches ref/orca/src/main/runtime/rpc/core.ts RpcResponse.
type Response struct {
	ID        string          `json:"id"`
	OK        bool            `json:"ok"`
	Result    json.RawMessage `json:"result,omitempty"`
	Streaming bool            `json:"streaming,omitempty"`
	Error     *RPCError       `json:"error,omitempty"`
	Meta      *EnvelopeMeta   `json:"_meta,omitempty"`
	Keepalive bool            `json:"_keepalive,omitempty"`
}

// WebRuntimeClientCapabilities mirrors WEB_RUNTIME_CLIENT_CAPABILITIES in
// ref/orca/src/shared/remote-runtime/protocol/web-runtime-client-capabilities.ts
// so orcad unlocks full structured chat (including non-Claude/Codex registered agents),
// session tabs, worktrees, git graph, and orchestration person approvals.
var WebRuntimeClientCapabilities = []string{
	"layout.git-graph-tab.v1",
	"git.conflict-operation.revert.v1",
	"agent-session.commands-on-request.v1",
	"agent-session.structured.v1",
	"agent-session.structured.claude.v1",
	"agent-session.structured.registered-agents.v1",
	"agent-session.structured.pi-dialogs.v1",
	"agent-session.structured.client-launch-mode.v1",
	"agent-session.create.message.v1",
	"agent-session.send.pending-result.v1",
	"agent-session.send.accepted.v1",
	"agent-session.optional-model.v1",
	"agent-session.coherent-model-catalog.v1",
	"agent-session.model-catalog.progress.v1",
	"agent-session.current-requests.v1",
	"agent-session.snapshot-catch-up.v1",
	"agent-session.turn-item.v1",
	"agent-session.queued-image-cards.v1",
	"agent-session.background-task.stop.v1",
	"agent-session.background-task.row-stop.v1",
	"agent-session.background-task.child-views.v1",
	"agent-session.structured.availability.v1",
	"agent-session.structured.hold.v1",
	"agent-session.structured.reveal.v1",
	"agent-session.structured.rename.v1",
	"agent-session.structured.regenerate-name.v1",
	"agent-session.structured.resume-history.v1",
	"agent-session.structured.resume-linked-cwd.v1",
	"agent-session.structured.resume-subfolder-cwd.v1",
	"agent-session.attachments.v1",
	"agent-session.item-detail.v1",
	"agent-session.rewind.v1",
	"agent-session.status-feed.v1",
	"session-tabs.close-intent.v1",
	"session-tabs.split-group-placement.v1",
	"session-tabs.retirement-proof-delta.v1",
	"session-tabs.tab-delta.v1",
	"terminal.agent-id.v1",
	"worktree.background-removal.v1",
	"worktree.github-pr-suppression.v1",
	"worktree.visibility-defaults.v1",
	"worktree.visibility-source-defaults.v1",
	"orchestration.person-approvals.v1",
	"e2ee.v2.aes-256-gcm.v1",
	"e2ee.v2.token-capabilities.v1",
	"transport.compressed-frames.v1",
	"rpc.staged-reply.v1",
	"pairing.device-key.v1",
	"pairing.ticket-exchange.v1",
	"network.portForward.v1",
	"network.browserTunnel.window.v2",
}

// LegacyAgentSessionFramesCapability is what GOrca's own UI (Client) adds to its capabilities: it
// reads agentSession.subscribe as item/delta/end frames. Every other client, this package's
// default WSClient included, gets Orca's snapshot/batch/reset/end frames
// (orcadserver/agent_sessions_wire.go).
const LegacyAgentSessionFramesCapability = "gorca.agent-session.legacy-frames.v1"

// LoopbackRuntimeClientCapabilities mirrors WebRuntimeClientCapabilities without
// "transport.compressed-frames.v1" so local loopback connections skip redundant gzip overhead.
var LoopbackRuntimeClientCapabilities = func() []string {
	out := make([]string, 0, len(WebRuntimeClientCapabilities))
	for _, capName := range WebRuntimeClientCapabilities {
		if capName == "transport.compressed-frames.v1" {
			continue
		}
		out = append(out, capName)
	}
	return out
}()

var (
	rePairingCode = regexp.MustCompile(`orca://pair\?code=[A-Za-z0-9_-]+`)
	reTokenField  = regexp.MustCompile(`("(?:authToken|deviceToken|exchangeToken|token|pairingUrl|inviteToken)"\s*:\s*")[^"]+(")`)
)

// RedactSecrets strips bearer tokens and pairing URLs from diagnostic strings.
func RedactSecrets(s string) string {
	s = rePairingCode.ReplaceAllString(s, "orca://pair?code=[REDACTED]")
	s = reTokenField.ReplaceAllString(s, `${1}[REDACTED]${2}`)
	return s
}
