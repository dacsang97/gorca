package codex

import (
	"encoding/json"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// obj is a JSON object read field by field: app-server frames vary by
// version, so a field of an unexpected type reads as absent instead of
// failing the frame.
type obj map[string]json.RawMessage

func parse(raw []byte) obj {
	var o obj
	if json.Unmarshal(raw, &o) != nil {
		return nil
	}
	return o
}

// raw is the value of k, nil when absent or null.
func (o obj) raw(k string) json.RawMessage {
	r := o[k]
	if len(r) == 0 || string(r) == "null" {
		return nil
	}
	return r
}

func (o obj) str(k string) string {
	var s string
	if json.Unmarshal(o[k], &s) != nil {
		return ""
	}
	return s
}

func (o obj) obj(k string) obj { return parse(o[k]) }

func (o obj) arr(k string) []json.RawMessage {
	var a []json.RawMessage
	if json.Unmarshal(o[k], &a) != nil {
		return nil
	}
	return a
}

func (o obj) flag(k string) bool {
	var b bool
	return json.Unmarshal(o[k], &b) == nil && b
}

func (o obj) num(k string) (int64, bool) {
	var n int64
	if o.raw(k) == nil || json.Unmarshal(o[k], &n) != nil {
		return 0, false
	}
	return n, true
}

// text is the string at k, or the strings and {text} parts of an array at k
// joined by sep.
func (o obj) text(k, sep string) string {
	if s := o.str(k); s != "" {
		return s
	}
	var parts []string
	for _, raw := range o.arr(k) {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			s = parse(raw).str("text")
		}
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, sep)
}

// request is a frame we send that the server answers under ID.
type request struct {
	Method string `json:"method"`
	ID     int64  `json:"id"`
	Params any    `json:"params,omitempty"`
}

// reply answers a server request under the id it came with, verbatim.
type reply struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func result(id json.RawMessage, v any) string {
	return agentwire.Frame(reply{ID: id, Result: v})
}

func refusal(id json.RawMessage, code int, message string) string {
	return agentwire.Frame(reply{ID: id, Error: &rpcError{Code: code, Message: message}})
}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type capabilities struct {
	ExperimentalAPI                bool                `json:"experimentalApi"`
	RequestAttestation             bool                `json:"requestAttestation"`
	McpServerOpenaiFormElicitation bool                `json:"mcpServerOpenaiFormElicitation"`
	Extensions                     map[string]struct{} `json:"extensions"`
}

type initializeParams struct {
	ClientInfo   clientInfo   `json:"clientInfo"`
	Capabilities capabilities `json:"capabilities"`
}

func initialize(version string) initializeParams {
	if version == "" {
		version = "0.0.0"
	}
	return initializeParams{
		ClientInfo: clientInfo{Name: "gorca_desktop", Title: "GOrca", Version: version},
		Capabilities: capabilities{
			ExperimentalAPI: true,
			Extensions:      map[string]struct{}{"openai/standard-form-input": {}},
		},
	}
}

const initialized = `{"method":"initialized"}`

type threadParams struct {
	ThreadID          string `json:"threadId,omitempty"`
	Cwd               string `json:"cwd,omitempty"`
	ApprovalPolicy    string `json:"approvalPolicy,omitempty"`
	Sandbox           string `json:"sandbox,omitempty"`
	ApprovalsReviewer string `json:"approvalsReviewer,omitempty"`
	ThreadSource      string `json:"threadSource,omitempty"`
	Model             string `json:"model,omitempty"`
	ExcludeTurns      bool   `json:"excludeTurns,omitempty"`
	LastTurnID        string `json:"lastTurnId,omitempty"`
}

type turnParams struct {
	ThreadID            string      `json:"threadId"`
	ClientUserMessageID string      `json:"clientUserMessageId"`
	Input               []inputItem `json:"input"`
	ApprovalPolicy      string      `json:"approvalPolicy,omitempty"`
	ApprovalsReviewer   string      `json:"approvalsReviewer,omitempty"`
	SandboxPolicy       any         `json:"sandboxPolicy,omitempty"`
	Model               string      `json:"model,omitempty"`
	Effort              string      `json:"effort,omitempty"`
	ServiceTier         string      `json:"serviceTier,omitempty"`
}

type inputItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
}

type interruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type sandboxPolicy struct {
	Type string `json:"type"`
}

type workspaceWrite struct {
	Type                string   `json:"type"`
	WritableRoots       []string `json:"writableRoots"`
	NetworkAccess       bool     `json:"networkAccess"`
	ExcludeTmpdirEnvVar bool     `json:"excludeTmpdirEnvVar"`
	ExcludeSlashTmp     bool     `json:"excludeSlashTmp"`
}

// permission maps a chat's permission to the thread fields and the per-turn
// sandbox policy. PermissionOwn sends none, so Codex's own config decides;
// accept-edits has no Codex equivalent and asks.
func permission(o agentwire.Options) (approval, sandbox, reviewer string, policy any) {
	switch o.Permission {
	case agentwire.PermissionOwn:
		return "", "", "", nil
	case agentwire.PermissionAuto:
		roots := make([]string, 0, 1+len(o.AddDirs))
		if o.Cwd != "" {
			roots = append(roots, o.Cwd)
		}
		roots = append(roots, o.AddDirs...)
		return "on-request", "workspace-write", "auto_review", workspaceWrite{Type: "workspaceWrite", WritableRoots: roots}
	case agentwire.PermissionFullAccess:
		return "never", "danger-full-access", "", sandboxPolicy{Type: "dangerFullAccess"}
	default:
		return "on-request", "read-only", "user", sandboxPolicy{Type: "readOnly"}
	}
}
