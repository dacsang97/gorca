package orcarpc

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcaskills"
)

// OrchestrationSkillGetStatus reports where the Orchestrator skills are installed.
func (c *Client) OrchestrationSkillGetStatus(ctx context.Context) (*orcaskills.Status, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st orcaskills.Status
	if err := c.Call(ctx, "gorca.orchestrationSkill.getStatus", map[string]any{}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// OrchestrationSkillSetInstalled installs or removes the Orchestrator skills over the local owner socket.
func (c *Client) OrchestrationSkillSetInstalled(ctx context.Context, installed bool) (*orcaskills.Status, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st orcaskills.Status
	if err := c.Call(ctx, "gorca.orchestrationSkill.setInstalled", map[string]any{"installed": installed}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}
