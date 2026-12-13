package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (c catalog) dispatchProfile(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	if c.state == nil {
		return nil, rpcError("runtime_error", "Profile store is not initialized")
	}
	switch req.Method {
	case "profile.discoverRoots":
		var p struct {
			Explicit string `json:"sourceRoot"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		roots, ambiguous, err := profile.DiscoverOrcaRoots(p.Explicit)
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error())
		}
		return map[string]any{"roots": roots, "ambiguous": ambiguous}, nil

	case "profile.previewImport":
		var p struct {
			SourceRoot string `json:"sourceRoot"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid preview arguments")
		}
		src := strings.TrimSpace(p.SourceRoot)
		var ambigRoots []profile.DiscoveredRoot
		if src == "" {
			c.state.mu.RLock()
			src = c.state.defaultSource
			c.state.mu.RUnlock()
		}
		if src == "" {
			roots, ambiguous, err := profile.DiscoverOrcaRoots("")
			if err != nil {
				return nil, rpcError("runtime_error", err.Error())
			}
			if ambiguous {
				return &profile.MigrationPreview{AmbiguousRoots: roots}, nil
			}
			if len(roots) == 0 {
				return nil, rpcError("not_found", "No installed Orca profile directory found")
			}
			src = roots[0].Path
			ambigRoots = roots
		}
		preview, err := profile.PreviewSourceRoot(ctx, src)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		if len(ambigRoots) > 1 {
			preview.AmbiguousRoots = ambigRoots
		}
		return preview, nil

	case "profile.quitSourceOrca":
		c.state.importMu.Lock()
		defer c.state.importMu.Unlock()

		var p struct {
			SourceRoot     string `json:"sourceRoot"`
			CloseTerminals bool   `json:"closeTerminals"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid quitSourceOrca arguments")
		}
		src := strings.TrimSpace(p.SourceRoot)
		if src == "" {
			c.state.mu.RLock()
			src = c.state.defaultSource
			c.state.mu.RUnlock()
		}
		if src == "" {
			roots, ambiguous, err := profile.DiscoverOrcaRoots("")
			if err != nil {
				return nil, rpcError("runtime_error", err.Error())
			}
			if ambiguous {
				return nil, rpcError("ambiguous_source_root", profile.ErrAmbiguousSourceRoot.Error())
			}
			if len(roots) == 0 {
				return nil, rpcError("not_found", "No installed Orca profile directory found")
			}
			src = roots[0].Path
		}
		if pathsOverlap(c.state.candidateRoot, src) || pathsOverlap(src, c.state.candidateRoot) {
			return nil, rpcError("invalid_argument", "Candidate profile must not overlap source Orca root")
		}
		res, err := profile.QuitSourceOrca(ctx, src, p.CloseTerminals)
		if err != nil {
			var blockerErr *profile.BlockerError
			if errors.As(err, &blockerErr) {
				return nil, rpcError("source_orca_busy", blockerErr.Error())
			}
			if errors.Is(err, profile.ErrSourcePtyBusy) {
				return nil, rpcError("source_terminals_busy", err.Error())
			}
			return nil, rpcError("runtime_error", err.Error())
		}
		return res, nil

	case "profile.runImport":
		c.state.importMu.Lock()
		defer c.state.importMu.Unlock()

		var p struct {
			SourceRoot     string `json:"sourceRoot"`
			ConfirmCutover bool   `json:"confirmCutover"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid import arguments")
		}
		src := strings.TrimSpace(p.SourceRoot)
		if src == "" {
			c.state.mu.RLock()
			src = c.state.defaultSource
			c.state.mu.RUnlock()
		}
		if src == "" {
			roots, ambiguous, err := profile.DiscoverOrcaRoots("")
			if err != nil {
				return nil, rpcError("runtime_error", err.Error())
			}
			if ambiguous {
				return nil, rpcError("ambiguous_source_root", profile.ErrAmbiguousSourceRoot.Error())
			}
			if len(roots) == 0 {
				return nil, rpcError("not_found", "No installed Orca profile directory found")
			}
			src = roots[0].Path
		}
		if pathsOverlap(c.state.candidateRoot, src) || pathsOverlap(src, c.state.candidateRoot) {
			return nil, rpcError("invalid_argument", "Candidate profile must not overlap source Orca root")
		}
		// Quiesce background automations and close open persistent SQLite handles BEFORE import stages/publishes profile-state.db.
		if c.server != nil && c.server.automations != nil {
			c.server.automations.Quiesce()
		}
		_ = c.Close()
		if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
			SourceRoot:    src,
			CandidateRoot: c.state.candidateRoot,
			// Copying the workspace is read-only and works while Orca is open; only the pairing
			// handoff rotates Orca's identity and therefore needs Orca closed.
			RequireExclusiveFence: p.ConfirmCutover,
			ConfirmCutover:        p.ConfirmCutover,
		}); err != nil {
			var blockerErr *profile.BlockerError
			if errors.As(err, &blockerErr) {
				return nil, rpcError("source_orca_busy", blockerErr.Error())
			}
			if errors.Is(err, profile.ErrSourcePtyBusy) {
				return nil, rpcError("source_terminals_busy", err.Error())
			}
			return nil, rpcError("migration_failed", err.Error())
		}
		return c.finishProfileSetup(ctx)

	case "profile.startFresh":
		c.state.importMu.Lock()
		defer c.state.importMu.Unlock()

		if c.currentStore() != nil {
			return nil, rpcError("profile_already_initialized", "GOrca already has a profile")
		}
		candidateState, err := profile.InspectCandidateMigrationState(c.state.candidateRoot)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		if candidateState != profile.CandidateStateUnmigrated {
			return nil, rpcError("profile_already_initialized", "GOrca already has a profile")
		}
		journal, err := profile.ReadCutoverJournal(c.state.candidateRoot)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, rpcError("runtime_error", err.Error())
		}
		if journal != nil && journal.State != "aborted" && journal.State != "rolled_back" {
			return nil, rpcError("migration_recovery_required", "Restart GOrca to recover the previous import before starting fresh")
		}
		if err := initFreshEmptyCandidateStore(ctx, c.state.candidateRoot); err != nil {
			return nil, rpcError("profile_setup_failed", err.Error())
		}
		return c.finishProfileSetup(ctx)

	case "profile.list":
		return c.profileListPayload(), nil

	case "profile.setActive":
		var p struct {
			ProfileID string `json:"profileId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.ProfileID) == "" {
			return nil, rpcError("invalid_argument", "profileId is required")
		}
		store := c.currentStore()
		if store == nil {
			return nil, rpcError("migration_required", "Complete profile migration before switching profiles")
		}
		if c.server != nil && c.server.automations != nil {
			c.server.automations.Quiesce()
		}
		if _, err := store.SetActiveProfile(ctx, strings.TrimSpace(p.ProfileID)); err != nil {
			if c.server != nil && c.server.automations != nil {
				rCtx := ctx
				if c.server.runCtx != nil {
					rCtx = c.server.runCtx
				}
				c.server.automations.Start(rCtx)
			}
			return nil, rpcError("invalid_argument", err.Error())
		}
		if c.server != nil && c.server.automations != nil {
			rCtx := ctx
			if c.server.runCtx != nil {
				rCtx = c.server.runCtx
			}
			c.server.automations.OnProfileSwitched(rCtx)
		}
		return c.profileListPayload(), nil

	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}

// finishProfileSetup publishes the writable store and brings the runtime out
// of its setup-only listener configuration.
func (c catalog) finishProfileSetup(ctx context.Context) (any, *orcarpc.RPCError) {
	store, err := profile.OpenManagedStore(ctx, c.state.candidateRoot)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	c.state.mu.Lock()
	prev := c.state.store
	c.state.store = store
	c.state.migrationRequired = false
	c.state.migrationErr = ""
	c.state.migrationReason = ""
	// The desktop already reports a manual setup; the startup notice no longer applies.
	c.state.importedFromOrca = false
	hook := c.state.onCutoverImported
	c.state.mu.Unlock()
	if prev != nil && prev != store {
		_ = prev.Close()
	}
	if hook != nil {
		hook()
	}
	return c.profileListPayload(), nil
}

func isSensitiveKeyName(k string) bool {
	lower := strings.ToLower(k)
	for _, sub := range []string{
		"token", "secret", "encrypted", "safestorage", "apikey", "api_key",
		"cookie", "password", "credential", "authorization", "openaikey",
	} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func redactSensitiveRPCValue(v any) any {
	switch node := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for k, val := range node {
			if isSensitiveKeyName(k) {
				continue
			}
			lower := strings.ToLower(k)
			if lower == "env" || lower == "headers" || lower == "customheaders" {
				if subMap, ok := val.(map[string]any); ok {
					cleanSub := make(map[string]any, len(subMap))
					for sk := range subMap {
						cleanSub[sk] = "[REDACTED]"
					}
					out[k] = cleanSub
					continue
				}
			}
			out[k] = redactSensitiveRPCValue(val)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = redactSensitiveRPCValue(item)
		}
		return out
	default:
		return v
	}
}

func (c catalog) profileListPayload() map[string]any {
	if c.state == nil {
		return map[string]any{
			"activeProfileId":   c.imported.ProfileID,
			"migrationRequired": false,
			"profiles":          []profile.ProfileListItem{},
		}
	}
	c.state.mu.RLock()
	store := c.state.store
	migReq := c.state.migrationRequired
	migErr := c.state.migrationErr
	migReason := c.state.migrationReason
	imported := c.state.importedFromOrca
	c.state.mu.RUnlock()
	if store == nil {
		return map[string]any{
			"activeProfileId":   "",
			"migrationRequired": migReq,
			"migrationError":    migErr,
			"migrationReason":   migReason,
			"profiles":          []profile.ProfileListItem{},
		}
	}
	return map[string]any{
		"activeProfileId":   store.ActiveProfileID(),
		"migrationRequired": false,
		"importedFromOrca":  imported,
		"profiles":          store.ListProfiles(),
	}
}

func (c catalog) dispatchSettings(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	switch req.Method {
	case "settings.get":
		var raw []byte
		if store != nil {
			var err error
			raw, err = store.ReadRawDomain(ctx, "settings")
			if err != nil {
				return nil, rpcError("runtime_error", err.Error())
			}
		} else if c.imported.PublicSettings != nil {
			raw, _ = json.Marshal(c.imported.PublicSettings)
		}
		var generic any
		var fields map[string]json.RawMessage
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &generic)
			_ = json.Unmarshal(raw, &fields)
		}
		settings, ok := redactSensitiveRPCValue(generic).(map[string]any)
		if !ok {
			settings = map[string]any{}
		}
		// Orca hosts publish their Chat or CLI choice; without it a phone cannot offer the switch
		// and leaves every launch's surface to agent.launch.
		settings["nativeChatDefaults"] = hostNativeChatDefaults(fields)
		return map[string]any{"settings": settings}, nil

	case "settings.update":
		if store == nil {
			return nil, rpcError("migration_required", "Profile store is read-only until migration completes")
		}
		var patch map[string]json.RawMessage
		if json.Unmarshal(req.Params, &patch) != nil {
			return nil, rpcError("invalid_argument", "Invalid settings patch")
		}
		_, err := store.MutateDomains(ctx, []string{"settings"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			merged := make(map[string]json.RawMessage)
			if len(cur["settings"]) > 0 {
				_ = json.Unmarshal(cur["settings"], &merged)
			}
			for k, v := range patch {
				if string(v) == "null" {
					delete(merged, k)
				} else {
					merged[k] = v
				}
			}
			encoded, mErr := json.Marshal(merged)
			if mErr != nil {
				return nil, mErr
			}
			return map[string]json.RawMessage{"settings": encoded}, nil
		})
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		return map[string]any{"ok": true}, nil

	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}
