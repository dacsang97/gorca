package orcarpc

import (
	"context"
	"errors"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

// ErrOwnerLocalUnavailable indicates the client is connected to a remote server
// rather than a local owner socket (`c.Local == nil`).
var ErrOwnerLocalUnavailable = errors.New("orcarpc: owner-local socket unavailable")

// LocalAgentHookTitles fetches the owner-local `terminalHandle -> derivedTitle` map
// strictly over the local owner socket. Returns nil without error on remote connections.
func (c *Client) LocalAgentHookTitles(ctx context.Context) (map[string]string, error) {
	if c == nil || c.Local == nil {
		return nil, nil
	}
	var res struct {
		Titles map[string]string `json:"titles"`
	}
	if err := c.Local.Call(ctx, "gorca.agentHooks.localTitles", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Titles, nil
}

// AgentHooksGetStatus inspects managed agent hook setup status over the local owner socket.
func (c *Client) AgentHooksGetStatus(ctx context.Context) (*agenthooks.SetupStatus, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st agenthooks.SetupStatus
	if err := c.Call(ctx, "gorca.agentHooks.getStatus", map[string]any{}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// AgentHooksSetEnabled enables or disables managed agent hooks over the local owner socket.
func (c *Client) AgentHooksSetEnabled(ctx context.Context, enabled bool) (*agenthooks.SetupStatus, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st agenthooks.SetupStatus
	if err := c.Call(ctx, "gorca.agentHooks.setEnabled", map[string]any{"enabled": enabled}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}
