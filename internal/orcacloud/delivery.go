package orcacloud

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type pollResponse struct {
	V          int
	Deliveries []delivery
}
type delivery struct {
	Kind, DeliveryID, AutomationID, BotID, TriggerID string
	ExpiresAt                                        int64
	Conversation                                     struct{ Source string }
	Event                                            struct {
		Key, ActorID string
		Webhook      struct {
			CallID string
			Sample bool
		}
	}
}

var callID = regexp.MustCompile(`^call_[A-Za-z0-9]{20}$`)

func (b *bridge) deliver(ctx context.Context, batch pollResponse) error {
	if batch.V != 1 || len(batch.Deliveries) > 20 {
		return errors.New("Unexpected Cloud poll response.")
	}
	for _, d := range batch.Deliveries {
		outcome, err := b.start(ctx, d)
		if err != nil {
			return err
		}
		result := map[string]string{"outcome": outcome}
		if outcome == "refused" {
			result["reason"] = "automation_not_listening"
		}
		ack := map[string]any{"deliveryId": d.DeliveryID, "step": "done", "result": result}
		if err := b.call(ctx, "POST", "acks", map[string]any{"v": 1, "helloRev": b.revision, "acks": []any{ack}}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (b *bridge) start(ctx context.Context, d delivery) (string, error) {
	if d.Kind != "trigger" || d.Conversation.Source != "webhook" {
		return "unsupported", nil
	}
	if d.ExpiresAt <= time.Now().UnixMilli() {
		return "expired", nil
	}
	id := d.Event.Webhook.CallID
	if !callID.MatchString(id) || d.Event.Key != id || d.DeliveryID == "" {
		return "refused", nil
	}
	var localID string
	for local, h := range b.hooks {
		if h.State == "live" && h.BotID == d.BotID && h.AutomationID == d.AutomationID && d.TriggerID == "wh-"+h.HookID && d.Event.ActorID == "webhook:"+h.HookID {
			localID = local
			break
		}
	}
	if localID == "" {
		return "refused", nil
	}
	path := "webhook-calls/" + id
	var envelope struct {
		ReceivedAt int64
		Body       struct {
			Kind  string
			Value json.RawMessage
		}
	}
	if err := b.call(ctx, "GET", path+"/envelope", nil, &envelope); err != nil {
		if errors.Is(err, refusal{status: 410}) || errors.Is(err, refusal{status: 404}) {
			return "expired", nil
		}
		return "", err
	}
	if envelope.ReceivedAt <= 0 || len(envelope.Body.Value) == 0 || len(envelope.Body.Value) > 256<<10 {
		return "refused", nil
	}
	var grant struct {
		Started bool
		RunID   string
		RetryAt int64
	}
	if err := b.call(ctx, "POST", path+"/start", map[string]any{"v": 1, "runId": id}, &grant); err != nil {
		if errors.Is(err, refusal{status: 410}) {
			return "expired", nil
		}
		if errors.Is(err, refusal{status: 409}) {
			return "refused", nil
		}
		return "", err
	}
	if !grant.Started {
		return "", errors.New("Cloud webhook run limit reached. Retrying.")
	}
	if grant.RunID != "" && grant.RunID != id {
		return "refused", nil
	}
	call := orcarpc.CloudWebhookCall{ProfileID: b.client.profile, HookID: localID, BotID: d.BotID, AutomationID: d.AutomationID, CallID: id, ReceivedAt: envelope.ReceivedAt, Body: envelope.Body.Value, Sample: d.Event.Webhook.Sample}
	var result struct{ State string }
	if err := b.local.Call(ctx, "webhooks.cloudDeliver", call, &result); err != nil {
		return "", err
	}
	if result.State != "started" {
		return "refused", nil
	}
	return "accepted", nil
}
