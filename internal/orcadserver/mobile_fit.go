package orcadserver

import (
	"context"
	"encoding/json"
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

type desktopMuxTarget struct {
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

func (m *multiplex) markMobileActor(ctx context.Context, handle, clientID string) {
	if m == nil || handle == "" {
		return
	}
	cols, rows := m.currentPtySize(ctx, handle)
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
	m.mobileFitMu.Unlock()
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

	m.sendMobileStateEvents(ctx, desktopMuxTarget{conn: c, muxReqID: reqID, streamID: s.id}, snap, "idle")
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
					conn:     conn,
					muxReqID: reqID,
					streamID: st.id,
				})
			}
		}
	}
	m.mu.Unlock()

	for _, t := range targets {
		m.sendMobileStateEvents(ctx, t, snap, fallbackDriverKind)
	}
}

func (m *multiplex) sendMobileStateEvents(ctx context.Context, target desktopMuxTarget, snap mobileFitEntry, fallbackDriverKind string) {
	if target.conn == nil || target.muxReqID == "" {
		return
	}
	mode := "desktop-fit"
	if snap.Held {
		mode = "mobile-fit"
	}
	fitJSON, _ := json.Marshal(map[string]any{
		"type":     "fit-override-changed",
		"streamId": target.streamID,
		"mode":     mode,
		"cols":     snap.Cols,
		"rows":     snap.Rows,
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
