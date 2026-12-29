package orcadserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/sshhost"
)

type persistedSSHDomain struct {
	Targets       []savedSSHTarget `json:"targets"`
	RemovedLabels []string         `json:"removedLabels,omitempty"`
}

// savedSSHTarget is a saved SSH host with what only this runtime needs of it.
type savedSSHTarget struct {
	orcarpc.SSHTarget
	LocalPort  int `json:"localPort,omitempty"`
	RemotePort int `json:"remotePort,omitempty"`
	// KeepConnected: it was connected, and the user did not disconnect it.
	KeepConnected bool `json:"keepConnected,omitempty"`
}

func (s *runtimeServer) loadSSHDomain(ctx context.Context) persistedSSHDomain {
	var dom persistedSSHDomain
	if store := s.catalog.currentStore(); store != nil {
		if raw, err := store.ReadRawDomain(ctx, "sshTargets"); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &dom)
		}
	}
	if dom.Targets == nil {
		dom.Targets = []savedSSHTarget{}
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
	for i := range dom.Targets {
		// How a connection does is told, not saved.
		t := &dom.Targets[i]
		t.ConnectionStatus, t.Connected, t.Phase, t.Progress, t.Error, t.Notice, t.Prompt = "", false, "", 0, "", "", nil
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

type sshTargetParams struct {
	TargetID string `json:"targetId"`
	ID       string `json:"id"`
	Label    string `json:"label"`
	Host     string `json:"host"`
}

func (s *runtimeServer) sshTargetNamed(ctx context.Context, raw json.RawMessage) (savedSSHTarget, *orcarpc.RPCError) {
	var p sshTargetParams
	if json.Unmarshal(raw, &p) != nil || firstNonempty(p.TargetID, p.ID, p.Label, p.Host) == "" {
		return savedSSHTarget{}, rpcError("invalid_argument", "targetId is required")
	}
	t, ok := findSSHTarget(s.loadSSHDomain(ctx), p.TargetID, p.ID, p.Label, p.Host)
	if !ok {
		return t, rpcError("not_found", "SSH target not found")
	}
	return t, nil
}

func (s *runtimeServer) dispatchSSHDomain(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "ssh.listEditableTargets", "ssh.listTargets", "ssh.listTargetSummaries":
		targets := []orcarpc.SSHTarget{}
		for _, t := range s.loadSSHDomain(ctx).Targets {
			targets = append(targets, s.ssh.describe(t.SSHTarget))
		}
		return map[string]any{"targets": targets}, nil, true

	case "ssh.listRemovedTargetLabels":
		return map[string]any{"labels": s.loadSSHDomain(ctx).RemovedLabels}, nil, true

	case "ssh.addTarget":
		out, rpcErr := s.addSSHTarget(ctx, principal, req.Params)
		return out, rpcErr, true

	case "ssh.updateTarget":
		out, rpcErr := s.updateSSHTarget(ctx, principal, req.Params)
		return out, rpcErr, true

	case "ssh.removeTarget":
		out, rpcErr := s.removeSSHTarget(ctx, req.Params)
		return out, rpcErr, true

	case "ssh.getState":
		var p sshTargetParams
		_ = json.Unmarshal(req.Params, &p)
		dom := s.loadSSHDomain(ctx)
		t, ok := findSSHTarget(dom, p.TargetID)
		if !ok && p.TargetID == "" && len(dom.Targets) > 0 {
			t, ok = dom.Targets[0], true
		}
		state := map[string]any{"targetId": p.TargetID, "connected": false, "connectionStatus": orcarpc.SSHDisconnected}
		if ok {
			now := s.ssh.describe(t.SSHTarget)
			state = map[string]any{"targetId": t.ID, "connected": now.Connected, "connectionStatus": now.ConnectionStatus}
			if now.Error != "" {
				state["error"] = now.Error
			}
		}
		return map[string]any{"state": state}, nil, true

	case "ssh.connect":
		// Its caller waits for the outcome, and has nowhere to answer what ssh asks.
		t, rpcErr := s.sshTargetNamed(ctx, req.Params)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		attempt, err := s.ssh.connect(t.ID, false)
		if err != nil {
			return nil, rpcError("ssh_connection_failed", err.Error()), true
		}
		select {
		case <-attempt.settled:
		case <-ctx.Done():
			return nil, rpcError("runtime_timeout", "The host is still being connected."), true
		}
		now := s.ssh.describe(t.SSHTarget)
		if !now.Connected {
			return nil, rpcError("ssh_connection_failed", firstNonempty(now.Error, "The host is not connected.")), true
		}
		return map[string]any{"ok": true, "connected": true, "target": now}, nil, true

	case "ssh.browseDir":
		return nil, rpcError("ssh_unavailable", "SSH remote directory browsing is not served on headless runtime"), true
	}
	return nil, nil, false
}

// sshProxyRefused: a proxy command runs on this computer, so no other device may set one.
func sshProxyRefused(principal *paired.Principal, before, after string) *orcarpc.RPCError {
	if principal != nil && before != after && after != "" {
		return rpcError("forbidden", "A proxy command can only be set on this computer.")
	}
	return nil
}

func (s *runtimeServer) addSSHTarget(ctx context.Context, principal *paired.Principal, params json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Target *orcarpc.SSHTarget `json:"target"`
		orcarpc.SSHTarget
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid SSH target")
	}
	in := p.SSHTarget
	if p.Target != nil {
		in = *p.Target
	}
	if err := in.Normalize(); err != nil {
		return nil, rpcError("invalid_argument", err.Error())
	}
	if rpcErr := sshProxyRefused(principal, "", in.ProxyCommand); rpcErr != nil {
		return nil, rpcErr
	}
	s.ssh.saving.Lock()
	defer s.ssh.saving.Unlock()
	dom := s.loadSSHDomain(ctx)
	if slices.ContainsFunc(dom.Targets, func(t savedSSHTarget) bool { return orcarpc.SameSSHHost(t.SSHTarget, in) }) {
		return nil, rpcError("already_exists", "That SSH host is already in GOrca.")
	}
	uid, err := orcad.NewUUIDv4()
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	in.ID = "ssh_" + strings.ReplaceAll(uid, "-", "")[:12]
	in.MachineID = ""
	dom.Targets = append(dom.Targets, savedSSHTarget{SSHTarget: in})
	if rpcErr := s.saveSSHDomain(ctx, dom); rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"target": s.ssh.describe(in)}, nil
}

func (s *runtimeServer) updateSSHTarget(ctx context.Context, principal *paired.Principal, params json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		TargetID string          `json:"targetId"`
		ID       string          `json:"id"`
		Target   json.RawMessage `json:"target"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid SSH update parameters")
	}
	id := firstNonempty(p.TargetID, p.ID)
	if id == "" || len(p.Target) == 0 {
		return nil, rpcError("invalid_argument", "targetId and target are required")
	}
	s.ssh.saving.Lock()
	dom := s.loadSSHDomain(ctx)
	i := slices.IndexFunc(dom.Targets, func(t savedSSHTarget) bool { return t.ID == id })
	if i < 0 {
		s.ssh.saving.Unlock()
		return nil, rpcError("not_found", "SSH target not found")
	}
	before := dom.Targets[i].SSHTarget
	// What the update leaves out stays.
	after := before
	err := json.Unmarshal(p.Target, &after)
	after.ID, after.MachineID = before.ID, before.MachineID
	if err == nil {
		err = after.Normalize()
	}
	var rpcErr *orcarpc.RPCError
	switch {
	case err != nil:
		rpcErr = rpcError("invalid_argument", err.Error())
	case slices.ContainsFunc(dom.Targets, func(t savedSSHTarget) bool { return t.ID != id && orcarpc.SameSSHHost(t.SSHTarget, after) }):
		rpcErr = rpcError("already_exists", "That SSH host is already in GOrca.")
	default:
		rpcErr = sshProxyRefused(principal, before.ProxyCommand, after.ProxyCommand)
	}
	if rpcErr == nil {
		dom.Targets[i].SSHTarget = after
		rpcErr = s.saveSSHDomain(ctx, dom)
	}
	s.ssh.saving.Unlock()
	if rpcErr != nil {
		return nil, rpcErr
	}
	if before.Address() != after.Address() || before.ConfigHost != after.ConfigHost || before.IdentityFile != after.IdentityFile ||
		before.ProxyCommand != after.ProxyCommand || before.JumpHost != after.JumpHost {
		// The connection there is goes to where the host was.
		s.ssh.disconnect(id, true)
	}
	return map[string]any{"ok": true, "target": s.ssh.describe(after)}, nil
}

func (s *runtimeServer) removeSSHTarget(ctx context.Context, params json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		sshTargetParams
		Target string `json:"target"`
	}
	if json.Unmarshal(params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid SSH remove parameters")
	}
	t, ok := findSSHTarget(s.loadSSHDomain(ctx), p.TargetID, p.ID, p.Target)
	if !ok {
		return nil, rpcError("not_found", "SSH target not found")
	}
	s.ssh.disconnect(t.ID, true)
	s.ssh.saving.Lock()
	dom := s.loadSSHDomain(ctx)
	dom.Targets = slices.DeleteFunc(dom.Targets, func(o savedSSHTarget) bool {
		if o.ID == t.ID {
			t = o
			return true
		}
		return false
	})
	if t.Label != "" && !slices.Contains(dom.RemovedLabels, t.Label) {
		dom.RemovedLabels = append(dom.RemovedLabels, t.Label)
	}
	rpcErr := s.saveSSHDomain(ctx, dom)
	s.ssh.saving.Unlock()
	if rpcErr != nil {
		return nil, rpcErr
	}
	s.ssh.remove(t)
	return map[string]any{"ok": true, "removed": true}, nil
}

// dispatchOwnerSSH is what this computer's own programs may ask: the desktop shows what ssh
// wants to know and brings the answer.
func (s *runtimeServer) dispatchOwnerSSH(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	if req.Method == "gorca.ssh.configHosts" {
		hosts := sshhost.ConfigHosts()
		if hosts == nil {
			hosts = []orcarpc.SSHConfigHost{}
		}
		return map[string]any{"hosts": hosts}, nil
	}
	t, rpcErr := s.sshTargetNamed(ctx, req.Params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch req.Method {
	case "gorca.ssh.connect":
		if _, err := s.ssh.connect(t.ID, true); err != nil {
			return nil, rpcError("ssh_connection_failed", err.Error())
		}
	case "gorca.ssh.disconnect":
		s.ssh.disconnect(t.ID, true)
	case "gorca.ssh.test":
		if err := s.ssh.test(ctx, t.SSHTarget); err != nil {
			return nil, rpcError("ssh_connection_failed", err.Error())
		}
	case "gorca.ssh.answerPrompt":
		var p struct {
			PromptID, Answer string
			Cancel           bool
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid answer")
		}
		if err := s.ssh.answerPrompt(t.ID, p.PromptID, p.Answer, !p.Cancel); err != nil {
			return nil, rpcError("not_found", err.Error())
		}
	}
	return map[string]any{"ok": true}, nil
}
