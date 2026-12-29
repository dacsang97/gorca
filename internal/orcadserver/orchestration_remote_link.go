package orcadserver

// The home side of work on paired servers: the connection to each, and the loop that pulls what
// they queued for this Orca and resends what they have not yet confirmed.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	remoteConnectTimeout = 20 * time.Second
	remoteMutateTimeout  = 180 * time.Second
	remoteStopTimeout    = 60 * time.Second
	remoteReadTimeout    = 15 * time.Second
	remotePullWait       = 20 * time.Second
	remotePullTimeout    = 35 * time.Second
	remoteBackoffMax     = time.Minute
	remoteCatalogEvery   = 5 * time.Second
	// remoteListenFor keeps pulling after the last use of a link, for late mail and follow-ups.
	remoteListenFor = 7 * 24 * time.Hour
	remoteForgetFor = 30 * 24 * time.Hour
)

// pairingPin tells one pairing with a server from a later one: work belongs to the pairing it
// was started under, which is how the server knows this Orca.
type pairingPin struct {
	PublicKey string `json:"publicKey"`
	DeviceID  string `json:"deviceId,omitempty"`
	TokenHash string `json:"tokenHash"`
}

func pinOf(r orcarpc.ResolvedRemoteEnvironment) pairingPin {
	sum := sha256.Sum256([]byte(r.DeviceToken))
	return pairingPin{PublicKey: r.PublicKeyB64, DeviceID: r.PairedDeviceID, TokenHash: hex.EncodeToString(sum[:])}
}

func (p pairingPin) same(o pairingPin) bool {
	return p.PublicKey == o.PublicKey && (p.TokenHash == o.TokenHash || p.DeviceID != "" && p.DeviceID == o.DeviceID)
}

// remoteLink ties one Run of this Orca to the Run a paired server keeps for its workers.
type remoteLink struct {
	ConversationID string     `json:"conversationId"`
	RunID          string     `json:"runId,omitempty"` // "" for work outside any Run
	WireRunID      string     `json:"wireRunId"`       // what the server knows the Run as
	ServerID       string     `json:"serverId"`
	ServerName     string     `json:"serverName"`
	Pairing        pairingPin `json:"pairing"`
	PeerRunID      string     `json:"peerRunId,omitempty"`
	LastSequence   int64      `json:"lastSequence,omitempty"`
	Closed         string     `json:"closed,omitempty"`
	// CancelRequest: this Orca gave the Run up; the server still has to stop its workers.
	CancelRequest string `json:"cancelRequest,omitempty"`
	UsedAt        int64  `json:"usedAt"`
}

func (l *remoteLink) envelope(label, requestID string) orcarpc.OrchestrationEnvelope {
	return orcarpc.OrchestrationEnvelope{
		ContractVersion: orcarpc.OrchestrationContractVersion,
		RequestID:       requestID,
		PeerRun:         &orcarpc.OrchestrationPeerRun{RunID: l.WireRunID, ConversationID: l.ConversationID, Label: label},
	}
}

func (h *orchestrationHub) linkLocked(conversationID string) *remoteLink {
	for _, l := range h.state.Federation.Links {
		if l.ConversationID == conversationID {
			return l
		}
	}
	return nil
}

type remoteServer struct {
	id, name string
	pin      pairingPin
}

// remoteServerState is the loop's memory of one server (guarded by remoteOrchestration.mu).
type remoteServerState struct {
	connMu sync.Mutex // held while connecting, so callers share one connection
	client *orcarpc.Client
	pin    pairingPin

	pulling, sending      bool
	pullAfter, sendAfter  time.Time
	pullFailed, sendFails int
}

type remoteOrchestration struct {
	s       *runtimeServer
	mu      sync.Mutex
	servers map[string]*remoteServerState
	// sendingNow holds the starts and messages being sent, by id (claim).
	sendingNow map[string]bool
	wake       chan struct{}
	catalog    time.Time
}

func (s *runtimeServer) remoteOrchestration() *remoteOrchestration {
	s.remoteOrchOnce.Do(func() {
		s.remoteOrch = &remoteOrchestration{
			s: s, servers: map[string]*remoteServerState{}, sendingNow: map[string]bool{}, wake: make(chan struct{}, 1),
		}
	})
	return s.remoteOrch
}

func (r *remoteOrchestration) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *remoteOrchestration) start(ctx context.Context) {
	if r.s.orchestration == nil {
		return
	}
	go func() {
		defer r.closeAll()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			r.pass(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-r.wake:
			}
		}
	}()
}

func (r *remoteOrchestration) closeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range r.servers {
		if st.client != nil {
			_ = st.client.Close()
			st.client = nil
		}
	}
}

func (r *remoteOrchestration) stateLocked(serverID string) *remoteServerState {
	st := r.servers[serverID]
	if st == nil {
		st = &remoteServerState{}
		r.servers[serverID] = st
	}
	return st
}

// pass starts a pull or a send for each server that needs one and has none under way.
func (r *remoteOrchestration) pass(ctx context.Context) {
	h := r.s.orchestration
	h.mu.Lock()
	listen, owed := h.remoteNeedsLocked(time.Now())
	h.mu.Unlock()
	if len(listen) == 0 && len(owed) == 0 {
		return
	}
	r.checkPairings(ctx)
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := range listen {
		st := r.stateLocked(id)
		if st.pulling || now.Before(st.pullAfter) {
			continue
		}
		st.pulling = true
		go func() {
			err := r.pull(ctx, id)
			r.mu.Lock()
			st.pulling = false
			st.pullFailed, st.pullAfter = nextTry(st.pullFailed, err)
			r.mu.Unlock()
			r.kick()
		}()
	}
	for id := range owed {
		st := r.stateLocked(id)
		if st.sending || now.Before(st.sendAfter) {
			continue
		}
		st.sending = true
		go func() {
			err := r.sendOwed(ctx, id)
			r.mu.Lock()
			st.sending = false
			st.sendFails, st.sendAfter = nextTry(st.sendFails, err)
			r.mu.Unlock()
		}()
	}
}

func nextTry(failures int, err error) (int, time.Time) {
	if err == nil {
		return 0, time.Time{}
	}
	wait := min(time.Second<<min(failures, 6), remoteBackoffMax)
	return failures + 1, time.Now().Add(wait)
}

// remoteNeedsLocked lists the servers to listen to and those that something is still owed.
func (h *orchestrationHub) remoteNeedsLocked(now time.Time) (listen, owed map[string]bool) {
	listen, owed = map[string]bool{}, map[string]bool{}
	recent := now.Add(-remoteListenFor).UnixMilli()
	f := &h.state.Federation
	if len(f.Links) == 0 && len(f.Mail) == 0 {
		return listen, owed
	}
	for _, l := range f.Links {
		if l.Closed != "" {
			continue
		}
		if l.UsedAt > recent {
			listen[l.ServerID] = true
		}
		if l.CancelRequest != "" {
			owed[l.ServerID] = true
		}
	}
	for _, c := range f.Mail {
		if c.Home && c.Closed == "" && c.UsedAt > recent {
			listen[c.ServerID] = true
		}
	}
	for _, w := range h.state.Workers {
		if w == nil || w.Remote == nil {
			continue
		}
		l := h.linkLocked(w.Remote.ConversationID)
		if l == nil || l.Closed != "" {
			continue
		}
		if workerStillLive(w.Status) {
			listen[l.ServerID] = true
		}
		if w.Remote.Start != nil || w.Remote.StopRequest != "" && w.Remote.DispatchID != "" {
			owed[l.ServerID] = true
		}
	}
	for _, m := range h.state.Messages {
		if serverID := h.outboxServerLocked(m); serverID != "" {
			owed[serverID] = true
		}
	}
	return listen, owed
}

// ---------- servers and connections ----------

func readRemoteServers(root string) (orcarpc.SavedRemoteCatalog, *orcarpc.RPCError) {
	cat, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		return cat, rpcError("remote_runtime_unavailable", "Could not read this Orca's paired servers")
	}
	return cat, nil
}

// server resolves --on: a paired server's name or id.
func (r *remoteOrchestration) server(selector string) (remoteServer, *orcarpc.RPCError) {
	want := strings.TrimPrefix(strings.TrimSpace(selector), "id:")
	cat, rpcErr := readRemoteServers(r.s.root)
	if rpcErr != nil {
		return remoteServer{}, rpcErr
	}
	var found []orcarpc.SavedRemoteSummary
	for _, sum := range cat.Summaries() {
		if sum.ID == want {
			found = []orcarpc.SavedRemoteSummary{sum}
			break
		}
		if strings.EqualFold(sum.Name, want) {
			found = append(found, sum)
		}
	}
	switch {
	case len(found) == 0:
		return remoteServer{}, rpcError("not_found", r.s.botCLIText("No paired server named "+want+" on this computer; see `orca host list`. No effects were applied."))
	case len(found) > 1:
		ids := make([]string, len(found))
		for i, sum := range found {
			ids[i] = sum.ID
		}
		return remoteServer{}, rpcError("invalid_argument", fmt.Sprintf("Several paired servers are named %s; pass --on with an id: %s", want, strings.Join(ids, ", ")))
	case found[0].Unavailable != "":
		return remoteServer{}, rpcError("remote_runtime_unavailable", found[0].Name+" cannot be reached directly from this computer: "+found[0].Unavailable)
	}
	resolved, err := cat.Resolve(found[0].ID)
	if err != nil {
		return remoteServer{}, rpcError("remote_runtime_unavailable", err.Error())
	}
	return remoteServer{id: resolved.ID, name: firstNonempty(resolved.Name, resolved.ID), pin: pinOf(resolved)}, nil
}

// connect returns the shared connection to a server, checked once to take work from here: an
// older GOrca lists these capabilities but answers without them.
func (r *remoteOrchestration) connect(ctx context.Context, srv remoteServer) (*orcarpc.Client, error) {
	r.mu.Lock()
	st := r.stateLocked(srv.id)
	r.mu.Unlock()
	st.connMu.Lock()
	defer st.connMu.Unlock()

	cat, rpcErr := readRemoteServers(r.s.root)
	if rpcErr != nil {
		return nil, rpcErr
	}
	resolved, err := cat.Resolve(srv.id)
	if err != nil {
		return nil, err
	}
	pin := pinOf(resolved)
	if !pin.same(srv.pin) {
		return nil, rpcError("server_pairing_changed", "The pairing with "+srv.name+" was re-made since this work began")
	}
	r.mu.Lock()
	client, known := st.client, st.pin
	r.mu.Unlock()
	if client != nil && client.WS.IsConnected() && known == pin {
		return client, nil
	}
	if client != nil {
		_ = client.Close()
	}
	dialCtx, cancel := context.WithTimeout(ctx, remoteConnectTimeout)
	defer cancel()
	client, err = cat.ConnectResolved(dialCtx, resolved, orcarpc.ConnectOptions{
		RemoteHTTPClient: r.s.remoteHTTPClient(resolved.URL), DisableReconnect: true,
	})
	if err != nil {
		return nil, err
	}
	if client.RuntimeID == r.s.id {
		_ = client.Close()
		return nil, rpcError("invalid_argument", srv.name+" is this computer; leave out --on")
	}
	var probe struct {
		Items *[]json.RawMessage `json:"items"`
	}
	err = client.WS.Call(dialCtx, "orchestration.peerMailPull", map[string]any{"waitMs": 0}, &probe)
	var refused *orcarpc.RPCError
	if err == nil && probe.Items == nil || errors.As(err, &refused) && (refused.Code == "method_not_found" || refused.Code == "unknown_method") {
		_ = client.Close()
		return nil, rpcError("server_mail_unsupported", srv.name+" runs an older version that cannot take work or mail from another computer. Update it there, then try again. Nothing was sent.")
	}
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	r.mu.Lock()
	st.client, st.pin = client, pin
	r.mu.Unlock()
	return client, nil
}

// remoteFailure is a call that got no usable answer. sent: the server may have acted on it.
type remoteFailure struct {
	server string
	sent   bool
	err    error
}

// tryLater reports an answer that says nothing about the command: the connection dropped under
// it, or the server (or this Orca's own list of servers) could not take it just now.
func tryLater(err error) (*orcarpc.RPCError, bool) {
	var answer *orcarpc.RPCError
	if !errors.As(err, &answer) {
		return nil, false
	}
	switch answer.Code {
	case "disconnected", "update_busy", "runtime_timeout", "remote_runtime_unavailable":
		return answer, true
	}
	return answer, false
}

func (f *remoteFailure) Error() string {
	if f.sent {
		return fmt.Sprintf("%s did not answer (%v), so this Orca cannot tell whether the command reached it", f.server, f.err)
	}
	return fmt.Sprintf("%s could not be reached (%v). Make sure Orca is running on %s, then try again", f.server, f.err, f.server)
}

func (f *remoteFailure) rpc() *orcarpc.RPCError {
	if f.sent && errors.Is(f.err, context.DeadlineExceeded) {
		return rpcError("runtime_timeout", f.Error())
	}
	return rpcError("remote_runtime_unavailable", f.Error())
}

// call runs one method on a server. The error is an *orcarpc.RPCError when the call was refused
// for good, so it had no effect, else a *remoteFailure: what is owed is then sent again.
func (r *remoteOrchestration) call(ctx context.Context, srv remoteServer, method string, params any, env orcarpc.OrchestrationEnvelope, timeout time.Duration, out any) error {
	client, err := r.connect(ctx, srv)
	if err != nil {
		if refused, later := tryLater(err); refused != nil && !later {
			return refused
		}
		return &remoteFailure{server: srv.name, err: err}
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err = client.WS.CallWithEnvelope(callCtx, method, params, env, out)
	if err == nil {
		return nil
	}
	if answer, later := tryLater(err); answer != nil {
		if !later {
			return answer
		}
		if answer.Code != "disconnected" {
			// It answered, so the connection is good and nothing was done.
			return &remoteFailure{server: srv.name, err: err}
		}
	}
	if ctx.Err() == nil {
		// Nothing is known about this connection now; the next call opens another.
		r.mu.Lock()
		if st := r.stateLocked(srv.id); st.client == client {
			st.client = nil
		}
		r.mu.Unlock()
		_ = client.Close()
	}
	return &remoteFailure{server: srv.name, sent: true, err: err}
}

// remoteRPCError is what a command that a server refused or never answered reports.
func remoteRPCError(err error) *orcarpc.RPCError {
	var refused *orcarpc.RPCError
	if errors.As(err, &refused) {
		return refused
	}
	var failed *remoteFailure
	if errors.As(err, &failed) {
		return failed.rpc()
	}
	return rpcError("runtime_error", err.Error())
}

// ---------- pairings that ended ----------

// checkPairings closes work on servers that were removed or paired anew: the server no longer
// knows this Orca as the one that started it, so nothing more will come.
func (r *remoteOrchestration) checkPairings(ctx context.Context) {
	r.mu.Lock()
	due := time.Since(r.catalog) >= remoteCatalogEvery
	if due {
		r.catalog = time.Now()
	}
	r.mu.Unlock()
	if !due {
		return
	}
	cat, err := orcarpc.ReadSavedRemoteCatalog(r.s.root)
	if err != nil {
		return // unreadable now says nothing about the pairings
	}
	listed := map[string]bool{}
	for _, sum := range cat.Summaries() {
		listed[sum.ID] = true
	}
	for _, rec := range cat.Unreadable {
		listed[rec.ID] = true
	}
	ended := func(serverID, name string, pin pairingPin) string {
		if !listed[serverID] {
			return name + " was removed from this Orca's paired servers."
		}
		resolved, err := cat.Resolve(serverID)
		if err == nil && !pinOf(resolved).same(pin) {
			return "The pairing with " + name + " was re-made."
		}
		return ""
	}
	h := r.s.orchestration
	var wake, unsent []orchMessage
	changed := false
	h.mu.Lock()
	for _, l := range h.state.Federation.Links {
		if l.Closed != "" {
			continue
		}
		reason := ended(l.ServerID, l.ServerName, l.Pairing)
		if reason == "" {
			continue
		}
		l.Closed, l.CancelRequest, changed = reason, "", true
		for _, w := range h.state.Workers {
			if w == nil || w.Remote == nil || w.Remote.ConversationID != l.ConversationID {
				continue
			}
			w.Remote.Start, w.Remote.StopRequest = nil, ""
			if workerStillLive(w.Status) {
				wake = append(wake, r.failWorkerLocked(w, reason))
			}
		}
	}
	for _, c := range h.state.Federation.Mail {
		if !c.Home || c.Closed != "" || c.Pairing == nil {
			continue
		}
		if reason := ended(c.ServerID, firstNonempty(c.RemoteLabel, c.ServerID), *c.Pairing); reason != "" {
			for _, m := range h.state.Messages {
				if h.outboxServerLocked(m) != "" && m.To == peerAddress(c.ConversationID) {
					m.Relayed = true
					unsent = append(unsent, *m)
				}
			}
			c.Closed, changed = reason, true
		}
	}
	if changed {
		h.saveLocked()
	}
	h.mu.Unlock()
	r.told(ctx, wake)
	for _, m := range unsent {
		r.mailRefused(ctx, m, "It was not delivered: the server never confirmed it, and its pairing ended.")
	}
}

// told delivers imported mail and refreshes whoever shows workers.
func (r *remoteOrchestration) told(ctx context.Context, wake []orchMessage) {
	if len(wake) == 0 {
		return
	}
	for _, msg := range wake {
		r.s.deliverMail(ctx, msg, nil)
	}
	r.s.orchestrationChanged()
}

func (s *runtimeServer) orchestrationChanged() {
	s.orchestration.broadcastDockUpdate(s.id)
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "agentOrchestrationChanged"})
}
