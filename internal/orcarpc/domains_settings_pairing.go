package orcarpc

import (
	"context"
	"encoding/json"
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
