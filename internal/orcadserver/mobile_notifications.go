package orcadserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	mobileNotificationReplayLimit = 256
	mobileNotificationCooldown    = 5 * time.Second
	mobileDesktopPresenceTTL      = 90 * time.Second
)

type mobileNotification struct {
	Type         string `json:"type"`
	Source       string `json:"source"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	AgentState   string `json:"agentState"`
	WorktreeID   string `json:"worktreeId,omitempty"`
	PaneKey      string `json:"paneKey,omitempty"`
	AttentionKey string `json:"attentionKey,omitempty"`
	ID           string `json:"notificationId"`
	Seq          uint64 `json:"notificationSeq"`
	Epoch        string `json:"notificationEpoch"`
	EmittedAt    int64  `json:"emittedAt"`
	DesktopAway  bool   `json:"desktopAway"`
}

type mobileNotifications struct {
	epoch  string
	mu     sync.Mutex
	seq    uint64
	replay [mobileNotificationReplayLimit]mobileNotification
	subs   map[string]*clientEventSubscriber
	// A desktop is only considered present while it sends fresh foreground reports.
	present map[*paired.Connection]time.Time
	last    map[[2]string]time.Time // workspace and alert kind
	push    *mobilePush
}

func newMobileNotifications(s *runtimeServer) *mobileNotifications {
	return &mobileNotifications{
		epoch:   s.id,
		subs:    make(map[string]*clientEventSubscriber),
		present: make(map[*paired.Connection]time.Time),
		last:    make(map[[2]string]time.Time),
		push:    newMobilePush(s),
	}
}

// emitMobileAgentNotification publishes an agent alert worded by buildAgentNotificationOptions
// from req, as Orca's hosts word every agent-task-complete alert with buildNotificationOptions.
func (s *runtimeServer) emitMobileAgentNotification(worktreeID, paneKey, state string, req agentNotificationRequest) {
	n := s.mobileNotifications
	if n == nil || worktreeID == "" {
		return
	}
	switch state {
	case "waiting", "blocked", "needs-input":
		state = "needs-input"
	case "done", "finished":
		state = "finished"
	default:
		return
	}
	if !s.mobileAgentNotificationEnabled(worktreeID, state) {
		return
	}
	title, body := buildAgentNotificationOptions(req)
	// Both the socket and provider payload use these IDs to deduplicate the same alert.
	n.publish(mobileNotification{
		Type: "notification", Source: "agent-task-complete", Title: title, Body: body,
		AgentState: state, WorktreeID: worktreeID, PaneKey: paneKey,
	})
}

func (s *runtimeServer) mobileAgentNotificationEnabled(worktreeID, state string) bool {
	store := s.catalog.currentStore()
	if store == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var settings struct {
		Notifications struct {
			Enabled           *bool `json:"enabled"`
			AgentNeedsInput   *bool `json:"agentNeedsInput"`
			AgentTaskComplete *bool `json:"agentTaskComplete"`
		} `json:"notifications"`
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) > 0 && json.Unmarshal(raw, &settings) != nil {
		return false
	}
	p := settings.Notifications
	if p.Enabled != nil && !*p.Enabled ||
		state == "needs-input" && p.AgentNeedsInput != nil && !*p.AgentNeedsInput ||
		state == "finished" && p.AgentTaskComplete != nil && !*p.AgentTaskComplete {
		return false
	}
	var ui struct {
		Muted map[string]bool `json:"notificationsMutedByWorktree"`
	}
	raw, err = store.ReadRawDomain(ctx, "ui")
	return err == nil && (len(raw) == 0 || json.Unmarshal(raw, &ui) == nil) && !ui.Muted[worktreeID]
}

func (n *mobileNotifications) publish(event mobileNotification) {
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	for key, sent := range n.last {
		if now.Sub(sent) >= mobileNotificationCooldown {
			delete(n.last, key)
		}
	}
	event.AttentionKey = event.PaneKey
	subject := event.AttentionKey
	if subject == "" {
		subject = event.WorktreeID
	}
	key := [2]string{subject, event.AgentState}
	if _, duplicate := n.last[key]; duplicate {
		return
	}
	n.last[key] = now
	n.seq++
	event.Seq, event.Epoch, event.EmittedAt = n.seq, n.epoch, now.UnixMilli()
	event.ID = n.epoch + ":" + strconv.FormatUint(n.seq, 10)
	event.DesktopAway = true
	for conn, reported := range n.present {
		if conn.Context().Err() != nil || now.Sub(reported) >= mobileDesktopPresenceTTL {
			delete(n.present, conn)
		} else {
			event.DesktopAway = false
		}
	}
	n.replay[(n.seq-1)%mobileNotificationReplayLimit] = event
	if len(n.subs) != 0 {
		data, _ := json.Marshal(event)
		for id, sub := range n.subs {
			select {
			case sub.events <- data:
			default:
				delete(n.subs, id)
				close(sub.events)
			}
		}
	}
	n.push.enqueue(event)
}

func (n *mobileNotifications) missed(since uint64, epoch *string) []mobileNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	if epoch != nil && *epoch != n.epoch {
		since = 0
	}
	if since >= n.seq {
		return []mobileNotification{}
	}
	if n.seq-since > mobileNotificationReplayLimit {
		since = n.seq - mobileNotificationReplayLimit
	}
	out := make([]mobileNotification, 0, n.seq-since)
	for i := since; i < n.seq; i++ {
		out = append(out, n.replay[i%mobileNotificationReplayLimit])
	}
	return out
}

func (s *runtimeServer) handleMobileNotificationStream(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	n := s.mobileNotifications
	send := func(result any, failure *orcarpc.RPCError) error {
		data, _ := json.Marshal(result)
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: failure == nil, Result: data, Error: failure, Meta: &orcarpc.EnvelopeMeta{RuntimeID: s.id}})
		return c.SendText(ctx, b)
	}
	if n == nil {
		return send(nil, rpcError("runtime_error", "Mobile notifications unavailable"))
	}
	switch req.Method {
	case "notifications.reportDesktopPresence":
		var p struct {
			Away *bool `json:"away"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Away == nil {
			return send(nil, rpcError("invalid_argument", "away is required"))
		}
		recorded := c.Principal().Scope == "runtime" && c.Context().Err() == nil
		if recorded {
			n.mu.Lock()
			if *p.Away {
				delete(n.present, c)
			} else {
				n.present[c] = time.Now()
			}
			n.mu.Unlock()
		}
		return send(map[string]bool{"recorded": recorded}, nil)
	case "notifications.unsubscribe":
		var p struct {
			ID string `json:"subscriptionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
			return send(nil, rpcError("invalid_argument", "subscriptionId is required"))
		}
		n.unsubscribe(c, p.ID)
		return send(map[string]bool{"unsubscribed": true}, nil)
	}
	// A ready frame is sent before draining anything published during subscription setup.
	id := "notifications-" + rand.Text()
	sub := &clientEventSubscriber{conn: c, reqID: req.ID, events: make(chan json.RawMessage, clientEventQueueSize)}
	n.mu.Lock()
	n.subs[id] = sub
	n.mu.Unlock()
	ready, _ := json.Marshal(map[string]string{"type": "ready", "subscriptionId": id, "epoch": n.epoch})
	if err := s.sendClientEvent(ctx, sub, ready, true); err != nil {
		n.removeSubscription(id, sub)
		return err
	}
	go func() {
		ctx := c.Context()
		defer n.removeSubscription(id, sub)
		for {
			select {
			case <-ctx.Done():
				return
			case data, open := <-sub.events:
				if !open {
					_ = s.sendClientEvent(ctx, sub, json.RawMessage(`{"type":"end"}`), false)
					return
				}
				if s.sendClientEvent(ctx, sub, data, true) != nil {
					return
				}
			}
		}
	}()
	return nil
}

func (n *mobileNotifications) unsubscribe(c *paired.Connection, id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if sub := n.subs[id]; sub != nil && sub.conn == c {
		delete(n.subs, id)
		close(sub.events)
	}
}

func (n *mobileNotifications) removeSubscription(id string, sub *clientEventSubscriber) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.subs[id] == sub {
		delete(n.subs, id)
		close(sub.events)
	}
}

func (s *runtimeServer) dispatchMobileNotifications(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	n := s.mobileNotifications
	if n == nil {
		return nil, rpcError("runtime_error", "Mobile notifications unavailable")
	}
	switch req.Method {
	case "notifications.getMissedSince":
		var p struct {
			Since *uint64 `json:"lastSeenSeq"`
			Epoch *string `json:"epoch"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Since == nil || *p.Since > (1<<53)-1 {
			return nil, rpcError("invalid_argument", "lastSeenSeq must be a non-negative safe integer")
		}
		return map[string]any{"epoch": n.epoch, "notifications": n.missed(*p.Since, p.Epoch)}, nil
	case "notifications.pushCoverage":
		var p struct {
			Subject string   `json:"subject"`
			Digests []string `json:"tokenDigests"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Subject == "" || len(p.Subject) > 4096 || p.Digests == nil || len(p.Digests) > 64 {
			return nil, rpcError("invalid_argument", "Invalid push coverage request")
		}
		for _, digest := range p.Digests {
			if len(digest) == 0 || len(digest) > 128 {
				return nil, rpcError("invalid_argument", "Invalid push coverage token digest")
			}
		}
		covered := []string{}
		if principal != nil && principal.Scope == "runtime" {
			covered = n.push.covered(p.Subject, p.Digests)
		}
		return map[string][]string{"coveredTokenDigests": covered}, nil
	case "notifications.registerPush", "notifications.unregisterPush", "notifications.testPush":
		return n.push.dispatch(ctx, principal, req)
	default:
		return nil, rpcError("invalid_argument", strings.TrimPrefix(req.Method, "notifications.")+" requires a paired WebSocket")
	}
}
