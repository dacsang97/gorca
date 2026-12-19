package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// debugRPCMaxResult bounds one `gorca debug rpc` result, so a large terminal
// read cannot flood an agent's context or a paired connection.
const debugRPCMaxResult = 256 << 10

// dispatchDebug serves the read-only gorca.debug.* methods behind `gorca debug`.
// They answer only while Developer Mode is on, for the local owner and for
// paired desktops alike; phones are refused before this by the method catalog.
func (s *runtimeServer) dispatchDebug(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	if s.developer == nil {
		return nil, rpcError("debug_unsupported", "This runtime cannot be debugged with gorca debug")
	}
	if !s.developer.enabled() {
		return nil, rpcError("developer_mode_required", "Developer Mode is off on this computer. Turn it on in GOrca Settings → Developer to allow gorca debug.")
	}
	switch req.Method {
	case "gorca.debug.status":
		return s.debugStatus(ctx, principal), nil
	case "gorca.debug.listLogs":
		return map[string]any{"logs": developerLogFiles(s.developer.root)}, nil
	case "gorca.debug.readLog":
		var in developerReadLogArgs
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &in) != nil {
			return nil, rpcError("invalid_argument", "Invalid log read parameters")
		}
		text, err := readDeveloperLog(s.developer.root, in, time.Now())
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error())
		}
		return map[string]any{"text": orcarpc.RedactSecrets(text)}, nil
	case "gorca.debug.rpc":
		return s.debugRPC(ctx, principal, req.Params)
	}
	return nil, rpcError("method_not_found", "Unknown debug method")
}

func (s *runtimeServer) debugStatus(ctx context.Context, principal *paired.Principal) map[string]any {
	d := s.developer
	out := map[string]any{
		"build":            d.build(),
		"version":          orcad.GoCandidateVersion,
		"runtimeId":        s.id,
		"pid":              os.Getpid(),
		"startedAt":        d.started.Format(time.RFC3339),
		"uptime":           time.Since(d.started).Round(time.Second).String(),
		"platform":         runtime.GOOS + "/" + runtime.GOARCH,
		"goVersion":        runtime.Version(),
		"profileRoot":      d.root,
		"orcadBinary":      s.opts.OrcadBinary,
		"helperGeneration": s.opts.HelperGeneration,
		"logs":             developerLogFiles(d.root),
	}
	// Tailscale details stay with the owner, as gorca.tailnet.status does.
	if principal == nil && s.tailnet != nil {
		tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		out["tailnet"] = s.tailnet.status(tctx)
	}
	return out
}

// debugRPC runs one allow-listed read-only method as the caller: the local
// owner through the owner dispatcher, a paired client with its own
// permissions, so debugging never widens what a paired device may read.
func (s *runtimeServer) debugRPC(ctx context.Context, principal *paired.Principal, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var in struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil {
		return nil, rpcError("invalid_argument", "method is required")
	}
	if _, ok := orcarpc.DebugRPCMethods[in.Method]; !ok {
		return nil, rpcError("invalid_argument", "Method "+in.Method+" is not available to gorca debug; use one of the read-only methods listed by gorca debug rpc --help")
	}
	if len(in.Params) == 0 || string(in.Params) == "null" {
		in.Params = json.RawMessage("{}")
	}
	inner := localrpc.Request{ID: "debug-rpc", Method: in.Method, Params: in.Params}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var (
		out    any
		rpcErr *orcarpc.RPCError
	)
	if principal == nil {
		out, rpcErr = s.dispatchLocal(ctx, inner)
	} else {
		if rpcErr = authorizeCallerForMethod(principal, in.Method); rpcErr != nil {
			return nil, rpcErr
		}
		out, rpcErr = s.dispatch(ctx, principal, inner)
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, rpcError("runtime_error", "Could not encode the result")
	}
	text := orcarpc.RedactSecrets(string(encoded))
	truncated := false
	if len(text) > debugRPCMaxResult {
		text, truncated = text[:debugRPCMaxResult], true
	}
	return map[string]any{"method": in.Method, "result": text, "truncated": truncated}, nil
}
