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
		CopyURL    string
		SampleSent bool
	}
)

type localCaller interface {
	Call(context.Context, string, any, any) error
}

type bridge struct {
	connector
	local         localCaller
	path          string
	hooks         map[string]Hook
	targets       map[string]orcarpc.CloudWebhookTarget
	tombstoned    map[string]bool
	publishedURLs map[string]string
	revision      int64
	inventory     [32]byte
	version       string
}

var (
	hookID         = regexp.MustCompile(`^wh_[A-Za-z0-9]{16}$`)
	errWebhookGone = errors.New("Webhook no longer exists.")
)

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

func (b *bridge) cloudURLs() map[string]string {
	out := make(map[string]string, len(b.hooks))
	for id, h := range b.hooks {
		out[id] = h.URL
	}
	return out
}

func (b *bridge) publishCloudURLs(ctx context.Context) error {
	urls := b.cloudURLs()
	if maps.Equal(urls, b.publishedURLs) {
		return nil
	}
	var snapshot struct{ Targets []orcarpc.CloudWebhookTarget }
	req := map[string]any{"profileId": b.client.profile, "cloudUrls": urls}
	if err := b.local.Call(ctx, "webhooks.cloudTargets", req, &snapshot); err != nil {
		return err
	}
	b.publishedURLs = urls
	return nil
}

func (b *bridge) syncTargets(ctx context.Context, add string) error {
	urls := b.cloudURLs()
	var snapshot struct{ Targets []orcarpc.CloudWebhookTarget }
	req := map[string]any{"profileId": b.client.profile, "cloudUrls": urls}
	if err := b.local.Call(ctx, "webhooks.cloudTargets", req, &snapshot); err != nil {
		return err
	}
	b.publishedURLs = urls
	b.targets = map[string]orcarpc.CloudWebhookTarget{}
	for _, t := range snapshot.Targets {
		h, linked := b.hooks[t.HookID]
		if linked && (h.BotID != t.BotID || h.AutomationID != t.AutomationID) {
			return errors.New("Cloud webhook target changed.")
		}
		if linked || add == "*" || t.HookID == add {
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
	if add != "" && add != "*" {
		if _, ok := b.targets[add]; !ok {
			return errWebhookGone
		}
	}
	if len(b.targets) == 0 {
		return nil
	}
	if err := b.hello(ctx); err != nil {
		return err
	}
	if add == "*" {
		minted := false
		for _, id := range slices.Sorted(maps.Keys(b.targets)) {
			if _, linked := b.hooks[id]; !linked && !b.tombstoned[id] {
				if err := b.mintHook(ctx, id, false); err != nil {
					return err
				}
				minted = true
			}
		}
		if minted {
			if err := b.hello(ctx); err != nil {
				return err
			}
		}
	} else if _, linked := b.hooks[add]; add != "" && !linked {
		delete(b.tombstoned, add)
		if err := b.mintHook(ctx, add, true); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(b.hooks)) {
		h := b.hooks[id]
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
		if err := b.callWithHelloRetry(ctx, "PUT", "webhooks/"+h.HookID+"/state", body, &next); err != nil {
			return friendlyWebhookError(err)
		}
		if !next.valid() || next.HookID != h.HookID || next.BotID != h.BotID || next.AutomationID != h.AutomationID || next.State != state {
			return errors.New("Cloud webhook state did not change.")
		}
		b.hooks[id] = next
		if err := b.persist(); err != nil {
			return err
		}
	}
	return b.publishCloudURLs(ctx)
}

func (b *bridge) callWithHelloRetry(ctx context.Context, method, path string, body, out any) error {
	err := b.call(ctx, method, path, body, out)
	if errors.Is(err, refusal{status: 409, code: "hello_required"}) {
		b.revision = 0
		if helloErr := b.hello(ctx); helloErr != nil {
			return helloErr
		}
		return b.call(ctx, method, path, body, out)
	}
	return err
}

func (b *bridge) mintHook(ctx context.Context, add string, sayHello bool) error {
	t := b.targets[add]
	var h Hook
	body := map[string]any{"v": 1, "botId": t.BotID, "automationId": t.AutomationID, "operationId": secret()}
	// Retry a lost mint response with the same operation ID.
	if err := b.callWithHelloRetry(ctx, "POST", "webhooks", body, &h); err != nil {
		var status refusal
		if ctx.Err() != nil || (errors.As(err, &status) && status.status < 500 && status.code != "bot_not_on_host") {
			return friendlyWebhookError(err)
		}
		if err = b.callWithHelloRetry(ctx, "POST", "webhooks", body, &h); err != nil {
			return friendlyWebhookError(err)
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
	if sayHello {
		return b.hello(ctx)
	}
	return nil
}

func friendlyWebhookError(err error) error {
	var r refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.code {
	case "account_webhook_cap":
		return errors.New("This Orca account has reached its 100-webhook limit; delete one first.")
	case "host_webhook_cap":
		return errors.New("This computer has reached its 50-webhook limit; delete one first.")
	case "webhook_mint_rate":
		return errors.New("Too many webhooks were created recently; try again later.")
	case "automation_has_webhook":
		return errors.New("This automation already has a webhook in Orca Cloud.")
	case "bot_not_on_host":
		return errors.New("Orca Cloud does not recognize this bot on this computer yet; retry in a moment.")
	}
	if r.status == 404 && r.code == "" {
		return errors.New("Webhooks are unavailable on this Orca Cloud account.")
	}
	return err
}

func (b *bridge) remove(ctx context.Context, id string, h Hook) error {
	if err := b.call(ctx, "DELETE", "webhooks/"+h.HookID, nil, nil); err != nil && !errors.Is(err, refusal{status: 404}) {
		return friendlyWebhookError(err)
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
			name := t.Name
			if name == "" {
				name = t.BotID
			}
			agent := t.Agent
			if agent == "" {
				agent = "claude"
			}
			bots = append(bots, map[string]any{"id": t.BotID, "name": name, "agent": agent, "members": []string{}, "paused": t.Paused})
		}
		if h, ok := b.hooks[id]; ok {
			var rule map[string]any
			if json.Unmarshal(t.Rule, &rule) != nil || rule == nil {
				return errors.New("Invalid webhook rule.")
			}
			if rev, _ := rule["rev"].(float64); rev < 1 {
				rule["rev"] = 1
			}
			grace := max(t.GraceMinutes, 0)
			rule["id"], rule["botId"], rule["automationId"], rule["graceMinutes"] = "wh-"+h.HookID, t.BotID, t.AutomationID, grace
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
		return friendlyWebhookError(err)
	}
	if answer.HelloRev <= 0 || !slices.Contains(answer.Features, "webhooks") {
		return errors.New("Webhooks are unavailable on this Orca Cloud account.")
	}
	for id, h := range b.hooks {
		if slices.Contains(answer.WebhookTombstones, h.HookID) {
			if b.tombstoned == nil {
				b.tombstoned = map[string]bool{}
			}
			b.tombstoned[id] = true
			delete(b.hooks, id)
			if err := b.persist(); err != nil {
				return err
			}
		}
	}
	b.inventory, b.revision = digest, answer.HelloRev
	return nil
}

type hookActionResult struct {
	copyKey    string
	copyURL    string
	sampleSent bool
}

func (b *bridge) apply(ctx context.Context, a HookAction) (hookActionResult, error) {
	switch a.Action {
	case "sync":
		return hookActionResult{}, b.syncTargets(ctx, "*")
	case "enable":
		return hookActionResult{}, b.syncTargets(ctx, a.LocalID)
	}
	h, ok := b.hooks[a.LocalID]
	if !ok {
		return hookActionResult{}, errors.New("Cloud webhook not linked.")
	}
	switch a.Action {
	case "remove":
		if err := b.remove(ctx, a.LocalID, h); err != nil {
			return hookActionResult{}, err
		}
		_ = b.publishCloudURLs(ctx)
		return hookActionResult{}, nil
	case "copy", "copy-url":
		var answer struct{ Key string }
		err := b.call(ctx, "POST", "webhooks/"+h.HookID+"/reveal", map[string]int{"v": 1}, &answer)
		if err != nil {
			return hookActionResult{}, friendlyWebhookError(err)
		}
		if !cloudKey.MatchString(answer.Key) {
			return hookActionResult{}, errors.New("Invalid Cloud webhook key.")
		}
		if a.Action == "copy-url" {
			return hookActionResult{copyURL: h.URL + "/" + answer.Key}, nil
		}
		return hookActionResult{copyKey: answer.Key}, nil
	case "sample":
		if err := b.call(ctx, "POST", "webhooks/"+h.HookID+"/sample", map[string]any{"v": 1, "operationId": secret()}, nil); err != nil {
			return hookActionResult{}, friendlyWebhookError(err)
		}
		return hookActionResult{sampleSent: true}, nil
	}
	return hookActionResult{}, errors.New("Unknown Cloud webhook action.")
}

var cloudKey = regexp.MustCompile(`^orcawh_[A-Za-z0-9_-]{43}$`)

// RunWebhooks serializes inventory changes with polling. A UI action interrupts
// only the held poll, never a delivery that is already starting a run.
func (c *Client) RunWebhooks(ctx context.Context, local localCaller, version string, actions <-chan HookAction, notify func(HookStatus)) {
	c.runWebhooks(ctx, local, version, actions, notify, 15*time.Second)
}

func (c *Client) runWebhooks(ctx context.Context, local localCaller, version string, actions <-chan HookAction, notify func(HookStatus), retryDelay time.Duration) {
	b, err := c.newBridge(local, version)
	if err != nil {
		notify(HookStatus{Err: err, Finished: true})
		return
	}
	var action HookAction
	pendingSync := "*"
	for ctx.Err() == nil {
		var res hookActionResult
		acted := action.Action != ""
		if acted {
			res, err = b.apply(ctx, action)
			switch action.Action {
			case "sync":
				if err == nil {
					pendingSync = ""
				} else {
					pendingSync = "*"
				}
			case "enable":
				switch {
				case err == nil && pendingSync == action.LocalID:
					pendingSync = ""
				case err != nil && errors.Is(err, errWebhookGone):
					if pendingSync == action.LocalID {
						pendingSync = ""
					}
				case err != nil && pendingSync == "":
					pendingSync = action.LocalID
				}
			}
			action = HookAction{}
		} else if pendingSync != "" {
			err = b.syncTargets(ctx, pendingSync)
			if err == nil || errors.Is(err, errWebhookGone) {
				pendingSync = ""
			}
		} else if len(b.hooks) > 0 {
			err = b.syncTargets(ctx, "")
		} else {
			err = nil
		}
		notify(HookStatus{Hooks: maps.Clone(b.hooks), Err: err, CopyKey: res.copyKey, CopyURL: res.copyURL, SampleSent: res.sampleSent, ActionDone: acted})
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
			tick = time.After(retryDelay)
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
