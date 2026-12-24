package orcacloud

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type hookRuntime struct {
	target    orcarpc.CloudWebhookTarget
	received  chan orcarpc.CloudWebhookCall
	mu        sync.Mutex
	cloudURLs map[string]string
}

func (rt *hookRuntime) Call(_ context.Context, method string, params, out any) error {
	switch method {
	case "webhooks.cloudTargets":
		if p, ok := params.(map[string]any); ok {
			if urls, ok := p["cloudUrls"].(map[string]string); ok {
				rt.mu.Lock()
				rt.cloudURLs = urls
				rt.mu.Unlock()
			}
		}
		raw, err := json.Marshal(map[string]any{"targets": []orcarpc.CloudWebhookTarget{rt.target}})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, out)
	case "webhooks.cloudDeliver":
		rt.received <- params.(orcarpc.CloudWebhookCall)
		return json.Unmarshal([]byte(`{"state":"started"}`), out)
	}
	return errors.New("wrong method")
}

func (rt *hookRuntime) snapshotCloudURLs() map[string]string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make(map[string]string, len(rt.cloudURLs))
	for k, v := range rt.cloudURLs {
		out[k] = v
	}
	return out
}

func TestCloudWebhookLifecycle(t *testing.T) {
	c := isolatedClient(t)
	s := testSession()
	s.Capabilities.Flags.HostKey = true
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	const local = "wh_0000000000000001"
	const remote = "wh_0000000000000002"
	const call = "call_00000000000000000001"
	const hookPath = "/webhooks/" + remote
	rt := &hookRuntime{target: orcarpc.CloudWebhookTarget{HookID: local, BotID: "bot", AutomationID: "auto", Name: "Review", Agent: "codex", GraceMinutes: 10, Rule: json.RawMessage(`{"id":"wh-wh_0000000000000001","source":"webhook","event":"call","rev":1}`)}, received: make(chan orcarpc.CloudWebhookCall, 2)}
	ack := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	sent := false
	pollDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "GET" && r.Method != "DELETE" {
			decoder := json.NewDecoder(r.Body)
			decoder.UseNumber()
			if decoder.Decode(&body) != nil {
				t.Error("not JSON")
				w.WriteHeader(400)
				return
			}
		}
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		if r.URL.Path == "/connector-token" {
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Error("missing account proof")
			}
			proof := body["hostKey"].(map[string]any)
			pub, _ := base64.RawURLEncoding.DecodeString(proof["publicKey"].(string))
			sig, _ := base64.RawURLEncoding.DecodeString(proof["signature"].(string))
			message := fmt.Sprintf("orca-connector-host-proof/v1\nowner\n%s\n%s\n%s\n%s\nmint", body["machineId"], proof["publicKey"], proof["signedAt"], proof["nonce"])
			if !ed25519.Verify(pub, []byte(message), sig) {
				t.Error("invalid signed host proof")
			}
			reply(map[string]any{"connectorToken": "connector", "expiresAt": time.Now().Add(time.Minute * 5).UnixMilli()})
			return
		}
		if r.Header.Get("Authorization") != "Bearer connector" {
			t.Error("wrong connector credentials")
		}
		hook := Hook{HookID: remote, BotID: "bot", AutomationID: "auto", URL: "https://hooks.example.com/hooks/" + remote, State: "pending"}
		switch r.Method + " " + r.URL.Path {
		case "PUT /hello":
			rules := body["triggers"].([]any)
			if len(rules) == 1 {
				if rules[0].(map[string]any)["id"] != "wh-"+remote {
					t.Error("wrong rule")
				}
				select {
				case ready <- struct{}{}:
				default:
				}
			}
			reply(map[string]any{"helloRev": 4, "features": []string{"webhooks"}})
		case "POST /webhooks":
			if body["botId"] != "bot" || body["automationId"] != "auto" {
				t.Error("target mismatch")
			}
			reply(hook)
		case "PUT " + hookPath + "/state":
			select {
			case <-ready:
			default:
				t.Error("published before registering trigger")
			}
			hook.State = body["state"].(string)
			reply(hook)
		case "POST /poll":
			if sent {
				select {
				case <-pollDone:
				case <-r.Context().Done():
				}
				return
			}
			sent = true
			reply(map[string]any{"v": 1, "deliveries": []any{map[string]any{"kind": "trigger", "conversation": map[string]string{"source": "webhook"}, "deliveryId": "delivery", "botId": "bot", "automationId": "auto", "triggerId": "wh-" + remote, "expiresAt": time.Now().Add(time.Minute).UnixMilli(), "event": map[string]any{"actorId": "webhook:" + remote, "key": call, "webhook": map[string]any{"callId": call}}}}})
		case "GET /webhook-calls/" + call + "/envelope":
			reply(map[string]any{"receivedAt": time.Now().UnixMilli(), "body": map[string]any{"kind": "json", "value": map[string]string{"service": "api"}}})
		case "POST /webhook-calls/" + call + "/start":
			if body["runId"] != call {
				t.Error("unstable run ID")
			}
			reply(map[string]any{"started": true, "runId": call})
		case "POST /acks":
			item := body["acks"].([]any)[0].(map[string]any)
			if item["step"] != "done" || item["result"].(map[string]any)["outcome"] != "accepted" {
				t.Error("not accepted")
			}
			ack <- struct{}{}
			w.WriteHeader(204)
		case "POST " + hookPath + "/reveal":
			reply(map[string]string{"key": "orcawh_" + strings.Repeat("x", 43)})
		case "POST " + hookPath + "/sample":
			reply(map[string]string{"callId": call})
		case "DELETE " + hookPath:
			w.WriteHeader(204)
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	defer close(pollDone)
	c.base, c.connector = server.URL+"/", server.URL+"/"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	actions := make(chan HookAction, 1)
	statuses := make(chan HookStatus, 8)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.RunWebhooks(ctx, rt, "1.0", actions, func(s HookStatus) { statuses <- s })
	}()
	wait := func(want func(HookStatus) bool) {
		t.Helper()
		for {
			select {
			case st := <-statuses:
				if st.Err != nil {
					t.Fatal(st.Err)
				}
				if want(st) {
					return
				}
			case <-ctx.Done():
				t.Fatal("missing status")
			}
		}
	}
	actions <- HookAction{local, "enable"}
	wait(func(st HookStatus) bool { return st.Hooks[local].State == "live" })
	if urls := rt.snapshotCloudURLs(); urls[local] != "https://hooks.example.com/hooks/"+remote {
		t.Fatalf("expected published cloud URL, got %v", urls)
	}
	select {
	case <-ack:
	case <-ctx.Done():
		t.Fatal("missing delivery ack")
	}
	select {
	case got := <-rt.received:
		if got.HookID != local || got.CallID != call || string(got.Body) != `{"service":"api"}` {
			t.Fatal("bad delivery")
		}
	default:
		t.Fatal("missing run")
	}
	restored, err := c.newBridge(rt, "1.0")
	if err != nil || restored.hooks[local].HookID != remote {
		t.Fatal("missing saved link", err)
	}
	actions <- HookAction{local, "copy"}
	wait(func(st HookStatus) bool { return st.CopyKey != "" })
	actions <- HookAction{local, "copy-url"}
	wait(func(st HookStatus) bool {
		return st.CopyURL == "https://hooks.example.com/hooks/"+remote+"/orcawh_"+strings.Repeat("x", 43)
	})
	actions <- HookAction{local, "sample"}
	wait(func(st HookStatus) bool { return st.SampleSent })
	actions <- HookAction{local, "remove"}
	wait(func(st HookStatus) bool { return len(st.Hooks) == 0 })
	if urls := rt.snapshotCloudURLs(); len(urls) != 0 {
		t.Fatalf("expected cloud URLs cleared after remove, got %v", urls)
	}
	cancel()
	<-stopped
}

func TestCloudWebhookErrorAndRetry(t *testing.T) {
	c := isolatedClient(t)
	s := testSession()
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	const local = "wh_0000000000000001"
	rt := &hookRuntime{target: orcarpc.CloudWebhookTarget{HookID: local, BotID: "bot", AutomationID: "auto", Name: "Review", Agent: "codex", Rule: json.RawMessage(`{"id":"wh-wh_0000000000000001","source":"webhook","event":"call","rev":1}`)}}
	mintCalls := 0
	helloCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connector-token":
			mintCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"connectorToken": fmt.Sprintf("tok-%d", mintCalls), "expiresAt": time.Now().Add(5 * time.Minute).UnixMilli()})
		case "/hello":
			helloCalls++
			if helloCalls == 1 {
				// Simulate expired connector token to verify 401 refreshes and retries once.
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"helloRev": 1, "features": []string{"webhooks"}})
		case "/webhooks":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "account_webhook_cap"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c.base, c.connector = server.URL+"/", server.URL+"/"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	actions := make(chan HookAction, 1)
	statuses := make(chan HookStatus, 4)
	go c.RunWebhooks(ctx, rt, "1.0", actions, func(st HookStatus) { statuses <- st })
	st := <-statuses
	if st.Err == nil || !strings.Contains(st.Err.Error(), "100-webhook limit") {
		t.Fatalf("expected translated cap error, got: %v", st.Err)
	}
	if mintCalls != 2 || helloCalls != 2 {
		t.Fatalf("expected 401 retry with remint, mintCalls=%d helloCalls=%d", mintCalls, helloCalls)
	}
	cancel()
}

type flakyHookRuntime struct {
	hookRuntime
	failures int
	calls    int
	failErr  error
}

func (rt *flakyHookRuntime) Call(ctx context.Context, method string, params, out any) error {
	if method == "webhooks.cloudTargets" {
		rt.calls++
		if rt.calls <= rt.failures {
			return rt.failErr
		}
	}
	return rt.hookRuntime.Call(ctx, method, params, out)
}

func TestCloudWebhookInitialSyncRetriesAfterFailure(t *testing.T) {
	c := isolatedClient(t)
	s := testSession()
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	const local = "wh_0000000000000001"
	const remote = "wh_0000000000000002"
	failErr := errors.New("temporary runtime error")
	rt := &flakyHookRuntime{
		hookRuntime: hookRuntime{target: orcarpc.CloudWebhookTarget{
			HookID:       local,
			BotID:        "bot",
			AutomationID: "auto",
			Name:         "Review",
			Agent:        "codex",
			Rule:         json.RawMessage(`{"id":"wh-wh_0000000000000001","source":"webhook","event":"call","rev":1}`),
		}},
		failures: 1,
		failErr:  failErr,
	}
	pollDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connector-token":
			_ = json.NewEncoder(w).Encode(map[string]any{"connectorToken": "tok", "expiresAt": time.Now().Add(5 * time.Minute).UnixMilli()})
		case "/hello":
			_ = json.NewEncoder(w).Encode(map[string]any{"helloRev": 1, "features": []string{"webhooks"}})
		case "/webhooks":
			_ = json.NewEncoder(w).Encode(map[string]any{"hookId": remote, "botId": "bot", "automationId": "auto", "url": "https://hooks.example.com/hooks/" + remote, "state": "paused"})
		case "/webhooks/" + remote + "/state":
			_ = json.NewEncoder(w).Encode(map[string]any{"hookId": remote, "botId": "bot", "automationId": "auto", "url": "https://hooks.example.com/hooks/" + remote, "state": "live"})
		case "/poll":
			select {
			case <-pollDone:
			case <-r.Context().Done():
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	defer close(pollDone)
	c.base, c.connector = server.URL+"/", server.URL+"/"

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	actions := make(chan HookAction, 1)
	statuses := make(chan HookStatus, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.runWebhooks(ctx, rt, "1.0", actions, func(st HookStatus) { statuses <- st }, 10*time.Millisecond)
	}()

	first := <-statuses
	if !errors.Is(first.Err, failErr) {
		t.Fatalf("first status err = %v, want %v", first.Err, failErr)
	}
	second := <-statuses
	if second.Err != nil {
		t.Fatalf("retry status err = %v, want nil", second.Err)
	}
	if got := second.Hooks[local]; got.State != "live" || got.HookID != remote {
		t.Fatalf("retry did not link webhook: got %+v", got)
	}
	if rt.calls < 2 {
		t.Fatalf("expected initial sync retry, got %d cloudTargets calls", rt.calls)
	}
	cancel()
	<-done
}
