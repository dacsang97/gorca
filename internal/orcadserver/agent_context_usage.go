package orcadserver

import "github.com/dacsang97/gorca/internal/orcadserver/agentwire"

// sessionContextUsage is a chat's last context reading, kept with what it was measured against
// (journal epoch, agent and model) so a reading from before a reset, or of another agent or
// model, is never shown as the current one.
type sessionContextUsage struct {
	Used       int64  `json:"used"`
	Window     int64  `json:"window"`
	Epoch      string `json:"epoch"`
	Agent      string `json:"agent"`
	Model      string `json:"model,omitempty"`
	Seq        int64  `json:"seq"`
	CapturedAt int64  `json:"capturedAt"`
}

// noteContextUsageLocked stores a provider's reading as the chat's newest. It reports whether
// what readers are told changed.
func noteContextUsageLocked(rec *persistedAgentSession, c *agentwire.ContextUsage, now int64) bool {
	if c == nil || c.Window <= 0 || c.Used < 0 {
		return false
	}
	model := rec.Options["model"]
	if prev := rec.ContextUsage; prev != nil && prev.Used == c.Used && prev.Window == c.Window &&
		prev.Epoch == rec.Epoch && prev.Agent == rec.Agent && prev.Model == model {
		return false
	}
	rec.ContextSeq++
	rec.ContextUsage = &sessionContextUsage{
		Used: c.Used, Window: c.Window, Epoch: rec.Epoch, Agent: rec.Agent, Model: model,
		Seq: rec.ContextSeq, CapturedAt: now,
	}
	return true
}

// contextUsageWire is the reading a reader may show now, or nil when there is none for the
// chat's current epoch, agent and model.
func contextUsageWire(rec *persistedAgentSession) map[string]any {
	c := rec.ContextUsage
	if c == nil || c.Window <= 0 || c.Epoch != rec.Epoch || c.Agent != rec.Agent || c.Model != rec.Options["model"] {
		return nil
	}
	return map[string]any{
		"usedTokens":   c.Used,
		"windowTokens": c.Window,
		"epoch":        c.Epoch,
		"model":        c.Model,
		"sequence":     c.Seq,
		"capturedAt":   c.CapturedAt,
	}
}
