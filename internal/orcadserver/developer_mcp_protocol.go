package orcadserver

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

// MCP protocol revisions this stateless Streamable HTTP server speaks. The
// first is offered when a client asks for one it does not know.
var developerMCPProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

const developerMCPMaxBody = 1 << 20

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

// handler serves MCP at /mcp. Every request needs the profile's bearer token;
// browsers are refused (any Origin header) and, on loopback, so are foreign
// Host names, which closes DNS-rebinding paths into the token check.
func (d *developerMCPService) handler(tailnet bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != developerMCPPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "Browser origins are not allowed", http.StatusForbidden)
			return
		}
		if !tailnet && !isLoopbackHost(r.Host) {
			http.Error(w, "Unexpected Host header", http.StatusForbidden)
			return
		}
		token := d.token()
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		ok = ok && strings.EqualFold(scheme, "Bearer")
		if token == "" || !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="gorca-orcad"`)
			http.Error(w, "Missing or invalid bearer token", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			// Stateless server: no server-initiated stream and no sessions to end.
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, developerMCPMaxBody+1))
		if err != nil || len(body) > developerMCPMaxBody {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		body = bytes.TrimSpace(body)
		if len(body) > 0 && body[0] == '[' {
			writeMCP(w, mcpResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &mcpError{Code: -32600, Message: "Batch requests are not supported"}})
			return
		}
		var req mcpRequest
		if json.Unmarshal(body, &req) != nil {
			writeMCP(w, mcpResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &mcpError{Code: -32700, Message: "Parse error"}})
			return
		}
		if req.JSONRPC != "2.0" || req.Method == "" {
			writeMCP(w, mcpResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &mcpError{Code: -32600, Message: "Invalid JSON-RPC request"}})
			return
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			// Notifications (initialized, cancelled) need no answer.
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result, rpcErr := d.handleMCP(r, req)
		writeMCP(w, mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
	})
}

func writeMCP(w http.ResponseWriter, resp mcpResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

func (d *developerMCPService) handleMCP(r *http.Request, req mcpRequest) (any, *mcpError) {
	switch req.Method {
	case "initialize":
		var in struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &in)
		version := developerMCPProtocolVersions[0]
		if slices.Contains(developerMCPProtocolVersions, in.ProtocolVersion) {
			version = in.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo": map[string]any{
				"name":    "gorca-orcad",
				"title":   "GOrca Orcad debug (" + d.build() + ")",
				"version": orcad.GoCandidateVersion,
			},
			"instructions": "Debug a running GOrca. Start with gorca_status, then gorca_read_log for the " +
				"'orcad' (daemon) or 'desktop' (app window) log. Pass the returned cursor back to read only newer lines.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": developerMCPTools()}, nil
	case "tools/call":
		var in struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &in) != nil || in.Name == "" {
			return nil, &mcpError{Code: -32602, Message: "Expected a tool name"}
		}
		if len(in.Arguments) == 0 || string(in.Arguments) == "null" {
			in.Arguments = json.RawMessage("{}")
		}
		text, err, found := d.callTool(r.Context(), in.Name, in.Arguments)
		if !found {
			return nil, &mcpError{Code: -32602, Message: "Unknown tool: " + in.Name}
		}
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	}
	return nil, &mcpError{Code: -32601, Message: "Method not found: " + req.Method}
}
