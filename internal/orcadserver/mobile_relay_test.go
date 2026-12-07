package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type liveTestServerNode struct {
	server *runtimeServer
	root   string
	wsURL  string
}

func startLivePairedTestNode(t *testing.T, id string) liveTestServerNode {
	t.Helper()
	tmp := t.TempDir()
	candRoot := filepath.Join(tmp, id)
	root, err := candidateRoot(candRoot, "")
	if err != nil {
		t.Fatalf("candidateRoot: %v", err)
	}
	cat, err := openCandidateCatalog(context.Background(), root, "", RunOptions{InitEmptyDevProfile: true, ParallelDevSnapshot: true})
	if err != nil {
		t.Fatalf("openCandidateCatalog: %v", err)
	}
	ident, err := paired.LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatalf("LoadOrCreateHostIdentity: %v", err)
	}
	reg, err := paired.LoadDeviceRegistry(root)
	if err != nil {
		t.Fatalf("LoadDeviceRegistry: %v", err)
	}
	guard, err := paired.LoadSourceAdmissionGuard(root, true, false, "")
	if err != nil {
		t.Fatalf("LoadSourceAdmissionGuard: %v", err)
	}
	termDir := filepath.Join(root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	s := &runtimeServer{
		id:            id,
		root:          root,
		identity:      ident,
		registry:      reg,
		sourceGuard:   guard,
		stagedReplies: newStagedReplyStore(),
		streamTokens:  newStreamTokenManager(),
		inputSessions: newInputSessionLedger(termDir),
		clipboard:     newClipboardUploadManager(),
		orchestration: newOrchestrationHub(root),
		catalog:       cat,
		terminal:      &terminals{dir: termDir},
	}
	s.terminal.server = s
	s.catalog.server = s
	s.portForwards = newPortForwardHub(s)
	s.agentSessions = newAgentSessionManager(s)
	s.mobileNotifications = newMobileNotifications(s)
	s.mux = &multiplex{
		server:     s,
		streams:    make(map[*paired.Connection]map[uint32]*terminalStream),
		appliedSeq: make(map[string]uint64),
	}
	s.ensureMobileRelay()

	handler := paired.NewWithRegistry(paired.ServerOptions{
		KeyFunc:     s.currentE2EEKey,
		Registry:    reg,
		SourceGuard: guard,
		Dispatch:    s.mux.dispatch,
	})
	httpSrv := httptest.NewServer(handler)
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http")
	s.endpoint = wsURL
	s.boundEndpoint = wsURL
	s.advEndpoint = wsURL

	t.Cleanup(func() {
		httpSrv.Close()
		s.mobileRelay.Close()
		s.agentSessions.Close()
		_ = s.catalog.Close()
	})
	return liveTestServerNode{server: s, root: root, wsURL: wsURL}
}

func TestMobileRelayExposesHostPlusThreeRemotesAndForwardsExecutionHostRPCs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	host := startLivePairedTestNode(t, "rt_host_main")
	rem1 := startLivePairedTestNode(t, "rt_remote_1")
	rem2 := startLivePairedTestNode(t, "rt_remote_2")
	rem3 := startLivePairedTestNode(t, "rt_remote_3")
	remotes := []struct {
		envID string
		label string
		node  liveTestServerNode
	}{
		{"rem-1", "Remote Linux 1", rem1},
		{"rem-2", "Remote Mac 2", rem2},
		{"rem-3", "Remote GPU 3", rem3},
	}

	// Register a folder workspace on the Host + on each of the 3 Remotes, plus an agent on rem-2.
	addFolderWorkspace := func(n liveTestServerNode, name string) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]string{"path": dir, "kind": "folder"})
		out, rpcErr := n.server.dispatchLocal(ctx, localrpc.Request{ID: "add", Method: "repo.add", Params: raw})
		if rpcErr != nil {
			t.Fatalf("repo.add on %s: %v", n.server.id, rpcErr)
		}
		repo := out.(map[string]any)["repo"].(orcarpc.RepoInfo)
		wtOut, wtErr := n.server.dispatchLocal(ctx, localrpc.Request{ID: "wt", Method: "worktree.list", Params: json.RawMessage(`{}`)})
		if wtErr != nil {
			t.Fatalf("worktree.list: %v", wtErr)
		}
		b, _ := json.Marshal(wtOut)
		var wl struct {
			Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
		}
		_ = json.Unmarshal(b, &wl)
		for _, w := range wl.Worktrees {
			if w.RepoID == repo.ID {
				return w.ID
			}
		}
		t.Fatalf("no worktree created for repo %s", repo.ID)
		return ""
	}

	hostWT := addFolderWorkspace(host, "host-project")
	// Add a 2-hour-old PTY running Claude on the Host to prove local agents >30m stay fresh for Mobile!
	oldStartMS := time.Now().Add(-2 * time.Hour).UnixMilli()
	pid := uint32(os.Getpid())
	hostTermRec := orcarpc.TerminalInfo{
		Handle:      "term_host_aged",
		TabID:       "tab_host_1",
		LeafID:      "tab_host_1",
		WorktreeID:  hostWT,
		Title:       "Terminal",
		StartedAtMS: oldStartMS,
	}
	recBytes, _ := json.Marshal(hostTermRec)
	_ = orcad.WritePrivateFileAtomic(filepath.Join(host.root, "terminals", "term_host_aged.json"), recBytes)
	host.server.terminal.listSessionsOverride = func(context.Context) ([]ptyhost.Session, error) {
		return []ptyhost.Session{{
			SessionID: "term_host_aged",
			IsAlive:   true,
			PID:       &pid,
			LastTitle: "◐ Claude Code",
		}}, nil
	}

	var remWTs [3]string
	for i, rm := range remotes {
		remWTs[i] = addFolderWorkspace(rm.node, fmt.Sprintf("remote-proj-%d", i+1))
		// Seed an active structured agent session on each remote machine.
		rm.node.server.agentSessions.mu.Lock()
		rm.node.server.agentSessions.sessions[fmt.Sprintf("sess_rem_%d", i+1)] = &persistedAgentSession{
			SessionID:  fmt.Sprintf("sess_rem_%d", i+1),
			WorktreeID: remWTs[i],
			Agent:      "claude",
			Title:      fmt.Sprintf("Remote task %d", i+1),
			Status:     "working",
			UpdatedAt:  time.Now().Add(-45 * time.Minute).UnixMilli(),
		}
		rm.node.server.agentSessions.mu.Unlock()
	}

	// Pair the Host desktop with all 3 Remote `orcad` servers and save them into `orca-environments.json`.
	for _, rm := range remotes {
		offer, err := rm.node.server.registry.CreateOffer(
			paired.CreateOfferRequest{Scope: "runtime", Reach: "network", GrantDesktopControl: true},
			rm.node.wsURL,
			rm.node.server.identity.PublicKeyB64,
			&rm.node.server.identity.Descriptor,
		)
		if err != nil {
			t.Fatalf("CreateOffer on %s: %v", rm.envID, err)
		}
		if _, err := orcarpc.AddRemoteAccessLink(ctx, host.root, offer.PairingURL, orcarpc.ConnectOptions{}); err != nil {
			t.Fatalf("AddRemoteAccessLink %s: %v", rm.envID, err)
		}
	}
	savedCat, err := orcarpc.ReadSavedRemoteCatalog(host.root)
	if err != nil {
		t.Fatalf("ReadSavedRemoteCatalog: %v", err)
	}
	savedSums := savedCat.Summaries()
	if len(savedSums) != 3 {
		t.Fatalf("saved remote count = %d, want 3", len(savedSums))
	}

	// Pair an Orca Mobile phone with the Gorca Host!
	mobileOffer, err := host.server.registry.CreateOffer(
		paired.CreateOfferRequest{Scope: "mobile", Reach: "network"},
		host.wsURL,
		host.server.identity.PublicKeyB64,
		&host.server.identity.Descriptor,
	)
	if err != nil {
		t.Fatalf("CreateOffer mobile: %v", err)
	}
	parsedOffer, err := orcarpc.DecodePairingOffer(mobileOffer.PairingURL)
	if err != nil {
		t.Fatalf("DecodePairingOffer: %v", err)
	}
	pubPin, err := orcarpc.DecodeBase64Key32(parsedOffer.PublicKeyB64)
	if err != nil {
		t.Fatalf("DecodeBase64Key32: %v", err)
	}

	rawReplies := make(chan string, 32)
	phoneWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         host.wsURL,
		DeviceToken:      parsedOffer.DeviceToken,
		PinnedDesktopPub: pubPin,
		TextHandler: func(pt string) {
			rawReplies <- pt
		},
	})
	t.Cleanup(func() { _ = phoneWS.Close() })
	if err := phoneWS.Connect(ctx); err != nil {
		t.Fatalf("phoneWS.Connect: %v", err)
	}

	// 1. Verify Host's own `worktree.ps` reports fresh `updatedAt` (not 2h stale!) and suppresses "Claude Code" conversationName.
	var hostPS struct {
		Worktrees []orcarpc.WorktreePSSummary `json:"worktrees"`
	}
	if err := phoneWS.Call(ctx, "worktree.ps", map[string]any{"limit": 10000}, &hostPS); err != nil {
		t.Fatalf("host worktree.ps: %v", err)
	}
	if len(hostPS.Worktrees) != 1 || len(hostPS.Worktrees[0].Agents) != 1 {
		t.Fatalf("unexpected host worktrees/agents: %+v", hostPS.Worktrees)
	}
	localAg := hostPS.Worktrees[0].Agents[0]
	if time.Now().UnixMilli()-localAg.UpdatedAt > 60_000 {
		t.Fatalf("local agent UpdatedAt = %d is stale (shell StartedAtMS leaked); Mobile would drop it!", localAg.UpdatedAt)
	}
	if localAg.ConversationName != "" {
		t.Fatalf("local agent ConversationName = %q, want empty so identity/default title never masks prompt/agentType", localAg.ConversationName)
	}

	// 2. Verify `mobileRelay.hosts.list` returns all 3 Remote servers as `ready` (so Mobile sees 1 Host + 3 Remotes = 4 machines!).
	var hostsRes struct {
		Hosts []mobileRelayHostWire `json:"hosts"`
	}
	if err := phoneWS.Call(ctx, "mobileRelay.hosts.list", map[string]any{}, &hostsRes); err != nil {
		t.Fatalf("mobileRelay.hosts.list: %v", err)
	}
	if len(hostsRes.Hosts) != 3 {
		t.Fatalf("mobileRelay.hosts.list count = %d, want 3: %+v", len(hostsRes.Hosts), hostsRes.Hosts)
	}
	for i, h := range hostsRes.Hosts {
		wantHostID := "runtime:" + savedSums[i].ID
		if h.HostID != wantHostID || h.Health != "available" || h.Relay != "ready" || !h.RowChanges {
			t.Fatalf("relay host[%d] = %+v, want hostId=%s available/ready/rowChanges", i, h, wantHostID)
		}
	}

	// 3. Verify `mobileRelay.hosts.worktrees` returns remote worktrees + remote agents with `hostId: "runtime:<id>"` & snapshot delta!
	for i, h := range hostsRes.Hosts {
		var wtRes struct {
			Worktrees  []orcarpc.WorktreePSSummary `json:"worktrees"`
			SnapshotID string                      `json:"snapshotId"`
		}
		if err := phoneWS.Call(ctx, "mobileRelay.hosts.worktrees", map[string]any{
			"hostId":         h.HostID,
			"acceptRowDelta": true,
		}, &wtRes); err != nil {
			t.Fatalf("mobileRelay.hosts.worktrees(%s): %v", h.HostID, err)
		}
		if len(wtRes.Worktrees) != 1 || wtRes.Worktrees[0].HostID != h.HostID || wtRes.SnapshotID == "" {
			t.Fatalf("remote %s worktrees = %+v (snap=%q)", h.HostID, wtRes.Worktrees, wtRes.SnapshotID)
		}
		if len(wtRes.Worktrees[0].Agents) != 1 || wtRes.Worktrees[0].Agents[0].ConversationName != fmt.Sprintf("Remote task %d", i+1) || !wtRes.Worktrees[0].Agents[0].StructuredHostOwned {
			t.Fatalf("remote %s agents = %+v", h.HostID, wtRes.Worktrees[0].Agents)
		}

		// Re-polling with `afterSnapshotId` returns `unchanged: true`!
		var deltaRes struct {
			Unchanged  bool   `json:"unchanged"`
			SnapshotID string `json:"snapshotId"`
		}
		if err := phoneWS.Call(ctx, "mobileRelay.hosts.worktrees", map[string]any{
			"hostId":          h.HostID,
			"afterSnapshotId": wtRes.SnapshotID,
			"acceptRowDelta":  true,
		}, &deltaRes); err != nil {
			t.Fatalf("delta poll(%s): %v", h.HostID, err)
		}
		if !deltaRes.Unchanged || deltaRes.SnapshotID != wtRes.SnapshotID {
			t.Fatalf("expected unchanged snapshot %q, got %+v", wtRes.SnapshotID, deltaRes)
		}
	}

	// 4. Verify `mobileRelay.projectSections` returns `{ catalog: { repos, projects, setups, ... } }` across all 4 machines!
	var secRes struct {
		Catalog *struct {
			Repos    []map[string]any `json:"repos"`
			Projects []map[string]any `json:"projects"`
			Setups   []map[string]any `json:"setups"`
		} `json:"catalog"`
	}
	if err := phoneWS.Call(ctx, "mobileRelay.projectSections", map[string]any{}, &secRes); err != nil {
		t.Fatalf("mobileRelay.projectSections: %v", err)
	}
	if secRes.Catalog == nil || len(secRes.Catalog.Repos) != 4 || len(secRes.Catalog.Setups) != 4 {
		t.Fatalf("expected 4 repos & 4 setups across Host + 3 Remotes, got: %+v", secRes.Catalog)
	}

	// 5. Verify top-level `"executionHost": "runtime:<id>"` forwards RPCs to Remote 2 over a delegated mobile session!
	targetHostID := hostsRes.Hosts[1].HostID
	reqID := "relayed-status-rem2"
	relayedReq, _ := json.Marshal(map[string]any{
		"id":            reqID,
		"executionHost": targetHostID,
		"deviceToken":   parsedOffer.DeviceToken,
		"method":        "status.get",
		"params":        map[string]any{},
	})
	if err := phoneWS.SendRawText(string(relayedReq)); err != nil {
		t.Fatalf("SendRawText relayed status.get: %v", err)
	}
	select {
	case replyText := <-rawReplies:
		var resp struct {
			ID     string               `json:"id"`
			OK     bool                 `json:"ok"`
			Result orcarpc.StatusResult `json:"result"`
			Error  *orcarpc.RPCError    `json:"error"`
		}
		if err := json.Unmarshal([]byte(replyText), &resp); err != nil {
			t.Fatalf("decode relayed reply: %v (%s)", err, replyText)
		}
		if resp.ID != reqID || !resp.OK || resp.Result.RuntimeID != "rt_remote_2" {
			t.Fatalf("expected relayed status.get from rt_remote_2, got: %+v (raw=%s)", resp, replyText)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for relayed status.get reply")
	}

	// 6. Verify relayed `pairing.delegatedMobileDevice.createOffer`:
	//    - On loopback-only Remote 1: returns `{available: false, reason: "no_route", guidance: "..."}` (never missing guidance).
	//    - On LAN-advertised Remote 2: mints a 10m direct pairing offer chained to the delegated phone.
	loopbackOfferReq, _ := json.Marshal(map[string]any{
		"id":            "relayed-offer-rem1",
		"executionHost": hostsRes.Hosts[0].HostID,
		"method":        "pairing.delegatedMobileDevice.createOffer",
		"params":        map[string]any{},
	})
	if err := phoneWS.SendRawText(string(loopbackOfferReq)); err != nil {
		t.Fatalf("SendRawText loopback createOffer: %v", err)
	}
	select {
	case replyText := <-rawReplies:
		var resp struct {
			OK     bool `json:"ok"`
			Result struct {
				Available bool   `json:"available"`
				Reason    string `json:"reason"`
				Guidance  string `json:"guidance"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(replyText), &resp); err != nil {
			t.Fatalf("decode loopback createOffer: %v (%s)", err, replyText)
		}
		if !resp.OK || resp.Result.Available || resp.Result.Guidance == "" {
			t.Fatalf("expected unavailable offer with guidance on loopback server, got: %s", replyText)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for loopback createOffer reply")
	}

	rem2.server.advEndpoint = "ws://192.168.1.50:6768"
	offerReqID := "relayed-offer-rem2"
	offerReq, _ := json.Marshal(map[string]any{
		"id":            offerReqID,
		"executionHost": targetHostID,
		"method":        "pairing.delegatedMobileDevice.createOffer",
		"params":        map[string]any{},
	})
	if err := phoneWS.SendRawText(string(offerReq)); err != nil {
		t.Fatalf("SendRawText createOffer: %v", err)
	}
	select {
	case replyText := <-rawReplies:
		var resp struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Result struct {
				Available  bool   `json:"available"`
				PairingURL string `json:"pairingUrl"`
				DeviceID   string `json:"deviceId"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(replyText), &resp); err != nil {
			t.Fatalf("decode createOffer reply: %v (%s)", err, replyText)
		}
		if !resp.OK || !resp.Result.Available || !strings.HasPrefix(resp.Result.PairingURL, "orca://pair?code=") {
			t.Fatalf("expected available direct offer from rt_remote_2, got: %s", replyText)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for relayed createOffer reply")
	}

	// 7. Verify revoking the Host's runtime device on Remote 2 cascades revocation to all delegated mobile children!
	hostDevicesOnRem2 := rem2.server.registry.ListSanitizedDevices()
	if len(hostDevicesOnRem2) < 3 {
		// 1 desktop runtime + 1 delegated mobile child + 1 chained direct offer
		t.Fatalf("expected >= 3 devices on rem2 before revoke, got %+v", hostDevicesOnRem2)
	}
	var parentDevID string
	for _, d := range hostDevicesOnRem2 {
		if d.Scope == "runtime" {
			parentDevID = d.DeviceID
			break
		}
	}
	if parentDevID == "" {
		t.Fatalf("missing runtime parent device on rem2: %+v", hostDevicesOnRem2)
	}
	revokedIDs, err := rem2.server.registry.RevokeDevice(parentDevID)
	if err != nil || len(revokedIDs) < 3 {
		t.Fatalf("RevokeDevice cascade = (%v, %v), want >= 3 revoked IDs", revokedIDs, err)
	}
	if left := rem2.server.registry.ListSanitizedDevices(); len(left) != 0 {
		t.Fatalf("expected 0 devices left on rem2 after parent revoke, got %+v", left)
	}
}
