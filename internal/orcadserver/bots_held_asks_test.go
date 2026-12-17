package orcadserver

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// remoteVenue sets up a mailEnv with one paired host whose bot capability and peer asks are fake.
type remoteVenue struct {
	*mailEnv
	mu        sync.Mutex
	reqs      []botPeerAskRequest
	answer    string
	askErr    error
	infoErr   error
	caps      []string
	blockCh   chan struct{}
	blockedCh chan struct{}
}

func newRemoteVenue(t *testing.T) *remoteVenue {
	t.Helper()
	e := newMailEnv(t)
	v := &remoteVenue{mailEnv: e, answer: "Remote answer.", caps: []string{botHostCapability}, blockedCh: make(chan struct{})}
	e.srv.botsHostHooks = &botsHostHooks{
		paired: func(id string) bool { return id == "studio" },
		hostInfo: func(context.Context, string) (botHostInfo, error) {
			v.mu.Lock()
			defer v.mu.Unlock()
			if v.infoErr != nil {
				return botHostInfo{}, v.infoErr
			}
			return botHostInfo{HostID: "local", Capabilities: append([]string(nil), v.caps...), Computer: "Studio Mac"}, nil
		},
		peerAsk: func(ctx context.Context, hostID string, req botPeerAskRequest) (botPeerAskResponse, error) {
			v.mu.Lock()
			v.reqs = append(v.reqs, req)
			block := v.blockCh
			answer := v.answer
			askErr := v.askErr
			v.mu.Unlock()
			if block != nil {
				close(v.blockedCh)
				<-block
			}
			if askErr != nil {
				return botPeerAskResponse{}, askErr
			}
			return botPeerAskResponse{RequestID: req.RequestID, Reply: answer}, nil
		},
	}
	return v
}

func (v *remoteVenue) setAnswer(text string) {
	v.mu.Lock()
	v.answer = text
	v.mu.Unlock()
}

func (v *remoteVenue) setAskErr(err error) {
	v.mu.Lock()
	v.askErr = err
	v.mu.Unlock()
}

func (v *remoteVenue) setBlock(block bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if block {
		v.blockCh = make(chan struct{})
	} else if v.blockCh != nil {
		close(v.blockCh)
		v.blockCh = nil
	}
}

func (v *remoteVenue) peerRequests() []botPeerAskRequest {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]botPeerAskRequest(nil), v.reqs...)
}

func (e *mailEnv) createRemoteGroup(t *testing.T, name string, localIDs []any, remote map[string]any) map[string]any {
	t.Helper()
	remoteBots := []any{}
	if remote != nil {
		remoteBots = append(remoteBots, remote)
	}
	return e.mustCall(t, "bots.groups.create", map[string]any{"name": name, "botIds": localIDs, "remoteBots": remoteBots})["group"].(map[string]any)
}

func remoteBotParam(env, id, name string) map[string]any {
	return map[string]any{"environmentId": env, "botId": id, "chatSessionId": "remote-home", "name": name, "agent": "claude"}
}

func TestHeldAskQueueBoundsAndTTL(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	ctx := context.Background()
	// Payload too big is refused.
	big := []byte(strings.Repeat("x", botHeldAskMaxPayload+1))
	if _, err := e.srv.enqueueBotHeldAsk(ctx, "studio", "b1", botHeldAskKindGroupAsk, big, 0, time.Now()); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversized payload: %v", err)
	}
	// Local host is not a held-ask target.
	if _, err := e.srv.enqueueBotHeldAsk(ctx, "local", "b1", botHeldAskKindGroupAsk, []byte(`{}`), 0, time.Now()); err == nil {
		t.Fatal("local host accepted a held ask")
	}
	// TTL is clamped to at most one day.
	now := time.Now()
	ask, err := e.srv.enqueueBotHeldAsk(ctx, "studio", "b1", botHeldAskKindGroupAsk, []byte(`{"text":"hi"}`), 72*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := ask.ExpiresAt - ask.CreatedAt; got != botHeldAskTTL.Milliseconds() {
		t.Fatalf("ttl = %dms, want %d", got, botHeldAskTTL.Milliseconds())
	}
	out := e.mustCall(t, "bots.heldAsks", map[string]any{})
	asks := out["asks"].([]any)
	if len(asks) != 1 {
		t.Fatalf("heldAsks visible: %v", out)
	}
	view := asks[0].(map[string]any)
	if view["state"] != "held" || view["hostId"] != "studio" || view["requestId"] != ask.RequestID {
		t.Fatalf("view: %v", view)
	}
	if _, leaked := view["payload"]; leaked {
		t.Fatalf("heldAsks leaked payload: %v", view)
	}
	// Expired asks are never delivered.
	if err := e.srv.expireBotHeldAsks(ctx, ask.ExpiresAt+1); err != nil {
		t.Fatal(err)
	}
	all, err := e.srv.heldBotAsks(ctx, "studio", true)
	if err != nil || len(all) != 1 || all[0].State != "expired" {
		t.Fatalf("expired: %+v err=%v", all, err)
	}
	if n, err := e.srv.deliverBotHeldAsksForHost(ctx, "studio"); err != nil || n != 0 {
		t.Fatalf("expired ask delivered: n=%d err=%v", n, err)
	}
}

func TestRemoteGroupAskIsHeldThenDeliveredWhenHostReturns(t *testing.T) {
	v := newRemoteVenue(t)
	t.Cleanup(func() { v.settle() })
	e := v.mailEnv
	g := e.createRemoteGroup(t, "Ops", []any{e.alpha}, remoteBotParam("studio", "rb1", "Remote"))
	// Capability handshake supplied the computer name.
	rm := g["remoteMembers"].([]any)[0].(map[string]any)
	if rm["environmentId"] != "studio" || rm["computer"] != "Studio Mac" || rm["name"] != "Remote" {
		t.Fatalf("remote member: %v", rm)
	}
	// The paired host is unreachable: the ask is held, not failed.
	v.setAskErr(errors.New("dial tcp: connection refused"))
	postID := e.post(t, g, "@Remote status?")
	alpha := memberSession(g, e.alpha)
	e.answer(t, alpha, "status?", "Noted.")
	waitFor(t, "ask held", func() bool {
		asks, err := e.srv.heldBotAsks(context.Background(), "studio", false)
		return err == nil && len(asks) == 1 && asks[0].State == "held"
	})
	msg := e.groupMessages(t, g["id"].(string), "")[0]
	if msg.ID != postID || len(msg.RemoteAsks) != 1 {
		t.Fatalf("post remote asks: %+v", msg.RemoteAsks)
	}
	ask := msg.RemoteAsks[0]
	if ask.State != "sending" || !ask.Held || ask.Reply != nil || ask.RequestID == "" {
		t.Fatalf("held remote ask: %+v", ask)
	}
	// When the host returns, the held ask is delivered and its answer lands on the post.
	v.setAskErr(nil)
	v.setAnswer("Green.")
	delivered, err := e.srv.deliverBotHeldAsksForHost(context.Background(), "studio")
	if err != nil || delivered != 1 {
		t.Fatalf("deliver held asks: n=%d err=%v", delivered, err)
	}
	msg = e.groupMessages(t, g["id"].(string), "")[0]
	ask = msg.RemoteAsks[0]
	if ask.State != "sent" || ask.Held || ask.Reply == nil || ask.Reply.Kind != "answer" || ask.Reply.Text != "Green." {
		t.Fatalf("delivered remote ask: %+v", ask)
	}
	// Our queue says delivered too.
	views := e.mustCall(t, "bots.heldAsks", map[string]any{})["asks"].([]any)
	if len(views) != 1 || views[0].(map[string]any)["state"] != "delivered" {
		t.Fatalf("heldAsks after delivery: %v", views)
	}
	// The question sent to the remote computer has no images field and is for the right bot; the
	// initial attempt and the held retry carry the same request.
	reqs := v.peerRequests()
	if len(reqs) < 1 {
		t.Fatal("no peer ask was recorded")
	}
	for _, req := range reqs {
		if req.BotID != "rb1" || req.ChatSessionID != "remote-home" || !strings.Contains(req.Text, "@Remote status?") || req.RequestID != ask.RequestID {
			t.Fatalf("peer request: %+v", req)
		}
	}
}
