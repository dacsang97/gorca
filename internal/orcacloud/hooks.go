package orcacloud

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type Hook struct {
	HookID, BotID, AutomationID, URL, State string
}
type (
	HookAction struct{ LocalID, Action string }
	HookStatus struct {
		Finished   bool
		ActionDone bool
		Hooks      map[string]Hook
		Err        error
		CopyKey    string
	}
)

type localCaller interface {
	Call(context.Context, string, any, any) error
}

type bridge struct {
	connector
	local     localCaller
	path      string
	hooks     map[string]Hook
	targets   map[string]orcarpc.CloudWebhookTarget
	revision  int64
	inventory [32]byte
	version   string
}

var hookID = regexp.MustCompile(`^wh_[A-Za-z0-9]{16}$`)

func (c *Client) newBridge(local localCaller, version string) (*bridge, error) {
	s, err := c.read()
	if err != nil {
		return nil, err
	}
	if s.Cloud.UserID == "" {
		return nil, errExpired
	}
	path := filepath.Join(c.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(s.Cloud.UserID))))
	b := &bridge{connector: connector{client: c, user: s.Cloud.UserID}, local: local, path: path, hooks: map[string]Hook{}, version: version}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil || json.Unmarshal(raw, &b.hooks) != nil || b.hooks == nil {
		return nil, errors.New("Cannot read Cloud webhook settings.")
	}
	for id, h := range b.hooks {
		if !hookID.MatchString(id) || !h.valid() {
			return nil, errors.New("Invalid Cloud webhook settings.")
		}
	}
	return b, nil
}

func (h Hook) valid() bool {
	u, err := url.Parse(h.URL)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.Path == "/hooks/"+h.HookID && u.User == nil && u.RawQuery == "" && u.Fragment == "" && hookID.MatchString(h.HookID) && h.BotID != "" && h.AutomationID != ""
}

func (b *bridge) persist() error {
	data, err := json.Marshal(b.hooks)
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(b.path, data)
}

func (b *bridge) syncTargets(ctx context.Context, add string) error {
	var snapshot struct{ Targets []orcarpc.CloudWebhookTarget }
	if err := b.local.Call(ctx, "webhooks.cloudTargets", map[string]string{"profileId": b.client.profile}, &snapshot); err != nil {
		return err
	}
	b.targets = map[string]orcarpc.CloudWebhookTarget{}
	for _, t := range snapshot.Targets {
		h, linked := b.hooks[t.HookID]
		if linked && (h.BotID != t.BotID || h.AutomationID != t.AutomationID) {
			return errors.New("Cloud webhook target changed.")
		}
		if linked || t.HookID == add {
			b.targets[t.HookID] = t
		}
	}
	for id, h := range b.hooks {
		if _, ok := b.targets[id]; !ok {
			if err := b.remove(ctx, id, h); err != nil {
				return err
			}
		}
	}
	if _, ok := b.targets[add]; add != "" && !ok {
		return errors.New("Webhook no longer exists.")
	}
	if len(b.targets) == 0 {
		return nil
	}
	if err := b.hello(ctx); err != nil {
		return err
	}
	if _, linked := b.hooks[add]; add != "" && !linked {
		if err := b.mintHook(ctx, add); err != nil {
			return err
		}
	}
	for id, h := range b.hooks {
		t := b.targets[id]
		state := "live"
		if t.Disabled || t.Paused {
			state = "paused"
		}
		if h.State == state {
			continue
		}
		var next Hook
		body := map[string]any{"v": 1, "operationId": secret(), "state": state}
		if err := b.call(ctx, "PUT", "webhooks/"+h.HookID+"/state", body, &next); err != nil {
			return err
		}
		if !next.valid() || next.HookID != h.HookID || next.BotID != h.BotID || next.AutomationID != h.AutomationID || next.State != state {
			return errors.New("Cloud webhook state did not change.")
		}
		b.hooks[id] = next
		if err := b.persist(); err != nil {
			return err
		}
	}
	return nil
}

func (b *bridge) mintHook(ctx context.Context, add string) error {
	t := b.targets[add]
	var h Hook
	body := map[string]any{"v": 1, "botId": t.BotID, "automationId": t.AutomationID, "operationId": secret()}
	// Retry a lost mint response with the same operation ID.
	if err := b.call(ctx, "POST", "webhooks", body, &h); err != nil {
		var status refusal
		if ctx.Err() != nil || (errors.As(err, &status) && status < 500) {
			return err
		}
		if err = b.call(ctx, "POST", "webhooks", body, &h); err != nil {
			return err
		}
	}
	if !h.valid() || h.BotID != t.BotID || h.AutomationID != t.AutomationID {
		return errors.New("Invalid cloud webhook response.")
	}
	b.hooks[add] = h
	if err := b.persist(); err != nil {
		_ = b.remove(ctx, add, h)
		return err
	}
	return b.hello(ctx)
}

func (b *bridge) remove(ctx context.Context, id string, h Hook) error {
	if err := b.call(ctx, "DELETE", "webhooks/"+h.HookID, nil, nil); err != nil && !errors.Is(err, refusal(404)) {
		return err
	}
	delete(b.hooks, id)
	b.revision = 0
	return b.persist()
}

func (b *bridge) hello(ctx context.Context) error {
	bots := []any{}
	seen := map[string]bool{}
	rules := []any{}
	for _, id := range slices.Sorted(maps.Keys(b.targets)) {
		t := b.targets[id]
		if !seen[t.BotID] {
			seen[t.BotID] = true
			bots = append(bots, map[string]any{"id": t.BotID, "name": t.Name, "agent": t.Agent, "members": []string{}, "paused": t.Paused})
		}
		if h, ok := b.hooks[id]; ok {
			var rule map[string]any
			if json.Unmarshal(t.Rule, &rule) != nil || rule == nil {
				return errors.New("Invalid webhook rule.")
			}
			rule["id"], rule["botId"], rule["automationId"], rule["graceMinutes"] = "wh-"+h.HookID, t.BotID, t.AutomationID, t.GraceMinutes
			rules = append(rules, rule)
		}
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	data := map[string]any{"v": 1, "contract": 1, "runtime": "desktop", "hostName": "GOrca", "orcaVersion": b.version, "platform": platform, "agents": []string{}, "projects": []string{}, "promptKinds": []string{}, "sources": []string{}, "features": []string{"trigger", "webhook"}, "bots": bots, "triggers": rules, "triggersTruncated": false}
	wire, err := json.Marshal(data)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(wire)
	if b.revision > 0 && b.inventory == digest {
		return nil
	}
	var answer struct {
		HelloRev                    int64
		Features, WebhookTombstones []string
	}
	if err := b.call(ctx, "PUT", "hello", data, &answer); err != nil {
		return err
	}
	if answer.HelloRev <= 0 || !slices.Contains(answer.Features, "webhooks") {
		return errors.New("Webhooks are unavailable on this Orca Cloud account.")
	}
	for id, h := range b.hooks {
		if slices.Contains(answer.WebhookTombstones, h.HookID) {
			delete(b.hooks, id)
			if err := b.persist(); err != nil {
				return err
			}
		}
	}
	b.inventory, b.revision = digest, answer.HelloRev
	return nil
}

func (b *bridge) apply(ctx context.Context, a HookAction) (string, error) {
	if a.Action == "enable" {
		return "", b.syncTargets(ctx, a.LocalID)
	}
	h, ok := b.hooks[a.LocalID]
	if !ok {
		return "", errors.New("Cloud webhook not linked.")
	}
	switch a.Action {
	case "remove":
		return "", b.remove(ctx, a.LocalID, h)
	case "copy":
		var answer struct{ Key string }
		err := b.call(ctx, "POST", "webhooks/"+h.HookID+"/reveal", map[string]int{"v": 1}, &answer)
		if err != nil {
			return "", err
		}
		if !cloudKey.MatchString(answer.Key) {
			return "", errors.New("Invalid Cloud webhook key.")
		}
		return answer.Key, nil
	}
	return "", errors.New("Unknown Cloud webhook action.")
}

var cloudKey = regexp.MustCompile(`^orcawh_[A-Za-z0-9_-]{43}$`)

// RunWebhooks serializes inventory changes with polling. A UI action interrupts
// only the held poll, never a delivery that is already starting a run.
func (c *Client) RunWebhooks(ctx context.Context, local localCaller, version string, actions <-chan HookAction, notify func(HookStatus)) {
	b, err := c.newBridge(local, version)
	if err != nil {
		notify(HookStatus{Err: err, Finished: true})
		return
	}
	var action HookAction
	for ctx.Err() == nil {
		var key string
		acted := action.Action != ""
		if acted {
			key, err = b.apply(ctx, action)
			action = HookAction{}
		} else if len(b.hooks) > 0 {
			err = b.syncTargets(ctx, "")
		} else {
			err = nil
		}
		notify(HookStatus{Hooks: maps.Clone(b.hooks), Err: err, CopyKey: key, ActionDone: acted})
		if errors.Is(err, errExpired) {
			notify(HookStatus{Err: err, Finished: true})
			return
		}
		if err == nil && len(b.hooks) > 0 && b.revision != 0 {
			var batch pollResponse
			pollCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				done <- b.call(pollCtx, "POST", "poll", map[string]any{"v": 1, "helloRev": b.revision}, &batch)
			}()
			select {
			case <-ctx.Done():
				cancel()
				<-done
				return
			case action = <-actions:
				cancel()
				<-done
				continue
			case err = <-done:
				cancel()
			}
			if err == nil {
				err = b.deliver(ctx, batch)
			}
			if err != nil {
				b.revision = 0
				notify(HookStatus{Hooks: maps.Clone(b.hooks), Err: err})
			}
		}
		var tick <-chan time.Time
		if err != nil {
			tick = time.After(15 * time.Second)
		} else if len(b.hooks) > 0 {
			tick = time.After(time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case action = <-actions:
		case <-tick:
		}
	}
}
