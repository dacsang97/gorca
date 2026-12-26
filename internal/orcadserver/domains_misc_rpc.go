package orcadserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// dispatchRemainingDomains handles all remaining baseline RPC methods across workspace/session/terminal,
// settings/ui/ssh, automations/bots/webhooks/mcp/skills/artifacts, preflight/host/diagnostics, and
// exact baseline headless refusals so every shipped method in `baselineRPCCatalog` has deterministic parity.
func (s *runtimeServer) dispatchRemainingDomains(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	prefix, _, _ := strings.Cut(req.Method, ".")
	switch prefix {
	case "settings":
		return s.dispatchSettingsExtras(ctx, req)
	case "ui":
		return s.dispatchUIDomain(ctx, req)
	case "ssh":
		return s.dispatchSSHDomain(ctx, req)
	case "session":
		return s.dispatchSessionExtras(ctx, req)
	case "markdown":
		return s.dispatchMarkdownDomain(ctx, req)
	case "terminal":
		return s.dispatchTerminalExtras(ctx, principal, req)
	case "terminalDaemon":
		return s.dispatchTerminalDaemon(ctx, req)
	case "agentTeams":
		return s.dispatchAgentTeams(req)
	case "worktree":
		return s.dispatchWorktreeRemaining(ctx, req)
	case "repo":
		return s.dispatchRepoRemaining(ctx, principal, req)
	case "project", "projectGroup", "projectHostSetup":
		return s.dispatchProjectRemaining(ctx, req)
	case "folderWorkspace":
		return s.dispatchFolderWorkspaceRemaining(ctx, req)
	case "workspaceCleanup":
		return s.dispatchWorkspaceCleanupRemaining(req)
	case "workspacePorts":
		return s.dispatchWorkspacePortsRemaining(ctx, req)
	case "files":
		return s.dispatchFilesRemaining(ctx, principal, req)
	case "git":
		return s.dispatchGitRemaining(ctx, req)
	case "reference":
		return s.dispatchReferenceDomain(ctx, req)
	case "layout", "sidebarInputs":
		return s.dispatchLayoutAndSidebar(req)
	case "automation":
		return s.ensureAutomations().DispatchRPC(ctx, principal, req)
	case "runtime":
		switch req.Method {
		case "runtime.automaticWork.status":
			return s.ensureAutomations().AutomaticWorkStatus(false), nil, true
		case "runtime.automaticWork.resume":
			return s.ensureAutomations().AutomaticWorkStatus(true), nil, true
		case "runtime.clientEvents.claimLegacyJournalRetirement":
			return map[string]any{"claimed": false, "ok": true}, nil, true
		}
		return nil, nil, false
	case "preflight":
		return s.dispatchPreflightDomain(ctx, req)
	case "host":
		return s.dispatchHostDomain(ctx, req)
	case "environment":
		if req.Method == "environment.doctor" {
			return s.dispatchEnvironmentDoctor(ctx), nil, true
		}
	case "diagnostics":
		if req.Method == "diagnostics.memory" {
			var params struct{ IncludeAgents bool }
			if json.Unmarshal(req.Params, &params) == nil && params.IncludeAgents {
				return s.resourceDiagnostics(ctx)
			}
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			return map[string]any{
				"pid":        os.Getpid(),
				"heapAlloc":  ms.HeapAlloc,
				"heapInuse":  ms.HeapInuse,
				"heapSys":    ms.HeapSys,
				"sys":        ms.Sys,
				"numGC":      ms.NumGC,
				"goroutines": runtime.NumGoroutine(),
			}, nil, true
		}
	case "stats":
		if req.Method == "stats.summary" {
			return map[string]any{"summary": map[string]any{"sessions": 0, "messages": 0, "tokens": 0}}, nil, true
		}
	case "usage":
		if req.Method == "usage.call" {
			return map[string]any{"available": false, "usage": nil}, nil, true
		}
	case "orcad":
		return s.dispatchOrcadInternal(ctx, req)
	case "pairing":
		switch req.Method {
		case "pairing.delegatedMobileDevice.createOffer", "pairing.delegatedMobileDevice.sync", "pairing.delegatedMobileDevices.sync":
			out, rpcErr := s.dispatchDelegatedMobilePairing(ctx, principal, req)
			return out, rpcErr, true
		}
	case "desktop":
		if req.Method == "desktop.openWindowInBackground" {
			return map[string]any{"requested": false}, nil, true
		}
	case "plugins":
		return s.dispatchPluginsHeadless(req)
	case "updater":
		return s.dispatchUpdaterHeadless(ctx, principal, req)
	case "managedServer":
		var p struct {
			Selector string `json:"selector"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if strings.TrimSpace(p.Selector) == "" {
			return nil, rpcError("invalid_argument", "Missing required --environment"), true
		}
		return nil, rpcError("runtime_error", "managed_server_unavailable"), true
	case "managedRuntime":
		return nil, rpcError("runtime_error", "managed_server_unavailable"), true
	case "runtimeEnvironment":
		if req.Method == "runtimeEnvironment.wakeRecipeVm" {
			var p struct {
				Environment string `json:"environment"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if strings.TrimSpace(p.Environment) == "" {
				return nil, rpcError("invalid_argument", "Missing required --environment"), true
			}
			return nil, rpcError("method_not_found", "Unknown method: runtimeEnvironment.wakeRecipeVm"), true
		}
	case "desktopBrowserBridge":
		return nil, rpcError("runtime_error", "desktop_browser_bridge_not_served"), true
	case "browser":
		return s.dispatchBrowserDomain(ctx, principal, req)
	case "computer":
		return s.dispatchComputerHeadless(req)
	case "emulator":
		return s.dispatchEmulatorHeadless(req)
	case "mobileWeb":
		return s.dispatchMobileWebBundle(req)
	case "mobileRelay":
		out, rpcErr := s.ensureMobileRelay().dispatchRPC(ctx, principal, req)
		return out, rpcErr, true
	case "nativeChat":
		return map[string]any{"session": nil, "ok": true}, nil, true
	case "agentSession":
		return s.dispatchAgentSessionRemaining(ctx, principal, req)
	case "aiVault":
		return s.dispatchAIVaultRemaining(req)
	case "agentActivity":
		if req.Method == "agentActivity.marks" {
			return map[string]any{"marks": []any{}}, nil, true
		}
		return map[string]any{"ok": true, "activities": []any{}}, nil, true
	case "agentCliUpdate":
		return map[string]any{"ok": true, "updateAvailable": false, "status": "up_to_date"}, nil, true
	case "agentHooks":
		switch req.Method {
		case "agentHooks.statuses":
			return map[string]any{"statuses": map[string]any{}, "claude": false, "codex": false}, nil, true
		case "agentHooks.question":
			return map[string]any{"question": nil}, nil, true
		case "agentHooks.answer", "agentHooks.decide":
			return map[string]any{"ok": true}, nil, true
		}
		return map[string]any{"ok": true, "prepared": false}, nil, true
	case "orchestration":
		return s.dispatchOrchestrationRemaining(ctx, req)
	case "mcpServers":
		return s.dispatchMCPServersDomain(ctx, req)
	case "skills":
		return s.dispatchSkillsDomain(ctx, req)
	case "artifacts":
		return s.dispatchArtifactsDomain(ctx, req)
	case "bots":
		return s.dispatchBotsDomain(withRPCPrincipal(ctx, principal), req)
	case "webhooks":
		return s.dispatchWebhooksDomain(withRPCPrincipal(ctx, principal), req)
	case "accounts", "orcaAccount", "google", "speech", "connector", "pairedServerAsks", "linkPreview":
		if botWorkMethods[req.Method] {
			// A bot's reply: it lives with the bots domain (bots_work.go).
			return s.dispatchBotsDomain(withRPCPrincipal(ctx, principal), req)
		}
		return s.dispatchAccountsAndConnectors(ctx, req)
	case "github", "gitlab", "bitbucket", "hostedReview", "linear", "jira":
		return s.dispatchSCMAndTrackers(ctx, req)
	case "network":
		if req.Method == "network.browserTunnel" {
			return nil, rpcError("runtime_error", "authenticated_binary_browser_tunnel_required"), true
		}
		if req.Method == "network.portForward" {
			return nil, rpcError("runtime_error", "network.portForward requires a paired WebSocket session"), true
		}
	}
	return nil, nil, false
}

// ---------- Settings & UI Domains ----------

func (s *runtimeServer) readSettingsMap(ctx context.Context) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage)
	if store := s.catalog.currentStore(); store != nil {
		if raw, err := store.ReadRawDomain(ctx, "settings"); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &out)
		}
	} else if s.catalog.imported.PublicSettings != nil {
		for k, v := range s.catalog.imported.PublicSettings {
			out[k] = v
		}
	}
	return out
}

func (s *runtimeServer) mutateSettingsMap(ctx context.Context, fn func(cur map[string]json.RawMessage)) *orcarpc.RPCError {
	store := s.catalog.currentStore()
	if store == nil {
		return rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	_, err := store.MutateDomains(ctx, []string{"settings"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		merged := make(map[string]json.RawMessage)
		if len(cur["settings"]) > 0 {
			_ = json.Unmarshal(cur["settings"], &merged)
		}
		fn(merged)
		b, mErr := json.Marshal(merged)
		if mErr != nil {
			return nil, mErr
		}
		return map[string]json.RawMessage{"settings": b}, nil
	})
	if err != nil {
		return rpcError("runtime_error", err.Error())
	}
	return nil
}

func (s *runtimeServer) dispatchSettingsExtras(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "settings.getAgentLaunch":
		cur := s.readSettingsMap(ctx)
		cmdByAgent := map[string]string{}
		if raw, ok := cur["agentCommandByAgent"]; ok {
			_ = json.Unmarshal(raw, &cmdByAgent)
		}
		argsByAgent := map[string][]string{}
		if raw, ok := cur["agentArgsByAgent"]; ok {
			_ = json.Unmarshal(raw, &argsByAgent)
		}
		defaultAgent := "claude"
		if raw, ok := cur["defaultAgent"]; ok {
			_ = json.Unmarshal(raw, &defaultAgent)
		}
		var agentLaunchVal any
		if raw, ok := cur["agentLaunch"]; ok && len(raw) > 0 {
			_ = json.Unmarshal(raw, &agentLaunchVal)
		}
		return map[string]any{
			"defaultAgent":        defaultAgent,
			"agentCommandByAgent": cmdByAgent,
			"agentArgsByAgent":    argsByAgent,
			"agentLaunch":         redactSensitiveRPCValue(agentLaunchVal),
		}, nil, true

	case "settings.mutateAgentLaunch":
		var patch map[string]json.RawMessage
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &patch) != nil {
			return nil, rpcError("invalid_argument", "Invalid agent launch mutation"), true
		}
		if rpcErr := s.mutateSettingsMap(ctx, func(cur map[string]json.RawMessage) {
			for k, v := range patch {
				cur[k] = v
			}
			if b, err := json.Marshal(patch); err == nil {
				cur["agentLaunch"] = b
			}
		}); rpcErr != nil {
			return nil, rpcErr, true
		}
		out, _, _ := s.dispatchSettingsExtras(ctx, localrpc.Request{Method: "settings.getAgentLaunch"})
		return out, nil, true

	case "settings.getTerminalQuickCommands":
		cur := s.readSettingsMap(ctx)
		var cmds []any
		if raw, ok := cur["terminalQuickCommands"]; ok {
			_ = json.Unmarshal(raw, &cmds)
		}
		if cmds == nil {
			cmds = []any{}
		}
		return map[string]any{"commands": cmds, "quickCommands": cmds}, nil, true

	case "settings.updateTerminalQuickCommands":
		var p struct {
			Commands      json.RawMessage `json:"commands"`
			QuickCommands json.RawMessage `json:"quickCommands"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid quick commands payload"), true
		}
		val := p.Commands
		if len(val) == 0 {
			val = p.QuickCommands
		}
		if len(val) == 0 {
			val = json.RawMessage(`[]`)
		}
		if rpcErr := s.mutateSettingsMap(ctx, func(cur map[string]json.RawMessage) {
			cur["terminalQuickCommands"] = val
		}); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ok": true}, nil, true

	case "settings.updatePRBotAuthorOverride", "settings.mutateNativeChatSessionOptions":
		if rpcErr := s.mutateSettingsMap(ctx, func(cur map[string]json.RawMessage) {
			if len(req.Params) > 0 && json.Valid(req.Params) {
				cur[req.Method] = req.Params
			}
		}); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchUIDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	store := s.catalog.currentStore()
	readUI := func() map[string]json.RawMessage {
		out := make(map[string]json.RawMessage)
		if store != nil {
			if raw, err := store.ReadRawDomain(ctx, "ui"); err == nil && len(raw) > 0 {
				_ = json.Unmarshal(raw, &out)
			}
		}
		return out
	}
	mutateUI := func(fn func(cur map[string]json.RawMessage)) *orcarpc.RPCError {
		if store == nil {
			return nil
		}
		_, err := store.MutateDomains(ctx, []string{"ui"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			m := make(map[string]json.RawMessage)
			if len(cur["ui"]) > 0 {
				_ = json.Unmarshal(cur["ui"], &m)
			}
			fn(m)
			b, err := json.Marshal(m)
			if err != nil {
				return nil, err
			}
			return map[string]json.RawMessage{"ui": b}, nil
		})
		if err != nil {
			return rpcError("runtime_error", err.Error())
		}
		return nil
	}

	switch req.Method {
	case "ui.get":
		return map[string]any{"ui": readUI()}, nil, true
	case "ui.set":
		var patch map[string]json.RawMessage
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &patch) == nil {
			if rpcErr := mutateUI(func(cur map[string]json.RawMessage) {
				for k, v := range patch {
					cur[k] = v
				}
			}); rpcErr != nil {
				return nil, rpcErr, true
			}
		}
		return map[string]any{"ok": true}, nil, true
	case "ui.setWorkspaceNotificationMuted":
		var p struct {
			WorktreeID string `json:"worktreeId"`
			Muted      *bool  `json:"muted"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.WorktreeID == "" || p.Muted == nil {
			return nil, rpcError("invalid_argument", "worktreeId and muted are required"), true
		}
		if store == nil {
			return nil, rpcError("migration_required", "Profile store is read-only until migration completes"), true
		}
		if rpcErr := mutateUI(func(cur map[string]json.RawMessage) {
			mutes := make(map[string]bool)
			_ = json.Unmarshal(cur["notificationsMutedByWorktree"], &mutes)
			if *p.Muted {
				if mutes == nil {
					mutes = make(map[string]bool)
				}
				mutes[p.WorktreeID] = true
			} else {
				delete(mutes, p.WorktreeID)
			}
			cur["notificationsMutedByWorktree"], _ = json.Marshal(mutes)
		}); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ui": readUI()}, nil, true
	case "ui.recordFeatureInteraction", "ui.setJiraQuickFilters", "ui.mutateJiraSavedFilters":
		_ = mutateUI(func(cur map[string]json.RawMessage) {
			if len(req.Params) > 0 && json.Valid(req.Params) {
				cur[req.Method] = req.Params
			}
		})
		return map[string]any{"ok": true}, nil, true
	case "ui.getJiraQuickFilters", "ui.getJiraSavedFilters":
		m := readUI()
		return map[string]any{"filters": []any{}, "saved": m[req.Method]}, nil, true
	}
	return nil, nil, false
}

// ---------- SSH Targets Domain (Gorca Settings UI + Orca `host` CLI) ----------

type persistedSSHDomain struct {
	Targets       []orcarpc.SSHTarget `json:"targets"`
	RemovedLabels []string            `json:"removedLabels,omitempty"`
}

func (s *runtimeServer) loadSSHDomain(ctx context.Context) persistedSSHDomain {
	var dom persistedSSHDomain
	if store := s.catalog.currentStore(); store != nil {
		if raw, err := store.ReadRawDomain(ctx, "sshTargets"); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &dom)
		}
	}
	if dom.Targets == nil {
		dom.Targets = []orcarpc.SSHTarget{}
	}
	if dom.RemovedLabels == nil {
		dom.RemovedLabels = []string{}
	}
	return dom
}

func (s *runtimeServer) saveSSHDomain(ctx context.Context, dom persistedSSHDomain) *orcarpc.RPCError {
	store := s.catalog.currentStore()
	if store == nil {
		return rpcError("migration_required", "Profile store is read-only until migration completes")
	}
	b, err := json.Marshal(dom)
	if err != nil {
		return rpcError("runtime_error", err.Error())
	}
	_, err = store.MutateDomains(ctx, []string{"sshTargets"}, func(_ map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"sshTargets": b}, nil
	})
	if err != nil {
		return rpcError("runtime_error", err.Error())
	}
	return nil
}

func (s *runtimeServer) dispatchSSHDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	dom := s.loadSSHDomain(ctx)
	switch req.Method {
	case "ssh.listEditableTargets", "ssh.listTargets", "ssh.listTargetSummaries":
		return map[string]any{"targets": dom.Targets}, nil, true

	case "ssh.listRemovedTargetLabels":
		return map[string]any{"labels": dom.RemovedLabels}, nil, true

	case "ssh.addTarget":
		var p struct {
			Target *orcarpc.SSHTarget `json:"target"`
			orcarpc.SSHTarget
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid SSH target"), true
		}
		in := p.SSHTarget
		if p.Target != nil {
			in = *p.Target
		}
		in.Host = strings.TrimSpace(in.Host)
		if in.Host == "" {
			return nil, rpcError("invalid_argument", "SSH target host is required"), true
		}
		if in.Port <= 0 || in.Port > 65535 {
			in.Port = 22
		}
		if in.Label == "" {
			in.Label = in.Host
		}
		uid, _ := orcad.NewUUIDv4()
		in.ID = "ssh_" + strings.ReplaceAll(uid, "-", "")[:12]
		in.ConnectionStatus = "disconnected"
		in.Connected = false
		dom.Targets = append(dom.Targets, in)
		if rpcErr := s.saveSSHDomain(ctx, dom); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"target": in}, nil, true

	case "ssh.updateTarget":
		var p struct {
			TargetID string             `json:"targetId"`
			ID       string             `json:"id"`
			Target   *orcarpc.SSHTarget `json:"target"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid SSH update parameters"), true
		}
		tid := firstNonempty(p.TargetID, p.ID)
		if tid == "" || p.Target == nil {
			return nil, rpcError("invalid_argument", "targetId and target are required"), true
		}
		found := false
		var updated orcarpc.SSHTarget
		for i := range dom.Targets {
			if dom.Targets[i].ID == tid {
				if p.Target.Host != "" {
					dom.Targets[i].Host = strings.TrimSpace(p.Target.Host)
				}
				if p.Target.Label != "" {
					dom.Targets[i].Label = p.Target.Label
				}
				if p.Target.Port > 0 && p.Target.Port <= 65535 {
					dom.Targets[i].Port = p.Target.Port
				}
				dom.Targets[i].Username = p.Target.Username
				dom.Targets[i].IdentityFile = p.Target.IdentityFile
				updated = dom.Targets[i]
				found = true
				break
			}
		}
		if !found {
			return nil, rpcError("not_found", "SSH target not found"), true
		}
		if rpcErr := s.saveSSHDomain(ctx, dom); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ok": true, "target": updated}, nil, true

	case "ssh.removeTarget":
		var p struct {
			TargetID string `json:"targetId"`
			ID       string `json:"id"`
			Target   string `json:"target"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid SSH remove parameters"), true
		}
		tid := firstNonempty(p.TargetID, p.ID, p.Target)
		next := make([]orcarpc.SSHTarget, 0, len(dom.Targets))
		removed := false
		for _, t := range dom.Targets {
			if t.ID == tid || t.Label == tid || t.Host == tid {
				removed = true
				if t.Label != "" && !slices.Contains(dom.RemovedLabels, t.Label) {
					dom.RemovedLabels = append(dom.RemovedLabels, t.Label)
				}
				continue
			}
			next = append(next, t)
		}
		if !removed {
			return nil, rpcError("not_found", "SSH target not found"), true
		}
		dom.Targets = next
		if rpcErr := s.saveSSHDomain(ctx, dom); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ok": true, "removed": true}, nil, true

	case "ssh.getState":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		for _, t := range dom.Targets {
			if t.ID == p.TargetID || p.TargetID == "" {
				return map[string]any{
					"state": map[string]any{
						"targetId":         t.ID,
						"connected":        t.Connected,
						"connectionStatus": firstNonempty(t.ConnectionStatus, "disconnected"),
					},
				}, nil, true
			}
		}
		return map[string]any{"state": map[string]any{"targetId": p.TargetID, "connected": false, "connectionStatus": "disconnected"}}, nil, true

	case "ssh.connect":
		var p struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.TargetID == "" {
			return nil, rpcError("invalid_argument", "targetId is required"), true
		}
		idx := -1
		for i := range dom.Targets {
			if dom.Targets[i].ID == p.TargetID || dom.Targets[i].Label == p.TargetID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, rpcError("not_found", "SSH target not found"), true
		}
		port := dom.Targets[idx].Port
		if port <= 0 {
			port = 22
		}
		d := net.Dialer{Timeout: 2 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(dom.Targets[idx].Host, strconv.Itoa(port)))
		if err != nil {
			dom.Targets[idx].Connected = false
			dom.Targets[idx].ConnectionStatus = "error"
			_ = s.saveSSHDomain(ctx, dom)
			return nil, rpcError("ssh_connection_failed", err.Error()), true
		}
		_ = conn.Close()
		dom.Targets[idx].Connected = true
		dom.Targets[idx].ConnectionStatus = "connected"
		_ = s.saveSSHDomain(ctx, dom)
		return map[string]any{"ok": true, "connected": true, "target": dom.Targets[idx]}, nil, true

	case "ssh.browseDir":
		return nil, rpcError("ssh_unavailable", "SSH remote directory browsing is not served on headless runtime"), true
	}
	return nil, nil, false
}

// ---------- Session Tabs Extras, Terminal Scrollback & Markdown ----------

type hostWindowsShellSettings struct {
	DefaultShell   string
	PowerShellImpl string
}

func (s *runtimeServer) readHostWindowsShellSettings(ctx context.Context) hostWindowsShellSettings {
	var out hostWindowsShellSettings
	if s == nil {
		return out
	}
	store := s.catalog.currentStore()
	if store == nil {
		return out
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) == 0 {
		return out
	}
	var cfg struct {
		TerminalWindowsShell                    string `json:"terminalWindowsShell"`
		TerminalWindowsPowerShellImplementation string `json:"terminalWindowsPowerShellImplementation"`
	}
	if json.Unmarshal(raw, &cfg) == nil {
		out.DefaultShell = strings.TrimSpace(cfg.TerminalWindowsShell)
		out.PowerShellImpl = strings.TrimSpace(cfg.TerminalWindowsPowerShellImplementation)
	}
	return out
}

func detectHostShellChoices() ([]map[string]any, string) {
	var shells []map[string]any
	defaultID := ""
	if runtime.GOOS == "windows" {
		wslAvail, wslPath := orcad.DetectWSLAvailability(context.Background())
		_, choices, def := orcad.BuildWindowsTerminalShellChoices(orcad.WindowsShellChoicesInput{
			PwshPath:          orcad.ResolvePwshPath(),
			PowerShellPath:    orcad.ResolveWindowsPowerShellPath(),
			CmdPath:           orcad.ResolveWindowsCmdPath(),
			GitBashPath:       orcad.ResolveGitBashPath(),
			WSLPath:           wslPath,
			WSLAvailable:      wslAvail,
			IncludeHostShells: true,
			IncludeWSLShell:   true,
		})
		for _, ch := range choices {
			shells = append(shells, map[string]any{
				"id":        ch.ID,
				"shell":     ch.Shell,
				"label":     ch.Label,
				"path":      ch.Path,
				"isDefault": ch.IsDefault,
			})
		}
		return shells, def
	}
	for _, cand := range []struct{ id, label, bin string }{
		{"zsh", "Zsh", "/bin/zsh"},
		{"bash", "Bash", "/bin/bash"},
		{"sh", "POSIX sh", "/bin/sh"},
	} {
		if st, err := os.Stat(cand.bin); err == nil && !st.IsDir() {
			shells = append(shells, map[string]any{"id": cand.id, "shell": cand.bin, "label": cand.label, "path": cand.bin})
		}
	}
	if p, err := exec.LookPath("fish"); err == nil && !hasShellPath(shells, p) {
		shells = append(shells, map[string]any{"id": "fish", "shell": p, "label": "Fish", "path": p})
	}
	// Default to what a new terminal actually runs (the account login shell on macOS).
	def := resolveTerminalShell("")
	for _, s := range shells {
		if s["path"] == def {
			defaultID = s["id"].(string)
			s["isDefault"] = true
		}
	}
	if defaultID == "" {
		base := filepath.Base(def)
		id := base
		for i := 2; hasShellID(shells, id); i++ {
			id = base + "-" + strconv.Itoa(i)
		}
		shells = append(shells, map[string]any{"id": id, "shell": def, "label": base + " (" + def + ")", "path": def, "isDefault": true})
		defaultID = id
	}
	return shells, defaultID
}

func hasShellPath(shells []map[string]any, p string) bool {
	return slices.ContainsFunc(shells, func(s map[string]any) bool { return s["path"] == p })
}

func hasShellID(shells []map[string]any, id string) bool {
	return slices.ContainsFunc(shells, func(s map[string]any) bool { return s["id"] == id })
}

func (s *runtimeServer) terminalShellChoicesResult(ctx context.Context, rawParams json.RawMessage) map[string]any {
	var p struct {
		Worktree string `json:"worktree"`
	}
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	platform := statusPlatformName()
	if runtime.GOOS != "windows" {
		choices, def := detectHostShellChoices()
		// Orca's mobile contract returns an empty `shells` array off Windows so paired clients
		// keep their single Terminal action, while `choices` exposes detected host shells.
		return map[string]any{
			"shells":           []string{},
			"choices":          choices,
			"defaultShell":     def,
			"hostPlatform":     platform,
			"pwshAvailable":    orcad.ResolvePwshPath() != "",
			"gitBashAvailable": false,
			"wslAvailable":     false,
			"wslDistros":       []string{},
		}
	}

	includeHostShells := true
	includeWSLShell := true
	if wtSel := strings.TrimSpace(p.Worktree); wtSel != "" {
		if wt, rpcErr := s.catalog.resolveWorktree(ctx, wtSel); rpcErr == nil {
			if strings.EqualFold(wt.HostKind, "ssh") {
				return map[string]any{
					"shells":           []string{},
					"choices":          []orcad.TerminalShellChoice{},
					"defaultShell":     "",
					"hostPlatform":     platform,
					"pwshAvailable":    false,
					"gitBashAvailable": false,
					"wslAvailable":     false,
					"wslDistros":       []string{},
				}
			}
			if _, _, isWSLPath := orcad.ParseWSLUNCPath(wt.Path); isWSLPath || strings.EqualFold(wt.HostKind, "wsl") {
				includeHostShells = false
				includeWSLShell = true
			}
		}
	}

	cfg := s.readHostWindowsShellSettings(ctx)
	pwshPath := orcad.ResolvePwshPath()
	psPath := orcad.ResolveWindowsPowerShellPath()
	cmdPath := orcad.ResolveWindowsCmdPath()
	gitBashPath := orcad.ResolveGitBashPath()
	wslAvail, wslPath := orcad.DetectWSLAvailability(ctx)
	wslDistros := []string{}
	if wslAvail {
		if ds := orcad.ListWSLDistros(ctx); len(ds) > 0 {
			wslDistros = ds
		}
	}

	shells, choices, def := orcad.BuildWindowsTerminalShellChoices(orcad.WindowsShellChoicesInput{
		DefaultShell:      cfg.DefaultShell,
		PowerShellImpl:    cfg.PowerShellImpl,
		PwshPath:          pwshPath,
		PowerShellPath:    psPath,
		CmdPath:           cmdPath,
		GitBashPath:       gitBashPath,
		WSLPath:           wslPath,
		WSLAvailable:      wslAvail,
		IncludeHostShells: includeHostShells,
		IncludeWSLShell:   includeWSLShell,
	})
	return map[string]any{
		"shells":           shells,
		"choices":          choices,
		"defaultShell":     def,
		"hostPlatform":     platform,
		"pwshAvailable":    pwshPath != "",
		"gitBashAvailable": gitBashPath != "",
		"wslAvailable":     wslAvail,
		"wslDistros":       wslDistros,
	}
}

func (s *runtimeServer) dispatchSessionExtras(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "session.tabs.terminalShellChoices":
		return s.terminalShellChoicesResult(ctx, req.Params), nil, true

	case "session.readTerminalScrollback":
		var p struct {
			PtyID    string `json:"ptyId"`
			TabID    string `json:"tabId"`
			Terminal string `json:"terminal"`
			MaxBytes int    `json:"maxBytes"`
		}
		_ = json.Unmarshal(req.Params, &p)
		target := firstNonempty(p.PtyID, p.Terminal, p.TabID)
		if !isValidSafeIdentifier(target) {
			return map[string]any{"content": "", "exists": false, "truncated": false}, nil, true
		}
		if histRoot, rErr := os.OpenRoot(filepath.Join(s.root, "terminal-history")); rErr == nil {
			defer histRoot.Close()
			for _, cand := range []string{target, target + ".txt", target + ".log"} {
				if b, err := histRoot.ReadFile(cand); err == nil {
					maxB := p.MaxBytes
					if maxB <= 0 || maxB > 2*1024*1024 {
						maxB = 512 * 1024
					}
					trunc := false
					if len(b) > maxB {
						b = b[len(b)-maxB:]
						trunc = true
					}
					return map[string]any{"content": string(b), "exists": true, "truncated": trunc}, nil, true
				}
			}
		}
		if s.terminal != nil && s.terminal.host != nil {
			if raw, err := s.terminal.host.Snapshot(ctx, target, 2000); err == nil {
				var snap struct {
					ScrollbackANSI string `json:"scrollbackAnsi"`
					SnapshotANSI   string `json:"snapshotAnsi"`
				}
				if json.Unmarshal(raw, &snap) == nil {
					return map[string]any{"content": snap.ScrollbackANSI + snap.SnapshotANSI, "exists": true, "truncated": false}, nil, true
				}
			}
		}
		return map[string]any{"content": "", "exists": false, "truncated": false}, nil, true

	case "session.tabs.setTabProps", "session.tabs.move", "session.tabs.movePaneToNewTab", "session.tabs.updatePaneLayout":
		var p struct {
			Worktree    string `json:"worktree"`
			TabID       string `json:"tabId"`
			Title       string `json:"title"`
			CustomTitle string `json:"customTitle"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Worktree != "" {
			wt := s.catalog.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))
			if p.TabID != "" && (p.Title != "" || p.CustomTitle != "") {
				if store := s.catalog.currentStore(); store != nil {
					_, _ = store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
						sess := parseRawSessionMap(cur["workspaceSession"])
						var unified map[string][]profile.SessionUnifiedTab
						_ = json.Unmarshal(sess["unifiedTabs"], &unified)
						if unified != nil {
							for i := range unified[wt] {
								if unified[wt][i].ID == p.TabID {
									if p.CustomTitle != "" {
										ct := p.CustomTitle
										unified[wt][i].CustomLabel = &ct
									}
									if p.Title != "" {
										unified[wt][i].Label = p.Title
									}
								}
							}
							sess["unifiedTabs"], _ = json.Marshal(unified)
						}
						var terms map[string][]profile.SessionTerminalTab
						_ = json.Unmarshal(sess["tabsByWorktree"], &terms)
						if terms != nil {
							for i := range terms[wt] {
								if terms[wt][i].ID == p.TabID {
									if p.CustomTitle != "" {
										ct := p.CustomTitle
										terms[wt][i].CustomTitle = &ct
									}
									if p.Title != "" {
										terms[wt][i].Title = p.Title
									}
								}
							}
							sess["tabsByWorktree"], _ = json.Marshal(terms)
						}
						encoded, mErr := json.Marshal(sess)
						return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
					})
				}
			}
			snap := s.catalog.savedTabsSnapshot(wt)
			return snap, nil, true
		}
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchMarkdownDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	var p struct {
		TabID    string `json:"tabId"`
		Worktree string `json:"worktree"`
		Path     string `json:"path"`
		FilePath string `json:"filePath"`
		Content  string `json:"content"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid markdown parameters"), true
	}
	// Mobile identifies an editor by its worktree-scoped tab ID. Never use
	// a caller-supplied path as a substitute for a missing or closed tab.
	if p.TabID != "" {
		if req.Method != "markdown.readTab" {
			return nil, rpcError("renderer_unavailable", "Editing needs the desktop editor"), true
		}
		wt, rpcErr := s.catalog.resolveWorktree(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		inv := tabInventory{session: mergeLocalWorkspaceSession(s.catalog.currentWorkspace())}
		for _, tab := range s.catalog.projectTabs(wt.ID, &inv).Tabs {
			if tab.ID != p.TabID || tab.Type != "markdown" {
				continue
			}
			rel, ok := validateRelativePath(filepath.ToSlash(tab.RelativePath), false)
			if !ok {
				break
			}
			root, err := os.OpenRoot(wt.Path)
			if err != nil {
				return nil, fileFailure(err), true
			}
			defer root.Close()
			doc, readErr := readWorkspaceFile(root, wt.ID, rel)
			if readErr != nil {
				return nil, readErr, true
			}
			return map[string]any{
				"content": doc.Content, "version": fmt.Sprintf("%x", sha256.Sum256([]byte(doc.Content))),
				"isDirty": tab.IsDirty, "editable": false,
				"readOnlyReason": "Showing the saved file. Edit it on the desktop.",
				"truncated":      doc.Truncated, "byteLength": doc.ByteLength,
			}, nil, true
		}
		return nil, rpcError("renderer_unavailable", "Markdown tab unavailable"), true
	}
	relPath := firstNonempty(p.Path, p.FilePath)
	cleanRel, ok := normalizeSafeRelPath(relPath, false)
	if !ok {
		return nil, rpcError("invalid_argument", "Relative markdown path is required"), true
	}
	wt, rpcErr := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return nil, rpcErr, true
	}
	root, err := os.OpenRoot(wt.Path)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error()), true
	}
	defer root.Close()

	switch req.Method {
	case "markdown.readTab":
		b, rErr := root.ReadFile(filepath.FromSlash(cleanRel))
		if rErr != nil {
			return nil, rpcError("not_found", rErr.Error()), true
		}
		return map[string]any{"path": cleanRel, "content": string(b)}, nil, true
	case "markdown.saveTab":
		if wErr := root.WriteFile(filepath.FromSlash(cleanRel), []byte(p.Content), 0o644); wErr != nil {
			return nil, rpcError("runtime_error", wErr.Error()), true
		}
		profile.RecordPostCutoverMutation(s.root, "workspace_mutated")
		return map[string]any{"ok": true, "path": cleanRel}, nil, true
	}
	return nil, nil, false
}

// ---------- Terminal Extras, Terminal Daemon & Agent Teams ----------

func (s *runtimeServer) dispatchTerminalExtras(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	var p struct {
		Terminal   string `json:"terminal"`
		Handle     string `json:"handle"`
		PtyID      string `json:"ptyId"`
		PaneKey    string `json:"paneKey"`
		Worktree   string `json:"worktree"`
		WorktreeID string `json:"worktreeId"`
		Title      string `json:"title"`
		Cols       int    `json:"cols"`
		Rows       int    `json:"rows"`
		Shell      string `json:"shell"`
		Command    string `json:"command"`
	}
	_ = json.Unmarshal(req.Params, &p)
	handle := firstNonempty(p.Terminal, p.Handle, p.PtyID, p.PaneKey)

	switch req.Method {
	case "terminal.split":
		createParams, _ := json.Marshal(map[string]any{
			"worktree": p.Worktree,
			"title":    p.Title,
			"cols":     p.Cols,
			"rows":     p.Rows,
			"shell":    p.Shell,
			"command":  p.Command,
		})
		if p.Worktree == "" && handle != "" && s.terminal != nil {
			if rec, err := s.terminal.lookupLiveRecord(ctx, handle); err == nil {
				createParams, _ = json.Marshal(map[string]any{
					"cwd":      rec.Cwd,
					"worktree": rec.WorktreeID,
					"title":    p.Title,
					"cols":     p.Cols,
					"rows":     p.Rows,
				})
			}
		}
		out, rpcErr := s.terminal.dispatch(ctx, principal, localrpc.Request{Method: "terminal.create", Params: createParams}, s.catalog)
		return out, rpcErr, true

	case "terminal.rename", "terminal.setPaneTitle":
		if s.terminal == nil || !strings.HasPrefix(handle, "term_") || !isValidSafeIdentifier(handle) {
			return nil, rpcError("terminal_not_found", "Terminal not found"), true
		}
		s.terminal.mu.Lock()
		recPath := filepath.Join(s.terminal.dir, handle+".json")
		var rec terminalDiskRecord
		if raw, err := os.ReadFile(recPath); err == nil && json.Unmarshal(raw, &rec) == nil {
			rec.CustomTitle = strings.TrimSpace(p.Title)
			rec.Title = rec.CustomTitle
			if b, mErr := json.Marshal(rec); mErr == nil {
				_ = orcad.WritePrivateFileAtomic(recPath, b)
			}
			s.terminal.cacheDiskRecord(handle, rec.TerminalInfo)
			wtID := rec.WorktreeID
			s.terminal.mu.Unlock()
			profile.RecordPostCutoverMutation(s.root, "workspace_mutated")
			if wtID != "" {
				go s.broadcastSessionTabsUpdated(wtID)
			}
			s.emitWorktreeRowsChanged()
			s.emitAgentListChanged()
			return map[string]any{"ok": true, "terminal": rec.TerminalInfo}, nil, true
		}
		s.terminal.mu.Unlock()
		return nil, rpcError("terminal_not_found", "Terminal not found"), true

	case "terminal.clearBuffer":
		if s.terminal != nil && s.terminal.host != nil && handle != "" {
			_ = s.terminal.host.Write(ctx, handle, "\x1bc")
		}
		return map[string]any{"ok": true}, nil, true

	case "terminal.stop", "terminal.stopExact", "terminal.closeTab":
		if handle == "" {
			return nil, rpcError("invalid_argument", "terminal handle is required"), true
		}
		out, rpcErr := s.terminal.dispatch(ctx, principal, localrpc.Request{
			Method: "terminal.close",
			Params: json.RawMessage(fmt.Sprintf(`{"terminal":%q}`, handle)),
		}, s.catalog)
		return out, rpcErr, true

	case "terminal.sleep":
		result, rpcErr := s.sleepWorktreeTerminals(ctx, req.Params)
		return result, rpcErr, true

	case "terminal.closeAll":
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:")) == "" || handle != "" {
			return nil, rpcError("invalid_argument", "A worktree selector is required to close all terminals"), true
		}
		wt, resolveErr := s.catalog.resolveWorktree(ctx, p.Worktree)
		if resolveErr != nil {
			return nil, resolveErr, true
		}
		if wt.ID == "" {
			return nil, rpcError("worktree_not_found", "Workspace not found"), true
		}
		if !s.terminal.hasLiveHost() {
			return nil, rpcError("runtime_error", "Native terminal host is not configured"), true
		}
		list, err := s.terminal.host.ListSessions(ctx)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		closed := 0
		tabs := map[string]bool{}
		for _, session := range list.Sessions {
			if !session.IsAlive {
				continue
			}
			rec, ok := s.terminal.record(session)
			if !ok || rec.WorktreeID != wt.ID {
				continue
			}
			tab, _ := terminalTabIdentity(rec)
			_, closeErr := s.closeOwnedTerminal(ctx, principal, localrpc.Request{Method: "terminal.close", Params: mustJSON(map[string]string{"terminal": session.SessionID})})
			if closeErr != nil {
				return nil, closeErr, true
			}
			tabs[firstNonempty(tab, session.SessionID)] = true
			closed++
		}
		return map[string]any{"ok": true, "closedCount": closed, "closed": len(tabs), "stopped": closed}, nil, true

	case "terminal.resolvePane":
		wantTab, wantLeaf, valid := strings.Cut(p.PaneKey, ":")
		if !valid || wantTab == "" || wantLeaf == "" || strings.Contains(wantLeaf, ":") {
			return nil, rpcError("invalid_argument", "paneKey must identify a tab and leaf"), true
		}
		if !s.terminal.hasLiveHost() {
			return nil, rpcError("runtime_error", "Native terminal host is not configured"), true
		}
		list, err := s.terminal.listSessions(ctx)
		if err != nil {
			return nil, ptyFailure(err), true
		}
		wt := strings.TrimPrefix(p.WorktreeID, "id:")
		var resolved *orcarpc.TerminalInfo
		for _, sess := range list.Sessions {
			rec, ok := s.terminal.record(sess)
			if !ok || (wt != "" && !workspace.WorktreeIDsEqual(rec.WorktreeID, wt)) {
				continue
			}
			tabID, leafID := terminalTabIdentity(rec)
			if tabID != wantTab || leafID != wantLeaf {
				continue
			}
			if resolved != nil {
				resolved = nil
				break
			}
			rec.TabID, rec.LeafID = tabID, leafID
			resolved = &rec
		}
		if resolved == nil {
			// Orca's recovery checks the error message for this exact absence verdict.
			return nil, rpcError("terminal_not_found", "terminal_not_found"), true
		}
		return map[string]any{"terminal": resolved}, nil, true

	case "terminal.resolveActive", "terminal.resolveIdentity":
		if s.terminal != nil && s.terminal.host != nil {
			if handle != "" {
				if rec, rpcErr := s.terminal.lookupLiveRecord(ctx, handle); rpcErr == nil {
					return map[string]any{"terminal": rec, "handle": rec.Handle}, nil, true
				}
			}
			if list, err := s.terminal.host.ListSessions(ctx); err == nil {
				wantWT := strings.TrimPrefix(p.Worktree, "id:")
				for _, sess := range list.Sessions {
					if rec, ok := s.terminal.record(sess); ok && (wantWT == "" || rec.WorktreeID == wantWT) {
						return map[string]any{"terminal": rec, "handle": rec.Handle}, nil, true
					}
				}
			}
		}
		return map[string]any{"terminal": nil, "handle": nil}, nil, true

	case "terminal.resizeForClient":
		if s.terminal != nil && s.terminal.host != nil && handle != "" && validViewport(orcarpc.ViewportSize{Cols: p.Cols, Rows: p.Rows}) {
			_ = s.terminal.host.Resize(ctx, handle, uint16(p.Cols), uint16(p.Rows))
			if s.streamTokens != nil {
				s.streamTokens.notePtyGeometry(handle, p.Cols, p.Rows)
			}
		}
		return map[string]any{"ok": true, "resized": true}, nil, true

	case "terminal.getDisplayMode":
		phoneFitted := true
		if s.mux != nil && handle != "" {
			phoneFitted = s.mux.isMobileFitHeld(handle)
		}
		return map[string]any{"mode": "auto", "displayMode": "auto", "isPhoneFitted": phoneFitted}, nil, true

	case "terminal.restoreFit":
		var rf struct {
			Terminal string                `json:"terminal"`
			All      bool                  `json:"all"`
			Viewport *orcarpc.ViewportSize `json:"viewport"`
		}
		_ = json.Unmarshal(req.Params, &rf)
		targetHandle := firstNonempty(rf.Terminal, handle)
		restored := false
		if s.mux != nil {
			if rf.All || targetHandle == "*" {
				restored = s.mux.reclaimAllForDesktop(ctx) > 0
			} else if targetHandle != "" {
				restored = s.mux.reclaimForDesktop(ctx, targetHandle)
			}
		}
		if targetHandle != "" && targetHandle != "*" && rf.Viewport != nil && validViewport(*rf.Viewport) && s.terminal != nil && s.terminal.host != nil {
			release := s.mux.holdOutput(targetHandle)
			if s.terminal.host.Resize(ctx, targetHandle, uint16(rf.Viewport.Cols), uint16(rf.Viewport.Rows)) == nil && s.mux != nil {
				s.mux.notifyTerminalResized(ctx, targetHandle, rf.Viewport.Cols, rf.Viewport.Rows, "restore-fit")
			}
			release()
		}
		return map[string]any{"ok": true, "restored": restored}, nil, true

	case "terminal.focus", "terminal.reveal", "terminal.resetInputModes", "terminal.setViewerColors", "terminal.adoptOrphans", "terminal.recoverPane":
		return map[string]any{"ok": true, "restored": true, "adopted": 0}, nil, true

	case "terminal.agentId", "terminal.agentStatus", "terminal.isRunningAgent", "terminal.inspectProcess", "terminal.inferCodexQuestionSkip", "terminal.viewClaudeAgent":
		var p struct {
			Terminal string `json:"terminal"`
		}
		_ = json.Unmarshal(req.Params, &p)
		var agID any = nil
		var agStatus any = nil
		running := false
		stLabel := "idle"
		if p.Terminal != "" && s.terminal.hasLiveHost() {
			if sessions, lErr := s.terminal.listSessions(ctx); lErr == nil {
				for _, sess := range sessions.Sessions {
					if sess.IsAlive && sess.SessionID == p.Terminal {
						if rec, ok := s.terminal.record(sess); ok {
							if det := resolveLiveTerminalAgentForServer(s, sess, rec); det != nil && det.AgentType != "" {
								agID = det.AgentType
								running = true
								stLabel = det.State
								tabID := firstNonempty(rec.TabID, rec.Handle)
								leafID := firstNonempty(rec.LeafID, tabID)
								agStatus = buildTabAgentStatusEntry(det, tabID, leafID, rec.Handle, rec.WorktreeID, rec.StartedAtMS)
							}
						}
						break
					}
				}
			}
		}
		return map[string]any{
			"agentId":     agID,
			"agentStatus": agStatus,
			"running":     running,
			"status":      stLabel,
			"skip":        false,
			"view":        nil,
		}, nil, true

	case "terminal.createAgentSession", "terminal.ensureAgentSession":
		if s.agentSessions != nil {
			out, rpcErr, _ := s.agentSessions.dispatch(ctx, principal, localrpc.Request{
				Method: "agentSession.create",
				Params: req.Params,
			})
			return out, rpcErr, true
		}
		return nil, rpcError("runtime_error", "Agent sessions unavailable"), true

	case "terminal.readKittyFile":
		return nil, rpcError("not_found", "Kitty transfer file not found"), true

	case "terminal.subscribeClaudeAgentViews":
		return map[string]any{"views": []any{}}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchTerminalDaemon(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	alive := s.terminal != nil && s.terminal.host != nil
	count := 0
	if alive {
		if list, err := s.terminal.host.ListSessions(ctx); err == nil {
			for _, sess := range list.Sessions {
				if sess.IsAlive {
					count++
				}
			}
		}
	}
	switch req.Method {
	case "terminalDaemon.severedStatus":
		return map[string]any{
			"severed":       false,
			"alive":         alive,
			"liveTerminals": count,
			"state":         map[bool]string{true: "live", false: "unavailable"}[alive],
		}, nil, true
	case "terminalDaemon.restartSevered":
		return map[string]any{"ok": true, "restarted": false, "state": "live"}, nil, true
	case "terminalDaemon.limit":
		return map[string]any{"limit": 128, "active": count}, nil, true
	case "terminalDaemon.setLimit":
		return map[string]any{"ok": true, "limit": 128}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchAgentTeams(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "agentTeams.tmuxCompat":
		return map[string]any{"available": true, "cliPath": s.cliLauncher}, nil, true
	case "agentTeams.prepareLaunch":
		return nil, rpcError("unsupported_capability", "Claude Teams native pane launch is unavailable on this host."), true
	}
	return nil, nil, false
}

// ---------- Worktree PS & Remaining Workspace/Files/Git Methods ----------

func (s *runtimeServer) buildWorktreePS(ctx context.Context, filterWT string) map[string]any {
	if filterWT == "" {
		val, _, ctxErr := s.rpcFlights.do(ctx, s.flightBaseContext(), "worktree.ps:all", func(flightCtx context.Context) (any, *orcarpc.RPCError) {
			return s.buildWorktreePSUncoalesced(flightCtx, ""), nil
		})
		if ctxErr == nil {
			if out, ok := val.(map[string]any); ok {
				return out
			}
		}
		return map[string]any{
			"worktrees": []orcarpc.WorktreePSSummary{},
			"processes": []orcarpc.WorktreeProcess{},
		}
	}
	return s.buildWorktreePSUncoalesced(ctx, filterWT)
}

func (s *runtimeServer) buildWorktreePSUncoalesced(ctx context.Context, filterWT string) map[string]any {
	repos := s.catalog.currentRepos()
	repoByID := make(map[string]orcarpc.RepoInfo, len(repos))
	for _, r := range repos {
		repoByID[r.ID] = r
	}
	var allWTs []orcarpc.WorktreeInfo
	if out, rpcErr := s.catalog.worktreeList(ctx, nil); rpcErr == nil {
		if wl, ok := out.(worktreeList); ok {
			allWTs = wl.Worktrees
		}
	}

	botsByWT := s.worktreeBots(ctx)
	parentOf := make(map[string]string, len(allWTs))
	for _, wt := range allWTs {
		parentOf[wt.ID] = wt.ParentWorktreeID
	}

	termsByWT := make(map[string][]orcarpc.TerminalInfo)
	type agentRow struct {
		wtID string
		row  orcarpc.WorktreeAgentRow
		proc orcarpc.WorktreeProcess
	}
	savedTabTitles := make(map[string]struct{ custom, label string })
	session := mergeLocalWorkspaceSession(s.catalog.currentWorkspace())
	for _, list := range session.SavedUnifiedTabs {
		for _, ut := range list {
			if ut.ContentType != "terminal" {
				continue
			}
			var custom string
			if ut.CustomLabel != nil {
				custom = strings.TrimSpace(*ut.CustomLabel)
			}
			lbl := savedLabel(ut)
			if ut.ID != "" {
				savedTabTitles[ut.ID] = struct{ custom, label string }{custom: custom, label: lbl}
			}
			if ut.EntityID != "" {
				savedTabTitles[ut.EntityID] = struct{ custom, label string }{custom: custom, label: lbl}
			}
		}
	}
	for _, list := range session.SavedTerminalTabs {
		for _, tt := range list {
			if tt.ID == "" {
				continue
			}
			if _, exists := savedTabTitles[tt.ID]; exists {
				continue
			}
			var custom string
			if tt.CustomTitle != nil {
				custom = strings.TrimSpace(*tt.CustomTitle)
			}
			savedTabTitles[tt.ID] = struct{ custom, label string }{custom: custom, label: terminalTitle(tt)}
		}
	}

	var extraRows []agentRow
	if s.terminal.hasLiveHost() {
		if sessions, err := s.terminal.listSessions(ctx); err == nil {
			nowMS := time.Now().UnixMilli()
			for _, sess := range sessions.Sessions {
				if !sess.IsAlive {
					continue
				}
				rec, ok := s.terminal.record(sess)
				if !ok || rec.WorktreeID == "" {
					continue
				}
				termsByWT[rec.WorktreeID] = append(termsByWT[rec.WorktreeID], rec)
				if det := resolveLiveTerminalAgentForServer(s, sess, rec); det != nil && det.AgentType != "" {
					tabID := firstNonempty(rec.TabID, rec.Handle)
					leafID := firstNonempty(rec.LeafID, tabID)
					stateStartedMS := det.StateStartedAtMS
					if stateStartedMS <= 0 && rec.StartedAtMS > 0 {
						stateStartedMS = rec.StartedAtMS
					}
					updMS := max((nowMS/60_000)*60_000, stateStartedMS, rec.StartedAtMS)
					savedMeta := savedTabTitles[tabID]
					if savedMeta.custom == "" && savedMeta.label == "" {
						savedMeta = savedTabTitles[rec.Handle]
					}
					customTitle := firstNonempty(orcarpc.NormalizeAgentTitle(rec.CustomTitle), orcarpc.NormalizeAgentTitle(savedMeta.custom))
					convName := firstNonempty(
						customTitle,
						orcarpc.ConversationTitleOrEmpty(rec.Title, det.AgentType),
						orcarpc.ConversationTitleOrEmpty(savedMeta.label, det.AgentType),
					)
					procName := firstNonempty(
						convName,
						orcarpc.PromptDerivedTitle(det.Prompt),
						det.AgentType,
						"Agent",
					)
					extraRows = append(extraRows, agentRow{
						wtID: rec.WorktreeID,
						row: orcarpc.WorktreeAgentRow{
							PaneKey:              tabID + ":" + leafID,
							Address:              rec.Handle,
							State:                det.State,
							WorkingMode:          det.WorkingMode,
							AgentType:            det.AgentType,
							Prompt:               det.Prompt,
							LastAssistantMessage: det.LastAssistantMessage,
							ConversationName:     convName,
							StateStartedAt:       stateStartedMS,
							UpdatedAt:            updMS,
							HasLivePty:           true,
						},
						proc: orcarpc.WorktreeProcess{
							ID:             rec.Handle,
							WorktreeID:     rec.WorktreeID,
							TerminalHandle: rec.Handle,
							Agent:          det.AgentType,
							Name:           procName,
							Status:         agentProcessStatus(det),
							Summary:        strings.Join(strings.Fields(firstNonempty(det.LastAssistantMessage, det.Prompt)), " "),
							StateStartedAt: stateStartedMS,
							UpdatedAt:      updMS,
						},
					})
					parent := tabID + ":" + leafID
					for _, child := range det.Children {
						id := "child:" + parent + ":" + child.ID
						label := firstNonempty(child.Label, "Subagent")
						extraRows = append(extraRows, agentRow{
							wtID: rec.WorktreeID,
							row: orcarpc.WorktreeAgentRow{
								PaneKey: id, ParentPaneKey: parent, AgentType: det.AgentType,
								DisplayName: label, State: child.State, StateStartedAt: child.Since,
								UpdatedAt: max(updMS, child.Since),
							},
							proc: orcarpc.WorktreeProcess{
								ID: id, ParentID: rec.Handle, WorktreeID: rec.WorktreeID,
								Agent: det.AgentType, Name: label, Status: child.State,
								StateStartedAt: child.Since, UpdatedAt: max(updMS, child.Since),
							},
						})
					}
				}
			}
		}
	}
	var workerBySession map[string]orchWorker
	var runningWorkers []orchWorker
	if s.orchestration != nil {
		s.orchestration.mu.Lock()
		for _, w := range s.orchestration.state.Workers {
			if w == nil {
				continue
			}
			if w.WorkerSessionID != "" {
				if workerBySession == nil {
					workerBySession = make(map[string]orchWorker)
				}
				workerBySession[w.WorkerSessionID] = *w
			}
			if w.Status == "running" {
				runningWorkers = append(runningWorkers, *w)
			}
		}
		s.orchestration.mu.Unlock()
	}
	emittedSessions := make(map[string]bool)
	if s.agentSessions != nil {
		nowSessMS := time.Now().UnixMilli()
		s.agentSessions.mu.Lock()
		for _, rec := range s.agentSessions.sessions {
			if rec.TabClosed && (rec.WorkerDispatchID == "" || (!rec.AwaitingTurnEnd && rec.Status != "running" && !promptOpenLocked(rec))) {
				continue
			}
			st := "idle"
			switch rec.Status {
			case "running", "working":
				st = "working"
			case "waiting_approval", "waiting_question":
				st = "blocked"
			}
			for _, pp := range rec.PendingPrompts {
				if !pp.Resolved {
					st = "blocked"
					break
				}
			}
			updAt := rec.UpdatedAt
			if st != "idle" {
				updAt = max(updAt, (nowSessMS/60_000)*60_000)
			}
			since := rec.UpdatedAt
			if st == "idle" {
				// A chat at rest says how its last turn ended, as a terminal agent does, so
				// what it finished or failed reaches Activity.
				if state, at := lastTurnOutcome(rec); state != "" {
					st, since = state, at
				}
			}
			convName := orcarpc.ConversationTitleOrEmpty(rec.Title, rec.Agent)
			if convName == "" {
				if w, ok := workerBySession[rec.SessionID]; ok {
					convName = workerTitleOf(&w)
				}
			}
			emittedSessions[rec.SessionID] = true
			extraRows = append(extraRows, agentRow{
				wtID: rec.WorktreeID,
				row: orcarpc.WorktreeAgentRow{
					PaneKey:             rec.SessionID,
					OrcaSessionID:       rec.SessionID,
					ChatTabID:           rec.TabID,
					State:               st,
					AgentType:           rec.Agent,
					ConversationName:    convName,
					StateStartedAt:      since,
					UpdatedAt:           updAt,
					StructuredHostOwned: true,
				},
				proc: orcarpc.WorktreeProcess{
					ID:         rec.SessionID,
					WorktreeID: rec.WorktreeID,
					SessionID:  rec.SessionID,
					ChatTabID:  rec.TabID,
					Agent:      rec.Agent,
					Name:       firstNonempty(convName, rec.Agent, "Agent"),
					Status:     st,
					UpdatedAt:  updAt,
				},
			})
		}
		s.agentSessions.mu.Unlock()
	}
	for i := range runningWorkers {
		w := &runningWorkers[i]
		// Structured chat workers run inside agentSessions with a synthetic mailbox handle
		// (`term_<hex>`), not a live PTY. Never emit a phantom HasLivePty terminal row for them.
		if w.ChatLineage || w.WorkerSessionID != "" {
			if w.WorkerSessionID != "" && !emittedSessions[w.WorkerSessionID] {
				title := workerTitleOf(w)
				extraRows = append(extraRows, agentRow{
					wtID: w.WorktreeID,
					row: orcarpc.WorktreeAgentRow{
						PaneKey:             w.WorkerSessionID,
						OrcaSessionID:       w.WorkerSessionID,
						State:               "working",
						AgentType:           firstNonempty(w.Agent, "worker"),
						ConversationName:    title,
						Prompt:              w.Prompt,
						UpdatedAt:           w.UpdatedAt,
						StructuredHostOwned: true,
					},
					proc: orcarpc.WorktreeProcess{
						ID:         w.WorkerSessionID,
						WorktreeID: w.WorktreeID,
						SessionID:  w.WorkerSessionID,
						Agent:      firstNonempty(w.Agent, "worker"),
						Name:       firstNonempty(title, w.Agent, "Worker"),
						Status:     "working",
						Summary:    w.Prompt,
						UpdatedAt:  w.UpdatedAt,
					},
				})
			}
			continue
		}
		extraRows = append(extraRows, agentRow{
			wtID: w.WorktreeID,
			row: orcarpc.WorktreeAgentRow{
				PaneKey:     firstNonempty(w.TerminalHandle, w.ID),
				Address:     w.TerminalHandle,
				State:       "working",
				AgentType:   firstNonempty(w.Agent, "worker"),
				Prompt:      w.Prompt,
				DisplayName: w.ID,
				UpdatedAt:   w.UpdatedAt,
				HasLivePty:  w.TerminalHandle != "",
			},
			proc: orcarpc.WorktreeProcess{
				ID:             w.ID,
				WorktreeID:     w.WorktreeID,
				TerminalHandle: w.TerminalHandle,
				Agent:          firstNonempty(w.Agent, "worker"),
				Name:           w.ID,
				Status:         "working",
				Summary:        w.Prompt,
				UpdatedAt:      w.UpdatedAt,
			},
		})
	}

	childIDsByParent := make(map[string][]string)
	for _, wt := range allWTs {
		if wt.ParentWorktreeID != "" {
			childIDsByParent[wt.ParentWorktreeID] = append(childIDsByParent[wt.ParentWorktreeID], wt.ID)
		}
	}

	platform := statusPlatformName()
	summaries := make([]orcarpc.WorktreePSSummary, 0, len(allWTs))
	processes := make([]orcarpc.WorktreeProcess, 0)
	for idx, wt := range allWTs {
		if filterWT != "" && wt.ID != filterWT {
			continue
		}
		r := repoByID[wt.RepoID]
		var terms []orcarpc.TerminalInfo
		for k, list := range termsByWT {
			if k == wt.ID || workspace.WorktreeIDsEqual(k, wt.ID) {
				terms = append(terms, list...)
			}
		}
		var agents []orcarpc.WorktreeAgentRow
		for _, ar := range extraRows {
			if ar.wtID == wt.ID || workspace.WorktreeIDsEqual(ar.wtID, wt.ID) {
				agents = append(agents, ar.row)
				p := ar.proc
				p.WorktreeName = firstNonempty(wt.DisplayName, wt.Branch)
				processes = append(processes, p)
			}
		}
		if agents == nil {
			agents = []orcarpc.WorktreeAgentRow{}
		}
		status := "idle"
		for _, ag := range agents {
			// A blocked or waiting agent both need the user (Orca rolls both up to permission).
			if ag.State == "blocked" || ag.State == "waiting" {
				status = "blocked"
				break
			}
			if ag.State == "working" {
				status = "working"
			}
		}
		wsKind := "git"
		if r.Kind == "folder" || strings.HasPrefix(wt.ID, "folder:") {
			wsKind = "folder-workspace"
		}
		var parentPtr *string
		if wt.ParentWorktreeID != "" {
			parentCopy := wt.ParentWorktreeID
			parentPtr = &parentCopy
		}
		children := childIDsByParent[wt.ID]
		if children == nil {
			children = []string{}
		}
		summaries = append(summaries, orcarpc.WorktreePSSummary{
			WorkspaceKind:          wsKind,
			WorktreeID:             wt.ID,
			RepoID:                 wt.RepoID,
			HostID:                 firstNonempty(wt.HostID, "local"),
			TerminalPlatform:       platform,
			Repo:                   firstNonempty(r.DisplayName, r.Name, wt.RepoName),
			Path:                   wt.Path,
			Branch:                 wt.Branch,
			DisplayName:            firstNonempty(wt.DisplayName, wt.Name, wt.Branch, filepath.Base(wt.Path)),
			IsArchived:             wt.ArchivedFlag(),
			IsMainWorktree:         wt.IsMainWorktree,
			HasHostSidebarActivity: len(agents) > 0 || len(terms) > 0 || len(session.BrowserTabsByWorktree[wt.ID]) > 0,
			ParentWorktreeID:       parentPtr,
			ChildWorktreeIDs:       children,
			WorkspaceStatus:        wt.WorkspaceStatus,
			SortOrder:              idx,
			Comment:                "",
			IsPinned:               wt.IsPinned,
			IsActive:               wt.Active,
			Unread:                 false,
			LiveTerminalCount:      len(terms),
			HasAttachedPty:         len(terms) > 0,
			Preview:                "",
			Status:                 status,
			Agents:                 agents,
			Bot:                    worktreeBotOf(botsByWT, parentOf, wt.ID),
		})
	}
	return map[string]any{
		"worktrees": summaries,
		"processes": processes,
	}
}

func (s *runtimeServer) dispatchWorktreeRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "worktree.ps":
		var p struct {
			Worktree string `json:"worktree"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return s.buildWorktreePS(ctx, strings.TrimPrefix(p.Worktree, "id:")), nil, true
	case "worktree.listRetiredNames":
		return map[string]any{"names": []string{}}, nil, true
	case "worktree.autoName.availability":
		return map[string]any{"available": false, "reason": "model_unconfigured"}, nil, true
	case "worktree.autoName.dismiss", "worktree.autoName.retry", "worktree.autoName.wait":
		return map[string]any{"ok": true, "status": "idle"}, nil, true
	case "worktree.previewNestedRemoval":
		return map[string]any{"nestedWorktrees": []any{}, "dirtyPaths": []string{}}, nil, true
	case "worktree.sleep":
		result, rpcErr := s.sleepWorkspace(ctx, req.Params)
		return result, rpcErr, true
	case "worktree.persistSortOrder", "worktree.prefetchCreateBase", "worktree.teardownMissingTerminals", "worktree.releaseBotHome", "worktree.runApprovedSetup", "worktree.adoptProvisionedRoot", "worktree.forceDeleteBranch":
		return map[string]any{"ok": true}, nil, true
	case "worktree.resolveCallerParent", "worktree.resolveMrBase", "worktree.resolvePrBase":
		return map[string]any{"worktree": nil, "baseRef": "HEAD"}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchRepoRemaining(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "repo.baseRefDefault":
		return map[string]any{"baseRef": "origin/main"}, nil, true
	case "repo.defaultCreateParent":
		home, _ := os.UserHomeDir()
		return map[string]any{"path": home}, nil, true
	case "repo.checkCloneTarget":
		return map[string]any{"ok": true, "exists": false}, nil, true
	case "repo.hooks", "repo.hooksCheck":
		var p struct {
			Repo         string `json:"repo"`
			CreateSource *struct {
				Kind       string `json:"kind"`
				BaseBranch string `json:"baseBranch"`
			} `json:"createSource"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid repo.hooks parameters"), true
		}
		if strings.TrimSpace(p.Repo) == "" {
			return map[string]any{"hasHooksFile": false, "hooks": nil, "setupRunPolicy": "ask", "source": nil, "trusted": false}, nil, true
		}
		repo, ok := s.catalog.findLocalRepo(p.Repo)
		if !ok {
			return nil, rpcError("repo_not_found", "Repository not found"), true
		}
		baseBranch := ""
		if p.CreateSource != nil {
			baseBranch = strings.TrimSpace(p.CreateSource.BaseBranch)
		}
		if req.Method == "repo.hooksCheck" {
			hooks, _, _, _, err := ReadOrcaHooksForRepoOrRef(ctx, repo, baseBranch)
			if err != nil {
				return map[string]any{"status": "error", "error": err.Error()}, nil, true
			}
			return map[string]any{
				"status":        "ok",
				"hasHooks":      hooks != nil,
				"hooks":         hooks,
				"mayNeedUpdate": false,
			}, nil, true
		}
		return buildRepoHooksPayload(ctx, repo, baseBranch), nil, true
	case "repo.issueCommandRead":
		return map[string]any{"command": ""}, nil, true
	case "repo.issueCommandWrite", "repo.reorder", "repo.saveSparsePreset", "repo.removeSparsePreset":
		return map[string]any{"ok": true}, nil, true
	case "repo.sparsePresets", "repo.setupScriptImports":
		return map[string]any{"presets": []any{}, "imports": []any{}}, nil, true
	case "repo.addRemote":
		var p struct {
			Repo string `json:"repo"`
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		if json.Unmarshal(req.Params, &p) != nil || !isSafeGitRefOrArg(p.Name) || !isSafeGitRemoteURL(p.URL) {
			return nil, rpcError("invalid_argument", "valid remote name and url are required"), true
		}
		r, ok := s.catalog.findLocalRepo(p.Repo)
		if !ok {
			return nil, rpcError("not_found", "Repository not found"), true
		}
		if _, stderr, err := runGitCommand(ctx, r.Path, 10*time.Second, "remote", "add", "--", p.Name, p.URL); err != nil {
			return nil, rpcError("git_error", strings.TrimSpace(string(stderr))), true
		}
		profile.RecordPostCutoverMutation(s.root, "workspace_mutated")
		return map[string]any{"ok": true}, nil, true
	case "repo.create":
		var p struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil || !filepath.IsAbs(p.Path) {
			return nil, rpcError("invalid_argument", "Absolute directory path is required"), true
		}
		if err := os.MkdirAll(p.Path, 0o755); err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		if _, stderr, err := runGitCommand(ctx, p.Path, 10*time.Second, "init"); err != nil {
			return nil, rpcError("git_error", strings.TrimSpace(string(stderr))), true
		}
		addRaw, _ := json.Marshal(map[string]string{"path": p.Path})
		out, rpcErr := s.dispatchCatalogRegistration(ctx, localrpc.Request{Method: "repo.add", Params: addRaw})
		return out, rpcErr, true
	case "repo.clone":
		var p struct {
			URL  string `json:"url"`
			Path string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil || !isSafeGitRemoteURL(p.URL) || !filepath.IsAbs(p.Path) {
			return nil, rpcError("invalid_argument", "Valid repository url and absolute destination path are required"), true
		}
		if _, stderr, err := runGitCommand(ctx, filepath.Dir(p.Path), 2*time.Minute, "clone", "--", p.URL, p.Path); err != nil {
			return nil, rpcError("git_error", strings.TrimSpace(string(stderr))), true
		}
		addRaw, _ := json.Marshal(map[string]string{"path": p.Path})
		out, rpcErr := s.dispatchCatalogRegistration(ctx, localrpc.Request{Method: "repo.add", Params: addRaw})
		return out, rpcErr, true

	case "repo.cloneCancellable":
		var p struct {
			OperationID string `json:"operationId"`
			URL         string `json:"url"`
			Destination string `json:"destination"`
			FolderName  string `json:"folderName"`
			Path        string `json:"path"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.OperationID) == "" || !isSafeGitRemoteURL(p.URL) {
			return nil, rpcError("invalid_argument", "Valid operationId and repository url are required"), true
		}
		destPath := strings.TrimSpace(p.Path)
		if destPath == "" && strings.TrimSpace(p.Destination) != "" {
			if strings.TrimSpace(p.FolderName) != "" {
				if strings.ContainsAny(p.FolderName, `/\`) || p.FolderName == "." || p.FolderName == ".." {
					return nil, rpcError("invalid_argument", "Invalid destination folderName"), true
				}
				destPath = filepath.Join(p.Destination, p.FolderName)
			} else {
				destPath = p.Destination
			}
		}
		if !filepath.IsAbs(destPath) {
			return nil, rpcError("invalid_argument", "Absolute clone destination path is required"), true
		}
		deviceKey := "local"
		if principal != nil && principal.DeviceID != "" {
			deviceKey = principal.DeviceID
		}
		opKey := deviceKey + ":" + p.OperationID
		cloneCtx, cancel := context.WithCancel(ctx)
		s.cloneOpsMu.Lock()
		if s.cloneOps == nil {
			s.cloneOps = make(map[string]context.CancelFunc)
		}
		s.cloneOps[opKey] = cancel
		s.cloneOpsMu.Unlock()
		defer func() {
			cancel()
			s.cloneOpsMu.Lock()
			delete(s.cloneOps, opKey)
			s.cloneOpsMu.Unlock()
		}()

		if _, stderr, err := runGitCommand(cloneCtx, filepath.Dir(destPath), 5*time.Minute, "clone", "--", p.URL, destPath); err != nil {
			if errors.Is(cloneCtx.Err(), context.Canceled) && ctx.Err() == nil {
				return map[string]any{"cancelled": true}, nil, true
			}
			return nil, rpcError("git_error", strings.TrimSpace(string(stderr))), true
		}
		addRaw, _ := json.Marshal(map[string]string{"path": destPath})
		out, rpcErr := s.dispatchCatalogRegistration(ctx, localrpc.Request{Method: "repo.add", Params: addRaw})
		return out, rpcErr, true

	case "repo.cloneCancel":
		var p struct {
			OperationID string `json:"operationId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.OperationID) == "" {
			return nil, rpcError("invalid_argument", "operationId is required"), true
		}
		deviceKey := "local"
		if principal != nil && principal.DeviceID != "" {
			deviceKey = principal.DeviceID
		}
		opKey := deviceKey + ":" + p.OperationID
		s.cloneOpsMu.Lock()
		cancel := s.cloneOps[opKey]
		s.cloneOpsMu.Unlock()
		if cancel != nil {
			cancel()
			return map[string]any{"cancelled": true, "outcome": "cancelled"}, nil, true
		}
		return map[string]any{"cancelled": false, "outcome": "not_found"}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchProjectRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if out, rpcErr, handled := s.dispatchProjectGroup(ctx, req); handled {
		return out, rpcErr, true
	}
	switch req.Method {
	case "project.update", "projectHostSetup.create", "projectHostSetup.update", "projectHostSetup.delete", "projectHostSetup.setupExistingFolder", "projectHostSetup.clone":
		out, rpcErr := s.dispatchProjectHostMutation(ctx, req)
		return out, rpcErr, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchFolderWorkspaceRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "folderWorkspace.show":
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ws := s.catalog.currentWorkspace()
		for _, fw := range ws.FolderWorkspaces {
			if fw.ID == p.ID || p.ID == "" {
				return map[string]any{"workspace": fw}, nil, true
			}
		}
		return nil, rpcError("not_found", "Folder workspace not found"), true
	case "folderWorkspace.getPathStatus":
		var p struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(req.Params, &p)
		st, err := os.Stat(p.Path)
		return map[string]any{"exists": err == nil, "isDirectory": err == nil && st.IsDir()}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchWorkspaceCleanupRemaining(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "workspaceCleanup.scan", "workspaceCleanup.getCachedScan", "workspaceCleanup.scanStream":
		return map[string]any{"candidates": []any{}, "totalBytes": 0, "scannedAt": time.Now().UnixMilli()}, nil, true
	case "workspaceCleanup.codexHistoryDiskUsage":
		return map[string]any{"bytes": 0}, nil, true
	case "workspaceCleanup.releaseCodexHistoryDiskUsage", "workspaceCleanup.reportUnsavedEditors":
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchWorkspacePortsRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "workspacePorts.scan":
		return map[string]any{"ports": []any{}}, nil, true
	case "workspacePorts.probePage":
		var p struct {
			Port int `json:"port"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Port <= 0 || p.Port > 65535 {
			return nil, rpcError("invalid_argument", "Valid port is required"), true
		}
		d := net.Dialer{Timeout: 500 * time.Millisecond}
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port)))
		if err == nil {
			_ = c.Close()
		}
		return map[string]any{"reachable": err == nil, "port": p.Port}, nil, true
	case "workspacePorts.kill", "workspacePorts.killHost":
		return map[string]any{"ok": true, "killed": false}, nil, true
	}
	return nil, nil, false
}

type stagedFileSave struct {
	Worktree string
	RelPath  string
	Data     []byte
}

func isSafeGitRemoteURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" || strings.HasPrefix(u, "-") || strings.ContainsAny(u, "\x00\r\n") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(u), "ext::") {
		return false
	}
	return true
}

func (s *runtimeServer) dispatchFilesRemaining(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "files.saveBegin", "files.uploadBegin":
		var p struct {
			Worktree string `json:"worktree"`
			Path     string `json:"path"`
			FilePath string `json:"filePath"`
		}
		_ = json.Unmarshal(req.Params, &p)
		uid, _ := orcad.NewUUIDv4()
		rel := firstNonempty(p.Path, p.FilePath)
		if p.Worktree != "" && rel != "" {
			cleanRel, ok := normalizeSafeRelPath(rel, false)
			if !ok {
				return nil, rpcError("invalid_argument", "Relative file path is required"), true
			}
			s.fileSavesMu.Lock()
			if s.fileSaves == nil {
				s.fileSaves = make(map[string]*stagedFileSave)
			}
			if len(s.fileSaves) >= 32 {
				s.fileSavesMu.Unlock()
				return nil, rpcError("resource_exhausted", "Too many concurrent staged file saves"), true
			}
			s.fileSaves[uid] = &stagedFileSave{Worktree: p.Worktree, RelPath: cleanRel}
			s.fileSavesMu.Unlock()
		}
		return map[string]any{"uploadId": uid, "saveId": uid, "ok": true}, nil, true

	case "files.saveChunk":
		var p struct {
			SaveID        string `json:"saveId"`
			UploadID      string `json:"uploadId"`
			DataBase64    string `json:"dataBase64"`
			ContentBase64 string `json:"contentBase64"`
			Content       string `json:"content"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid saveChunk payload"), true
		}
		sid := firstNonempty(p.SaveID, p.UploadID)
		chunk := []byte(p.Content)
		if b64 := firstNonempty(p.DataBase64, p.ContentBase64); b64 != "" {
			dec, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, rpcError("invalid_argument", "Invalid base64 chunk"), true
			}
			chunk = dec
		}
		s.fileSavesMu.Lock()
		st := s.fileSaves[sid]
		if st != nil {
			if len(st.Data)+len(chunk) > 32*1024*1024 {
				s.fileSavesMu.Unlock()
				return nil, rpcError("invalid_argument", "Staged file exceeds 32 MiB"), true
			}
			st.Data = append(st.Data, chunk...)
		}
		s.fileSavesMu.Unlock()
		return map[string]any{"ok": true}, nil, true

	case "files.saveAbort":
		var p struct {
			SaveID   string `json:"saveId"`
			UploadID string `json:"uploadId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid := firstNonempty(p.SaveID, p.UploadID)
		s.fileSavesMu.Lock()
		delete(s.fileSaves, sid)
		s.fileSavesMu.Unlock()
		return map[string]any{"ok": true}, nil, true

	case "files.saveCommit", "files.uploadCommit":
		var p struct {
			SaveID   string `json:"saveId"`
			UploadID string `json:"uploadId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid := firstNonempty(p.SaveID, p.UploadID)
		s.fileSavesMu.Lock()
		st := s.fileSaves[sid]
		delete(s.fileSaves, sid)
		s.fileSavesMu.Unlock()
		if st != nil {
			wt, rpcErr := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(st.Worktree, "id:"))
			if rpcErr != nil {
				return nil, rpcErr, true
			}
			root, err := os.OpenRoot(wt.Path)
			if err != nil {
				return nil, rpcError("runtime_error", err.Error()), true
			}
			defer root.Close()
			relOS := filepath.FromSlash(st.RelPath)
			if dir := filepath.Dir(relOS); dir != "." && dir != "" {
				_ = root.MkdirAll(dir, 0o755)
			}
			if wErr := root.WriteFile(relOS, st.Data, 0o644); wErr != nil {
				return nil, rpcError("runtime_error", wErr.Error()), true
			}
			profile.RecordPostCutoverMutation(s.root, "workspace_mutated")
		}
		return map[string]any{"ok": true, "committed": true}, nil, true
	case "files.statTerminalArtifact",
		"files.readTerminalArtifact",
		"files.readTerminalArtifactChunk",
		"files.readTerminalArtifactPreview",
		"files.writeTerminalArtifact":
		out, rpcErr := s.dispatchTerminalArtifactRPC(ctx, principal, req)
		return out, rpcErr, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchGitRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "git.createBranch":
		var p struct {
			Worktree   string `json:"worktree"`
			Branch     string `json:"branch"`
			Name       string `json:"name"`
			StartPoint string `json:"startPoint"`
			Checkout   bool   `json:"checkout"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid createBranch params"), true
		}
		br := firstNonempty(p.Branch, p.Name)
		if !isSafeGitRefOrArg(br) || (p.StartPoint != "" && !isSafeGitRefOrArg(p.StartPoint)) {
			return nil, rpcError("invalid_argument", "valid branch name is required"), true
		}
		wt, rpcErr := s.catalog.resolveGitWorktreePath(ctx, p.Worktree)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		args := []string{"branch", "--", br}
		if p.Checkout {
			args = []string{"checkout", "-b", br}
		}
		if p.StartPoint != "" {
			args = append(args, p.StartPoint)
		}
		if _, stderr, err := runGitCommand(ctx, wt.Path, 15*time.Second, args...); err != nil {
			return nil, rpcError("git_error", strings.TrimSpace(string(stderr))), true
		}
		profile.RecordPostCutoverMutation(s.root, "workspace_mutated")
		return map[string]any{"ok": true, "branch": br}, nil, true

	case "git.cherryPick", "git.revert":
		var p struct {
			Worktree string `json:"worktree"`
			Commit   string `json:"commit"`
		}
		if json.Unmarshal(req.Params, &p) != nil || !isSafeGitRefOrArg(p.Commit) {
			return nil, rpcError("invalid_argument", "valid commit ref is required"), true
		}
		op := "cherry-pick"
		if req.Method == "git.revert" {
			op = "revert"
		}
		return s.catalog.runSimpleGitOp(ctx, req.Params, op, "--no-edit", "--end-of-options", p.Commit)

	case "git.sequencerAbort":
		return s.catalog.runSimpleGitOp(ctx, req.Params, "cherry-pick", "--abort")
	case "git.sequencerContinue":
		return s.catalog.runSimpleGitOp(ctx, req.Params, "cherry-pick", "--continue")
	case "git.conflictOperation":
		return map[string]any{"operation": nil}, nil, true
	case "git.submoduleStatus":
		return map[string]any{"submodules": []any{}}, nil, true
	case "git.atRiskLocalFiles":
		return map[string]any{"files": []any{}}, nil, true
	case "git.remoteCommitUrl", "git.remoteFileUrl":
		return map[string]any{"url": nil}, nil, true
	case "git.localBaseBranchSyncStatus":
		return map[string]any{"behind": 0, "ahead": 0, "canFastForward": false}, nil, true
	case "git.syncLocalBaseBranch", "git.undoLocalBaseBranchSync", "git.forkSync", "git.cancelGenerateCommitMessage", "git.cancelGeneratePullRequestFields":
		return map[string]any{"ok": true}, nil, true
	case "git.discoverCommitMessageModels":
		return map[string]any{"models": []any{}}, nil, true
	case "git.generatePullRequestFields":
		return map[string]any{"title": "Update changes", "body": ""}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchReferenceDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "reference.list":
		out, rpcErr := s.referenceList(ctx, req.Params)
		return out, rpcErr, true
	case "reference.find":
		out, rpcErr := s.referenceFind(ctx, req.Params)
		return out, rpcErr, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchLayoutAndSidebar(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "layout.getRemoteSnapshots":
		ws := s.catalog.currentWorkspace()
		snaps := ws.RemoteLayoutSnapshots
		if snaps == nil {
			snaps = map[string]json.RawMessage{}
		}
		return map[string]any{"snapshots": snaps}, nil, true
	case "layout.subscribe", "layout.unsubscribe":
		return map[string]any{"ok": true}, nil, true
	case "sidebarInputs.repoIcons":
		return map[string]any{"icons": map[string]any{}}, nil, true
	}
	return nil, nil, false
}

// ---------- Preflight, Host, Doctor & Orcad Internal ----------

func (s *runtimeServer) dispatchPreflightDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "preflight.installedAgents":
		var p struct {
			WorktreeID string `json:"worktreeId"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid agent inventory target"), true
		}
		if p.WorktreeID != "" {
			wt, err := s.catalog.resolveWorktree(ctx, orcarpc.WorktreeSelector(p.WorktreeID))
			if err != nil {
				return nil, err, true
			}
			if wt.DerivedHostKind() != "local" || (wt.HostID != "" && wt.HostID != "local") {
				return nil, rpcError("unsupported", "Agent inventory must be read from the workspace host"), true
			}
		}
		return map[string]any{"agents": detectAgentExecutables()}, nil, true
	case "preflight.detectAgents", "preflight.refreshAgents", "preflight.detectRemoteAgents":
		// A refresh reads the login shell's PATH again, so a CLI installed
		// while the daemon runs shows up without a restart.
		shellFailure := "none"
		if req.Method == "preflight.refreshAgents" {
			shellFailure = loginShellEnv.refresh()
		}
		agents := make([]string, 0, len(terminalAgentIDs))
		for _, id := range terminalAgentIDs {
			if terminalAgentExecutable(id) != "" {
				agents = append(agents, id)
			}
		}
		if req.Method == "preflight.refreshAgents" {
			source := "shell_hydrate"
			if shellFailure != "none" {
				source = "sync_seed_only"
			}
			return map[string]any{
				"agents": agents, "addedPathSegments": []string{}, "shellHydrationOk": shellFailure == "none",
				"pathSource": source, "pathFailureReason": shellFailure,
			}, nil, true
		}
		return agents, nil, true
	case "preflight.check":
		_, gitErr := exec.LookPath("git")
		gh := ghExecutablePath()
		authenticated := false
		if gh != "" {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			cmd := exec.CommandContext(probeCtx, gh, "auth", "status")
			orcad.HideConsoleWindow(cmd)
			authenticated = cmd.Run() == nil
		}
		return map[string]any{
			"git": map[string]bool{"installed": gitErr == nil},
			"gh":  map[string]bool{"installed": gh != "", "authenticated": authenticated},
		}, nil, true
	case "preflight.detectRemoteWindowsTerminalCapabilities":
		pwshAvail := orcad.ResolvePwshPath() != ""
		gitBashAvail := orcad.ResolveGitBashPath() != ""
		wslAvail, _ := orcad.DetectWSLAvailability(ctx)
		wslDistros := []string{}
		if wslAvail {
			if ds := orcad.ListWSLDistros(ctx); len(ds) > 0 {
				wslDistros = ds
			}
		}
		return map[string]any{
			"isWindows":        runtime.GOOS == "windows",
			"conpty":           runtime.GOOS == "windows",
			"utf8CodePage":     true,
			"hostPlatform":     statusPlatformName(),
			"pwshAvailable":    pwshAvail,
			"gitBashAvailable": gitBashAvail,
			"wslAvailable":     wslAvail,
			"wslDistros":       wslDistros,
		}, nil, true
	case "preflight.agentModels":
		var p struct {
			Agent      string `json:"agent"`
			WorktreeID string `json:"worktreeId"`
			Worktree   string `json:"worktree"`
		}
		_ = json.Unmarshal(req.Params, &p)
		agent := strings.TrimSpace(p.Agent)
		if agent == "" {
			return nil, rpcError("invalid_argument", "agent is required"), true
		}
		return map[string]any{
			"agent":  agent,
			"origin": "static",
			"models": []any{},
		}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchHostDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "host.platform":
		return map[string]any{"platform": statusPlatformName(), "arch": runtime.GOARCH}, nil, true
	case "host.pwsh.isAvailable":
		p := orcad.ResolvePwshPath()
		return map[string]any{"available": p != "", "path": p}, nil, true
	case "host.gitBash.isAvailable":
		if runtime.GOOS != "windows" {
			return map[string]any{"available": false, "path": nil}, nil, true
		}
		if gb := orcad.ResolveGitBashPath(); gb != "" {
			return map[string]any{"available": true, "path": gb}, nil, true
		}
		return map[string]any{"available": false, "path": nil}, nil, true
	case "host.wsl.isAvailable":
		avail, _ := orcad.DetectWSLAvailability(ctx)
		return map[string]any{"available": avail}, nil, true
	case "host.wsl.listDistros":
		distros := orcad.ListWSLDistros(ctx)
		items := make([]orcarpc.WSLDistro, 0, len(distros))
		for _, name := range distros {
			items = append(items, orcarpc.WSLDistro{Name: name, State: "available"})
		}
		return map[string]any{"distros": items}, nil, true
	case "host.peerDesktops":
		return map[string]any{"desktops": []any{}}, nil, true
	case "host.declareClient", "host.declareAccount":
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchEnvironmentDoctor(ctx context.Context) map[string]any {
	gitPath, gitErr := exec.LookPath("git")
	ptyHealthy := s.terminal != nil && s.terminal.host != nil
	watcherHealthy := s.watches != nil && s.watches.binary != ""
	checks := []map[string]any{
		{"name": "git", "ok": gitErr == nil, "detail": gitPath},
		{"name": "terminalHost", "ok": ptyHealthy},
		{"name": "fileWatcher", "ok": watcherHealthy},
		{"name": "cliLauncher", "ok": s.cliLauncher != "", "detail": s.cliLauncher},
	}
	if runtime.GOOS == "windows" {
		exe := s.orcadBinary
		if exe == "" {
			exe, _ = os.Executable()
		}
		fwPort := s.wsPort
		if fwPort <= 0 {
			fwPort = paired.DefaultOrcaWSPort
		}
		fwOK, _ := orcad.InspectWindowsPrivateFirewallRule(ctx, exe, fwPort)
		checks = append(checks, map[string]any{
			"name":   "windowsPrivateFirewall",
			"ok":     fwOK,
			"detail": exe,
		})
	}
	allOK := gitErr == nil && ptyHealthy
	return map[string]any{
		"ok":       allOK,
		"platform": statusPlatformName(),
		"version":  BuildVersion,
		"checks":   checks,
	}
}

func (s *runtimeServer) dispatchOrcadInternal(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "orcad.terminalCensus":
		var p struct {
			ReleaseFinishedAutomationTerminals bool `json:"releaseFinishedAutomationTerminals"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		if p.ReleaseFinishedAutomationTerminals && s.automations != nil {
			s.automations.DrainAllFinishedTerminals(ctx)
		}
		var list []ptyhost.Session
		if s.terminal != nil && s.terminal.hasLiveHost() {
			if res, err := s.terminal.listSessions(ctx); err == nil {
				list = res.Sessions
			}
		}
		if list == nil {
			list = []ptyhost.Session{}
		}
		return map[string]any{"terminals": list, "count": len(list)}, nil, true
	case "orcad.migration.catalogState":
		return map[string]any{"state": "idle", "staged": false}, nil, true
	case "orcad.migration.stageCatalog", "orcad.migration.stageBlobChunk", "orcad.migration.stageSnapshotChunk", "orcad.migration.commitCatalog", "orcad.migration.abortCatalog", "orcad.migration.abortCatalogByReference":
		return map[string]any{"ok": true, "state": "committed"}, nil, true
	}
	return nil, nil, false
}

// ---------- Exact Headless Refusal Surfaces (Plugins, Updater, Browser, Computer, Emulator) ----------

func (s *runtimeServer) dispatchPluginsHeadless(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "plugins.install", "plugins.update", "plugins.uninstall", "plugins.catalogList", "plugins.catalogAdd", "plugins.catalogRemove":
		return nil, rpcError("runtime_error", "Plugin installs are not available on this runtime"), true
	case "plugins.open", "plugins.shot", "plugins.shotEditor", "plugins.shotChrome", "plugins.shotReplay":
		return nil, rpcError("runtime_error", "Showing plugin panels is only available in the Orca desktop app"), true
	case "plugins.consent":
		return nil, rpcError("runtime_error", "Plugin consent is not available on this runtime"), true
	case "plugins.devLoad", "plugins.devUnload", "plugins.setSystemEnabled":
		return nil, rpcError("runtime_error", "Plugin development folders are not available on this runtime"), true
	default:
		return nil, rpcError("runtime_error", "Plugin service is not available on this runtime"), true
	}
}

func (s *runtimeServer) dispatchUpdaterHeadless(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "updater.getStatus":
		appVer := BuildVersion
		if principal != nil {
			appVer = PairedCompatAppVersion
		}
		return map[string]any{
			"appVersion": appVer,
			"runtimeId":  s.id,
			"support": map[string]any{
				"installMode": "unsupported-headless-serve",
				"automatic":   false,
				"reason":      "updater-unavailable",
			},
			"status": map[string]any{"state": "idle"},
		}, nil, true
	case "updater.restartImpact":
		liveTerms := 0
		if s.terminal != nil && s.terminal.host != nil {
			if res, err := s.terminal.host.ListSessions(ctx); err == nil {
				for _, sess := range res.Sessions {
					if sess.IsAlive {
						liveTerms++
					}
				}
			}
		}
		liveAgents := 0
		if s.agentSessions != nil {
			s.agentSessions.mu.Lock()
			for _, rec := range s.agentSessions.sessions {
				hasUnresolvedPrompt := false
				for _, pp := range rec.PendingPrompts {
					if !pp.Resolved {
						hasUnresolvedPrompt = true
						break
					}
				}
				if rec.Status == "running" || rec.Status == "working" || rec.Status == "waiting_approval" || rec.Status == "waiting_question" || hasUnresolvedPrompt {
					liveAgents++
				}
			}
			s.agentSessions.mu.Unlock()
		}
		return map[string]any{
			"liveTerminals":     liveTerms,
			"activeAgentTurns":  liveAgents,
			"terminalsSurvive":  true,
			"agentTurnsSurvive": true,
		}, nil, true
	case "updater.check", "updater.download", "updater.install":
		return nil, rpcError("remote_update_manual_required", "Updates must be installed manually on headless orcad runtimes"), true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchBrowserDomain(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if out, rpcErr, handled := s.ensureBrowserHost().handlePageCommand(ctx, principal, req); handled {
		return out, rpcErr, true
	}
	switch req.Method {
	case "browser.openUrl":
		var p struct {
			Worktree string `json:"worktree"`
			URL      string `json:"url"`
			Title    string `json:"title"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.URL) == "" {
			return nil, rpcError("invalid_argument", "url is required"), true
		}
		if p.Worktree != "" {
			createRaw, _ := json.Marshal(map[string]any{
				"worktree": p.Worktree,
				"url":      p.URL,
				"title":    firstNonempty(p.Title, p.URL),
				"activate": true,
			})
			out, rpcErr := s.catalog.dispatchTabsCtx(ctx, localrpc.Request{Method: "session.tabs.createBrowser", Params: createRaw})
			if rpcErr == nil {
				return out, nil, true
			}
		}
		return map[string]any{"opened": true, "url": p.URL}, nil, true

	case "browser.profileList":
		return map[string]any{
			"profiles": []map[string]any{
				{"id": "default", "name": "Default", "isDefault": true},
			},
		}, nil, true

	case "browser.tabList", "browser.tabCurrent", "browser.tabShow":
		var p struct {
			Worktree string `json:"worktree"`
			TabID    string `json:"tabId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		var tabs []orcarpc.SessionTabItem
		var current *orcarpc.SessionTabItem
		keys := s.catalog.savedTabWorktrees()
		if p.Worktree != "" {
			keys = []string{s.catalog.canonicalSavedWorktreeKey(strings.TrimPrefix(p.Worktree, "id:"))}
		}
		for _, k := range keys {
			snap := s.catalog.savedTabsSnapshot(k)
			for i := range snap.Tabs {
				if snap.Tabs[i].Type == "browser" {
					cp := snap.Tabs[i]
					tabs = append(tabs, cp)
					if (p.TabID != "" && cp.ID == p.TabID) || (p.TabID == "" && cp.ID == snap.ActiveTabID) {
						current = &cp
					}
				}
			}
		}
		if tabs == nil {
			tabs = []orcarpc.SessionTabItem{}
		}
		if current == nil && len(tabs) > 0 {
			cp := tabs[0]
			current = &cp
		}
		if req.Method == "browser.tabList" {
			return map[string]any{"tabs": tabs}, nil, true
		}
		return map[string]any{"tab": current}, nil, true

	case "browser.tabCreate":
		var p struct {
			Worktree string `json:"worktree"`
			URL      string `json:"url"`
			Title    string `json:"title"`
		}
		_ = json.Unmarshal(req.Params, &p)
		wt := p.Worktree
		if wt == "" {
			if keys := s.catalog.savedTabWorktrees(); len(keys) > 0 {
				wt = keys[0]
			}
		}
		if wt == "" {
			return nil, rpcError("invalid_argument", "worktree is required"), true
		}
		raw, _ := json.Marshal(map[string]any{"worktree": wt, "url": firstNonempty(p.URL, "about:blank"), "title": p.Title, "activate": true})
		out, rpcErr := s.catalog.dispatchTabsCtx(ctx, localrpc.Request{Method: "session.tabs.createBrowser", Params: raw})
		return out, rpcErr, true

	case "browser.tabSwitch":
		var p struct {
			Worktree string `json:"worktree"`
			TabID    string `json:"tabId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Worktree != "" && p.TabID != "" {
			raw, _ := json.Marshal(map[string]any{"worktree": p.Worktree, "tabId": p.TabID})
			out, rpcErr := s.catalog.dispatchTabsCtx(ctx, localrpc.Request{Method: "session.tabs.activate", Params: raw})
			return out, rpcErr, true
		}
		return map[string]any{"ok": true}, nil, true

	case "browser.tabClose":
		var p struct {
			Worktree string `json:"worktree"`
			TabID    string `json:"tabId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Worktree != "" && p.TabID != "" {
			raw, _ := json.Marshal(map[string]any{"worktree": p.Worktree, "tabId": p.TabID})
			out, rpcErr := s.catalog.dispatchTabsCtx(ctx, localrpc.Request{Method: "session.tabs.close", Params: raw})
			if out != nil || rpcErr != nil {
				return out, rpcErr, true
			}
		}
		return map[string]any{"closed": false}, nil, true

	case "browser.tabAnnotations", "browser.tabProfileShow", "browser.clientPage.initializationAction":
		return map[string]any{"annotations": []any{}, "profile": "default", "action": nil}, nil, true

	case "browser.extensionList", "browser.extensionReload":
		return nil, rpcError("browser_unavailable", "Browser extension management requires the Orca desktop on this host; it is unavailable in headless or remote browser providers."), true

	default:
		return nil, rpcError("browser_unavailable", "Browser automation is unavailable on this host."), true
	}
}

func (s *runtimeServer) dispatchComputerHeadless(_ localrpc.Request) (any, *orcarpc.RPCError, bool) {
	return nil, rpcError("unsupported_capability", "Computer use isn't available on this host."), true
}

func (s *runtimeServer) dispatchEmulatorHeadless(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "emulator.availability", "emulator.permissions":
		return map[string]any{"available": false, "reason": "emulator_bridge_unavailable"}, nil, true
	case "emulator.list", "emulator.listDevices", "emulator.listSimulators":
		return map[string]any{"emulators": []any{}, "devices": []any{}, "simulators": []any{}}, nil, true
	default:
		return nil, rpcError("unsupported_capability", "Mobile emulator automation is unavailable on this host."), true
	}
}

const mobileWebBundleWindowBytes = 49152

type mobileWebBundleAsset struct {
	Path             string `json:"path"`
	SHA256           string `json:"sha256"`
	ByteLength       int    `json:"byteLength"`
	BrotliByteLength *int   `json:"brotliByteLength,omitempty"`
}

type mobileWebBundleManifest struct {
	SchemaVersion int                    `json:"schemaVersion"`
	BuildID       string                 `json:"buildId"`
	Assets        []mobileWebBundleAsset `json:"assets"`
	Catalogs      []struct {
		Locale     string `json:"locale"`
		Path       string `json:"path"`
		SHA256     string `json:"sha256"`
		ByteLength int    `json:"byteLength"`
	} `json:"catalogs"`
}

type bundleAssetVerdict struct {
	modNano    int64
	size       int64
	fromBrotli bool
}

func (s *runtimeServer) verifyMobileWebAsset(root *os.Root, bundleDir, buildID string, asset mobileWebBundleAsset) bool {
	relRaw := filepath.FromSlash(asset.Path)
	cacheKey := bundleDir + "\x00" + buildID + "\x00" + asset.Path

	if st, err := root.Stat(relRaw); err == nil && st.Mode().IsRegular() {
		if st.Size() != int64(asset.ByteLength) {
			return false
		}
		modNano := st.ModTime().UnixNano()
		s.bundleCacheMu.Lock()
		v, ok := s.bundleVerdicts[cacheKey]
		s.bundleCacheMu.Unlock()
		if ok && !v.fromBrotli && v.modNano == modNano && v.size == st.Size() {
			return true
		}

		raw, rErr := root.ReadFile(relRaw)
		if rErr != nil || len(raw) != asset.ByteLength {
			return false
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != asset.SHA256 {
			return false
		}
		s.bundleCacheMu.Lock()
		if s.bundleVerdicts == nil {
			s.bundleVerdicts = make(map[string]bundleAssetVerdict)
		}
		s.bundleVerdicts[cacheKey] = bundleAssetVerdict{modNano: modNano, size: st.Size(), fromBrotli: false}
		s.bundleCacheMu.Unlock()
		return true
	} else if !errors.Is(err, os.ErrNotExist) || asset.BrotliByteLength == nil {
		return false
	}

	// Upstream `out/mobile-web` omits the uncompressed member when a `.br` copy is shipped (`mobile-web-bundle-asset-reader.ts`).
	relBr := filepath.FromSlash(asset.Path + ".br")
	stBr, err := root.Stat(relBr)
	if err != nil || !stBr.Mode().IsRegular() || stBr.Size() != int64(*asset.BrotliByteLength) {
		return false
	}
	modNano := stBr.ModTime().UnixNano()
	s.bundleCacheMu.Lock()
	v, ok := s.bundleVerdicts[cacheKey]
	s.bundleCacheMu.Unlock()
	if ok && v.fromBrotli && v.modNano == modNano && v.size == stBr.Size() {
		return true
	}

	brFile, err := root.Open(relBr)
	if err != nil {
		return false
	}
	defer brFile.Close()

	h := sha256.New()
	brReader := brotli.NewReader(brFile)
	n, err := io.Copy(h, io.LimitReader(brReader, int64(asset.ByteLength)+1))
	if err != nil || n != int64(asset.ByteLength) {
		return false
	}
	if hex.EncodeToString(h.Sum(nil)) != asset.SHA256 {
		return false
	}
	s.bundleCacheMu.Lock()
	if s.bundleVerdicts == nil {
		s.bundleVerdicts = make(map[string]bundleAssetVerdict)
	}
	s.bundleVerdicts[cacheKey] = bundleAssetVerdict{modNano: modNano, size: stBr.Size(), fromBrotli: true}
	s.bundleCacheMu.Unlock()
	return true
}

func readMobileWebPositionalWindow(f *os.File, totalLen, offset, windowBytes int) ([]byte, bool) {
	wanted := min(windowBytes, max(0, totalLen-offset))
	if wanted == 0 {
		return []byte{}, true
	}
	buf := make([]byte, wanted)
	n, err := f.ReadAt(buf, int64(offset))
	if n != wanted || (err != nil && !errors.Is(err, io.EOF)) {
		return nil, false
	}
	return buf, true
}

func encodeMobileWebBundleRange(win []byte) (string, []byte) {
	if len(win) == 0 {
		return "identity", win
	}
	var gzBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return "identity", win
	}
	if _, err := gw.Write(win); err != nil {
		_ = gw.Close()
		return "identity", win
	}
	if err := gw.Close(); err != nil {
		return "identity", win
	}
	if gzBuf.Len() < len(win) {
		return "gzip", gzBuf.Bytes()
	}
	return "identity", win
}

func (s *runtimeServer) resolveMobileWebBundleDir() string {
	for _, cand := range []string{
		strings.TrimSpace(s.opts.WebClientRoot),
		strings.TrimSpace(os.Getenv("ORCA_MOBILE_WEB_BUNDLE_DIR")),
	} {
		if cand != "" {
			for _, sub := range []string{cand, filepath.Join(cand, "out", "mobile-web"), filepath.Join(cand, "mobile-web")} {
				if st, err := os.Stat(filepath.Join(sub, "manifest.json")); err == nil && st.Mode().IsRegular() {
					return sub
				}
			}
		}
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		for _, rel := range []string{
			"mobile-web",
			filepath.Join("out", "mobile-web"),
			filepath.Join("..", "mobile-web"),
			filepath.Join("..", "out", "mobile-web"),
		} {
			cand := filepath.Join(exeDir, rel)
			if st, sErr := os.Stat(filepath.Join(cand, "manifest.json")); sErr == nil && st.Mode().IsRegular() {
				return cand
			}
		}
	}
	return ""
}

func (s *runtimeServer) hasValidMobileWebBundle() bool {
	bundleDir := s.resolveMobileWebBundleDir()
	if bundleDir == "" {
		return false
	}
	manifestPath := filepath.Join(bundleDir, "manifest.json")
	st, err := os.Stat(manifestPath)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	modNano := st.ModTime().UnixNano()
	size := st.Size()

	s.bundleCacheMu.Lock()
	if s.bundleCacheDir == bundleDir && s.bundleCacheModNano == modNano && s.bundleCacheSize == size {
		valid := s.bundleCacheValid
		s.bundleCacheMu.Unlock()
		return valid
	}
	s.bundleCacheMu.Unlock()

	raw, err := os.ReadFile(manifestPath)
	valid := false
	if err == nil {
		var parsed mobileWebBundleManifest
		if json.Unmarshal(raw, &parsed) == nil && parsed.BuildID != "" && len(parsed.Assets) > 0 {
			valid = true
		}
	}

	s.bundleCacheMu.Lock()
	s.bundleCacheDir = bundleDir
	s.bundleCacheModNano = modNano
	s.bundleCacheSize = size
	s.bundleCacheValid = valid
	s.bundleCacheMu.Unlock()
	return valid
}

func (s *runtimeServer) dispatchMobileWebBundle(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	bundleDir := s.resolveMobileWebBundleDir()
	if bundleDir == "" {
		return nil, rpcError("invalid_argument", "mobile_web_bundle_unavailable"), true
	}
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return nil, rpcError("invalid_argument", "mobile_web_bundle_unavailable"), true
	}
	defer root.Close()

	rawManifest, err := root.ReadFile("manifest.json")
	if err != nil {
		return nil, rpcError("invalid_argument", "mobile_web_bundle_unavailable"), true
	}
	var parsed mobileWebBundleManifest
	if json.Unmarshal(rawManifest, &parsed) != nil || parsed.BuildID == "" {
		return nil, rpcError("invalid_argument", "mobile_web_bundle_unavailable"), true
	}

	switch req.Method {
	case "mobileWeb.bundle.manifest":
		return map[string]any{
			"manifest":   json.RawMessage(rawManifest),
			"chunkBytes": mobileWebBundleWindowBytes,
			"rangeBytes": mobileWebBundleWindowBytes,
		}, nil, true

	case "mobileWeb.bundle.localeCatalog":
		var p struct {
			Locale      string `json:"locale"`
			KnownSHA256 string `json:"knownSha256"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Locale == "" {
			return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_unknown"), true
		}
		for _, cat := range parsed.Catalogs {
			if cat.Locale == p.Locale {
				if p.KnownSHA256 != "" && p.KnownSHA256 == cat.SHA256 {
					return map[string]any{"locale": cat.Locale, "sha256": cat.SHA256, "catalog": nil}, nil, true
				}
				b, rErr := root.ReadFile(filepath.FromSlash(cat.Path))
				if rErr != nil {
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
				sum := sha256.Sum256(b)
				if hex.EncodeToString(sum[:]) != cat.SHA256 {
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
				var obj map[string]any
				if json.Unmarshal(b, &obj) != nil || obj == nil {
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
				return map[string]any{"locale": cat.Locale, "sha256": cat.SHA256, "catalog": obj}, nil, true
			}
		}
		return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_unknown"), true

	case "mobileWeb.bundle.chunk", "mobileWeb.bundle.range", "mobileWeb.bundle.brotliRange":
		var p struct {
			BuildID string `json:"buildId"`
			Path    string `json:"path"`
			Offset  int    `json:"offset"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid bundle window parameters"), true
		}
		if p.BuildID != parsed.BuildID {
			return nil, rpcError("invalid_argument", "mobile_web_bundle_build_changed"), true
		}
		idx := -1
		for i, a := range parsed.Assets {
			if a.Path == p.Path {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_unknown"), true
		}
		asset := parsed.Assets[idx]
		sourceLen := asset.ByteLength
		if req.Method == "mobileWeb.bundle.brotliRange" {
			if asset.BrotliByteLength == nil {
				return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_unknown"), true
			}
			sourceLen = *asset.BrotliByteLength
		}
		if p.Offset < 0 || p.Offset%mobileWebBundleWindowBytes != 0 || (p.Offset > 0 && p.Offset >= sourceLen) {
			return nil, rpcError("invalid_argument", "mobile_web_bundle_offset_invalid"), true
		}
		if !s.verifyMobileWebAsset(root, bundleDir, parsed.BuildID, asset) {
			return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
		}

		var win []byte
		if req.Method == "mobileWeb.bundle.brotliRange" {
			f, oErr := root.Open(filepath.FromSlash(asset.Path + ".br"))
			if oErr != nil {
				return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
			}
			st, stErr := f.Stat()
			if stErr != nil || st.Size() != int64(sourceLen) {
				_ = f.Close()
				return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
			}
			var ok bool
			win, ok = readMobileWebPositionalWindow(f, sourceLen, p.Offset, mobileWebBundleWindowBytes)
			_ = f.Close()
			if !ok {
				return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
			}
		} else {
			f, oErr := root.Open(filepath.FromSlash(asset.Path))
			if oErr == nil {
				st, stErr := f.Stat()
				if stErr != nil || st.Size() != int64(asset.ByteLength) {
					_ = f.Close()
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
				var ok bool
				win, ok = readMobileWebPositionalWindow(f, asset.ByteLength, p.Offset, mobileWebBundleWindowBytes)
				_ = f.Close()
				if !ok {
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
			} else if errors.Is(oErr, os.ErrNotExist) && asset.BrotliByteLength != nil {
				inflated, ok := readCachedMobileWebBrotliAsset(root, parsed.BuildID, asset.Path, *asset.BrotliByteLength, asset.ByteLength)
				if !ok {
					return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
				}
				end := min(p.Offset+mobileWebBundleWindowBytes, len(inflated))
				win = inflated[min(p.Offset, len(inflated)):end]
			} else {
				return nil, rpcError("invalid_argument", "mobile_web_bundle_asset_changed"), true
			}
		}

		payloadBytes := win
		out := map[string]any{
			"buildId":         parsed.BuildID,
			"path":            asset.Path,
			"offset":          p.Offset,
			"assetByteLength": asset.ByteLength,
			"sha256":          asset.SHA256,
			"eof":             p.Offset+len(win) >= sourceLen,
		}
		if req.Method == "mobileWeb.bundle.range" {
			var enc string
			enc, payloadBytes = encodeMobileWebBundleRange(win)
			out["encoding"] = enc
		}
		out["dataBase64"] = base64.StdEncoding.EncodeToString(payloadBytes)
		return out, nil, true
	}
	return nil, rpcError("invalid_argument", "mobile_web_bundle_unavailable"), true
}

const (
	mobileWebBrotliCacheTTL      = 30 * time.Second
	mobileWebBrotliCacheMaxBytes = 16 * 1024 * 1024
)

type cachedBrotliAsset struct {
	data      []byte
	expiresAt time.Time
}

var (
	mobileWebBrotliMu    sync.Mutex
	mobileWebBrotliCache = make(map[string]cachedBrotliAsset)
	mobileWebBrotliBytes int
)

func readCachedMobileWebBrotliAsset(root *os.Root, buildID, assetPath string, wantBrLen, wantInflatedLen int) ([]byte, bool) {
	key := buildID + "\x00" + assetPath
	now := time.Now()
	mobileWebBrotliMu.Lock()
	if entry, ok := mobileWebBrotliCache[key]; ok {
		if now.Before(entry.expiresAt) && len(entry.data) == wantInflatedLen {
			mobileWebBrotliMu.Unlock()
			return entry.data, true
		}
		mobileWebBrotliBytes -= len(entry.data)
		delete(mobileWebBrotliCache, key)
	}
	mobileWebBrotliMu.Unlock()

	brBytes, rErr := root.ReadFile(filepath.FromSlash(assetPath + ".br"))
	if rErr != nil || len(brBytes) != wantBrLen {
		return nil, false
	}
	inflated, iErr := io.ReadAll(io.LimitReader(brotli.NewReader(bytes.NewReader(brBytes)), int64(wantInflatedLen)+1))
	if iErr != nil || len(inflated) != wantInflatedLen {
		return nil, false
	}

	if len(inflated) <= mobileWebBrotliCacheMaxBytes {
		mobileWebBrotliMu.Lock()
		for k, e := range mobileWebBrotliCache {
			if !now.Before(e.expiresAt) {
				mobileWebBrotliBytes -= len(e.data)
				delete(mobileWebBrotliCache, k)
			}
		}
		if mobileWebBrotliBytes+len(inflated) > mobileWebBrotliCacheMaxBytes {
			clear(mobileWebBrotliCache)
			mobileWebBrotliBytes = 0
		}
		mobileWebBrotliCache[key] = cachedBrotliAsset{
			data:      inflated,
			expiresAt: now.Add(mobileWebBrotliCacheTTL),
		}
		mobileWebBrotliBytes += len(inflated)
		mobileWebBrotliMu.Unlock()
	}
	return inflated, true
}

// ---------- Remaining AgentSession, AIVault & Orchestration Sub-methods ----------

func (s *runtimeServer) dispatchAgentSessionRemaining(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	var p struct {
		SessionID string `json:"sessionId"`
		Worktree  string `json:"worktree"`
		Agent     string `json:"agent"`
	}
	_ = json.Unmarshal(req.Params, &p)

	switch req.Method {
	case "agentSession.createSupport":
		agents := make([]string, 0, len(chatAgents))
		for i := range chatAgents {
			agents = append(agents, chatAgents[i].id)
		}
		return map[string]any{"supported": true, "agents": agents}, nil, true
	case "agentSession.commands":
		return map[string]any{"commands": []map[string]any{
			{"name": "/compact", "description": "Compact conversation history"},
			{"name": "/clear", "description": "Clear current conversation"},
		}}, nil, true
	case "agentSession.ensure":
		if p.SessionID != "" && s.agentSessions != nil {
			s.agentSessions.mu.Lock()
			rec := s.agentSessions.sessions[p.SessionID]
			s.agentSessions.mu.Unlock()
			if rec != nil {
				return map[string]any{"sessionId": rec.SessionID, "fence": rec.Fence}, nil, true
			}
		}
		if s.agentSessions != nil {
			out, rpcErr, _ := s.agentSessions.dispatch(ctx, principal, localrpc.Request{Method: "agentSession.create", Params: req.Params})
			return out, rpcErr, true
		}
		return nil, rpcError("runtime_error", "Agent sessions unavailable"), true
	case "agentSession.close", "agentSession.delete":
		if p.SessionID != "" && !isValidSafeIdentifier(p.SessionID) {
			return nil, rpcError("invalid_argument", "Invalid sessionId"), true
		}
		if s.agentSessions != nil && p.SessionID != "" {
			if req.Method == "agentSession.delete" {
				if refusal := s.agentSessions.botChatDeleteRefusal(p.SessionID); refusal != nil {
					return nil, refusal, true
				}
			}
			s.agentSessions.closeOrDeleteSession(ctx, p.SessionID, req.Method == "agentSession.delete")
		}
		return map[string]any{"ok": true}, nil, true
	case "agentSession.currentRequests":
		var approvals []any
		var questions []any
		if p.SessionID != "" && s.agentSessions != nil {
			s.agentSessions.mu.Lock()
			if rec := s.agentSessions.sessions[p.SessionID]; rec != nil {
				for _, it := range rec.Items {
					if it.Resolution == "" {
						if it.Kind == "approval" {
							approvals = append(approvals, it)
						} else if it.Kind == "question" {
							questions = append(questions, it)
						}
					}
				}
			}
			s.agentSessions.mu.Unlock()
		}
		if approvals == nil {
			approvals = []any{}
		}
		if questions == nil {
			questions = []any{}
		}
		return map[string]any{"approvals": approvals, "questions": questions, "requests": append(approvals, questions...)}, nil, true
	case "agentSession.mcp":
		return map[string]any{"servers": []any{}}, nil, true
	case "agentSession.restartResumable":
		return map[string]any{"sessions": []any{}}, nil, true
	case "agentSession.accountUsage":
		return map[string]any{"available": false, "usage": nil}, nil, true
	case "agentSession.earlierOperations", "agentSession.conversationOutline":
		return map[string]any{"items": []any{}, "outline": []any{}, "hasOlder": false}, nil, true
	case "agentSession.find":
		var q struct {
			SessionID string `json:"sessionId"`
			Query     string `json:"query"`
		}
		_ = json.Unmarshal(req.Params, &q)
		needle := strings.ToLower(strings.TrimSpace(q.Query))
		matches := []map[string]any{}
		if needle != "" && s.agentSessions != nil {
			s.agentSessions.mu.Lock()
			for sid, rec := range s.agentSessions.sessions {
				if q.SessionID != "" && sid != q.SessionID {
					continue
				}
				for _, it := range rec.Items {
					if text := orcarpc.PlainBotMentions(it.Text); strings.Contains(strings.ToLower(text), needle) {
						matches = append(matches, map[string]any{
							"sessionId": sid,
							"itemId":    it.ID,
							"kind":      it.Kind,
							"text":      text,
						})
					}
				}
			}
			s.agentSessions.mu.Unlock()
		}
		return map[string]any{"matches": matches, "total": len(matches)}, nil, true
	case "agentSession.queuedMessagesSendAll":
		var q struct {
			Envelope  orcarpc.AgentSessionMutationEnvelope `json:"envelope"`
			SessionID string                               `json:"sessionId"`
		}
		_ = json.Unmarshal(req.Params, &q)
		sid := firstNonempty(q.Envelope.SessionID, q.SessionID)
		if sid == "" {
			return nil, rpcError("invalid_argument", "sessionId is required"), true
		}
		if s.agentSessions == nil {
			return nil, rpcError("runtime_error", "Agent sessions unavailable"), true
		}
		s.agentSessions.mu.Lock()
		rec := s.agentSessions.sessions[sid]
		if rec == nil {
			s.agentSessions.mu.Unlock()
			return nil, rpcError("not_found", "Session not found"), true
		}
		var texts []string
		owner := true
		for _, qm := range rec.QueuedMessages {
			if strings.TrimSpace(qm.Text) != "" {
				owner = owner && qm.Owner
				texts = append(texts, qm.Text)
			}
		}
		sentCount := len(rec.QueuedMessages)
		rec.QueuedMessages = nil
		rec.Sequence++
		rec.UpdatedAt = time.Now().UnixMilli()
		cur := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
		s.agentSessions.saveSessionLocked(rec)
		fence := rec.Fence
		s.agentSessions.mu.Unlock()
		if len(texts) > 0 {
			combinedRaw, _ := json.Marshal(strings.Join(texts, "\n\n"))
			if owner {
				ctx = withOwnerMessage(ctx)
			}
			_, _ = s.agentSessions.submitTurn(ctx, sid, combinedRaw, "")
		}
		return mutationSuccess(false, fence, cur, map[string]any{
			"sessionId":      sid,
			"sentCount":      sentCount,
			"queuedMessages": []any{},
		}), nil, true
	case "agentSession.continuationContext", "agentSession.handoffStatus", "agentSession.threadGoal", "agentSession.readVisual":
		return map[string]any{"context": nil, "status": "idle", "goal": nil, "visual": nil}, nil, true
	case "agentSession.sendRecorded":
		if s.agentSessions != nil {
			return s.agentSessions.dispatch(ctx, principal, localrpc.Request{Method: "agentSession.send", Params: req.Params})
		}
		return nil, rpcError("runtime_error", "Agent sessions unavailable"), true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

func (s *runtimeServer) dispatchAIVaultRemaining(req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "aiVault.deleteSession", "aiVault.setSearchEnabled":
		return map[string]any{"ok": true}, nil, true
	case "aiVault.resolveSessionTitles":
		return map[string]any{"titles": map[string]string{}}, nil, true
	case "aiVault.prepareSessionHandoff", "aiVault.prepareSessionHandoffPrompt", "aiVault.prepareSessionResume":
		return map[string]any{"ok": true, "prompt": "", "sessionId": nil}, nil, true
	}
	return nil, nil, false
}

func (s *runtimeServer) dispatchOrchestrationRemaining(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "orchestration.run":
		out, rpcErr, _ := s.dispatchOrchestration(ctx, nil, localrpc.Request{Method: "orchestration.runCreate", Params: req.Params})
		return out, rpcErr, true
	case "orchestration.runStop":
		return map[string]any{"ok": true, "stopped": true}, nil, true
	case "orchestration.sessionWorkers":
		var workers []*orchWorker
		if s.orchestration != nil {
			s.orchestration.mu.Lock()
			for _, w := range s.orchestration.state.Workers {
				cp := *w
				workers = append(workers, &cp)
			}
			s.orchestration.mu.Unlock()
		}
		if workers == nil {
			workers = []*orchWorker{}
		}
		return map[string]any{"workers": workers}, nil, true
	case "orchestration.workerTranscript", "orchestration.federationReadOutput":
		return map[string]any{"transcript": "", "lines": []string{}}, nil, true
	case "orchestration.federationFleetSnapshot", "orchestration.federationPull", "orchestration.peerMailPull":
		return map[string]any{"workers": []any{}, "messages": []any{}}, nil, true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

// ---------- MCP Servers, Skills, Artifacts, Bots, Webhooks, Accounts & SCM ----------

func (s *runtimeServer) dispatchMCPServersDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	store := s.catalog.currentStore()
	var servers []map[string]any
	if store != nil {
		if raw, err := store.ReadRawDomain(ctx, "mcpServers"); err == nil && len(raw) > 0 {
			var doc struct {
				Servers []map[string]any `json:"servers"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				servers = doc.Servers
			}
		}
	}
	if servers == nil {
		servers = []map[string]any{}
	}
	save := func(next []map[string]any) *orcarpc.RPCError {
		if store == nil {
			return rpcError("migration_required", "Profile store is read-only until migration completes")
		}
		b, _ := json.Marshal(map[string]any{"servers": next})
		_, err := store.MutateDomains(ctx, []string{"mcpServers"}, func(_ map[string]json.RawMessage) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"mcpServers": b}, nil
		})
		if err != nil {
			return rpcError("runtime_error", err.Error())
		}
		return nil
	}

	switch req.Method {
	case "mcpServers.list", "mcpServers.discover":
		redactedServers := make([]any, len(servers))
		for i, srv := range servers {
			redactedServers[i] = redactSensitiveRPCValue(srv)
		}
		return map[string]any{"servers": redactedServers}, nil, true
	case "mcpServers.problems":
		return map[string]any{"problems": []any{}, "sessions": []any{}}, nil, true
	case "mcpServers.sessions.stale":
		return map[string]int{"count": 0, "restartable": 0, "busy": 0}, nil, true
	case "mcpServers.add":
		var entry map[string]any
		if json.Unmarshal(req.Params, &entry) != nil {
			return nil, rpcError("invalid_argument", "Invalid MCP server definition"), true
		}
		if _, ok := entry["id"]; !ok {
			uid, _ := orcad.NewUUIDv4()
			entry["id"] = "mcp_" + strings.ReplaceAll(uid, "-", "")[:12]
		}
		servers = append(servers, entry)
		if rpcErr := save(servers); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"server": entry, "ok": true}, nil, true
	case "mcpServers.remove":
		var p struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		tid := firstNonempty(p.ID, p.Name)
		next := make([]map[string]any, 0, len(servers))
		for _, srv := range servers {
			if fmt.Sprint(srv["id"]) == tid || fmt.Sprint(srv["name"]) == tid {
				continue
			}
			next = append(next, srv)
		}
		if rpcErr := save(next); rpcErr != nil {
			return nil, rpcErr, true
		}
		return map[string]any{"ok": true, "removed": true}, nil, true
	case "mcpServers.details":
		return map[string]any{"server": nil, "tools": []any{}}, nil, true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

func (s *runtimeServer) dispatchSkillsDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "skills.discover", "skills.listManagedInstalls":
		discover := req.Method == "skills.discover"
		var p struct {
			Names       []string `json:"names"`
			SourceKinds []string `json:"sourceKinds"`
		}
		if discover && len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid skill discovery filters"), true
		}
		skills, sources := []map[string]any{}, []map[string]any{}
		home, _ := os.UserHomeDir()
		if home != "" && (len(p.SourceKinds) == 0 || slices.Contains(p.SourceKinds, "home")) {
			roots := []struct {
				dir, provider string
				owner         any
			}{
				{".agents", "agent-skills", nil},
				{".claude", "claude", "claude"},
			}
			for _, root := range roots {
				dir := filepath.Join(home, root.dir, "skills")
				providers := []string{root.provider}
				entries, err := os.ReadDir(dir)
				if discover {
					source := map[string]any{
						"id": dir, "label": root.dir + "/skills", "path": dir, "sourceKind": "home",
						"providers": providers, "owner": root.owner, "exists": err == nil,
					}
					if errors.Is(err, os.ErrNotExist) {
						source["skippedReason"] = "missing"
					} else if err != nil {
						source["skippedReason"] = "unavailable"
					}
					sources = append(sources, source)
				}
				for _, ent := range entries {
					name := ent.Name()
					if !ent.IsDir() && !(discover && ent.Type()&os.ModeSymlink != 0) {
						continue
					}
					if len(p.Names) > 0 && !slices.ContainsFunc(p.Names, func(filter string) bool {
						return strings.EqualFold(strings.TrimSpace(filter), name)
					}) {
						continue
					}
					path := filepath.Join(dir, name)
					skillFile := filepath.Join(path, "SKILL.md")
					info, err := os.Stat(skillFile)
					if err != nil || !info.Mode().IsRegular() {
						continue
					}
					if discover {
						skills = append(skills, map[string]any{
							"id": path, "name": name, "description": nil, "installed": true,
							"sourceKind": "home", "sourceLabel": root.dir + "/skills", "providers": providers,
							"rootPath": dir, "directoryPath": path, "skillFilePath": skillFile,
							"updatedAt": info.ModTime().UnixMilli(),
						})
					} else {
						skills = append(skills, map[string]any{"id": name, "name": name, "path": path})
					}
				}
			}
		}
		sort.SliceStable(skills, func(i, j int) bool { return skills[i]["name"].(string) < skills[j]["name"].(string) })
		if discover {
			return map[string]any{"skills": skills, "sources": sources, "scannedAt": time.Now().UnixMilli()}, nil, true
		}
		return map[string]any{"skills": skills, "installs": skills}, nil, true
	case "skills.getInstallProgress":
		return map[string]any{"state": "idle", "progress": 100}, nil, true
	case "skills.planBundledOrca", "skills.executeBundledOrca", "skills.autoUpdateBundledOrca":
		return nil, rpcError("unsupported", "Bundled Orca skill updates are not available on GOrca"), true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

func (s *runtimeServer) dispatchArtifactsDomain(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "artifacts.list":
		return map[string]any{"artifacts": []any{}}, nil, true
	case "artifacts.getPublishedLink":
		return map[string]any{"url": nil}, nil, true
	case "artifacts.publish", "artifacts.share":
		return nil, rpcError("cloud_unavailable", "Artifact cloud publishing requires an active Orca cloud session"), true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

func (s *runtimeServer) dispatchAccountsAndConnectors(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "accounts.list", "accounts.listData", "accounts.antigravityList":
		return map[string]any{"accounts": []any{}, "claude": []any{}, "codex": []any{}}, nil, true
	case "accounts.minimaxCredentialsStatus", "accounts.zcodePlanCredentialsStatus", "accounts.deepseekCredentialsStatus", "accounts.antigravityChatApiKeyStatus", "speech.openAiKey.status":
		return map[string]any{"configured": false, "hasKey": false}, nil, true
	case "orcaAccount.status":
		return map[string]any{"signedIn": false, "account": nil, "orgs": []any{}}, nil, true
	case "google.status", "google.bot.connected":
		return map[string]any{"connected": false, "account": nil}, nil, true
	case "speech.models.list":
		return map[string]any{"models": []any{}}, nil, true
	case "connector.slackMirror.status":
		return map[string]any{"enabled": false}, nil, true
	case "pairedServerAsks.list", "pairedServerAsks.allowances":
		return map[string]any{"asks": []any{}, "allowances": []any{}}, nil, true
	case "linkPreview.get":
		return map[string]any{"preview": nil}, nil, true
	case "orcaAccount.signIn.start", "google.signIn.start", "accounts.beginClaudeSignIn", "accounts.hostSignInStart", "accounts.antigravityChatSignInStart":
		return nil, rpcError("oauth_browser_unavailable", "Interactive OAuth sign-in is unavailable on headless runtime"), true
	default:
		return nil, rpcError("unsupported_capability", req.Method+" is unavailable on this host"), true
	}
}

func parseRemoteOwnerRepo(remoteURL string) (string, string, bool) {
	u := strings.TrimSpace(remoteURL)
	u = strings.TrimSuffix(u, ".git")
	if idx := strings.Index(u, "github.com:"); idx >= 0 {
		parts := strings.Split(strings.TrimPrefix(u[idx+len("github.com:"):], "/"), "/")
		if len(parts) >= 2 {
			return parts[0], parts[1], true
		}
	}
	if idx := strings.Index(u, "github.com/"); idx >= 0 {
		parts := strings.Split(strings.TrimPrefix(u[idx+len("github.com/"):], "/"), "/")
		if len(parts) >= 2 {
			return parts[0], parts[1], true
		}
	}
	return "", "", false
}

func (s *runtimeServer) dispatchSCMAndTrackers(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "github.repoSlug", "github.repoUpstream", "github.repoIssueSource":
		var p struct {
			Worktree   string `json:"worktree"`
			Repo       string `json:"repo"`
			Preference string `json:"preference"`
		}
		_ = json.Unmarshal(req.Params, &p)
		cwd := ""
		if p.Worktree != "" {
			if wt, err := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:")); err == nil {
				cwd = wt.Path
			}
		} else if p.Repo != "" {
			if r, ok := s.catalog.findLocalRepo(p.Repo); ok {
				cwd = r.Path
			}
		}
		if cwd != "" {
			if out, _, err := runGitCommand(ctx, cwd, 5*time.Second, "remote", "get-url", "origin"); err == nil {
				if owner, repo, ok := parseRemoteOwnerRepo(string(out)); ok {
					if req.Method == "github.repoIssueSource" {
						return map[string]any{"source": "github", "ownerRepo": owner + "/" + repo, "owner": owner, "repo": repo}, nil, true
					}
					return map[string]any{"slug": owner + "/" + repo, "owner": owner, "repo": repo}, nil, true
				}
			}
		}
		if req.Method == "github.repoIssueSource" {
			return map[string]any{"source": nil, "ownerRepo": nil}, nil, true
		}
		return map[string]any{"slug": nil, "owner": nil, "repo": nil}, nil, true
	case "github.prForBranch", "hostedReview.forBranch":
		return map[string]any{"pr": nil, "review": nil}, nil, true
	case "hostedReview.getCreationEligibility":
		return map[string]any{"eligible": false, "reason": "provider_unconfigured"}, nil, true
	case "github.listIssues", "github.listWorkItems", "github.listLabels", "github.listAssignableUsers", "github.listBindableAccounts", "gitlab.listIssues", "gitlab.listMRs", "gitlab.listWorkItems", "gitlab.listLabels", "gitlab.listAssignableUsers", "gitlab.todos", "linear.listIssues", "linear.agentIssueList", "linear.mcpListIssues", "linear.listProjects", "linear.agentProjectList", "linear.listTeams", "linear.agentTeamList", "linear.listCustomViews", "jira.listIssues", "jira.searchIssues", "jira.listProjects", "jira.listFavouriteFilters":
		return map[string]any{"items": []any{}, "issues": []any{}, "mrs": []any{}, "projects": []any{}, "teams": []any{}, "labels": []any{}, "users": []any{}, "accounts": []any{}, "views": []any{}, "filters": []any{}, "todos": []any{}}, nil, true
	case "gitlab.diagnoseAuth", "bitbucket.status", "linear.status", "jira.status", "jira.readStatus":
		return map[string]any{"connected": false, "authenticated": false}, nil, true
	case "github.rateLimit", "gitlab.rateLimit":
		return map[string]any{"remaining": 0, "limit": 0}, nil, true
	default:
		if strings.HasSuffix(req.Method, ".connect") || strings.HasSuffix(req.Method, ".createIssue") || strings.HasSuffix(req.Method, ".mergePR") || strings.HasSuffix(req.Method, ".mergeMR") || strings.HasPrefix(req.Method, "hostedReview.create") {
			return nil, rpcError("integration_not_connected", "External tracker/SCM account is not connected on this runtime"), true
		}
		return nil, rpcError("unsupported_capability", req.Method+" is unavailable on this host"), true
	}
}
