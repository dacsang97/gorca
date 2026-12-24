package orcadserver

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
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
		var cp struct {
			CloudURLs map[string]string `json:"cloudUrls"`
		}
		if err := json.Unmarshal(raw, &cp); err != nil {
			return nil, botErr("invalid_argument", "Invalid Cloud webhook URLs")
		}
		if cp.CloudURLs != nil {
			if err := s.setWebhookCloudURLs(p.ProfileID, cp.CloudURLs); err != nil {
				return nil, err
			}
		}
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

func validCloudWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.HasPrefix(u.Path, "/hooks/") && webhookHookIDText.MatchString(strings.TrimPrefix(u.Path, "/hooks/"))
}

func (s *runtimeServer) setWebhookCloudURLs(profile string, urls map[string]string) error {
	clean := make(map[string]string, len(urls))
	for localID, rawURL := range urls {
		if !webhookHookIDText.MatchString(localID) || !validCloudWebhookURL(rawURL) {
			return botErr("invalid_argument", "Invalid Cloud webhook URL")
		}
		clean[localID] = rawURL
	}
	w := s.webhooks()
	w.lmu.Lock()
	w.cloudProfile = profile
	w.cloudURLs = clean
	w.lmu.Unlock()
	return nil
}

func (s *runtimeServer) webhookCloudURL(hookID string) string {
	store := s.catalog.currentStore()
	if store == nil {
		return ""
	}
	profile := store.ActiveProfileID()
	w := s.webhooks()
	w.lmu.Lock()
	defer w.lmu.Unlock()
	if w.cloudProfile != profile {
		return ""
	}
	return w.cloudURLs[hookID]
}
