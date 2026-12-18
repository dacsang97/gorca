package orcadserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	BrowserScreencastCapability       = "browser.screencast.v1"
	BrowserTabCreateKnownIDCapability = "browser.tab-create-known-id.v1"
	BrowserMobileStopCapability       = "browser.mobile-stop.v1"
	BrowserStopHardReloadCapability   = "browser.stop-hard-reload.v1"

	maxInFlightScreencastFrames = 2
	browserHostLeaseTTL         = 35 * time.Second
)

type hostedBrowserPageRecord struct {
	pageID      string
	workspaceID string
	worktreeID  string // canonical worktree key
	tabID       string
	creatorKey  string
	state       orcarpc.BrowserHostPageState

	lastFormat string
	lastMeta   orcarpc.BrowserScreencastFrameMeta
	lastImage  []byte
}

type pendingHostCommand struct {
	ch chan orcarpc.BrowserHostCommandReply
}

type queuedFrame struct {
	format string
	meta   orcarpc.BrowserScreencastFrameMeta
	image  []byte
}

type browserScreencastSub struct {
	subID        string
	reqID        string
	conn         *paired.Connection
	deviceID     string
	connectionID string
	worktreeID   string
	pageID       string
	format       string
	quality      int
	maxWidth     int
	maxHeight    int
	viewportW    int
	viewportH    int
	minInterval  int
	frameAck     bool

	mu          sync.Mutex
	closed      bool
	readySent   bool
	lastSentSeq uint32
	lastAckSeq  uint32
	pending     *queuedFrame
}

type browserHostHub struct {
	server *runtimeServer

	cmdSeq atomic.Uint64

	mu            sync.Mutex
	hostSessionID string
	lastSeen      time.Time
	activePolls   int
	cmdQueue      []orcarpc.BrowserHostCommand
	cmdWake       chan struct{}
	pendingCmds   map[string]*pendingHostCommand
	pages         map[string]*hostedBrowserPageRecord // pageID -> record
	subs          map[string]*browserScreencastSub    // subID -> subscriber
}

func newBrowserHostHub(s *runtimeServer) *browserHostHub {
	return &browserHostHub{
		server:      s,
		cmdWake:     make(chan struct{}, 1),
		pendingCmds: make(map[string]*pendingHostCommand),
		pages:       make(map[string]*hostedBrowserPageRecord),
		subs:        make(map[string]*browserScreencastSub),
	}
}

func (s *runtimeServer) ensureBrowserHost() *browserHostHub {
	if s == nil {
		return nil
	}
	s.browserHostOnce.Do(func() {
		if s.browserHost == nil {
			s.browserHost = newBrowserHostHub(s)
		}
	})
	return s.browserHost
}

func (h *browserHostHub) isAttached() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hostSessionID == "" {
		return false
	}
	if h.activePolls == 0 && time.Since(h.lastSeen) > browserHostLeaseTTL {
		sid := h.hostSessionID
		go h.detachSession(sid, "lease_expired")
		return false
	}
	return true
}

func (h *browserHostHub) pageState(pageID string) (orcarpc.BrowserHostPageState, bool) {
	if h == nil || pageID == "" {
		return orcarpc.BrowserHostPageState{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.pages[pageID]
	if rec == nil {
		return orcarpc.BrowserHostPageState{}, false
	}
	return rec.state, true
}

func (h *browserHostHub) wakePollerLocked() {
	select {
	case h.cmdWake <- struct{}{}:
	default:
	}
}

func (h *browserHostHub) detachSession(sessionID, _ string) {
	if h == nil || sessionID == "" {
		return
	}
	h.mu.Lock()
	if h.hostSessionID != sessionID {
		h.mu.Unlock()
		return
	}
	h.hostSessionID = ""
	h.activePolls = 0
	h.cmdQueue = nil

	pending := make([]*pendingHostCommand, 0, len(h.pendingCmds))
	for id, pc := range h.pendingCmds {
		pending = append(pending, pc)
		delete(h.pendingCmds, id)
	}
	endedSubs := make([]*browserScreencastSub, 0, len(h.subs))
	for id, sub := range h.subs {
		endedSubs = append(endedSubs, sub)
		delete(h.subs, id)
	}
	// Clear cached live frames/loading flags on detach while keeping saved tab metadata in profile store.
	for _, rec := range h.pages {
		rec.state.Loading = false
		rec.lastImage = nil
	}
	h.wakePollerLocked()
	h.mu.Unlock()

	for _, pc := range pending {
		select {
		case pc.ch <- orcarpc.BrowserHostCommandReply{
			OK:           false,
			ErrorCode:    "browser_unavailable",
			ErrorMessage: "GOrca desktop browser window closed.",
		}:
		default:
		}
	}
	for _, sub := range endedSubs {
		h.finishSubscriber(sub, true)
	}
}

func (h *browserHostHub) finishSubscriber(sub *browserScreencastSub, sendEnd bool) {
	if sub == nil {
		return
	}
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return
	}
	sub.closed = true
	sub.pending = nil
	readyWasSent := sub.readySent
	sub.mu.Unlock()

	if sendEnd && readyWasSent && sub.conn != nil {
		endJSON, _ := json.Marshal(map[string]any{
			"type":           "end",
			"subscriptionId": sub.subID,
		})
		frame, _ := json.Marshal(orcarpc.Response{
			ID:        sub.reqID,
			OK:        true,
			Streaming: true,
			Result:    endJSON,
			Meta:      &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		ctx, cancel := context.WithTimeout(sub.conn.Context(), time.Second)
		_ = sub.conn.SendText(ctx, frame)
		cancel()
	}
}

func (h *browserHostHub) revokeActiveDeviceStreams(registry *paired.DeviceRegistry) {
	if h == nil || registry == nil {
		return
	}
	active := registry.ActiveDeviceIDs()
	var revoked []*browserScreencastSub
	var affectedPages []string

	h.mu.Lock()
	for id, sub := range h.subs {
		if sub.deviceID != "" && !active[sub.deviceID] {
			revoked = append(revoked, sub)
			affectedPages = append(affectedPages, sub.pageID)
			delete(h.subs, id)
		}
	}
	h.mu.Unlock()

	for _, sub := range revoked {
		h.finishSubscriber(sub, false)
	}
	for _, pid := range affectedPages {
		h.reconcilePageCapture(pid)
	}
}

func (h *browserHostHub) onPagesClosed(closedIDs []string) {
	if h == nil || len(closedIDs) == 0 {
		return
	}
	closedSet := make(map[string]bool, len(closedIDs))
	for _, id := range closedIDs {
		if id != "" {
			closedSet[id] = true
		}
	}

	var (
		closedPageIDs []string
		endedSubs     []*browserScreencastSub
	)
	h.mu.Lock()
	for pid, rec := range h.pages {
		if closedSet[pid] || (rec.workspaceID != "" && closedSet[rec.workspaceID]) || (rec.tabID != "" && closedSet[rec.tabID]) {
			closedPageIDs = append(closedPageIDs, pid)
			delete(h.pages, pid)
		}
	}
	for sid, sub := range h.subs {
		if closedSet[sub.pageID] || slices.Contains(closedPageIDs, sub.pageID) {
			endedSubs = append(endedSubs, sub)
			delete(h.subs, sid)
		}
	}
	attached := h.hostSessionID != ""
	for _, pid := range closedPageIDs {
		if attached {
			cmdID := fmt.Sprintf("bh-close-%d", h.cmdSeq.Add(1))
			h.cmdQueue = append(h.cmdQueue, orcarpc.BrowserHostCommand{
				CommandID: cmdID,
				Kind:      "closePage",
				PageID:    pid,
			})
		}
	}
	if len(closedPageIDs) > 0 {
		h.wakePollerLocked()
	}
	h.mu.Unlock()

	for _, sub := range endedSubs {
		h.finishSubscriber(sub, true)
	}
}

func (h *browserHostHub) dispatchOwnerRPC(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "gorca.browserHost.attach":
		var p struct {
			Pages []orcarpc.BrowserHostPageState `json:"pages"`
		}
		_ = json.Unmarshal(req.Params, &p)
		sid, _ := orcad.NewUUIDv4()

		var oldSID string
		var stalePending []*pendingHostCommand
		h.mu.Lock()
		if h.hostSessionID != "" && h.hostSessionID != sid {
			oldSID = h.hostSessionID
			h.activePolls = 0
			h.cmdQueue = nil
			for id, pc := range h.pendingCmds {
				stalePending = append(stalePending, pc)
				delete(h.pendingCmds, id)
			}
			h.wakePollerLocked()
		}
		h.hostSessionID = sid
		h.lastSeen = time.Now()
		for _, st := range p.Pages {
			if st.PageID == "" {
				continue
			}
			rec := h.pages[st.PageID]
			if rec == nil {
				rec = &hostedBrowserPageRecord{pageID: st.PageID}
				h.pages[st.PageID] = rec
			}
			if st.WorkspaceID != "" {
				rec.workspaceID = st.WorkspaceID
			}
			if st.WorktreeID != "" {
				rec.worktreeID = h.server.catalog.canonicalSavedWorktreeKey(strings.TrimPrefix(st.WorktreeID, "id:"))
			}
			if st.TabID != "" {
				rec.tabID = st.TabID
			}
			rec.state = st
		}
		h.mu.Unlock()
		if oldSID != "" {
			for _, pc := range stalePending {
				select {
				case pc.ch <- orcarpc.BrowserHostCommandReply{
					OK:           false,
					ErrorCode:    "browser_unavailable",
					ErrorMessage: "GOrca desktop browser host session restarted.",
				}:
				default:
				}
			}
		}
		return map[string]any{"hostSessionId": sid, "ok": true}, nil

	case "gorca.browserHost.detach":
		var p struct {
			HostSessionID string `json:"hostSessionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.HostSessionID != "" {
			h.detachSession(p.HostSessionID, "explicit_detach")
		}
		return map[string]any{"ok": true}, nil

	case "gorca.browserHost.nextCommand":
		var p struct {
			HostSessionID string `json:"hostSessionId"`
			WaitMS        int    `json:"waitMs"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.HostSessionID == "" {
			return nil, rpcError("invalid_argument", "hostSessionId is required")
		}
		h.mu.Lock()
		if h.hostSessionID != p.HostSessionID {
			h.mu.Unlock()
			return nil, rpcError("browser_host_stale", "Browser host session is no longer active")
		}
		h.lastSeen = time.Now()
		if len(h.cmdQueue) > 0 {
			out := append([]orcarpc.BrowserHostCommand(nil), h.cmdQueue...)
			h.cmdQueue = nil
			h.mu.Unlock()
			return map[string]any{"commands": out}, nil
		}
		h.activePolls++
		wake := h.cmdWake
		h.mu.Unlock()

		waitDur := time.Duration(clampBrowserInt(p.WaitMS, 500, 20000)) * time.Millisecond
		timer := time.NewTimer(waitDur)
		defer timer.Stop()

		select {
		case <-wake:
		case <-timer.C:
		case <-ctx.Done():
			// Socket EOF / Desktop crash while blocking on nextCommand: detach immediately if no new poll replaced us!
			h.mu.Lock()
			if h.hostSessionID == p.HostSessionID {
				if h.activePolls > 0 {
					h.activePolls--
				}
				shouldDetach := h.activePolls == 0
				h.mu.Unlock()
				if shouldDetach {
					h.detachSession(p.HostSessionID, "poll_eof")
				}
			} else {
				h.mu.Unlock()
			}
			return nil, rpcError("canceled", "Browser host command poll canceled")
		}

		h.mu.Lock()
		if h.hostSessionID != p.HostSessionID {
			h.mu.Unlock()
			return nil, rpcError("browser_host_stale", "Browser host session ended")
		}
		if h.activePolls > 0 {
			h.activePolls--
		}
		h.lastSeen = time.Now()
		out := append([]orcarpc.BrowserHostCommand(nil), h.cmdQueue...)
		h.cmdQueue = nil
		h.mu.Unlock()
		if out == nil {
			out = []orcarpc.BrowserHostCommand{}
		}
		return map[string]any{"commands": out}, nil

	case "gorca.browserHost.reply":
		var rep orcarpc.BrowserHostCommandReply
		if json.Unmarshal(req.Params, &rep) != nil || rep.CommandID == "" {
			return nil, rpcError("invalid_argument", "commandId is required")
		}
		h.mu.Lock()
		if rep.HostSessionID != "" && rep.HostSessionID == h.hostSessionID {
			h.lastSeen = time.Now()
		}
		if rep.Page != nil && rep.Page.PageID != "" {
			h.applyPageStateLocked(*rep.Page)
		}
		pc := h.pendingCmds[rep.CommandID]
		delete(h.pendingCmds, rep.CommandID)
		h.mu.Unlock()
		if pc != nil {
			select {
			case pc.ch <- rep:
			default:
			}
		}
		return map[string]any{"ok": true}, nil

	case "gorca.browserHost.syncPages":
		var p struct {
			HostSessionID string                         `json:"hostSessionId"`
			Pages         []orcarpc.BrowserHostPageState `json:"pages"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "invalid syncPages payload")
		}
		var changedWorktrees []string
		h.mu.Lock()
		if p.HostSessionID != "" && p.HostSessionID == h.hostSessionID {
			h.lastSeen = time.Now()
		}
		for _, st := range p.Pages {
			if wt := h.applyPageStateLocked(st); wt != "" && !slices.Contains(changedWorktrees, wt) {
				changedWorktrees = append(changedWorktrees, wt)
			}
		}
		h.mu.Unlock()
		for _, st := range p.Pages {
			h.persistPageURLTitleIfChanged(ctx, st)
		}
		for _, wt := range changedWorktrees {
			h.server.broadcastSessionTabsUpdated(wt)
		}
		return map[string]any{"ok": true}, nil

	case "gorca.browserHost.pushFrame":
		var push orcarpc.BrowserHostFramePush
		if json.Unmarshal(req.Params, &push) != nil || push.PageID == "" || push.ImageBase64 == "" {
			return nil, rpcError("invalid_argument", "pageId and imageBase64 are required")
		}
		imgBytes, err := base64.StdEncoding.DecodeString(push.ImageBase64)
		if err != nil || len(imgBytes) == 0 {
			return nil, rpcError("invalid_argument", "invalid base64 image")
		}
		h.ingestFrame(push, imgBytes)
		return map[string]any{"ok": true}, nil
	}
	return nil, rpcError("method_not_found", "Unknown browserHost method: "+req.Method)
}

func (h *browserHostHub) applyPageStateLocked(st orcarpc.BrowserHostPageState) string {
	if st.PageID == "" {
		return ""
	}
	rec := h.pages[st.PageID]
	if rec == nil {
		return ""
	}
	prev := rec.state
	rec.state.Loading = st.Loading
	rec.state.CanGoBack = st.CanGoBack
	rec.state.CanGoForward = st.CanGoForward
	if st.URL != "" {
		rec.state.URL = st.URL
	}
	if st.Title != "" {
		rec.state.Title = st.Title
	}
	if st.ViewportWidth > 0 {
		rec.state.ViewportWidth = st.ViewportWidth
	}
	if st.ViewportHeight > 0 {
		rec.state.ViewportHeight = st.ViewportHeight
	}
	if st.ZoomFactor > 0 {
		rec.state.ZoomFactor = st.ZoomFactor
	}
	if prev.URL != rec.state.URL || prev.Title != rec.state.Title ||
		prev.Loading != rec.state.Loading || prev.CanGoBack != rec.state.CanGoBack || prev.CanGoForward != rec.state.CanGoForward {
		return rec.worktreeID
	}
	return ""
}

func (h *browserHostHub) persistPageURLTitleIfChanged(ctx context.Context, st orcarpc.BrowserHostPageState) {
	if st.PageID == "" || (st.URL == "" && st.Title == "") {
		return
	}
	h.mu.Lock()
	rec := h.pages[st.PageID]
	var wt, tabID string
	if rec != nil {
		wt = rec.worktreeID
		tabID = rec.tabID
	}
	h.mu.Unlock()
	if wt == "" || tabID == "" || (st.URL != "" && !isAllowedBrowserTabURL(st.URL)) {
		return
	}
	raw, _ := json.Marshal(map[string]any{
		"worktree":     "id:" + wt,
		"tabId":        tabID,
		"url":          st.URL,
		"title":        st.Title,
		"activePageId": st.PageID,
	})
	_, _ = h.server.catalog.mutateUpdateBrowserTab(ctx, raw)
}

func (h *browserHostHub) ingestFrame(push orcarpc.BrowserHostFramePush, imgBytes []byte) {
	fmtName := strings.ToLower(strings.TrimSpace(push.Format))
	if fmtName != "png" {
		fmtName = "jpeg"
	}

	var targets []*browserScreencastSub
	h.mu.Lock()
	if push.HostSessionID != "" && push.HostSessionID == h.hostSessionID {
		h.lastSeen = time.Now()
	}
	if rec := h.pages[push.PageID]; rec != nil {
		if push.Page != nil {
			h.applyPageStateLocked(*push.Page)
		}
		rec.lastFormat = fmtName
		rec.lastMeta = push.Metadata
		rec.lastImage = append([]byte(nil), imgBytes...)
	}
	for _, sub := range h.subs {
		if sub.pageID == push.PageID {
			targets = append(targets, sub)
		}
	}
	h.mu.Unlock()

	qf := &queuedFrame{
		format: fmtName,
		meta:   push.Metadata,
		image:  imgBytes,
	}
	for _, sub := range targets {
		h.deliverOrQueueSubscriberFrame(sub, qf)
	}
}

func (h *browserHostHub) deliverOrQueueSubscriberFrame(sub *browserScreencastSub, qf *queuedFrame) {
	if sub == nil || qf == nil {
		return
	}
	sub.mu.Lock()
	if sub.closed || !sub.readySent {
		if !sub.closed {
			sub.pending = qf
		}
		sub.mu.Unlock()
		return
	}
	if sub.frameAck && (sub.lastSentSeq-sub.lastAckSeq) >= maxInFlightScreencastFrames {
		// Slow viewer: hold only the freshest frame without queueing stale frames in memory!
		sub.pending = qf
		sub.mu.Unlock()
		return
	}
	sub.lastSentSeq++
	seq := sub.lastSentSeq
	sub.pending = nil
	sub.mu.Unlock()

	wire, err := orcarpc.EncodeBrowserScreencastFrame(seq, qf.format, qf.meta, qf.image)
	if err != nil || sub.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(sub.conn.Context(), 3*time.Second)
	sendErr := sub.conn.SendBinary(ctx, wire)
	cancel()
	if sendErr != nil {
		h.removeSubscriber(sub.subID, false)
	}
}

func (h *browserHostHub) acknowledgeFrame(principal *paired.Principal, subID string, ackSeq uint32) bool {
	if h == nil || subID == "" {
		return false
	}
	h.mu.Lock()
	sub := h.subs[subID]
	h.mu.Unlock()
	if sub == nil {
		return false
	}
	if principal != nil && sub.deviceID != "" && principal.DeviceID != sub.deviceID {
		return false
	}

	var toFlush *queuedFrame
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return false
	}
	credited := false
	if ackSeq > sub.lastAckSeq {
		if ackSeq > sub.lastSentSeq {
			ackSeq = sub.lastSentSeq
		}
		if ackSeq > sub.lastAckSeq {
			sub.lastAckSeq = ackSeq
			credited = true
		}
	}
	if sub.pending != nil && (!sub.frameAck || (sub.lastSentSeq-sub.lastAckSeq) < maxInFlightScreencastFrames) {
		toFlush = sub.pending
		sub.pending = nil
	}
	sub.mu.Unlock()

	if toFlush != nil {
		h.deliverOrQueueSubscriberFrame(sub, toFlush)
	}
	return credited
}

func (h *browserHostHub) removeSubscriber(subID string, sendEnd bool) bool {
	if h == nil || subID == "" {
		return false
	}
	h.mu.Lock()
	sub := h.subs[subID]
	if sub != nil {
		delete(h.subs, subID)
	}
	h.mu.Unlock()
	if sub == nil {
		return false
	}
	h.finishSubscriber(sub, sendEnd)
	h.reconcilePageCapture(sub.pageID)
	return true
}

func (h *browserHostHub) reconcilePageCapture(pageID string) {
	if h == nil || pageID == "" {
		return
	}
	h.mu.Lock()
	if h.hostSessionID == "" {
		h.mu.Unlock()
		return
	}
	rec := h.pages[pageID]
	var (
		hasSub      bool
		bestFormat  = "jpeg"
		bestQuality = 72
		bestMaxW    = 0
		bestMaxH    = 0
		bestVW      = 0
		bestVH      = 0
		bestMinMS   = 1000
	)
	for _, sub := range h.subs {
		if sub.pageID != pageID {
			continue
		}
		hasSub = true
		if sub.format == "png" {
			bestFormat = "png"
		}
		if sub.quality > bestQuality {
			bestQuality = sub.quality
		}
		if sub.maxWidth > bestMaxW {
			bestMaxW = sub.maxWidth
		}
		if sub.maxHeight > bestMaxH {
			bestMaxH = sub.maxHeight
		}
		if sub.viewportW > bestVW {
			bestVW = sub.viewportW
		}
		if sub.viewportH > bestVH {
			bestVH = sub.viewportH
		}
		if sub.minInterval > 0 && sub.minInterval < bestMinMS {
			bestMinMS = sub.minInterval
		}
	}
	if bestMinMS >= 1000 {
		bestMinMS = 50
	}
	cmdID := fmt.Sprintf("bh-cap-%d", h.cmdSeq.Add(1))
	cmd := orcarpc.BrowserHostCommand{
		CommandID:          cmdID,
		Kind:               "setCapture",
		PageID:             pageID,
		CaptureActive:      hasSub,
		Format:             bestFormat,
		Quality:            bestQuality,
		MaxWidth:           bestMaxW,
		MaxHeight:          bestMaxH,
		ViewportWidth:      bestVW,
		ViewportHeight:     bestVH,
		MinFrameIntervalMS: bestMinMS,
	}
	if rec != nil {
		cmd.WorkspaceID = rec.workspaceID
		cmd.WorktreeID = rec.worktreeID
		cmd.TabID = rec.tabID
		cmd.URL = rec.state.URL
	}
	h.cmdQueue = append(h.cmdQueue, cmd)
	h.wakePollerLocked()
	h.mu.Unlock()
}

func (h *browserHostHub) sendCommand(ctx context.Context, cmd orcarpc.BrowserHostCommand) (orcarpc.BrowserHostCommandReply, *orcarpc.RPCError) {
	if !h.isAttached() {
		return orcarpc.BrowserHostCommandReply{}, rpcError("browser_unavailable", "Browser automation is unavailable on this host.")
	}
	cmdID := fmt.Sprintf("bh-cmd-%d", h.cmdSeq.Add(1))
	cmd.CommandID = cmdID
	waiter := &pendingHostCommand{ch: make(chan orcarpc.BrowserHostCommandReply, 1)}

	h.mu.Lock()
	if h.hostSessionID == "" {
		h.mu.Unlock()
		return orcarpc.BrowserHostCommandReply{}, rpcError("browser_unavailable", "Browser automation is unavailable on this host.")
	}
	h.pendingCmds[cmdID] = waiter
	h.cmdQueue = append(h.cmdQueue, cmd)
	h.wakePollerLocked()
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.pendingCmds, cmdID)
		h.mu.Unlock()
	}()

	waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	select {
	case rep := <-waiter.ch:
		if !rep.OK {
			code := firstNonempty(rep.ErrorCode, "browser_error")
			msg := firstNonempty(rep.ErrorMessage, "Browser command failed.")
			return rep, rpcError(code, msg)
		}
		return rep, nil
	case <-waitCtx.Done():
		return orcarpc.BrowserHostCommandReply{}, rpcError("browser_error", "Timed out waiting for desktop browser renderer.")
	}
}

func browserCallerKey(principal *paired.Principal) string {
	if principal == nil {
		return "local-owner"
	}
	if principal.DeviceID != "" {
		return "device:" + principal.DeviceID
	}
	return "conn:" + principal.ConnectionID
}

func (h *browserHostHub) ensureKnownWorktreePage(ctx context.Context, rawWorktree, pageID string) (*hostedBrowserPageRecord, orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	if strings.TrimSpace(rawWorktree) == "" {
		return nil, orcarpc.WorktreeInfo{}, rpcError("invalid_argument", "worktree is required")
	}
	if strings.TrimSpace(pageID) == "" {
		return nil, orcarpc.WorktreeInfo{}, rpcError("invalid_argument", "page is required")
	}
	tree, rpcErr := h.server.catalog.resolveWorktree(ctx, strings.TrimPrefix(rawWorktree, "id:"))
	if rpcErr != nil {
		return nil, orcarpc.WorktreeInfo{}, rpcErr
	}
	wt := h.server.catalog.canonicalSavedWorktreeKey(tree.ID)

	h.mu.Lock()
	rec := h.pages[pageID]
	if rec != nil {
		if !worktreeKeyMatches(rec.worktreeID, wt) {
			h.mu.Unlock()
			return nil, orcarpc.WorktreeInfo{}, rpcError("not_found", "Browser page does not belong to the requested workspace.")
		}
		cp := *rec
		h.mu.Unlock()
		return &cp, tree, nil
	}
	h.mu.Unlock()

	// Hydrate from persisted `session.tabs` in `wt` (e.g., tab created on desktop before screencast started).
	snap := h.server.catalog.savedTabsSnapshot(wt)
	for _, tab := range snap.Tabs {
		if tab.Type != "browser" || tab.DocLocation != nil {
			continue
		}
		matchedURL := ""
		matchedTitle := tab.Title
		matched := false
		if tab.ActivePageID == pageID {
			matched = true
			matchedURL = tab.URL
		} else {
			for _, pg := range tab.Pages {
				if pg.ID == pageID && pg.DocLocation == nil {
					matched = true
					matchedURL = firstNonempty(pg.URL, tab.URL)
					matchedTitle = firstNonempty(pg.Title, tab.Title)
					break
				}
			}
		}
		if matched {
			newRec := &hostedBrowserPageRecord{
				pageID:      pageID,
				workspaceID: tab.BrowserWorkspaceID,
				worktreeID:  wt,
				tabID:       tab.ID,
				state: orcarpc.BrowserHostPageState{
					PageID:      pageID,
					WorkspaceID: tab.BrowserWorkspaceID,
					WorktreeID:  wt,
					TabID:       tab.ID,
					URL:         firstNonempty(matchedURL, "about:blank"),
					Title:       matchedTitle,
				},
			}
			h.mu.Lock()
			if existing := h.pages[pageID]; existing != nil {
				cp := *existing
				h.mu.Unlock()
				return &cp, tree, nil
			}
			h.pages[pageID] = newRec
			cp := *newRec
			h.mu.Unlock()
			return &cp, tree, nil
		}
	}
	return nil, orcarpc.WorktreeInfo{}, rpcError("not_found", "Browser page not found in workspace.")
}

func (h *browserHostHub) handleTabCreate(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	if !h.isAttached() {
		return nil, rpcError("browser_unavailable", "Browser automation is unavailable on this host.")
	}
	var p struct {
		Worktree            string `json:"worktree"`
		URL                 string `json:"url"`
		Title               string `json:"title"`
		Page                string `json:"page"`
		Navigation          string `json:"navigation"`
		Activate            *bool  `json:"activate"`
		WaitForRegistration *bool  `json:"waitForRegistration"`
		ProfileID           string `json:"profileId"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid browser.tabCreate parameters")
	}

	rawWT := strings.TrimSpace(p.Worktree)
	if rawWT == "" {
		// Paired / Mobile callers MUST supply an explicit authorized worktree (never fallback to savedTabWorktrees()[0]!).
		if principal != nil {
			return nil, rpcError("invalid_argument", "Explicit worktree selector is required")
		}
		if keys := h.server.catalog.savedTabWorktrees(); len(keys) > 0 {
			rawWT = keys[0]
		}
	}
	if rawWT == "" {
		return nil, rpcError("invalid_argument", "worktree is required")
	}

	// Verify worktree exists on this local execution host BEFORE allocating any tab or renderer.
	tree, rpcErr := h.server.catalog.resolveWorktree(ctx, strings.TrimPrefix(rawWT, "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}
	wt := h.server.catalog.canonicalSavedWorktreeKey(tree.ID)

	targetURL := strings.TrimSpace(p.URL)
	if targetURL == "" {
		targetURL = "about:blank"
	}
	if !isAllowedBrowserTabURL(targetURL) {
		return nil, rpcError("invalid_argument", "Only http://, https://, and about:blank URLs are supported")
	}

	store := h.server.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before creating browser tabs")
	}

	callerKey := browserCallerKey(principal)
	provisionalPageID := strings.TrimSpace(p.Page)
	waitReg := p.WaitForRegistration == nil || *p.WaitForRegistration

	// Idempotent reconciliation when client supplies provisional `page` (e.g. retry after lost reply / reconnect):
	if provisionalPageID != "" {
		h.mu.Lock()
		existingRec := h.pages[provisionalPageID]
		h.mu.Unlock()
		if existingRec != nil {
			if !worktreeKeyMatches(existingRec.worktreeID, wt) || (existingRec.creatorKey != "" && existingRec.creatorKey != callerKey) {
				return nil, rpcError("invalid_argument", "Browser page ID conflicts with another workspace or caller")
			}
			snap := h.server.catalog.savedTabsSnapshot(wt)
			for _, t := range snap.Tabs {
				if t.Type == "browser" && t.ActivePageID == provisionalPageID {
					if waitReg {
						_, _ = h.sendCommand(ctx, orcarpc.BrowserHostCommand{
							Kind:        "ensurePage",
							PageID:      provisionalPageID,
							WorkspaceID: t.BrowserWorkspaceID,
							WorktreeID:  wt,
							TabID:       t.ID,
							URL:         firstNonempty(t.URL, targetURL),
						})
					}
					return map[string]any{
						"browserPageId":    provisionalPageID,
						"tab":              t,
						"publicationEpoch": snap.PublicationEpoch,
						"snapshotVersion":  snap.SnapshotVersion,
					}, nil
				}
			}
		}
		// Also check persisted snapshot in case runtime restarted after commit!
		snapBefore := h.server.catalog.savedTabsSnapshot(wt)
		for _, t := range snapBefore.Tabs {
			if t.Type == "browser" && t.ActivePageID == provisionalPageID {
				h.mu.Lock()
				if h.pages[provisionalPageID] == nil {
					h.pages[provisionalPageID] = &hostedBrowserPageRecord{
						pageID:      provisionalPageID,
						workspaceID: t.BrowserWorkspaceID,
						worktreeID:  wt,
						tabID:       t.ID,
						creatorKey:  callerKey,
						state: orcarpc.BrowserHostPageState{
							PageID:      provisionalPageID,
							WorkspaceID: t.BrowserWorkspaceID,
							WorktreeID:  wt,
							TabID:       t.ID,
							URL:         firstNonempty(t.URL, targetURL),
							Title:       t.Title,
						},
					}
				}
				h.mu.Unlock()
				if waitReg {
					_, _ = h.sendCommand(ctx, orcarpc.BrowserHostCommand{
						Kind:        "ensurePage",
						PageID:      provisionalPageID,
						WorkspaceID: t.BrowserWorkspaceID,
						WorktreeID:  wt,
						TabID:       t.ID,
						URL:         firstNonempty(t.URL, targetURL),
					})
				}
				return map[string]any{
					"browserPageId":    provisionalPageID,
					"tab":              t,
					"publicationEpoch": snapBefore.PublicationEpoch,
					"snapshotVersion":  snapBefore.SnapshotVersion,
				}, nil
			}
		}
	}

	pageID := provisionalPageID
	if pageID == "" {
		pageID, _ = orcad.NewUUIDv4()
	}
	tabID, _ := orcad.NewUUIDv4()
	wsID, _ := orcad.NewUUIDv4()
	title := firstNonempty(strings.TrimSpace(p.Title), targetURL)
	nowMS := float64(time.Now().UnixMilli())

	// Mobile / `navigation: "caller"` opens the browser tab for the caller without stealing desktop focus!
	activateSharedDesktopFocus := true
	if p.Activate != nil && !*p.Activate {
		activateSharedDesktopFocus = false
	}
	if strings.TrimSpace(p.Navigation) == "caller" || (principal != nil && principal.Scope == "mobile" && strings.TrimSpace(p.Navigation) != "host" && strings.TrimSpace(p.Navigation) != "all") {
		activateSharedDesktopFocus = false
	}

	// Register page ownership BEFORE broadcasting session.tabs.updated so a phone reacting to the stream event
	// before the RPC reply immediately finds `pageID` registered and ready!
	h.mu.Lock()
	h.pages[pageID] = &hostedBrowserPageRecord{
		pageID:      pageID,
		workspaceID: wsID,
		worktreeID:  wt,
		tabID:       tabID,
		creatorKey:  callerKey,
		state: orcarpc.BrowserHostPageState{
			PageID:      pageID,
			WorkspaceID: wsID,
			WorktreeID:  wt,
			TabID:       tabID,
			URL:         targetURL,
			Title:       title,
		},
	}
	h.mu.Unlock()

	if waitReg {
		rep, cmdErr := h.sendCommand(ctx, orcarpc.BrowserHostCommand{
			Kind:        "ensurePage",
			PageID:      pageID,
			WorkspaceID: wsID,
			WorktreeID:  wt,
			TabID:       tabID,
			URL:         targetURL,
		})
		if cmdErr != nil {
			h.mu.Lock()
			delete(h.pages, pageID)
			h.mu.Unlock()
			return nil, cmdErr
		}
		if rep.Page != nil && rep.Page.Title != "" && strings.TrimSpace(p.Title) == "" {
			title = rep.Page.Title
		}
	}

	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		groupID := ensureWorktreeGroup(sess, wt, "", tabID, activateSharedDesktopFocus)

		var browsers map[string][]profile.SessionBrowserTab
		_ = json.Unmarshal(sess["browserTabsByWorktree"], &browsers)
		if browsers == nil {
			browsers = make(map[string][]profile.SessionBrowserTab)
		}
		browsers[wt] = append(browsers[wt], profile.SessionBrowserTab{
			ID:           wsID,
			WorktreeID:   wt,
			ActivePageID: &pageID,
			PageIDs:      []string{pageID},
			URL:          targetURL,
			Title:        title,
		})
		sess["browserTabsByWorktree"], _ = json.Marshal(browsers)

		var pages map[string][]profile.SessionBrowserPage
		_ = json.Unmarshal(sess["browserPagesByWorkspace"], &pages)
		if pages == nil {
			pages = make(map[string][]profile.SessionBrowserPage)
		}
		pages[wsID] = []profile.SessionBrowserPage{{
			ID:          pageID,
			WorkspaceID: wsID,
			WorktreeID:  wt,
			URL:         targetURL,
			Title:       title,
		}}
		sess["browserPagesByWorkspace"], _ = json.Marshal(pages)

		var unified map[string][]profile.SessionUnifiedTab
		_ = json.Unmarshal(sess["unifiedTabs"], &unified)
		if unified == nil {
			unified = make(map[string][]profile.SessionUnifiedTab)
		}
		unified[wt] = append(unified[wt], profile.SessionUnifiedTab{
			ID:          tabID,
			EntityID:    wsID,
			GroupID:     groupID,
			WorktreeID:  wt,
			ContentType: "browser",
			Label:       title,
			SortOrder:   float64(len(unified[wt])),
			CreatedAt:   nowMS,
		})
		sess["unifiedTabs"], _ = json.Marshal(unified)
		if activateSharedDesktopFocus {
			setNestedStringMapEntry(sess, "activeTabIdByWorktree", wt, tabID)
			setNestedStringMapEntry(sess, "activeBrowserTabIdByWorktree", wt, wsID)
			setNestedStringMapEntry(sess, "activeGroupIdByWorktree", wt, groupID)
			setNestedStringMapEntry(sess, "activeTabTypeByWorktree", wt, "browser")
		}
		encoded, mErr := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": encoded}, mErr
	})
	if err != nil {
		h.onPagesClosed([]string{pageID})
		return nil, rpcError("runtime_error", err.Error())
	}

	h.server.broadcastSessionTabsUpdated(wt)
	snap := h.server.catalog.savedTabsSnapshot(wt)
	var createdTab orcarpc.SessionTabItem
	for _, t := range snap.Tabs {
		if t.ID == tabID {
			createdTab = t
			break
		}
	}
	if createdTab.ID == "" {
		f := false
		pidCopy := pageID
		createdTab = orcarpc.SessionTabItem{
			Type:               "browser",
			ID:                 tabID,
			Title:              title,
			URL:                targetURL,
			BrowserWorkspaceID: wsID,
			BrowserPageID:      &pidCopy,
			ActivePageID:       pageID,
			Loading:            &f,
			CanGoBack:          &f,
			CanGoForward:       &f,
			IsActive:           activateSharedDesktopFocus,
		}
	}
	return map[string]any{
		"browserPageId":    pageID,
		"tab":              createdTab,
		"publicationEpoch": snap.PublicationEpoch,
		"snapshotVersion":  snap.SnapshotVersion,
	}, nil
}

func (h *browserHostHub) handleScreencastSubscribe(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	sendRefusal := func(rpcErr *orcarpc.RPCError) error {
		b, _ := json.Marshal(orcarpc.Response{
			ID:    req.ID,
			OK:    false,
			Error: rpcErr,
			Meta:  &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		return c.SendText(ctx, b)
	}
	if !h.isAttached() {
		return sendRefusal(rpcError("browser_unavailable", "Browser automation is unavailable on this host."))
	}
	var p struct {
		Worktree           string `json:"worktree"`
		Page               string `json:"page"`
		Format             string `json:"format"`
		Quality            int    `json:"quality"`
		MaxWidth           int    `json:"maxWidth"`
		MaxHeight          int    `json:"maxHeight"`
		ViewportWidth      int    `json:"viewportWidth"`
		ViewportHeight     int    `json:"viewportHeight"`
		MinFrameIntervalMS int    `json:"minFrameIntervalMs"`
		FrameAck           any    `json:"frameAck"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return sendRefusal(rpcError("invalid_argument", "Invalid browser.screencast parameters"))
	}
	rec, _, rpcErr := h.ensureKnownWorktreePage(ctx, p.Worktree, p.Page)
	if rpcErr != nil {
		return sendRefusal(rpcErr)
	}

	fmtName := strings.ToLower(strings.TrimSpace(p.Format))
	if fmtName != "png" {
		fmtName = "jpeg"
	}
	frameAck := false
	switch v := p.FrameAck.(type) {
	case bool:
		frameAck = v
	case float64:
		frameAck = v != 0
	}

	principal := c.Principal()
	subUUID, _ := orcad.NewUUIDv4()
	subID := rec.pageID + ":" + subUUID
	sub := &browserScreencastSub{
		subID:        subID,
		reqID:        req.ID,
		conn:         c,
		deviceID:     principal.DeviceID,
		connectionID: principal.ConnectionID,
		worktreeID:   rec.worktreeID,
		pageID:       rec.pageID,
		format:       fmtName,
		quality:      clampBrowserInt(defaultIfZero(p.Quality, 72), 30, 95),
		maxWidth:     clampBrowserInt(defaultIfZero(p.MaxWidth, 1280), 320, 2400),
		maxHeight:    clampBrowserInt(defaultIfZero(p.MaxHeight, 800), 240, 2160),
		viewportW:    p.ViewportWidth,
		viewportH:    p.ViewportHeight,
		minInterval:  clampBrowserInt(defaultIfZero(p.MinFrameIntervalMS, 50), 33, 1000),
		frameAck:     frameAck,
	}

	// Ensure a single active browser screencast per WebSocket connection (replacing any stale stream from this peer).
	var replaced []*browserScreencastSub
	var cachedInitial *queuedFrame
	h.mu.Lock()
	if h.hostSessionID == "" {
		h.mu.Unlock()
		return sendRefusal(rpcError("browser_unavailable", "Browser automation is unavailable on this host."))
	}
	for id, old := range h.subs {
		if old.conn == c {
			replaced = append(replaced, old)
			delete(h.subs, id)
		}
	}
	h.subs[subID] = sub
	if curRec := h.pages[rec.pageID]; curRec != nil && len(curRec.lastImage) > 0 && curRec.lastFormat == fmtName {
		cachedInitial = &queuedFrame{
			format: curRec.lastFormat,
			meta:   curRec.lastMeta,
			image:  append([]byte(nil), curRec.lastImage...),
		}
	}
	h.mu.Unlock()

	for _, old := range replaced {
		h.finishSubscriber(old, false)
		if old.pageID != rec.pageID {
			h.reconcilePageCapture(old.pageID)
		}
	}

	context.AfterFunc(c.Context(), func() {
		h.removeSubscriber(subID, false)
	})

	// Send `ready` text envelope FIRST so `RpcClientStreamRegistry` sets `activeBrowserRequestId` before binary `0x62` frames arrive!
	readyPayload := map[string]any{
		"type":           "ready",
		"subscriptionId": subID,
		"browserPageId":  rec.pageID,
		"format":         fmtName,
		"frameAck":       frameAck,
		"tab": map[string]any{
			"browserPageId": rec.pageID,
			"index":         0,
			"url":           firstNonempty(rec.state.URL, "about:blank"),
			"title":         firstNonempty(rec.state.Title, "Browser"),
			"active":        true,
			"canGoBack":     rec.state.CanGoBack,
			"canGoForward":  rec.state.CanGoForward,
		},
	}
	readyRaw, _ := json.Marshal(readyPayload)
	readyResp, _ := json.Marshal(orcarpc.Response{
		ID:        req.ID,
		OK:        true,
		Streaming: true,
		Result:    readyRaw,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
	})
	if err := c.SendText(ctx, readyResp); err != nil {
		h.removeSubscriber(subID, false)
		return err
	}

	var pendingAfterReady *queuedFrame
	sub.mu.Lock()
	sub.readySent = true
	if sub.pending != nil {
		pendingAfterReady = sub.pending
		sub.pending = nil
	} else if cachedInitial != nil {
		pendingAfterReady = cachedInitial
	}
	sub.mu.Unlock()

	if pendingAfterReady != nil {
		h.deliverOrQueueSubscriberFrame(sub, pendingAfterReady)
	}
	h.reconcilePageCapture(rec.pageID)
	return nil
}

func (h *browserHostHub) handlePageCommand(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "browser.profileList":
		if !h.isAttached() {
			return nil, rpcError("browser_unavailable", "Browser automation is unavailable on this host."), true
		}
		return map[string]any{
			"profiles": []map[string]any{
				{"id": "default", "label": "Default"},
			},
		}, nil, true

	case "browser.screencast.ack":
		var p struct {
			SubscriptionID string `json:"subscriptionId"`
			Seq            uint32 `json:"seq"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SubscriptionID == "" {
			return nil, rpcError("invalid_argument", "subscriptionId is required"), true
		}
		credited := h.acknowledgeFrame(principal, p.SubscriptionID, p.Seq)
		return map[string]any{"credited": credited}, nil, true

	case "browser.screencast.unsubscribe":
		var p struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.SubscriptionID == "" {
			return nil, rpcError("invalid_argument", "subscriptionId is required"), true
		}
		h.mu.Lock()
		sub := h.subs[p.SubscriptionID]
		h.mu.Unlock()
		if sub != nil && principal != nil && sub.deviceID != "" && principal.DeviceID != sub.deviceID {
			return map[string]any{"unsubscribed": false}, nil, true
		}
		h.removeSubscriber(p.SubscriptionID, false)
		return map[string]any{"unsubscribed": true}, nil, true

	case "browser.tabCreate":
		out, rpcErr := h.handleTabCreate(ctx, principal, req)
		return out, rpcErr, true
	}

	var kind string
	switch req.Method {
	case "browser.goto":
		kind = "goto"
	case "browser.back":
		kind = "back"
	case "browser.forward":
		kind = "forward"
	case "browser.reload":
		kind = "reload"
	case "browser.stop":
		kind = "stop"
	case "browser.viewport":
		kind = "viewport"
	case "browser.mouseClick":
		kind = "mouseClick"
	case "browser.mouseMove":
		kind = "mouseMove"
	case "browser.mouseDown":
		kind = "mouseDown"
	case "browser.mouseUp":
		kind = "mouseUp"
	case "browser.mouseWheel":
		kind = "mouseWheel"
	case "browser.keyboardInsertText":
		kind = "keyboardInsertText"
	case "browser.keypress":
		kind = "keypress"
	default:
		return nil, nil, false
	}

	if !h.isAttached() {
		return nil, rpcError("browser_unavailable", "Browser automation is unavailable on this host."), true
	}

	var p struct {
		Worktree    string   `json:"worktree"`
		Page        string   `json:"page"`
		URL         string   `json:"url"`
		IgnoreCache bool     `json:"ignoreCache"`
		Width       int      `json:"width"`
		Height      int      `json:"height"`
		X           float64  `json:"x"`
		Y           float64  `json:"y"`
		DX          *float64 `json:"dx"`
		DY          *float64 `json:"dy"`
		DeltaX      float64  `json:"deltaX"`
		DeltaY      float64  `json:"deltaY"`
		Radius      float64  `json:"radius"`
		Button      string   `json:"button"`
		Text        string   `json:"text"`
		Key         string   `json:"key"`
		Modifiers   []string `json:"modifiers"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid "+req.Method+" parameters"), true
	}
	rec, _, rpcErr := h.ensureKnownWorktreePage(ctx, p.Worktree, p.Page)
	if rpcErr != nil {
		return nil, rpcErr, true
	}
	if kind == "goto" && !isAllowedBrowserTabURL(p.URL) {
		return nil, rpcError("invalid_argument", "Only http://, https://, and about:blank URLs are allowed"), true
	}
	if kind == "mouseWheel" {
		// Orca Mobile sends dx/dy, including zero for a stationary axis.
		if p.DX != nil {
			p.DeltaX = *p.DX
		}
		if p.DY != nil {
			p.DeltaY = *p.DY
		}
	}

	cmd := orcarpc.BrowserHostCommand{
		Kind:           kind,
		PageID:         rec.pageID,
		WorkspaceID:    rec.workspaceID,
		WorktreeID:     rec.worktreeID,
		TabID:          rec.tabID,
		URL:            firstNonempty(p.URL, rec.state.URL),
		IgnoreCache:    p.IgnoreCache,
		ViewportWidth:  p.Width,
		ViewportHeight: p.Height,
		X:              p.X,
		Y:              p.Y,
		DeltaX:         p.DeltaX,
		DeltaY:         p.DeltaY,
		Radius:         p.Radius,
		Button:         p.Button,
		Text:           p.Text,
		Key:            p.Key,
		Modifiers:      p.Modifiers,
	}
	rep, cmdErr := h.sendCommand(ctx, cmd)
	if cmdErr != nil {
		return nil, cmdErr, true
	}
	if rep.Page != nil {
		h.persistPageURLTitleIfChanged(ctx, *rep.Page)
		h.server.broadcastSessionTabsUpdated(rec.worktreeID)
	}
	switch kind {
	case "goto":
		settledURL := firstNonempty(p.URL, rec.state.URL)
		settledTitle := rec.state.Title
		if rep.Page != nil {
			settledURL = firstNonempty(rep.Page.URL, settledURL)
			settledTitle = firstNonempty(rep.Page.Title, settledTitle)
		}
		return map[string]any{"url": settledURL, "title": settledTitle, "ok": true}, nil, true
	case "mouseWheel":
		return map[string]any{"positioned": true, "ok": true}, nil, true
	default:
		return map[string]any{"ok": true}, nil, true
	}
}

func clampBrowserInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func defaultIfZero(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}
