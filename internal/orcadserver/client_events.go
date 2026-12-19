package orcadserver

import (
	"context"
	"encoding/json"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const clientEventQueueSize = 64

type clientEventSubscriber struct {
	windowReplies map[string]chan bool
	focused       bool
	conn          *paired.Connection
	reqID         string
	events        chan json.RawMessage
}

type terminalSleepClientEvent struct {
	Type            string   `json:"type"`
	WorktreeID      string   `json:"worktreeId"`
	Generation      uint64   `json:"generation"`
	Phase           string   `json:"phase"`
	PTYIDs          []string `json:"ptyIds"`
	TerminalHandles []string `json:"terminalHandles"`
}

func (s *runtimeServer) subscribeClientEvents(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	subID, err := orcad.NewUUIDv4()
	if err != nil {
		return err
	}
	sub := &clientEventSubscriber{conn: c, reqID: req.ID, events: make(chan json.RawMessage, clientEventQueueSize)}
	ready, _ := json.Marshal(map[string]any{
		"type":           "ready",
		"subscriptionId": subID,
		"snapshot":       map[string]any{"sshStates": []any{}},
	})

	// Register before writing ready so transitions during the handshake queue up,
	// but start the sender only after ready is on the wire.
	s.clientEventsMu.Lock()
	if s.clientEvents == nil {
		s.clientEvents = make(map[string]*clientEventSubscriber)
	}
	s.clientEvents[subID] = sub
	s.clientEventsMu.Unlock()
	if err := s.sendClientEvent(ctx, sub, ready, true); err != nil {
		s.unsubscribeClientEvents(c, subID)
		return err
	}
	go s.forwardClientEvents(subID, sub)
	return nil
}

func (s *runtimeServer) forwardClientEvents(subID string, sub *clientEventSubscriber) {
	c := sub.conn
	ctx := c.Context()
	defer s.unsubscribeClientEvents(c, subID)
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-sub.events:
			if !ok {
				_ = s.sendClientEvent(ctx, sub, json.RawMessage(`{"type":"end"}`), false)
				return
			}
			if err := s.sendClientEvent(ctx, sub, event, true); err != nil {
				return
			}
		}
	}
}

func (s *runtimeServer) sendClientEvent(ctx context.Context, sub *clientEventSubscriber, event json.RawMessage, streaming bool) error {
	b, err := json.Marshal(orcarpc.Response{ID: sub.reqID, OK: true, Streaming: streaming, Result: event, Meta: &orcarpc.EnvelopeMeta{RuntimeID: s.id}})
	if err != nil {
		return err
	}
	return sub.conn.SendText(ctx, b)
}

func (s *runtimeServer) unsubscribeClientEvents(c *paired.Connection, subID string) {
	s.clientEventsMu.Lock()
	defer s.clientEventsMu.Unlock()
	if sub := s.clientEvents[subID]; sub != nil && sub.conn == c {
		delete(s.clientEvents, subID)
		close(sub.events)
	}
}

// emitTerminalSleepState publishes the upstream started, committed, cancelled,
// or woken phase without waiting for client connections to write.
func (s *runtimeServer) emitTerminalSleepState(worktreeID string, generation uint64, phase string, handles []string) {
	if handles == nil {
		handles = []string{}
	}
	s.emitClientEvent(terminalSleepClientEvent{
		Type: "worktreeTerminalSleepState", WorktreeID: worktreeID, Generation: generation,
		Phase: phase, PTYIDs: []string{}, TerminalHandles: handles,
	})
}

func (s *runtimeServer) hasClientEventSubscribers() bool {
	if s == nil {
		return false
	}
	s.clientEventsMu.Lock()
	defer s.clientEventsMu.Unlock()
	return len(s.clientEvents) > 0
}

func (s *runtimeServer) emitReposChanged() {
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "reposChanged"})
}

func (s *runtimeServer) emitWorktreesChanged(repoID string) {
	s.emitClientEvent(struct {
		Type   string `json:"type"`
		RepoID string `json:"repoId"`
	}{Type: "worktreesChanged", RepoID: repoID})
}

func (s *runtimeServer) emitWorktreeRowsChanged() {
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "worktreeRowsChanged"})
}

func (s *runtimeServer) emitAgentListChanged() {
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "agentListChanged"})
}

func (s *runtimeServer) emitRelayHostsChanged() {
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "relayHostsChanged"})
}

func (s *runtimeServer) emitRelayHostRowsChanged(hostID string) {
	s.emitClientEvent(struct {
		Type   string `json:"type"`
		HostID string `json:"hostId"`
	}{Type: "relayHostRowsChanged", HostID: hostID})
}

func (s *runtimeServer) emitAutomationsChanged(selector any, reason string) {
	if s == nil {
		return
	}
	ev := map[string]any{
		"type": "automationsChanged",
	}
	if reason != "" {
		ev["reason"] = reason
	}
	if selector != nil {
		ev["selector"] = selector
	}
	s.emitClientEvent(ev)
}

func (s *runtimeServer) emitClientEvent(event any) {
	s.clientEventsMu.Lock()
	defer s.clientEventsMu.Unlock()
	if len(s.clientEvents) == 0 {
		return
	}
	data, _ := json.Marshal(event)
	for id, sub := range s.clientEvents {
		select {
		case sub.events <- data:
		default:
			// End a lagging stream rather than dropping events silently or
			// letting a stalled client block the runtime.
			delete(s.clientEvents, id)
			close(sub.events)
		}
	}
}
