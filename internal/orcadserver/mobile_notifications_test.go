package orcadserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/pushgateway"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type recordedMobilePush struct {
	ids   []string
	alert mobilePushPayload
}

type recordingMobilePushGateway struct {
	mu            sync.Mutex
	registrations map[string]string
	sends         []recordedMobilePush
	deletes       []string
}

func (g *recordingMobilePushGateway) Register(_ context.Context, id, platform, token, environment string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.registrations[id] = platform + ":" + token + ":" + environment
	return "reg-" + id, nil
}

func (g *recordingMobilePushGateway) Send(_ context.Context, ids []string, notification any) ([]pushgateway.Result, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sends = append(g.sends, recordedMobilePush{slices.Clone(ids), notification.(mobilePushPayload)})
	var out []pushgateway.Result
	for _, id := range ids {
		out = append(out, pushgateway.Result{RegistrationID: id, Status: "queued"})
	}
	return out, nil
}

func (g *recordingMobilePushGateway) snapshot() (sends []recordedMobilePush, deletes []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.sends), slices.Clone(g.deletes)
}

func (g *recordingMobilePushGateway) Delete(_ context.Context, id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deletes = append(g.deletes, id)
	return nil
}

func TestPairedMobileAgentAvailability(t *testing.T) {
	ctx, _, phone, _, _, _, _, _ := startPairedMobileServerFixture(t)
	var status struct{ Capabilities []string }
	if err := phone.Call(ctx, "runtime.status", nil, &status); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(status.Capabilities, "agent-session.availability.phone.v1") {
		t.Fatal("paired phone was not offered agent availability")
	}
	feed, err := phone.Subscribe(ctx, "agentSession.subscribeAvailability", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-feed:
		var frame struct {
			Type   string
			Agents []struct {
				Agent       string
				Available   bool
				State       string
				ChatProgram string
			}
		}
		if err := json.Unmarshal(raw, &frame); err != nil || frame.Type != "availability" {
			t.Fatalf("invalid availability frame: %s (%v)", raw, err)
		}
		for _, row := range frame.Agents {
			if row.Agent != "claude" {
				continue
			}
			if row.Available && (row.State != "available" || row.ChatProgram != "available") ||
				!row.Available && (row.State != "unknown" || row.ChatProgram != "missing") {
				t.Fatalf("Claude row disagrees with host availability: %+v", row)
			}
			return
		}
		t.Fatal("availability frame omitted Claude")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestPairedMobileNotificationDelivery(t *testing.T) {
	t.Setenv("ORCA_MOBILE_PUSH_MODE", "full")
	s, _ := newTestParityServer(t)
	s.mobileNotifications = newMobileNotifications(s)
	n := s.mobileNotifications
	gateway := &recordingMobilePushGateway{registrations: make(map[string]string)}
	n.push.key, n.push.gateway = s.currentE2EEKey(), gateway
	m := &multiplex{server: s}
	listener := httptest.NewServer(paired.NewWithRegistry(paired.ServerOptions{
		Key: s.identity.Key, Registry: s.registry, Dispatch: m.dispatch,
	}))
	t.Cleanup(listener.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	connect := func(scope string) (*orcarpc.WSClient, string) {
		t.Helper()
		endpoint := "ws" + strings.TrimPrefix(listener.URL, "http")
		offer, err := s.registry.CreateOffer(paired.CreateOfferRequest{Scope: scope}, endpoint, s.identity.PublicKeyB64, nil)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := orcarpc.DecodePairingOffer(offer.PairingURL)
		if err != nil {
			t.Fatal(err)
		}
		c := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint: endpoint, DeviceToken: decoded.DeviceToken, PinnedDesktopPub: s.identity.Key.PublicKey().Bytes(),
		})
		t.Cleanup(func() { _ = c.Close() })
		if err := c.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		return c, decoded.PairedDeviceID
	}
	call := func(c *orcarpc.WSClient, method string, params, out any) {
		t.Helper()
		if err := c.Call(ctx, method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	phone, phoneID := connect("mobile")
	other, otherID := connect("mobile")
	desktop, _ := connect("runtime")
	for _, change := range []struct {
		id    string
		muted bool
	}{{"first", true}, {"second", true}, {"first", false}} {
		var result struct {
			UI struct {
				Mutes map[string]bool `json:"notificationsMutedByWorktree"`
			} `json:"ui"`
		}
		call(phone, "ui.setWorkspaceNotificationMuted", map[string]any{
			"worktreeId": change.id, "muted": change.muted,
		}, &result)
		if result.UI.Mutes[change.id] != change.muted || !change.muted && !result.UI.Mutes["second"] {
			t.Fatalf("mute toggle for %q changed the wrong state: %+v", change.id, result.UI.Mutes)
		}
	}
	register := func(c *orcarpc.WSClient, deviceID string, filter map[string]bool, token string) {
		t.Helper()
		var result struct {
			Registered bool   `json:"registered"`
			ID         string `json:"registrationId"`
		}
		call(c, "notifications.registerPush", map[string]any{"platform": "android", "token": token, "filter": filter}, &result)
		if !result.Registered || result.ID != "reg-"+deviceID {
			t.Fatalf("registration not bound to caller: %+v", result)
		}
	}
	if err := phone.Call(ctx, "notifications.registerPush", map[string]any{
		"deviceId": otherID, "platform": "ios", "token": "abcdef", "apnsEnvironment": "sandbox", "filter": map[string]bool{},
	}, nil); err == nil {
		t.Fatal("allowed caller to supply a different phone identity")
	}
	register(phone, phoneID, map[string]bool{"onlyWhenDesktopAway": true, "sound": true}, strings.Repeat("a", 48))
	register(other, otherID, map[string]bool{"onlyWhenAgentNeedsInput": true, "onlyWhenDesktopAway": true, "sound": false}, strings.Repeat("b", 48))

	feed, err := phone.Subscribe(ctx, "notifications.subscribe", map[string]bool{"includeDesktopSuppressed": true})
	if err != nil {
		t.Fatal(err)
	}
	next := func(want string) (mobileNotification, string) {
		t.Helper()
		select {
		case raw, ok := <-feed:
			var item struct {
				mobileNotification
				SubscriptionID string `json:"subscriptionId"`
				ReadyEpoch     string `json:"epoch"`
			}
			if !ok || json.Unmarshal(raw, &item) != nil || item.Type != want {
				t.Fatalf("want %s, got %s", want, raw)
			}
			if want == "ready" && item.ReadyEpoch != n.epoch {
				t.Fatal("missing ready epoch")
			}
			return item.mobileNotification, item.SubscriptionID
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", want)
			return mobileNotification{}, ""
		}
	}
	_, subscription := next("ready")
	if subscription == "" {
		t.Fatal("missing subscription identity")
	}
	call(other, "notifications.unsubscribe", map[string]string{"subscriptionId": subscription}, nil)

	emit := func(worktree, pane, inputState, wantState string, wantAway bool) mobileNotification {
		t.Helper()
		s.emitMobileAgentNotification(worktree, pane, inputState, agentNotificationRequest{})
		event, _ := next("notification")
		if event.Source != "agent-task-complete" || event.AgentState != wantState || event.DesktopAway != wantAway ||
			event.WorktreeID != worktree || event.PaneKey != pane || event.ID == "" || event.Epoch != n.epoch {
			t.Fatalf("unexpected live notification: %+v", event)
		}
		select {
		case queued := <-n.push.queue:
			n.push.deliver(ctx, queued)
		case <-ctx.Done():
			t.Fatal("live notification was not queued for push")
		}
		return event
	}
	call(desktop, "notifications.reportDesktopPresence", map[string]bool{"away": false}, nil)
	emit("workspace-held", "tab:held", "blocked", "needs-input", false)
	if sends, _ := gateway.snapshot(); len(sends) != 0 {
		t.Fatal("automatic push ignored the only-when-away phone filter")
	}
	call(desktop, "notifications.reportDesktopPresence", map[string]bool{"away": true}, nil)
	finished := emit("workspace", "tab:pane", "done", "finished", true)
	needsInput := emit("workspace", "tab:pane", "waiting", "needs-input", true)
	sends, _ := gateway.snapshot()
	if len(sends) != 3 {
		t.Fatalf("expected one completion and two needs-input deliveries, got %d", len(sends))
	}
	for i, want := range []struct {
		id    string
		event mobileNotification
		sound bool
	}{{phoneID, finished, true}, {phoneID, needsInput, true}, {otherID, needsInput, false}} {
		got := sends[i]
		if !slices.Equal(got.ids, []string{"reg-" + want.id}) || got.alert.Sound != want.sound ||
			got.alert.AgentState == nil || *got.alert.AgentState != want.event.AgentState || got.alert.ID != want.event.ID ||
			got.alert.Epoch != want.event.Epoch || got.alert.Seq != want.event.Seq || got.alert.PaneKey != want.event.PaneKey {
			t.Fatalf("delivery %d did not preserve payload identity, filter and route: %+v", i, got)
		}
	}
	var replay struct {
		Notifications []mobileNotification `json:"notifications"`
		Epoch         string               `json:"epoch"`
	}
	call(phone, "notifications.getMissedSince", map[string]any{"lastSeenSeq": finished.Seq, "epoch": n.epoch}, &replay)
	if replay.Epoch != n.epoch || !slices.Equal(replay.Notifications, []mobileNotification{needsInput}) {
		t.Fatalf("unexpected reconnect replay: %+v", replay)
	}
	var test struct {
		Accepted bool `json:"accepted"`
	}
	call(other, "notifications.testPush", nil, &test)
	sends, _ = gateway.snapshot()
	if !test.Accepted || len(sends) != 4 || !slices.Equal(sends[3].ids, []string{"reg-" + otherID}) {
		t.Fatal("test push did not target only its caller")
	}
	var removal struct {
		Unregistered bool `json:"unregistered"`
	}
	call(other, "notifications.unregisterPush", nil, &removal)
	if !removal.Unregistered {
		t.Fatal("unregister did not detach the caller")
	}
	if err := n.push.flushDeviceDeletes(ctx, otherID); err != nil {
		t.Fatalf("pending push removal not sent: %v", err)
	}
	if _, deletes := gateway.snapshot(); !slices.Equal(deletes, []string{"reg-" + otherID}) {
		t.Fatalf("unexpected gateway deletions: %v", deletes)
	}
	emit("workspace-second", "tab:second", "blocked", "needs-input", true)
	sends, _ = gateway.snapshot()
	if len(sends) != 5 || !slices.Equal(sends[4].ids, []string{"reg-" + phoneID}) {
		t.Fatal("unregistered phone was targeted by a subsequent alert")
	}
	call(phone, "notifications.unsubscribe", map[string]string{"subscriptionId": subscription}, nil)
	next("end")
}

func TestMobileAgentNotificationRespectsHostSettings(t *testing.T) {
	s, _ := newTestParityServer(t)
	s.mobileNotifications = newMobileNotifications(s)
	call := func(method, params string) {
		t.Helper()
		if _, failure := s.dispatchLocal(t.Context(), localrpc.Request{Method: method, Params: json.RawMessage(params)}); failure != nil {
			t.Fatalf("%s: %v", method, failure)
		}
	}
	call("settings.update", `{"notifications":{"agentTaskComplete":false}}`)
	s.emitMobileAgentNotification("workspace", "tab:pane", "done", agentNotificationRequest{})
	s.emitMobileAgentNotification("workspace", "tab:pane", "blocked", agentNotificationRequest{})
	call("ui.setWorkspaceNotificationMuted", `{"worktreeId":"muted","muted":true}`)
	s.emitMobileAgentNotification("muted", "tab:muted", "blocked", agentNotificationRequest{})
	call("ui.setWorkspaceNotificationMuted", `{"worktreeId":"muted","muted":false}`)
	s.emitMobileAgentNotification("muted", "tab:muted", "waiting", agentNotificationRequest{})
	got := s.mobileNotifications.missed(0, nil)
	if len(got) != 2 || got[0].AgentState != "needs-input" || got[1].WorktreeID != "muted" || got[1].AgentState != "needs-input" {
		t.Fatalf("notification settings not applied to agent alerts: %+v", got)
	}
}
