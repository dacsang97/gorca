package orcadserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	capDelegatedMobileDevices       = "pairing.delegated-mobile-devices.v1"
	capDelegatedMobileDevicesOrigin = "pairing.delegated-mobile-devices-origin.v1"
	capWorktreeRowsChangedEvent     = "worktree.rows-changed-event.v1"
	capStagedReply                  = "rpc.staged-reply.v1"
	capCompressedFrames             = "transport.compressed-frames.v1"
	capBrowserClientHost            = "browser.client-host.v1"

	relayProbeTimeout       = 4 * time.Second
	relayConnectTimeout     = 12 * time.Second
	relayWatchTick          = 3 * time.Second
	relaySwallowTombstoneMS = 60_000
	relayMaxTombstones      = 256
)

const (
	noLanRouteGuidance = "This server only listens on itself, so your phone can’t reach it on your network. Pair your phone with Orca Relay on your computer, or open this server to your network."
)

// pairedDesktopOnlyMethods mirrors upstream `PAIRED_DESKTOP_METHODS`: methods a phone calls that
// must ALWAYS be answered by the paired desktop itself, even if `executionHost` names a remote server.
var pairedDesktopOnlyMethods = map[string]bool{
	"mobileWeb.bundle.brotliRange":            true,
	"mobileWeb.bundle.chunk":                  true,
	"mobileWeb.bundle.localeCatalog":          true,
	"mobileWeb.bundle.manifest":               true,
	"mobileWeb.bundle.range":                  true,
	"notifications.getMissedSince":            true,
	"notifications.registerPush":              true,
	"notifications.subscribe":                 true,
	"notifications.testPush":                  true,
	"notifications.unregisterPush":            true,
	"notifications.unsubscribe":               true,
	"notifications.reportDesktopPresence":     true,
	"pairing.getEndpoints":                    true,
	"pairing.getDirectEndpoints":              true,
	"pairing.provisionRelay":                  true,
	"pairing.registerDeviceKey":               true,
	"pairing.exchangeTicket":                  true,
	"bots.shared.phoneList":                   true,
	"bots.shared.phoneProvision":              true,
	"bots.shared.phoneAccept":                 true,
	"bots.shared.phoneDecline":                true,
	"mobileRelay.hosts.list":                  true,
	"mobileRelay.hosts.worktrees":             true,
	"mobileRelay.hosts.unwatchRows":           true,
	"mobileRelay.projectSections":             true,
	"speech.dictation.cancel":                 true,
	"speech.dictation.chunk":                  true,
	"speech.dictation.finish":                 true,
	"speech.dictation.setup":                  true,
	"speech.dictation.start":                  true,
	"speech.models.delete":                    true,
	"speech.models.download":                  true,
	"speech.models.list":                      true,
	"runtime.clientCapabilities.update":       true,
	"runtime.clientEvents.subscribe":          true,
	"runtime.clientEvents.unsubscribe":        true,
	"diagnostics.memory":                      true,
	"stats.summary":                           true,
	"ui.get":                                  true,
	"ui.recordFeatureInteraction":             true,
	"ui.set":                                  true,
	"ui.setCollapsed":                         true,
	"accounts.consumeCodexResetCredit":        true,
	"accounts.hostSignInCancel":               true,
	"accounts.hostSignInStart":                true,
	"accounts.hostSignInSubmitCode":           true,
	"accounts.hostSignInWait":                 true,
	"accounts.list":                           true,
	"accounts.renameClaude":                   true,
	"accounts.renameCodex":                    true,
	"accounts.selectClaude":                   true,
	"accounts.selectCodex":                    true,
	"accounts.selectCodexForTarget":           true,
	"accounts.selectData":                     true,
	"accounts.subscribe":                      true,
	"accounts.unsubscribe":                    true,
	"settings.get":                            true,
	"settings.getTerminalQuickCommands":       true,
	"settings.mutateNativeChatSessionOptions": true,
	"settings.update":                         true,
	"settings.updateTerminalQuickCommands":    true,
	"terminal.getAutoRestoreFit":              true,
	"terminal.setAutoRestoreFit":              true,
	"sidebarInputs.repoIcons":                 true,
	"sidebarInputs.read":                      true,
}

func isPairedDesktopMethod(method string) bool {
	if pairedDesktopOnlyMethods[method] {
		return true
	}
	return strings.HasPrefix(method, "github.project.") || strings.HasPrefix(method, "managedServer.")
}

type mobileRelayHostWire struct {
	HostID               string `json:"hostId"`
	Label                string `json:"label"`
	Health               string `json:"health"`
	Relay                string `json:"relay"`
	UnavailableOnDesktop bool   `json:"unavailableOnDesktop,omitempty"`
	InstallationID       string `json:"installationId,omitempty"`
	RowChanges           bool   `json:"rowChanges,omitempty"`
}

type mobileRelayPeer struct {
	envID        string
	url          string
	token        string
	pubKeyB64    string
	client       *orcarpc.Client
	status       orcarpc.StatusResult
	eventsCancel context.CancelFunc

	grantsMu    sync.Mutex
	grants      map[string]paired.DelegatedMobileDeviceGrant
	refused     map[string]bool
	syncedFence string
	lastRowHash string
}

type relayedOpenRequest struct {
	swallow       bool
	hostStreamIDs []uint32
}

type mobileRelayPhoneLink struct {
	key         string
	conn        *paired.Connection
	envID       string
	phoneDevice string
	phoneToken  string
	hostToken   string
	ws          *orcarpc.WSClient

	mu                sync.Mutex
	closed            bool
	openRequests      map[string]*relayedOpenRequest
	swallowTombstones map[string]int64
	streamIDs         map[uint32]uint32
}

type mobileDesktopRelay struct {
	server           *runtimeServer
	clientInstanceID string

	mu            sync.Mutex
	peers         map[string]*mobileRelayPeer
	links         map[string]*mobileRelayPhoneLink
	lastFileStamp string
	lastHostList  string
	closed        bool
}

func newMobileDesktopRelay(s *runtimeServer) *mobileDesktopRelay {
	return &mobileDesktopRelay{
		server:           s,
		clientInstanceID: loadOrCreateDesktopInstanceID(s.root),
		peers:            make(map[string]*mobileRelayPeer),
		links:            make(map[string]*mobileRelayPhoneLink),
	}
}

func loadOrCreateDesktopInstanceID(root string) string {
	if root == "" {
		return "gorca-" + rand.Text()
	}
	p := filepath.Join(root, "paired-desktop-instance-id")
	if raw, err := os.ReadFile(p); err == nil {
		if id := strings.TrimSpace(string(raw)); id != "" && len(id) <= 128 {
			return id
		}
	}
	id, err := orcad.NewUUIDv4()
	if err != nil || id == "" {
		id = "gorca-" + rand.Text()
	}
	_ = orcad.WritePrivateFileAtomic(p, []byte(id+"\n"))
	return id
}

func (r *mobileDesktopRelay) start(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.lastFileStamp = r.envFilesStamp()
	r.mu.Unlock()

	go func() {
		ticker := time.NewTicker(relayWatchTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				r.Close()
				return
			case <-ticker.C:
				r.tick(ctx)
			}
		}
	}()
}

func (r *mobileDesktopRelay) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	peers := make([]*mobileRelayPeer, 0, len(r.peers))
	for _, p := range r.peers {
		peers = append(peers, p)
	}
	r.peers = make(map[string]*mobileRelayPeer)
	links := make([]*mobileRelayPhoneLink, 0, len(r.links))
	for _, l := range r.links {
		links = append(links, l)
	}
	r.links = make(map[string]*mobileRelayPhoneLink)
	r.mu.Unlock()

	for _, l := range links {
		r.endLink(l, "remote_runtime_unavailable", "The paired desktop stopped relaying.")
	}
	for _, p := range peers {
		closeRelayPeer(p)
	}
}

func closeRelayPeer(p *mobileRelayPeer) {
	if p == nil {
		return
	}
	if p.eventsCancel != nil {
		p.eventsCancel()
	}
	if p.client != nil {
		_ = p.client.Close()
	}
}

func (r *mobileDesktopRelay) envFilesStamp() string {
	if r.server == nil || r.server.root == "" {
		return ""
	}
	var b strings.Builder
	for _, name := range []string{"orca-environments.json", "orca-environment-sidecar.json"} {
		if st, err := os.Stat(filepath.Join(r.server.root, name)); err == nil {
			fmt.Fprintf(&b, "%s:%d:%d;", name, st.Size(), st.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s:missing;", name)
		}
	}
	return b.String()
}

func (r *mobileDesktopRelay) tick(ctx context.Context) {
	if r == nil || r.server == nil {
		return
	}
	stamp := r.envFilesStamp()
	r.mu.Lock()
	stampChanged := stamp != r.lastFileStamp
	r.lastFileStamp = stamp
	hasPeers := len(r.peers) > 0
	r.mu.Unlock()

	hasSubs := r.server.hasClientEventSubscribers()
	if !stampChanged && !hasSubs && !hasPeers {
		return
	}

	cat, err := orcarpc.ReadSavedRemoteCatalog(r.server.root)
	if err != nil {
		return
	}
	summaries := cat.Summaries()
	keepIDs := make(map[string]bool, len(summaries))
	for _, s := range summaries {
		keepIDs[s.ID] = true
	}

	r.mu.Lock()
	var retired []string
	for envID := range r.peers {
		if !keepIDs[envID] {
			retired = append(retired, envID)
		}
	}
	r.mu.Unlock()
	for _, envID := range retired {
		r.retireEnvironment(envID)
	}

	if stampChanged || hasSubs {
		hosts := r.buildHostsList(ctx, cat, summaries)
		encoded, _ := json.Marshal(hosts)
		r.mu.Lock()
		listChanged := string(encoded) != r.lastHostList
		r.lastHostList = string(encoded)
		r.mu.Unlock()
		if stampChanged || listChanged {
			r.server.emitRelayHostsChanged()
			if stampChanged {
				r.server.emitReposChanged()
			}
		}
	}

	if hasSubs {
		for _, s := range summaries {
			if s.Unavailable != "" {
				continue
			}
			r.pollPeerRowDigest(ctx, cat, s.ID)
		}
	}
}

func (r *mobileDesktopRelay) onDevicesMutated() {
	if r == nil {
		return
	}
	r.mu.Lock()
	peers := make([]*mobileRelayPeer, 0, len(r.peers))
	for _, p := range r.peers {
		peers = append(peers, p)
	}
	r.mu.Unlock()

	for _, p := range peers {
		p.grantsMu.Lock()
		p.syncedFence = ""
		p.grants = nil
		p.refused = nil
		p.grantsMu.Unlock()
	}
}

func (r *mobileDesktopRelay) retireEnvironment(envID string) {
	r.mu.Lock()
	peer := r.peers[envID]
	delete(r.peers, envID)
	var dropLinks []*mobileRelayPhoneLink
	for k, l := range r.links {
		if l.envID == envID {
			dropLinks = append(dropLinks, l)
			delete(r.links, k)
		}
	}
	r.mu.Unlock()

	for _, l := range dropLinks {
		r.endLink(l, "remote_runtime_unavailable", "The server connection was reset.")
	}
	closeRelayPeer(peer)
}

func (s *runtimeServer) remoteHTTPClient(endpoint string) *http.Client {
	if s == nil || s.tailnet == nil || s.root == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || orcad.TailnetHost(u.Hostname()) == "" || !orcad.TailnetEnabled(s.root) {
		return nil
	}
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return orcarpc.DialTailnetWithHostFallback(
					ctx,
					network,
					address,
					orcad.TailnetEnabled(s.root),
					detectHostTailscaleIPv4() != "",
					s.tailnet.dial,
				)
			},
		},
	}
}

func (r *mobileDesktopRelay) ensurePeer(ctx context.Context, cat orcarpc.SavedRemoteCatalog, envID string) (*mobileRelayPeer, error) {
	resolved, err := cat.Resolve(envID)
	if err != nil {
		r.retireEnvironment(envID)
		return nil, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("mobile relay closed")
	}
	existing := r.peers[envID]
	if existing != nil && existing.url == resolved.URL && existing.token == resolved.DeviceToken && existing.pubKeyB64 == resolved.PublicKeyB64 && existing.client != nil && existing.client.WS != nil && existing.client.WS.IsConnected() {
		r.mu.Unlock()
		return existing, nil
	}
	r.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, relayProbeTimeout)
	defer cancel()
	cl, err := cat.Connect(probeCtx, envID, orcarpc.ConnectOptions{
		RemoteHTTPClient: r.server.remoteHTTPClient(resolved.URL),
		OnConnected: func() {
			if r.server != nil {
				r.server.emitRelayHostsChanged()
				r.server.emitRelayHostRowsChanged("runtime:" + envID)
			}
		},
		OnDisconnected: func(error) {
			if r.server != nil {
				r.server.emitRelayHostsChanged()
			}
		},
	})
	if err != nil {
		return nil, err
	}
	var st orcarpc.StatusResult
	if err := cl.Call(probeCtx, "status.get", map[string]any{}, &st); err != nil {
		_ = cl.Close()
		return nil, err
	}

	evCtx, evCancel := context.WithCancel(context.Background())
	peer := &mobileRelayPeer{
		envID:        envID,
		url:          resolved.URL,
		token:        resolved.DeviceToken,
		pubKeyB64:    resolved.PublicKeyB64,
		client:       cl,
		status:       st,
		eventsCancel: evCancel,
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		closeRelayPeer(peer)
		return nil, errors.New("mobile relay closed")
	}
	old := r.peers[envID]
	r.peers[envID] = peer
	r.mu.Unlock()

	if old != nil {
		closeRelayPeer(old)
	}
	go r.watchPeerClientEvents(evCtx, envID, cl)
	return peer, nil
}

func (r *mobileDesktopRelay) watchPeerClientEvents(ctx context.Context, envID string, cl *orcarpc.Client) {
	if cl == nil || cl.WS == nil {
		return
	}
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := cl.WS.Subscribe(subCtx, "runtime.clientEvents.subscribe", map[string]any{})
	if err != nil {
		return
	}
	hostID := "runtime:" + envID
	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-ch:
			if !ok {
				return
			}
			var ev struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			switch ev.Type {
			case "worktreeRowsChanged", "agentListChanged", "worktreesChanged":
				r.server.emitRelayHostRowsChanged(hostID)
			case "reposChanged":
				r.server.emitReposChanged()
				r.server.emitRelayHostRowsChanged(hostID)
			}
		}
	}
}

func (r *mobileDesktopRelay) pollPeerRowDigest(ctx context.Context, cat orcarpc.SavedRemoteCatalog, envID string) {
	peer, err := r.ensurePeer(ctx, cat, envID)
	if err != nil || peer == nil {
		return
	}
	if slices.Contains(peer.status.Capabilities, capWorktreeRowsChangedEvent) {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, relayProbeTimeout)
	defer cancel()
	rows, err := r.fetchStampedWorktreeRows(pctx, peer, true)
	if err != nil {
		return
	}
	snapID := computeWorktreeSnapshotID(rows)
	peer.grantsMu.Lock()
	prev := peer.lastRowHash
	peer.lastRowHash = snapID
	peer.grantsMu.Unlock()
	if prev != "" && prev != snapID {
		r.server.emitRelayHostRowsChanged("runtime:" + envID)
	}
}

func (r *mobileDesktopRelay) buildHostsList(ctx context.Context, cat orcarpc.SavedRemoteCatalog, summaries []orcarpc.SavedRemoteSummary) []mobileRelayHostWire {
	if len(summaries) == 0 {
		return []mobileRelayHostWire{}
	}
	out := make([]mobileRelayHostWire, len(summaries))
	var wg sync.WaitGroup
	for i, sum := range summaries {
		wg.Go(func() {
			label := firstNonempty(sum.Name, sum.Host, "Remote machine")
			item := mobileRelayHostWire{
				HostID: "runtime:" + sum.ID,
				Label:  label,
				Health: "disconnected",
				Relay:  "unavailable",
			}
			if sum.Unavailable != "" {
				item.Health = "error"
				item.UnavailableOnDesktop = true
				out[i] = item
				return
			}
			peer, err := r.ensurePeer(ctx, cat, sum.ID)
			if err != nil || peer == nil {
				out[i] = item
				return
			}
			item.Health = "available"
			item.RowChanges = true
			if peer.status.HostDescriptor != nil && peer.status.HostDescriptor.InstallationID != "" {
				item.InstallationID = peer.status.HostDescriptor.InstallationID
			}
			if slices.Contains(peer.status.Capabilities, capDelegatedMobileDevices) {
				item.Relay = "ready"
			} else {
				item.Relay = "update-needed"
			}
			out[i] = item
		})
	}
	wg.Wait()
	return out
}

func (r *mobileDesktopRelay) fetchStampedWorktreeRows(ctx context.Context, peer *mobileRelayPeer, coarseActivity bool) ([]map[string]any, error) {
	if peer == nil || peer.client == nil {
		return nil, errors.New("peer unavailable")
	}
	var raw json.RawMessage
	err := peer.client.Call(ctx, "worktree.ps", map[string]any{
		"limit": 10000,
		"supportsWorktreeVisibilitySourceDefaults": true,
	}, &raw)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Worktrees []map[string]any `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	hostID := "runtime:" + peer.envID
	rows := make([]map[string]any, 0, len(envelope.Worktrees))
	for _, row := range envelope.Worktrees {
		if row == nil {
			continue
		}
		if removing, _ := row["removing"].(bool); removing {
			continue
		}
		row["hostId"] = hostID
		if coarseActivity {
			// Match upstream `coarsenRelayedWorktreePsRows`: avoid snapshot churn from high-rate timestamps.
			if _, ok := row["lastOutputAt"]; ok {
				row["lastOutputAt"] = nil
			}
			if rawAgents, ok := row["agents"].([]any); ok {
				for _, item := range rawAgents {
					if agMap, ok := item.(map[string]any); ok {
						if upd, ok := agMap["updatedAt"].(float64); ok && upd > 0 {
							agMap["updatedAt"] = float64((int64(upd) / 60_000) * 60_000)
						}
					}
				}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func computeWorktreeSnapshotID(rows []map[string]any) string {
	b, _ := json.Marshal(rows)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func parseRuntimeExecutionHost(hostID string) (string, bool) {
	envID, ok := strings.CutPrefix(strings.TrimSpace(hostID), "runtime:")
	if !ok || envID == "" || len(envID) > 1024 {
		return "", false
	}
	return envID, true
}

func (r *mobileDesktopRelay) dispatchRPC(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "mobileRelay.hosts.list":
		cat, err := orcarpc.ReadSavedRemoteCatalog(r.server.root)
		if err != nil {
			return map[string]any{"hosts": []mobileRelayHostWire{}}, nil
		}
		hosts := r.buildHostsList(ctx, cat, cat.Summaries())
		encoded, _ := json.Marshal(hosts)
		r.mu.Lock()
		r.lastHostList = string(encoded)
		r.mu.Unlock()
		return map[string]any{"hosts": hosts}, nil

	case "mobileRelay.hosts.worktrees":
		var p struct {
			HostID          string  `json:"hostId"`
			AfterSnapshotID *string `json:"afterSnapshotId"`
			AcceptRowDelta  bool    `json:"acceptRowDelta"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.HostID) == "" {
			return nil, rpcError("invalid_argument", "hostId is required")
		}
		envID, ok := parseRuntimeExecutionHost(p.HostID)
		if !ok {
			return map[string]any{"worktrees": nil}, nil
		}
		cat, err := orcarpc.ReadSavedRemoteCatalog(r.server.root)
		if err != nil {
			return map[string]any{"worktrees": nil}, nil
		}
		peer, err := r.ensurePeer(ctx, cat, envID)
		if err != nil || peer == nil {
			return map[string]any{"worktrees": nil}, nil
		}
		snapshotPoll := p.AfterSnapshotID != nil || p.AcceptRowDelta
		fctx, cancel := context.WithTimeout(ctx, relayConnectTimeout)
		rows, err := r.fetchStampedWorktreeRows(fctx, peer, snapshotPoll)
		cancel()
		if err != nil {
			return map[string]any{"worktrees": nil}, nil
		}
		if !snapshotPoll {
			return map[string]any{"worktrees": rows}, nil
		}
		snapID := computeWorktreeSnapshotID(rows)
		peer.grantsMu.Lock()
		peer.lastRowHash = snapID
		peer.grantsMu.Unlock()
		if p.AfterSnapshotID != nil && *p.AfterSnapshotID != "" && *p.AfterSnapshotID == snapID {
			return map[string]any{
				"unchanged":  true,
				"snapshotId": snapID,
			}, nil
		}
		return map[string]any{
			"worktrees":  rows,
			"snapshotId": snapID,
		}, nil

	case "mobileRelay.hosts.unwatchRows":
		return map[string]any{"ok": true}, nil

	case "mobileRelay.projectSections":
		return map[string]any{"catalog": r.buildProjectSectionsCatalog(ctx)}, nil

	default:
		return map[string]any{"ok": true}, nil
	}
}

func (r *mobileDesktopRelay) buildProjectSectionsCatalog(ctx context.Context) map[string]any {
	type hostRepoInput struct {
		hostID string
		repo   map[string]any
	}
	var allInputs []hostRepoInput
	var allGroups []map[string]any

	ws := r.server.catalog.currentWorkspace()
	if localOut, rpcErr := r.server.catalog.dispatch(ctx, localrpc.Request{Method: "repo.list", Params: json.RawMessage(`{}`)}); rpcErr == nil {
		if b, err := json.Marshal(localOut); err == nil {
			var wrap struct {
				Repos []map[string]any `json:"repos"`
			}
			if json.Unmarshal(b, &wrap) == nil {
				for _, rp := range wrap.Repos {
					if rp != nil {
						allInputs = append(allInputs, hostRepoInput{hostID: "local", repo: rp})
					}
				}
			}
		}
	}
	for _, grp := range ws.ProjectGroups {
		var m map[string]any
		if b, err := json.Marshal(grp); err == nil && json.Unmarshal(b, &m) == nil && m != nil {
			delete(m, "hookSettings")
			if _, has := m["executionHostId"]; !has {
				m["executionHostId"] = "local"
			}
			allGroups = append(allGroups, m)
		}
	}

	if cat, err := orcarpc.ReadSavedRemoteCatalog(r.server.root); err == nil {
		summaries := cat.Summaries()
		type remoteData struct {
			hostID string
			repos  []map[string]any
			groups []map[string]any
		}
		fetched := make([]remoteData, len(summaries))
		var wg sync.WaitGroup
		for i, sum := range summaries {
			if sum.Unavailable != "" {
				continue
			}
			wg.Go(func() {
				peer, err := r.ensurePeer(ctx, cat, sum.ID)
				if err != nil || peer == nil || peer.client == nil {
					return
				}
				pctx, cancel := context.WithTimeout(ctx, relayProbeTimeout)
				defer cancel()
				hostID := "runtime:" + sum.ID
				var repoRaw json.RawMessage
				var repos []map[string]any
				if peer.client.Call(pctx, "repo.list", map[string]any{}, &repoRaw) == nil {
					if json.Unmarshal(repoRaw, &repos) != nil {
						var wrap struct {
							Repos []map[string]any `json:"repos"`
						}
						if json.Unmarshal(repoRaw, &wrap) == nil {
							repos = wrap.Repos
						}
					}
				}
				var grpWrap struct {
					Groups        []map[string]any `json:"groups"`
					ProjectGroups []map[string]any `json:"projectGroups"`
				}
				_ = peer.client.Call(pctx, "projectGroup.list", map[string]any{}, &grpWrap)
				grps := grpWrap.Groups
				if len(grps) == 0 {
					grps = grpWrap.ProjectGroups
				}
				for _, g := range grps {
					if g != nil {
						delete(g, "hookSettings")
						g["executionHostId"] = hostID
					}
				}
				fetched[i] = remoteData{hostID: hostID, repos: repos, groups: grps}
			})
		}
		wg.Wait()
		for _, fd := range fetched {
			if fd.hostID == "" {
				continue
			}
			for _, repo := range fd.repos {
				if repo != nil {
					allInputs = append(allInputs, hostRepoInput{hostID: fd.hostID, repo: repo})
				}
			}
			allGroups = append(allGroups, fd.groups...)
		}
	}

	reposOut := make([]map[string]any, 0, len(allInputs))
	projectsOut := make([]map[string]any, 0, len(allInputs))
	setupsOut := make([]map[string]any, 0, len(allInputs))
	projectIDByKey := make(map[string]string)

	strField := func(m map[string]any, key string) string {
		s, _ := m[key].(string)
		return s
	}

	for idx, in := range allInputs {
		rm := in.repo
		repoID := strField(rm, "id")
		repoPath := strField(rm, "path")
		if repoID == "" {
			continue
		}
		displayName := firstNonempty(strField(rm, "displayName"), strField(rm, "name"), filepath.Base(repoPath), repoID)
		badge := firstNonempty(strField(rm, "badgeColor"), "#6366f1")
		addedAt, hasAdded := rm["addedAt"].(float64)
		if !hasAdded || addedAt <= 0 {
			addedAt = float64(idx + 1)
		}
		secRepo := map[string]any{
			"id":          repoID,
			"displayName": displayName,
			"path":        repoPath,
			"badgeColor":  badge,
			"addedAt":     addedAt,
		}
		if connID, ok := rm["connectionId"].(string); ok && connID != "" {
			secRepo["connectionId"] = connID
		}
		if in.hostID != "local" {
			secRepo["executionHostId"] = in.hostID
		} else if execID := strField(rm, "executionHostId"); execID != "" {
			secRepo["executionHostId"] = execID
		}
		if pgID := strField(rm, "projectGroupId"); pgID != "" {
			secRepo["projectGroupId"] = pgID
		}
		if pgOrder, ok := rm["projectGroupOrder"].(float64); ok {
			secRepo["projectGroupOrder"] = pgOrder
		}
		if hiddenAt, ok := rm["hiddenAt"].(float64); ok {
			secRepo["hiddenAt"] = hiddenAt
		}
		reposOut = append(reposOut, secRepo)

		kind := strField(rm, "kind")
		projKey := strings.ToLower(strings.TrimSpace(displayName))
		if kind == "folder" {
			projKey = "folder:" + in.hostID + ":" + repoID
		}
		projID, exists := projectIDByKey[projKey]
		if !exists {
			projID = "proj_" + shortHashHex(projKey)
			projectIDByKey[projKey] = projID
			projectsOut = append(projectsOut, map[string]any{
				"id":          projID,
				"displayName": displayName,
			})
		}
		setup := map[string]any{
			"id":          "setup_" + shortHashHex(in.hostID+"\x00"+repoID),
			"projectId":   projID,
			"hostId":      in.hostID,
			"repoId":      repoID,
			"path":        repoPath,
			"displayName": displayName,
			"setupMethod": "none",
		}
		if kind == "folder" {
			setup["kind"] = "folder"
		}
		if in.hostID != "local" {
			setup["executionHostId"] = in.hostID
		}
		setupsOut = append(setupsOut, setup)
	}
	if allGroups == nil {
		allGroups = []map[string]any{}
	}
	return map[string]any{
		"repos":          reposOut,
		"projects":       projectsOut,
		"setups":         setupsOut,
		"projectOrderBy": "manual",
		"projectGroups":  allGroups,
	}
}

func shortHashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// ---------- Relayed `executionHost` Routing & Per-Phone Passthrough Sockets ----------

// parseRelayedExecutionTarget classifies top-level `req.ExecutionHost`:
//   - ("", false, nil): execute locally on this host
//   - (envID, true, nil): forward to remote `runtime:<envID>`
//   - ("", false, rpcErr): malformed `executionHost`
func parseRelayedExecutionTarget(req localrpc.Request) (envID string, shouldRelay bool, rpcErr *orcarpc.RPCError) {
	raw := strings.TrimSpace(string(req.ExecutionHost))
	if raw == "" || raw == "null" {
		return "", false, nil
	}
	var hostID string
	if json.Unmarshal(req.ExecutionHost, &hostID) != nil || strings.TrimSpace(hostID) == "" {
		return "", false, rpcError("invalid_argument", "Invalid executionHost")
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "local" || strings.HasPrefix(hostID, "ssh:") {
		return "", false, nil
	}
	if isPairedDesktopMethod(req.Method) {
		return "", false, nil
	}
	if targetEnv, ok := parseRuntimeExecutionHost(hostID); ok {
		return targetEnv, true, nil
	}
	return "", false, rpcError("invalid_argument", "Invalid executionHost")
}

func (r *mobileDesktopRelay) prepareForwardPairedFrame(
	ctx context.Context,
	c *paired.Connection,
	req localrpc.Request,
	rawPayload []byte,
) (handled bool, forward func(), err error) {
	envID, shouldRelay, targetErr := parseRelayedExecutionTarget(req)
	if targetErr != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: targetErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: r.server.id}})
		return true, nil, c.SendText(ctx, b)
	}
	if !shouldRelay {
		return false, nil, nil
	}
	principal := c.Principal()
	if req.DeviceToken != "" {
		if principal.CredentialKind != "" || principal.Token == "" || subtle.ConstantTimeCompare([]byte(req.DeviceToken), []byte(principal.Token)) != 1 {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("unauthorized", "Device token does not match the authenticated WebSocket session"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: r.server.id}})
			return true, nil, c.SendText(ctx, b)
		}
	}
	if authErr := authorizeCallerForMethod(&principal, req.Method); authErr != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: authErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: r.server.id}})
		return true, nil, c.SendText(ctx, b)
	}
	if principal.Scope != "mobile" {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("remote_runtime_unavailable", "This computer only relays paired mobile devices to configured servers"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: r.server.id}})
		return true, nil, c.SendText(ctx, b)
	}

	rawCopy := string(rawPayload)
	return true, func() { r.forwardPhoneRequest(c, principal, envID, req, rawCopy) }, nil
}

func (r *mobileDesktopRelay) forwardPhoneRequest(
	c *paired.Connection,
	principal paired.Principal,
	envID string,
	req localrpc.Request,
	rawFrame string,
) {
	if !r.server.admitRuntimeRPC() {
		r.replyPhoneError(c, req.ID, "runtime_update_busy", "Orcad is checking or applying an update. Try again in a moment.")
		return
	}
	defer r.server.updateAdmission.RUnlock()

	link, errCode, errMsg := r.ensurePhoneLink(c, principal, envID)
	if link == nil {
		r.replyPhoneError(c, req.ID, errCode, errMsg)
		return
	}

	outgoing, err := rewriteRelayedPhoneFrame(rawFrame, req.Method, principal.Token, link.hostToken, "")
	if err != nil {
		r.replyPhoneError(c, req.ID, "bad_request", "Invalid relayed RPC frame")
		return
	}

	link.noteForwarded(req.ID, false)
	if err := link.ws.SendRawText(outgoing); err != nil {
		r.endLink(link, "remote_runtime_unavailable", "The server connection could not take the request.")
	}
}

func (r *mobileDesktopRelay) forwardClientCapabilities(connID string, caps []string) {
	if r == nil || connID == "" {
		return
	}
	r.mu.Lock()
	var targets []*mobileRelayPhoneLink
	for _, l := range r.links {
		if l.conn != nil && l.conn.Principal().ConnectionID == connID {
			targets = append(targets, l)
		}
	}
	r.mu.Unlock()

	for _, link := range targets {
		probeID := "relay-capabilities:" + rand.Text()
		frameBytes, err := json.Marshal(map[string]any{
			"id":     probeID,
			"method": "runtime.clientCapabilities.update",
			"params": map[string]any{
				"clientCapabilities": relayedPhoneCapabilities(caps),
			},
		})
		if err != nil {
			continue
		}
		link.noteForwarded(probeID, true)
		if err := link.ws.SendRawText(string(frameBytes)); err != nil {
			r.endLink(link, "remote_runtime_unavailable", "The server connection could not take the request.")
		}
	}
}

func (r *mobileDesktopRelay) ensurePhoneLink(
	c *paired.Connection,
	principal paired.Principal,
	envID string,
) (*mobileRelayPhoneLink, string, string) {
	linkKey := principal.ConnectionID + "\x00" + envID
	r.mu.Lock()
	if existing := r.links[linkKey]; existing != nil && existing.ws != nil && existing.ws.IsConnected() {
		r.mu.Unlock()
		return existing, "", ""
	}
	r.mu.Unlock()

	cat, err := orcarpc.ReadSavedRemoteCatalog(r.server.root)
	if err != nil {
		return nil, "remote_runtime_unavailable", "The server catalog could not be read on this computer."
	}
	resolved, err := cat.Resolve(envID)
	if err != nil {
		return nil, "remote_runtime_unavailable", "The server is not configured on this computer."
	}

	openCtx, cancel := context.WithTimeout(c.Context(), relayConnectTimeout)
	defer cancel()

	peer, err := r.ensurePeer(openCtx, cat, envID)
	if err != nil || peer == nil {
		return nil, "remote_runtime_unavailable", "Could not connect to the configured Orca server."
	}
	if !slices.Contains(peer.status.Capabilities, capDelegatedMobileDevices) {
		return nil, "remote_runtime_unavailable", "The server needs an Orca update to open its workspaces from a phone."
	}

	grant, gCode, gMsg := r.resolveDelegatedGrant(openCtx, peer, principal)
	if grant.Token == "" {
		return nil, gCode, gMsg
	}

	link := &mobileRelayPhoneLink{
		key:               linkKey,
		conn:              c,
		envID:             envID,
		phoneDevice:       principal.DeviceID,
		phoneToken:        principal.Token,
		hostToken:         grant.Token,
		openRequests:      make(map[string]*relayedOpenRequest),
		swallowTombstones: make(map[string]int64),
		streamIDs:         make(map[uint32]uint32),
	}

	ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		HTTPClient:         r.server.remoteHTTPClient(resolved.URL),
		Endpoint:           resolved.URL,
		DeviceToken:        grant.Token,
		PinnedDesktopPub:   resolved.PinnedDesktopPub,
		ClientCapabilities: relayedPhoneCapabilities(principal.ClientCapabilities),
		DisableReconnect:   true,
		TextHandler: func(plaintext string) {
			r.handleUpstreamText(link, plaintext)
		},
		OnDisconnected: func(err error) {
			if err != nil && strings.Contains(err.Error(), "unauthorized") {
				peer.grantsMu.Lock()
				if peer.refused == nil {
					peer.refused = make(map[string]bool)
				}
				peer.refused[principal.DeviceID] = true
				peer.grantsMu.Unlock()
			}
			r.endLink(link, "remote_runtime_unavailable", "The server connection was reset.")
		},
	})
	ws.SetBinaryHandler(func(pt []byte) {
		r.handleUpstreamBinary(link, pt)
	})
	if err := ws.Connect(openCtx); err != nil {
		_ = ws.Close()
		if strings.Contains(err.Error(), "unauthorized") || strings.Contains(err.Error(), "device_revoked") {
			peer.grantsMu.Lock()
			if peer.refused == nil {
				peer.refused = make(map[string]bool)
			}
			peer.refused[principal.DeviceID] = true
			peer.grantsMu.Unlock()
			return nil, "remote_runtime_unavailable", "The server revoked this phone."
		}
		return nil, "remote_runtime_unavailable", "Could not open the phone relay session to the server."
	}
	link.ws = ws

	r.mu.Lock()
	if r.closed || c.Context().Err() != nil {
		r.mu.Unlock()
		_ = ws.Close()
		return nil, "remote_runtime_unavailable", "The relayed request was cancelled."
	}
	if raceWinner := r.links[linkKey]; raceWinner != nil && raceWinner.ws != nil && raceWinner.ws.IsConnected() {
		r.mu.Unlock()
		_ = ws.Close()
		return raceWinner, "", ""
	}
	r.links[linkKey] = link
	r.mu.Unlock()

	context.AfterFunc(c.Context(), func() {
		r.endLink(link, "", "")
	})
	return link, "", ""
}

func (r *mobileDesktopRelay) resolveDelegatedGrant(
	ctx context.Context,
	peer *mobileRelayPeer,
	principal paired.Principal,
) (paired.DelegatedMobileDeviceGrant, string, string) {
	fence := peer.status.RuntimeID + "\x00" + peer.pubKeyB64
	phoneKey := principal.DeviceID

	peer.grantsMu.Lock()
	defer peer.grantsMu.Unlock()

	if peer.syncedFence == fence && peer.grants != nil {
		if peer.refused[phoneKey] {
			return paired.DelegatedMobileDeviceGrant{}, "remote_runtime_unavailable", "The server does not accept this phone."
		}
		if g, ok := peer.grants[phoneKey]; ok && g.Token != "" {
			return g, "", ""
		}
	}

	phones := r.server.registry.ListRelayableMobilePhones()
	hasCurrent := false
	for _, p := range phones {
		if p.PhoneKey == phoneKey {
			hasCurrent = true
			break
		}
	}
	if !hasCurrent && len(phones) < paired.MaxDelegatedMobilePhones {
		phones = append(phones, paired.DelegatedPhoneSpec{
			PhoneKey: phoneKey,
			Name:     firstNonempty(strings.TrimSpace(principal.Name), "Mobile"),
		})
	}

	syncParams := map[string]any{"phones": phones}
	if slices.Contains(peer.status.Capabilities, capDelegatedMobileDevicesOrigin) && r.clientInstanceID != "" {
		syncParams["clientInstanceId"] = r.clientInstanceID
	}
	var syncRes struct {
		Devices []paired.DelegatedMobileDeviceGrant `json:"devices"`
	}
	if err := peer.client.Call(ctx, "pairing.delegatedMobileDevice.sync", syncParams, &syncRes); err != nil {
		return paired.DelegatedMobileDeviceGrant{}, "remote_runtime_unavailable", err.Error()
	}

	grants := make(map[string]paired.DelegatedMobileDeviceGrant, len(syncRes.Devices))
	for _, d := range syncRes.Devices {
		if d.PhoneKey != "" && d.DeviceID != "" && d.Token != "" {
			grants[d.PhoneKey] = d
		}
	}
	peer.grants = grants
	peer.refused = make(map[string]bool)
	peer.syncedFence = fence

	g, ok := grants[phoneKey]
	if !ok || g.Token == "" {
		return paired.DelegatedMobileDeviceGrant{}, "remote_runtime_unavailable", "The server does not accept this phone."
	}
	return g, "", ""
}

func relayedPhoneCapabilities(in []string) []string {
	out := make([]string, 0, len(in)+2)
	hasCompressed := false
	hasBrowserHost := false
	for _, c := range in {
		if c == capStagedReply {
			continue
		}
		if c == capCompressedFrames {
			hasCompressed = true
		}
		if c == capBrowserClientHost {
			hasBrowserHost = true
		}
		out = append(out, c)
	}
	if !hasCompressed {
		out = append(out, capCompressedFrames)
	}
	if !hasBrowserHost {
		out = append(out, capBrowserClientHost)
	}
	return out
}

func rewriteRelayedPhoneFrame(rawFrame, method, phoneDesktopToken, phoneHostToken, overrideID string) (string, error) {
	replaced := rawFrame
	if phoneDesktopToken != "" && phoneHostToken != "" {
		replaced = strings.ReplaceAll(replaced, phoneDesktopToken, phoneHostToken)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(replaced), &parsed); err != nil || parsed == nil {
		return "", errors.New("invalid JSON object frame")
	}
	delete(parsed, "deviceToken")
	delete(parsed, "executionHost")
	if overrideID != "" {
		parsed["id"] = overrideID
	}

	switch method {
	case "runtime.clientCapabilities.update":
		if params, ok := parsed["params"].(map[string]any); ok {
			if rawCaps, ok := params["clientCapabilities"].([]any); ok {
				strCaps := make([]string, 0, len(rawCaps))
				for _, item := range rawCaps {
					if s, ok := item.(string); ok {
						strCaps = append(strCaps, s)
					}
				}
				params["clientCapabilities"] = relayedPhoneCapabilities(strCaps)
			}
		}
	case "pairing.delegatedMobileDevice.createOffer":
		params, _ := parsed["params"].(map[string]any)
		if params == nil {
			params = make(map[string]any)
		}
		params["connectionMode"] = "local-only"
		parsed["params"] = params
	case "agent.launch", "agent.launchReplay":
		if params, ok := parsed["params"].(map[string]any); ok {
			if _, has := params["nativeChatDefault"]; !has {
				params["nativeChatDefault"] = false
			}
		}
	}

	encoded, err := json.Marshal(parsed)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func (l *mobileRelayPhoneLink) noteForwarded(reqID string, swallow bool) {
	nowMS := time.Now().UnixMilli()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneTombstonesLocked(nowMS)
	if swallow {
		delete(l.openRequests, reqID)
		l.recordTombstoneLocked(reqID, nowMS)
		return
	}
	delete(l.swallowTombstones, reqID)
	l.openRequests[reqID] = &relayedOpenRequest{swallow: false}
}

func (l *mobileRelayPhoneLink) pruneTombstonesLocked(nowMS int64) {
	for id, exp := range l.swallowTombstones {
		if exp <= nowMS {
			delete(l.swallowTombstones, id)
		}
	}
}

func (l *mobileRelayPhoneLink) recordTombstoneLocked(reqID string, nowMS int64) {
	if len(l.swallowTombstones) >= relayMaxTombstones {
		for k := range l.swallowTombstones {
			delete(l.swallowTombstones, k)
			break
		}
	}
	l.swallowTombstones[reqID] = nowMS + relaySwallowTombstoneMS
}

func (r *mobileDesktopRelay) allocDesktopStreamID() uint32 {
	if r.server != nil && r.server.mux != nil {
		id := r.server.mux.nextSubStreamID.Add(1)
		if id == 0 {
			id = r.server.mux.nextSubStreamID.Add(1)
		}
		return id
	}
	return 1
}

func (r *mobileDesktopRelay) handleUpstreamText(link *mobileRelayPhoneLink, plaintext string) {
	var parsed map[string]any
	if json.Unmarshal([]byte(plaintext), &parsed) != nil || parsed == nil {
		_ = link.conn.SendText(link.conn.Context(), []byte(plaintext))
		return
	}
	reqID, _ := parsed["id"].(string)
	if reqID == "" {
		return
	}
	streaming, _ := parsed["streaming"].(bool)
	resultMap, _ := parsed["result"].(map[string]any)
	isEnd := resultMap != nil && resultMap["type"] == "end"

	nowMS := time.Now().UnixMilli()
	link.mu.Lock()
	link.pruneTombstonesLocked(nowMS)
	open := link.openRequests[reqID]
	if open == nil {
		if _, swallowed := link.swallowTombstones[reqID]; swallowed {
			if !streaming || isEnd {
				delete(link.swallowTombstones, reqID)
			}
			link.mu.Unlock()
			return
		}
		link.mu.Unlock()
		_ = link.conn.SendText(link.conn.Context(), []byte(plaintext))
		return
	}

	rewritten := false
	if resultMap != nil {
		if rawStreamID, ok := resultMap["streamId"].(float64); ok && rawStreamID > 0 {
			hostStreamID := uint32(rawStreamID)
			desktopID, known := link.streamIDs[hostStreamID]
			if !known {
				desktopID = r.allocDesktopStreamID()
				link.streamIDs[hostStreamID] = desktopID
				open.hostStreamIDs = append(open.hostStreamIDs, hostStreamID)
			}
			resultMap["streamId"] = desktopID
			rewritten = true
		}
	}
	swallow := open.swallow
	if !streaming || isEnd {
		delete(link.openRequests, reqID)
	}
	link.mu.Unlock()

	if swallow {
		return
	}
	outBytes := []byte(plaintext)
	if rewritten {
		if b, err := json.Marshal(parsed); err == nil {
			outBytes = b
		}
	}
	_ = link.conn.SendText(link.conn.Context(), outBytes)
}

func (r *mobileDesktopRelay) handleUpstreamBinary(link *mobileRelayPhoneLink, pt []byte) {
	if len(pt) < orcarpc.TerminalHeaderBytes || pt[0] != orcarpc.TerminalStreamKind || pt[1] != orcarpc.TerminalStreamVersion {
		_ = link.conn.SendBinary(link.conn.Context(), pt)
		return
	}
	hostStreamID := binary.LittleEndian.Uint32(pt[4:8])
	link.mu.Lock()
	desktopStreamID, ok := link.streamIDs[hostStreamID]
	link.mu.Unlock()
	if !ok {
		return
	}
	cp := make([]byte, len(pt))
	copy(cp, pt)
	binary.LittleEndian.PutUint32(cp[4:8], desktopStreamID)
	_ = link.conn.SendCompressibleBinaryOwned(link.conn.Context(), cp)
}

func (r *mobileDesktopRelay) endLink(link *mobileRelayPhoneLink, errCode, errMsg string) {
	if link == nil {
		return
	}
	r.mu.Lock()
	if r.links[link.key] == link {
		delete(r.links, link.key)
	}
	r.mu.Unlock()

	link.mu.Lock()
	if link.closed {
		link.mu.Unlock()
		return
	}
	link.closed = true
	var openIDs []string
	for id, open := range link.openRequests {
		if !open.swallow {
			openIDs = append(openIDs, id)
		}
	}
	clear(link.openRequests)
	clear(link.swallowTombstones)
	clear(link.streamIDs)
	link.mu.Unlock()

	if link.ws != nil {
		_ = link.ws.Close()
	}
	if errCode != "" && link.conn != nil && link.conn.Context().Err() == nil {
		for _, reqID := range openIDs {
			r.replyPhoneError(link.conn, reqID, errCode, errMsg)
		}
	}
}

func (r *mobileDesktopRelay) replyPhoneError(c *paired.Connection, reqID, code, message string) {
	if c == nil || c.Context().Err() != nil {
		return
	}
	b, _ := json.Marshal(orcarpc.Response{
		ID:    reqID,
		OK:    false,
		Error: rpcError(code, message),
		Meta:  &orcarpc.EnvelopeMeta{RuntimeID: r.server.id},
	})
	_ = c.SendText(c.Context(), b)
}

// ---------- Server-Side Delegated Mobile Pairing RPCs (`pairing.delegatedMobileDevice.*`) ----------

func (s *runtimeServer) dispatchDelegatedMobilePairing(
	ctx context.Context,
	principal *paired.Principal,
	req localrpc.Request,
) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "pairing.delegatedMobileDevice.sync", "pairing.delegatedMobileDevices.sync":
		var p struct {
			Phones           []paired.DelegatedPhoneSpec `json:"phones"`
			ClientInstanceID string                      `json:"clientInstanceId"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid delegatedMobileDevice.sync parameters")
		}
		if principal == nil {
			// Local owner socket parity probe (`TestAll1220...`): return empty devices list cleanly.
			return map[string]any{"devices": []paired.DelegatedMobileDeviceGrant{}}, nil
		}
		if principal.Scope != "runtime" || principal.Delegated {
			return nil, rpcError("forbidden", "Method 'pairing.delegatedMobileDevice.sync' requires a top-level paired desktop session")
		}
		grants, err := s.registry.SyncDelegatedMobileDevices(*principal, p.Phones, p.ClientInstanceID)
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error())
		}
		return map[string]any{"devices": grants}, nil

	case "pairing.delegatedMobileDevice.createOffer":
		if principal == nil {
			return map[string]any{
				"available": false,
				"reason":    "no_route",
				"guidance":  noLanRouteGuidance,
			}, nil
		}
		if principal.Scope != "mobile" || !principal.Delegated {
			return nil, rpcError("forbidden", "Method 'pairing.delegatedMobileDevice.createOffer' is only available to a phone relayed through a paired desktop")
		}
		endpoint, embedded := s.delegatedMobileDirectEndpoint(ctx)
		ident := s.currentIdentity()
		if endpoint == "" || ident == nil || ident.PublicKeyB64 == "" {
			return map[string]any{
				"available": false,
				"reason":    "no_route",
				"guidance":  noLanRouteGuidance,
			}, nil
		}
		pairingURL, devID, err := s.registry.CreateDelegatedMobileOffer(*principal, endpoint, ident.PublicKeyB64, embedded)
		if err != nil {
			return map[string]any{
				"available": false,
				"reason":    "revoked",
				"guidance":  "This phone was unpaired.",
			}, nil
		}
		return map[string]any{
			"available":      true,
			"pairingUrl":     pairingURL,
			"deviceId":       devID,
			"connectionMode": "local-only",
		}, nil
	}
	return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
}

func (s *runtimeServer) delegatedMobileDirectEndpoint(ctx context.Context) (endpoint string, embedded bool) {
	if s.tailnet != nil {
		if st := s.tailnet.status(ctx); st.Endpoint != "" {
			return st.Endpoint, true
		}
	}
	if s.dynListener != nil {
		bind := s.dynListener.BindHost()
		if bind == "" || bind == "127.0.0.1" || bind == "::1" || bind == "localhost" {
			return "", false
		}
	}
	s.metaMu.Lock()
	adv := s.advEndpoint
	s.metaMu.Unlock()
	if s.dynListener == nil && (strings.Contains(adv, "127.0.0.1") || strings.Contains(adv, "localhost")) {
		return "", false
	}
	if adv == "" || strings.Contains(adv, "127.0.0.1") || strings.Contains(adv, "[::1]") {
		return "", false
	}
	return adv, false
}
