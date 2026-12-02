package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
)

func (c *Client) SettingsGet(ctx context.Context) (map[string]any, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "settings.get", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Settings map[string]any `json:"settings"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Settings != nil {
		return wrapped.Settings, nil
	}
	var res map[string]any
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func (c *Client) SettingsUpdate(ctx context.Context, patch map[string]any) error {
	return c.Call(ctx, "settings.update", patch, nil)
}

func (c *Client) SettingsGetAgentLaunch(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "settings.getAgentLaunch", map[string]any{}, &raw)
	return raw, err
}

func (c *Client) SettingsMutateAgentLaunch(ctx context.Context, mutation map[string]any) error {
	return c.Call(ctx, "settings.mutateAgentLaunch", mutation, nil)
}

type SSHTarget struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Host             string `json:"host"`
	Port             int    `json:"port,omitempty"`
	Username         string `json:"username,omitempty"`
	ConnectionStatus string `json:"connectionStatus,omitempty"`
	Connected        bool   `json:"connected,omitempty"`
	IdentityFile     string `json:"identityFile,omitempty"`
}

func sshTargetInput(target SSHTarget) map[string]any {
	port := target.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	label := target.Label
	if label == "" {
		label = target.Host
	}
	m := map[string]any{
		"label":    label,
		"host":     target.Host,
		"port":     port,
		"username": target.Username,
	}
	if target.IdentityFile != "" {
		m["identityFile"] = target.IdentityFile
	}
	return m
}

func (c *Client) SSHListEditableTargets(ctx context.Context) ([]SSHTarget, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "ssh.listEditableTargets", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []SSHTarget
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Targets []SSHTarget `json:"targets"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Targets, nil
}

func (c *Client) SSHAddTarget(ctx context.Context, target SSHTarget) (*SSHTarget, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "ssh.addTarget", map[string]any{"target": sshTargetInput(target)}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Target *SSHTarget `json:"target"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Target != nil && wrapped.Target.ID != "" {
		return wrapped.Target, nil
	}
	var res SSHTarget
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) SSHUpdateTarget(ctx context.Context, target SSHTarget) error {
	return c.Call(ctx, "ssh.updateTarget", map[string]any{
		"targetId": target.ID,
		"target":   sshTargetInput(target),
	}, nil)
}

func (c *Client) SSHRemoveTarget(ctx context.Context, targetID string) error {
	return c.Call(ctx, "ssh.removeTarget", map[string]any{"targetId": targetID}, nil)
}

func (c *Client) SSHConnect(ctx context.Context, targetID string) error {
	return c.Call(ctx, "ssh.connect", map[string]any{"targetId": targetID}, nil)
}

// CreateMobilePairingOffer strictly routes over the local owner Unix/Named Pipe socket.
func (c *Client) CreateMobilePairingOffer(ctx context.Context, relay, rotate bool, address string) (*CreatePairingOfferResult, error) {
	if c.Local == nil {
		return nil, errors.New("orcarpc: local owner transport unavailable for pairing.createOffer")
	}
	return c.Local.CreatePairingOffer(ctx, CreatePairingOfferParams{
		Scope:   "mobile",
		Address: address,
		Relay:   &relay,
		Rotate:  &rotate,
	})
}

// ListPairedDevices strictly routes over the local owner transport and returns token-stripped rows.
func (c *Client) ListPairedDevices(ctx context.Context) ([]SanitizedPairedDevice, error) {
	if c.Local == nil {
		return nil, errors.New("orcarpc: local owner transport unavailable for pairing.listDevices")
	}
	return c.Local.ListPairedDevices(ctx)
}
