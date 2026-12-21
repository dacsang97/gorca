package orcadserver

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type mobileFitEntry struct {
	Held           bool
	Cols           int
	Rows           int
	DriverClientID string
	RestoreGen     uint64
}

type desktopViewportOwner struct {
	conn     *paired.Connection
	streamID uint32
	cols     int
	rows     int
}

// Desktop state is a snapshot. A slow desktop must never hold up an input
// acknowledgement or build an unbounded backlog of obsolete viewport updates.
type desktopStateDelivery struct {
	mu      sync.Mutex
	running bool
	latest  func()
}

func (d *desktopStateDelivery) enqueue(send func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running {
		d.latest = send
		return
	}
	d.running = true
	go func() {
		for {
			send()
			d.mu.Lock()
			send, d.latest = d.latest, nil
			if send == nil {
				d.running = false
				d.mu.Unlock()
				return
			}
			d.mu.Unlock()
		}
	}()
}

type desktopMuxTarget struct {
	stream   *terminalStream
	conn     *paired.Connection
	muxReqID string
	streamID uint32
}

func isMobileCaller(principal *paired.Principal, clientType string) bool {
	if clientType == "mobile" {
		return true
	}
	if clientType != "" && clientType != "mobile" {
		return false
	}
	return principal != nil && principal.Scope == "mobile"
}

func resolveMobileClientID(principal *paired.Principal, clientID string) string {
	if clientID != "" {
		return clientID
	}
	if principal != nil && principal.DeviceID != "" {
		return principal.DeviceID
	}
	return "mobile"
}

func (m *multiplex) registerMultiplexReqID(c *paired.Connection, reqID string) {
	if m == nil || c == nil || reqID == "" {
		return
	}
	m.mu.Lock()
	if m.muxReqIDs == nil {
		m.muxReqIDs = make(map[*paired.Connection]string)
	}
	m.muxReqIDs[c] = reqID
	m.mu.Unlock()
}

func (m *multiplex) isMobileFitHeld(handle string) bool {
	if m == nil || handle == "" {
		return false
	}
	m.mobileFitMu.Lock()
	defer m.mobileFitMu.Unlock()
	if m.mobileFits == nil {
		return false
	}
	e := m.mobileFits[handle]
	return e != nil && e.Held
}

func (m *multiplex) getAutoRestoreFitMS() *int64 {
	if m == nil {
		return nil
	}
	m.mobileFitMu.Lock()
	defer m.mobileFitMu.Unlock()
	if m.autoRestoreFitMS == nil {
		return nil
	}
	v := *m.autoRestoreFitMS
	return &v
}

func (m *multiplex) setAutoRestoreFitMS(ms *int64) *int64 {
	if m == nil {
		return nil
	}
	m.mobileFitMu.Lock()
	if ms == nil {
		m.autoRestoreFitMS = nil
	} else {
		v := max(int64(0), *ms)
		m.autoRestoreFitMS = &v
	}
	var out *int64
	if m.autoRestoreFitMS != nil {
		cp := *m.autoRestoreFitMS
		out = &cp
	}
	m.mobileFitMu.Unlock()
	return out
}

func (m *multiplex) currentPtySize(ctx context.Context, handle string) (int, int) {
	if m != nil && m.server != nil && m.server.terminal != nil && m.server.terminal.host != nil && handle != "" {
		if sessions, err := m.server.terminal.host.ListSessions(ctx); err == nil {
			for _, s := range sessions.Sessions {
				if s.SessionID == handle && s.Cols > 0 && s.Rows > 0 {
					return int(s.Cols), int(s.Rows)
				}
			}
		}
	}
	return 80, 24
}

func (m *multiplex) markMobileViewport(ctx context.Context, handle, clientID string, cols, rows int, setDriver bool) {
	if m == nil || handle == "" {
		return
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = m.currentPtySize(ctx, handle)
	}
	m.mobileFitMu.Lock()
	if m.mobileFits == nil {
		m.mobileFits = make(map[string]*mobileFitEntry)
	}
	e := m.mobileFits[handle]
	if e == nil {
		e = &mobileFitEntry{}
		m.mobileFits[handle] = e
	}
	e.Held = true
	e.Cols = cols
	e.Rows = rows
	e.RestoreGen++
	if setDriver {
		e.DriverClientID = firstNonempty(clientID, "mobile")
	}
	snap := *e
	m.mobileFitMu.Unlock()

	m.broadcastMobileStateToDesktop(ctx, handle, snap, "idle")
}

func (m *multiplex) markMobileActor(ctx context.Context, handle, clientID string, cols, rows int) {
	if m == nil || handle == "" {
		return
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	m.mobileFitMu.Lock()
	if m.mobileFits == nil {
		m.mobileFits = make(map[string]*mobileFitEntry)
	}
	e := m.mobileFits[handle]
	if e == nil {
		e = &mobileFitEntry{Cols: cols, Rows: rows}
		m.mobileFits[handle] = e
	}
	if e.Cols <= 0 || e.Rows <= 0 {
		e.Cols, e.Rows = cols, rows
	}
	if e.Held && e.DriverClientID == firstNonempty(clientID, "mobile") {
		e.RestoreGen++
		m.mobileFitMu.Unlock()
		return
	}
	e.Held = true
	e.DriverClientID = firstNonempty(clientID, "mobile")
	e.RestoreGen++
	snap := *e
	m.mobileFitMu.Unlock()

	m.broadcastMobileStateToDesktop(ctx, handle, snap, "idle")
}

func (m *multiplex) hasActiveMobileStream(handle string) (bool, string) {
	if m == nil || handle == "" {
		return false, ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, connStreams := range m.streams {
		for _, st := range connStreams {
			if st.handle == handle && st.isMobile && !st.leaseOnly && st.conn != nil && st.conn.Context().Err() == nil {
				return true, st.mobileClientID
			}
		}
	}
	return false, ""
}

func (m *multiplex) onMobileStreamClosed(handle string) {
	if m == nil || handle == "" {
		return
	}
	stillMobile, nextClientID := m.hasActiveMobileStream(handle)

	m.mobileFitMu.Lock()
	if m.mobileFits == nil {
		m.mobileFitMu.Unlock()
		return
	}
	e := m.mobileFits[handle]
	if e == nil {
		m.mobileFitMu.Unlock()
		return
	}
	var autoMS *int64
	if stillMobile {
		e.DriverClientID = firstNonempty(nextClientID, "mobile")
	} else {
		e.DriverClientID = ""
		if e.Held && m.autoRestoreFitMS != nil {
			v := *m.autoRestoreFitMS
			autoMS = &v
		}
	}
	e.RestoreGen++
	gen := e.RestoreGen
	snap := *e
	m.mobileFitMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	m.broadcastMobileStateToDesktop(ctx, handle, snap, "idle")
	cancel()

	if autoMS != nil {
		delay := time.Duration(*autoMS) * time.Millisecond
		time.AfterFunc(delay, func() {
			m.mobileFitMu.Lock()
			cur := m.mobileFits[handle]
			if cur == nil || !cur.Held || cur.RestoreGen != gen || cur.DriverClientID != "" {
				m.mobileFitMu.Unlock()
				return
			}
			cur.Held = false
			nextSnap := *cur
			m.mobileFitMu.Unlock()

			rctx, rcancel := context.WithTimeout(context.Background(), time.Second)
			m.broadcastMobileStateToDesktop(rctx, handle, nextSnap, "idle")
			rcancel()
		})
	}
}

func (m *multiplex) reclaimForDesktop(ctx context.Context, handle string) bool {
	if m == nil || handle == "" {
		return false
	}
	cols, rows := m.currentPtySize(ctx, handle)

	m.mobileFitMu.Lock()
	var wasActive bool
	var snap mobileFitEntry
	if m.mobileFits != nil {
		if e := m.mobileFits[handle]; e != nil {
			wasActive = e.Held || e.DriverClientID != ""
			e.Held = false
			e.DriverClientID = ""
			e.Cols = cols
			e.Rows = rows
			e.RestoreGen++
			snap = *e
			delete(m.mobileFits, handle)
		}
	}
	if !wasActive {
		snap = mobileFitEntry{Held: false, Cols: cols, Rows: rows}
	}
	m.mobileFitMu.Unlock()

	m.broadcastMobileStateToDesktop(ctx, handle, snap, "desktop")
	return wasActive
}

func (m *multiplex) reclaimAllForDesktop(ctx context.Context) int {
	if m == nil {
		return 0
	}
	m.mobileFitMu.Lock()
	handles := make([]string, 0, len(m.mobileFits))
	for h, e := range m.mobileFits {
		if e != nil && (e.Held || e.DriverClientID != "") {
			handles = append(handles, h)
		}
	}
	m.mobileFitMu.Unlock()

	count := 0
	for _, h := range handles {
		if m.reclaimForDesktop(ctx, h) {
			count++
		}
	}
	return count
}

func (m *multiplex) clearTerminalMobileState(handle string) {
	if m == nil || handle == "" {
		return
	}
	m.mobileFitMu.Lock()
	delete(m.mobileFits, handle)
	delete(m.desktopOwners, handle)
	m.mobileFitMu.Unlock()
}

func (m *multiplex) isDesktopOwnerAlive(owner desktopViewportOwner, handle string) bool {
	if m == nil || owner.conn == nil || owner.streamID == 0 || owner.conn.Context().Err() != nil {
		return false
	}
	m.mu.Lock()
	var st *terminalStream
	if connStreams := m.streams[owner.conn]; connStreams != nil {
		st = connStreams[owner.streamID]
	}
	m.mu.Unlock()
	if st == nil || st.handle != handle || st.isMobile || st.subReqID != "" {
		return false
	}
	st.mu.Lock()
	paused := st.paused
	st.mu.Unlock()
	return !paused
}

func (m *multiplex) activeDesktopOwner(handle string) (desktopViewportOwner, bool) {
	if m == nil || handle == "" {
		return desktopViewportOwner{}, false
	}
	m.mobileFitMu.Lock()
	owner, ok := m.desktopOwners[handle]
	m.mobileFitMu.Unlock()
	if !ok {
		return desktopViewportOwner{}, false
	}
	if !m.isDesktopOwnerAlive(owner, handle) {
		m.mobileFitMu.Lock()
		if cur, exists := m.desktopOwners[handle]; exists && cur == owner {
			delete(m.desktopOwners, handle)
		}
		m.mobileFitMu.Unlock()
		return desktopViewportOwner{}, false
	}
	return owner, true
}

func (m *multiplex) setDesktopOwner(handle string, owner desktopViewportOwner) {
	if m == nil || handle == "" || owner.conn == nil || owner.streamID == 0 {
		return
	}
	m.mobileFitMu.Lock()
	if m.desktopOwners == nil {
		m.desktopOwners = make(map[string]desktopViewportOwner)
	}
	m.desktopOwners[handle] = owner
	m.mobileFitMu.Unlock()
}

func (m *multiplex) releaseDesktopOwner(ctx context.Context, handle string, conn *paired.Connection, streamID uint32) {
	if m == nil || handle == "" || conn == nil || streamID == 0 {
		return
	}
	m.mobileFitMu.Lock()
	owner, ok := m.desktopOwners[handle]
	if !ok || owner.conn != conn || owner.streamID != streamID {
		m.mobileFitMu.Unlock()
		return
	}
	delete(m.desktopOwners, handle)
	held := m.mobileFits != nil && m.mobileFits[handle] != nil && m.mobileFits[handle].Held
	m.mobileFitMu.Unlock()
	if !held {
		cols, rows := m.currentPtySize(ctx, handle)
		m.broadcastMobileStateToDesktop(ctx, handle, mobileFitEntry{Held: false, Cols: cols, Rows: rows}, "idle")
	}
}

func (m *multiplex) emitDesktopFitToStream(ctx context.Context, c *paired.Connection, s *terminalStream, mode string, cols, rows int) {
	if m == nil || c == nil || s == nil || s.isMobile || s.subReqID != "" {
		return
	}
	m.mu.Lock()
	reqID := m.muxReqIDs[c]
	m.mu.Unlock()
	if reqID == "" {
		return
	}
	fitJSON, _ := json.Marshal(map[string]any{
		"type":     "fit-override-changed",
		"streamId": s.id,
		"mode":     mode,
		"cols":     cols,
		"rows":     rows,
	})
	fitEnv, _ := json.Marshal(orcarpc.Response{
		ID:        reqID,
		OK:        true,
		Streaming: true,
		Result:    fitJSON,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	_ = c.SendText(ctx, fitEnv)
}

func (m *multiplex) emitInitialMobileStateToStream(ctx context.Context, c *paired.Connection, s *terminalStream, defaultCols, defaultRows int) {
	if m == nil || c == nil || s == nil || s.isMobile || s.subReqID != "" {
		return
	}
	m.mu.Lock()
	reqID := m.muxReqIDs[c]
	m.mu.Unlock()
	if reqID == "" {
		return
	}

	m.mobileFitMu.Lock()
	var snap mobileFitEntry
	if m.mobileFits != nil && m.mobileFits[s.handle] != nil {
		snap = *m.mobileFits[s.handle]
	} else {
		snap = mobileFitEntry{Held: false, Cols: defaultCols, Rows: defaultRows}
	}
	m.mobileFitMu.Unlock()
	if snap.Cols <= 0 || snap.Rows <= 0 {
		snap.Cols, snap.Rows = defaultCols, defaultRows
	}

	var owner *desktopViewportOwner
	if !snap.Held {
		if o, ok := m.activeDesktopOwner(s.handle); ok {
			owner = &o
		}
	}
	m.sendMobileStateEvents(ctx, desktopMuxTarget{stream: s, conn: c, muxReqID: reqID, streamID: s.id}, snap, owner, "idle")
}

func (m *multiplex) broadcastMobileStateToDesktop(ctx context.Context, handle string, snap mobileFitEntry, fallbackDriverKind string) {
	if m == nil || handle == "" {
		return
	}
	var targets []desktopMuxTarget
	m.mu.Lock()
	for conn, connStreams := range m.streams {
		if conn == nil || conn.Context().Err() != nil {
			continue
		}
		reqID := m.muxReqIDs[conn]
		if reqID == "" {
			continue
		}
		for _, st := range connStreams {
			if st.handle == handle && !st.isMobile && st.subReqID == "" {
				targets = append(targets, desktopMuxTarget{
					stream:   st,
					conn:     conn,
					muxReqID: reqID,
					streamID: st.id,
				})
			}
		}
	}
	m.mu.Unlock()

	var owner *desktopViewportOwner
	if !snap.Held {
		if o, ok := m.activeDesktopOwner(handle); ok {
			owner = &o
		}
	}
	for _, t := range targets {
		t.stream.desktopState.enqueue(func() {
			// The request can finish before the desktop consumes the event.
			m.sendMobileStateEvents(t.conn.Context(), t, snap, owner, fallbackDriverKind)
		})
	}
}

func (m *multiplex) sendMobileStateEvents(ctx context.Context, target desktopMuxTarget, snap mobileFitEntry, owner *desktopViewportOwner, fallbackDriverKind string) {
	if target.conn == nil || target.muxReqID == "" {
		return
	}
	mode := "desktop-fit"
	cols, rows := snap.Cols, snap.Rows
	if snap.Held {
		mode = "mobile-fit"
	} else if owner != nil && (owner.conn != target.conn || owner.streamID != target.streamID) {
		mode = "remote-desktop-fit"
		if owner.cols > 0 && owner.rows > 0 {
			cols, rows = owner.cols, owner.rows
		}
	}
	fitJSON, _ := json.Marshal(map[string]any{
		"type":     "fit-override-changed",
		"streamId": target.streamID,
		"mode":     mode,
		"cols":     cols,
		"rows":     rows,
	})
	fitEnv, _ := json.Marshal(orcarpc.Response{
		ID:        target.muxReqID,
		OK:        true,
		Streaming: true,
		Result:    fitJSON,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	_ = target.conn.SendText(ctx, fitEnv)

	var driverObj map[string]any
	if snap.DriverClientID != "" {
		driverObj = map[string]any{
			"kind":     "mobile",
			"clientId": snap.DriverClientID,
		}
	} else {
		if fallbackDriverKind == "" {
			fallbackDriverKind = "idle"
		}
		driverObj = map[string]any{
			"kind": fallbackDriverKind,
		}
	}
	drvJSON, _ := json.Marshal(map[string]any{
		"type":     "driver-changed",
		"streamId": target.streamID,
		"driver":   driverObj,
	})
	drvEnv, _ := json.Marshal(orcarpc.Response{
		ID:        target.muxReqID,
		OK:        true,
		Streaming: true,
		Result:    drvJSON,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	_ = target.conn.SendText(ctx, drvEnv)
}
