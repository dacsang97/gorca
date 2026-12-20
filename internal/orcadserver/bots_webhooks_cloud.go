package orcadserver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (s *runtimeServer) desktopWebhooks(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if !fromDesktopApp(ctx) {
		return nil, errWebhookAppOnly()
	}
	var p orcarpc.CloudWebhookCall
	store := s.catalog.currentStore()
	if json.Unmarshal(raw, &p) != nil || store == nil || p.ProfileID == "" || p.ProfileID != store.ActiveProfileID() {
		return nil, botErr("invalid_argument", "The active profile changed")
	}
	if method == "webhooks.cloudTargets" {
		bots, err := s.normalizedBots(ctx)
		if err != nil {
			return nil, err
		}
		autos, _, err := loadAutomationSnapshotFromStore(ctx, store)
		if err != nil {
			return nil, err
		}
		var out []orcarpc.CloudWebhookTarget
		for _, a := range autos {
			w, bot := a.webhookTrigger(), a.botTarget()
			if w == nil || bot == nil {
				continue
			}
			_, b := findBot(bots, bot.BotID)
			if b == nil {
				continue
			}
			paused, _ := b["paused"].(bool)
			rule, _ := json.Marshal(w)
			out = append(out, orcarpc.CloudWebhookTarget{HookID: w.hookID(), BotID: bot.BotID, AutomationID: a.ID, Name: botString(b, "name"), Agent: botString(b, "agent"), Paused: paused, Disabled: !a.Enabled, GraceMinutes: a.MissedRunGraceMinutes, Rule: rule})
		}
		return map[string]any{"targets": out}, nil
	}
	if !webhookCallIDText.MatchString(p.CallID) || !webhookHookIDText.MatchString(p.HookID) || len(p.Body) == 0 || len(p.Body) > webhookBodyMax || p.ReceivedAt <= 0 {
		return nil, botErr("invalid_argument", "Invalid Cloud webhook call")
	}
	row, err := s.webhookRowOf(ctx, p.HookID)
	if err != nil {
		return nil, err
	}
	if row.BotID != p.BotID || row.AutomationID != p.AutomationID || s.botPaused(ctx, row.BotID) {
		return nil, botErr("unavailable", "Webhook target changed or paused")
	}
	call := webhookCall{CallID: p.CallID, HookID: p.HookID, ReceivedAt: p.ReceivedAt, Body: p.Body, Sample: p.Sample, SignatureValid: true}
	if time.Since(time.UnixMilli(call.ReceivedAt)) > 24*time.Hour {
		return nil, botErr("invalid_argument", "Expired webhook")
	}
	_, state, _ := s.processWebhookCall(ctx, row, call, p.ProfileID)
	return map[string]any{"state": state}, nil
}
