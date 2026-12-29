package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ---------- Persistent Device-Bound Terminal Input Session Ledger ----------

type appliedInputRecord struct {
	PayloadSHA      string `json:"payloadSha"`
	BytesWritten    int    `json:"bytesWritten"`
	DeliveryUnknown bool   `json:"deliveryUnknown,omitempty"`
}

type inputSessionRecord struct {
	SessionID     string                        `json:"sessionId"`
	DeviceID      string                        `json:"deviceId"`
	PtyID         string                        `json:"ptyId"`
	IncarnationID string                        `json:"incarnationId"`
	StartedAtMS   int64                         `json:"startedAtMs"`
	MaxSeq        uint64                        `json:"maxSeq"`
	Blocked       bool                          `json:"blocked,omitempty"`
	Applied       map[uint64]appliedInputRecord `json:"applied"`
	UpdatedAtMS   int64                         `json:"updatedAtMs"`
}

type inputSessionLedger struct {
	path string
	mu   sync.Mutex
	byID map[string]*inputSessionRecord
}

func newInputSessionLedger(dir string) *inputSessionLedger {
	l := &inputSessionLedger{
		path: filepath.Join(dir, "input-sessions.json"),
		byID: make(map[string]*inputSessionRecord),
	}
	if raw, err := os.ReadFile(l.path); err == nil {
		var list []*inputSessionRecord
		if json.Unmarshal(raw, &list) == nil {
			cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
			for _, rec := range list {
				if rec != nil && rec.SessionID != "" && rec.UpdatedAtMS >= cutoff {
					if rec.Applied == nil {
						rec.Applied = make(map[uint64]appliedInputRecord)
					}
					l.byID[rec.SessionID] = rec
				}
			}
		}
	}
	return l
}

func (l *inputSessionLedger) saveLocked() {
	if l.path == "" {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	list := make([]*inputSessionRecord, 0, len(l.byID))
	for id, rec := range l.byID {
		if rec.UpdatedAtMS < cutoff {
			delete(l.byID, id)
			continue
		}
		list = append(list, rec)
	}
	if b, err := json.Marshal(list); err == nil {
		_ = orcad.WritePrivateFileAtomic(l.path, b)
	}
}

func (l *inputSessionLedger) openSession(deviceID string, term orcarpc.TerminalInfo) (string, error) {
	sid, err := orcad.NewUUIDv4()
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byID[sid] = &inputSessionRecord{
		SessionID:     sid,
		DeviceID:      deviceID,
		PtyID:         term.PtyID,
		IncarnationID: term.IncarnationID,
		StartedAtMS:   term.StartedAtMS,
		Applied:       make(map[uint64]appliedInputRecord),
		UpdatedAtMS:   time.Now().UnixMilli(),
	}
	l.saveLocked()
	return sid, nil
}

type inputWriteDecision string

const (
	inputWriteNew      inputWriteDecision = "new"
	inputWriteRetry    inputWriteDecision = "retry"
	inputWriteRefused  inputWriteDecision = "refused"
	inputWriteGap      inputWriteDecision = "sequence_gap"
	inputWriteConflict inputWriteDecision = "sequence_conflict"
)

// checkBeforeWrite binds each sequence to the device, PTY incarnation and payload.
// A gap or conflict blocks the session; only the first such refusal reports why.
func (l *inputSessionLedger) checkBeforeWrite(
	sessionID string,
	seq uint64,
	callerDeviceID string,
	term orcarpc.TerminalInfo,
	payloadSHA string,
) (appliedInputRecord, inputWriteDecision) {
	if sessionID == "" || seq == 0 || callerDeviceID == "" {
		return appliedInputRecord{}, inputWriteRefused
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.byID[sessionID]
	if rec == nil || rec.Blocked || rec.DeviceID != callerDeviceID || rec.PtyID != term.PtyID {
		return appliedInputRecord{}, inputWriteRefused
	}
	if rec.IncarnationID != "" && term.IncarnationID != "" && rec.IncarnationID != term.IncarnationID {
		return appliedInputRecord{}, inputWriteRefused
	}
	if rec.StartedAtMS > 0 && term.StartedAtMS > 0 && !orcad.StartTimesWithinTolerance(rec.StartedAtMS, term.StartedAtMS) {
		return appliedInputRecord{}, inputWriteRefused
	}
	if prev, exists := rec.Applied[seq]; exists {
		if prev.PayloadSHA == payloadSHA && !prev.DeliveryUnknown {
			return prev, inputWriteRetry
		}
		rec.Blocked = true
		l.saveLocked()
		return appliedInputRecord{}, inputWriteConflict
	}
	if seq != rec.MaxSeq+1 {
		rec.Blocked = true
		l.saveLocked()
		return appliedInputRecord{}, inputWriteGap
	}
	return appliedInputRecord{}, inputWriteNew
}

func (l *inputSessionLedger) recordDeliveryUnknown(sessionID string, seq uint64, payloadSHA string) {
	if l == nil || sessionID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.byID[sessionID]
	if rec == nil {
		return
	}
	rec.Applied[seq] = appliedInputRecord{PayloadSHA: payloadSHA, DeliveryUnknown: true}
	if seq > rec.MaxSeq {
		rec.MaxSeq = seq
	}
	rec.Blocked = true
	rec.UpdatedAtMS = time.Now().UnixMilli()
	l.saveLocked()
}

func (l *inputSessionLedger) recordApplied(sessionID string, seq uint64, payloadSHA string, bytesWritten int) {
	if l == nil || sessionID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.byID[sessionID]
	if rec == nil {
		return
	}
	rec.Applied[seq] = appliedInputRecord{PayloadSHA: payloadSHA, BytesWritten: bytesWritten}
	if seq > rec.MaxSeq {
		rec.MaxSeq = seq
	}
	rec.UpdatedAtMS = time.Now().UnixMilli()
	l.saveLocked()
}

// ---------- Device-Bound Terminal Stream Resume Tokens (`terminal.subscribe` + `terminal.ackOutput`) ----------

const (
	maxPtyOutputRingBytes  = 256 * 1024
	maxPtyOutputRingChunks = 2048
	maxStreamResumePoints  = 4096
	maxRetainedPerDevice   = 8
	retainedStreamTokenTTL = 2 * time.Minute
)

type retainedOutputChunk struct {
	EndSeq uint64
	Cols   int
	Rows   int
	Data   []byte
}

type ptyOutputRing struct {
	epoch          uint64
	cols           int
	rows           int
	beforeStartSeq uint64
	endSeq         uint64
	ringBytes      int
	chunks         []retainedOutputChunk
}

type streamResumePoint struct {
	units  uint64
	ptySeq uint64
	epoch  uint64
	cols   int
	rows   int
}

type streamTokenEntry struct {
	token       string
	deviceID    string
	ptyID       string
	ackedUnits  uint64
	sentUnits   uint64
	points      []streamResumePoint
	invalidated bool
	spent       bool
	live        bool
	expiresAt   time.Time
}

type streamTokenManager struct {
	mu       sync.Mutex
	rings    map[string]*ptyOutputRing
	live     map[string]*streamTokenEntry
	retained map[string]*streamTokenEntry
	order    []string
}

func newStreamTokenManager() *streamTokenManager {
	return &streamTokenManager{
		rings:    make(map[string]*ptyOutputRing),
		live:     make(map[string]*streamTokenEntry),
		retained: make(map[string]*streamTokenEntry),
	}
}

// whatwgUTF16Units computes the exact UTF-16 `.length` produced by JavaScript's
// non-streaming `new TextDecoder('utf-8').decode(b)` (WHATWG maximal-subpart replacement).
func whatwgUTF16Units(b []byte) uint64 {
	var units uint64
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			units++
			i++
			continue
		}
		if c >= 0xC2 && c <= 0xDF {
			if i+1 < len(b) && b[i+1] >= 0x80 && b[i+1] <= 0xBF {
				units++
				i += 2
				continue
			}
			units++
			i++
			continue
		}
		if c >= 0xE0 && c <= 0xEF {
			lo1, hi1 := byte(0x80), byte(0xBF)
			if c == 0xE0 {
				lo1 = 0xA0
			} else if c == 0xED {
				hi1 = 0x9F
			}
			if i+1 >= len(b) || b[i+1] < lo1 || b[i+1] > hi1 {
				units++
				i++
				continue
			}
			if i+2 >= len(b) || b[i+2] < 0x80 || b[i+2] > 0xBF {
				units++
				i += 2
				continue
			}
			units++
			i += 3
			continue
		}
		if c >= 0xF0 && c <= 0xF4 {
			lo1, hi1 := byte(0x80), byte(0xBF)
			if c == 0xF0 {
				lo1 = 0x90
			} else if c == 0xF4 {
				hi1 = 0x8F
			}
			if i+1 >= len(b) || b[i+1] < lo1 || b[i+1] > hi1 {
				units++
				i++
				continue
			}
			if i+2 >= len(b) || b[i+2] < 0x80 || b[i+2] > 0xBF {
				units++
				i += 2
				continue
			}
			if i+3 >= len(b) || b[i+3] < 0x80 || b[i+3] > 0xBF {
				units++
				i += 3
				continue
			}
			// Supplementary plane scalar encodes as a UTF-16 surrogate pair (2 code units).
			units += 2
			i += 4
			continue
		}
		units++
		i++
	}
	return units
}

func (m *streamTokenManager) ensureRingLocked(ptyID string) *ptyOutputRing {
	r := m.rings[ptyID]
	if r == nil {
		r = &ptyOutputRing{epoch: 1}
		m.rings[ptyID] = r
	}
	return r
}

func (m *streamTokenManager) bumpPtyEpoch(ptyID string) {
	if m == nil || ptyID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.ensureRingLocked(ptyID)
	r.epoch++
	r.chunks = nil
	r.ringBytes = 0
}

func (m *streamTokenManager) forgetPty(ptyID string) {
	if m == nil || ptyID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rings, ptyID)
	for tok, e := range m.retained {
		if e != nil && e.ptyID == ptyID {
			delete(m.retained, tok)
		}
	}
}

func (m *streamTokenManager) notePtyGeometry(ptyID string, cols, rows int) {
	if m == nil || ptyID == "" || cols <= 0 || rows <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.ensureRingLocked(ptyID)
	if (r.cols > 0 && r.cols != cols) || (r.rows > 0 && r.rows != rows) {
		r.epoch++
		r.chunks = nil
		r.ringBytes = 0
	}
	r.cols = cols
	r.rows = rows
}

func (m *streamTokenManager) sweepExpiredLocked(now time.Time) {
	keptOrder := m.order[:0]
	for _, tok := range m.order {
		e := m.retained[tok]
		if e == nil {
			continue
		}
		if !now.Before(e.expiresAt) {
			delete(m.retained, tok)
			continue
		}
		keptOrder = append(keptOrder, tok)
	}
	m.order = keptOrder
}

func appendResumePointLocked(e *streamTokenEntry, pt streamResumePoint) {
	if n := len(e.points); n > 0 && e.points[n-1].units == pt.units {
		e.points[n-1] = pt
		return
	}
	if len(e.points) >= maxStreamResumePoints {
		copy(e.points, e.points[1:])
		e.points[len(e.points)-1] = pt
		return
	}
	e.points = append(e.points, pt)
}

func (m *streamTokenManager) registerLive(deviceID, ptyID string, anchorSeq uint64, cols, rows int) string {
	tok, err := orcad.NewUUIDv4()
	if err != nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.ensureRingLocked(ptyID)
	if cols > 0 && rows > 0 {
		if r.cols == 0 && r.rows == 0 {
			r.cols, r.rows = cols, rows
		}
	}
	if len(r.chunks) == 0 && anchorSeq > r.endSeq {
		r.beforeStartSeq = anchorSeq
		r.endSeq = anchorSeq
	}
	e := &streamTokenEntry{
		token:    tok,
		deviceID: deviceID,
		ptyID:    ptyID,
		live:     true,
	}
	appendResumePointLocked(e, streamResumePoint{
		units:  0,
		ptySeq: anchorSeq,
		epoch:  r.epoch,
		cols:   cols,
		rows:   rows,
	})
	m.live[tok] = e
	return tok
}

func (m *streamTokenManager) anchorLive(token string, anchorSeq uint64, cols, rows int) {
	if m == nil || token == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.live[token]
	if e == nil || e.invalidated {
		return
	}
	r := m.ensureRingLocked(e.ptyID)
	if cols > 0 && rows > 0 && r.cols == 0 && r.rows == 0 {
		r.cols, r.rows = cols, rows
	}
	if len(r.chunks) == 0 && anchorSeq >= r.endSeq {
		r.beforeStartSeq = anchorSeq
		r.endSeq = anchorSeq
	}
	e.sentUnits = 0
	e.points = e.points[:0]
	appendResumePointLocked(e, streamResumePoint{
		units:  0,
		ptySeq: anchorSeq,
		epoch:  r.epoch,
		cols:   cols,
		rows:   rows,
	})
}

func (m *streamTokenManager) invalidateStream(token string) {
	if m == nil || token == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.live[token]; e != nil {
		e.invalidated = true
		e.points = nil
	}
}

// notePtyOutput records authoritative PTY chunks into the per-PTY ring (even while Mobile is
// momentarily disconnected) so `claimResume` can replay missed chunks from the exact `ptySeq`
// corresponding to Mobile's UTF-16 `units` watermark.
func (m *streamTokenManager) notePtyOutput(ptyID string, seq uint64, data []byte) {
	if m == nil || ptyID == "" || len(data) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.ensureRingLocked(ptyID)
	// Full reset (`ESC c`) or scrollback purge (`CSI 3 J`) invalidates differential replay.
	if strings.Contains(string(data), "\x1b[3J") || strings.Contains(string(data), "\x1bc") {
		r.epoch++
		r.chunks = nil
		r.ringBytes = 0
		r.beforeStartSeq = seq
		r.endSeq = seq
		return
	}
	if len(data) > maxPtyOutputRingBytes {
		r.epoch++
		r.chunks = nil
		r.ringBytes = 0
		r.beforeStartSeq = seq
		r.endSeq = seq
		return
	}
	if len(r.chunks) > 0 {
		if seq <= r.endSeq {
			return
		}
		if seq != r.endSeq+1 {
			// Non-contiguous PTY sequence gap: reset ring window cleanly at `seq - 1`.
			r.epoch++
			r.chunks = nil
			r.ringBytes = 0
			r.beforeStartSeq = seq - 1
		}
	} else {
		r.beforeStartSeq = seq - 1
	}
	cp := append([]byte(nil), data...)
	r.chunks = append(r.chunks, retainedOutputChunk{
		EndSeq: seq,
		Cols:   r.cols,
		Rows:   r.rows,
		Data:   cp,
	})
	r.ringBytes += len(cp)
	r.endSeq = seq
	for (r.ringBytes > maxPtyOutputRingBytes || len(r.chunks) > maxPtyOutputRingChunks) && len(r.chunks) > 0 {
		r.ringBytes -= len(r.chunks[0].Data)
		r.beforeStartSeq = r.chunks[0].EndSeq
		r.chunks = r.chunks[1:]
	}
}

// noteOutput records an `OpOutput` frame actually transmitted on `token`'s stream, advancing
// `sentUnits` by the exact WHATWG UTF-16 code unit count Mobile's `TextDecoder` observes.
func (m *streamTokenManager) noteOutput(token string, endPtySeq uint64, cols, rows int, data []byte) {
	if m == nil || token == "" || len(data) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.live[token]
	if e == nil || e.invalidated {
		return
	}
	r := m.ensureRingLocked(e.ptyID)
	if cols <= 0 {
		cols = r.cols
	}
	if rows <= 0 {
		rows = r.rows
	}
	e.sentUnits += whatwgUTF16Units(data)
	appendResumePointLocked(e, streamResumePoint{
		units:  e.sentUnits,
		ptySeq: endPtySeq,
		epoch:  r.epoch,
		cols:   cols,
		rows:   rows,
	})
}

func (m *streamTokenManager) releaseLive(token string) {
	if token == "" {
		return
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredLocked(now)
	e := m.live[token]
	if e == nil {
		return
	}
	delete(m.live, token)
	if e.spent || e.invalidated || e.deviceID == "" {
		return
	}
	e.live = false
	e.expiresAt = now.Add(retainedStreamTokenTTL)
	sameDevCount := 0
	for _, t := range m.order {
		if r := m.retained[t]; r != nil && r.deviceID == e.deviceID {
			sameDevCount++
		}
	}
	if sameDevCount >= maxRetainedPerDevice {
		for i, t := range m.order {
			if r := m.retained[t]; r != nil && r.deviceID == e.deviceID {
				delete(m.retained, t)
				m.order = append(m.order[:i], m.order[i+1:]...)
				break
			}
		}
	}
	m.retained[token] = e
	m.order = append(m.order, token)
}

func (m *streamTokenManager) ackOutput(token, callerDeviceID string, units uint64) bool {
	if token == "" || callerDeviceID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.live[token]
	if e == nil || e.deviceID != callerDeviceID {
		return false
	}
	if units > e.ackedUnits {
		e.ackedUnits = units
	}
	return true
}

// claimResume spends `token` (single-use for its owning `deviceID`), translates Mobile's
// UTF-16 `units` cursor through `e.points` to the exact `ptySeq`, verifies epoch + geometry +
// contiguous ring window coverage up to `currentPtySeq`, and returns `(missedChunks, anchorSeq, ok)`.
// Any unit, epoch, geometry, or window mismatch fails closed (`ok == false`) for full-snapshot fallback.
func (m *streamTokenManager) claimResume(
	token, callerDeviceID, ptyID string,
	units uint64,
	currentPtySeq uint64,
	currentCols, currentRows int,
) ([]retainedOutputChunk, uint64, bool) {
	if m == nil || token == "" || callerDeviceID == "" {
		return nil, 0, false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepExpiredLocked(now)

	if live := m.live[token]; live != nil && live.deviceID == callerDeviceID {
		live.spent = true
		return nil, 0, false
	}
	e := m.retained[token]
	if e == nil || e.deviceID != callerDeviceID {
		return nil, 0, false
	}
	// Single-use: always spend & discard once presented by its owning principal.
	delete(m.retained, token)
	if e.ptyID != ptyID || e.invalidated {
		return nil, 0, false
	}
	r := m.rings[ptyID]
	if r == nil {
		return nil, 0, false
	}

	var matched *streamResumePoint
	for i := len(e.points) - 1; i >= 0; i-- {
		if e.points[i].units == units {
			pt := e.points[i]
			matched = &pt
			break
		}
	}
	if matched == nil {
		return nil, 0, false
	}
	if matched.epoch != r.epoch {
		return nil, 0, false
	}
	if currentCols > 0 && currentRows > 0 && (matched.cols != currentCols || matched.rows != currentRows) {
		return nil, 0, false
	}
	if matched.ptySeq > currentPtySeq {
		return nil, 0, false
	}
	if matched.ptySeq == currentPtySeq {
		return nil, currentPtySeq, true
	}
	if len(r.chunks) == 0 || matched.ptySeq < r.beforeStartSeq || r.endSeq < currentPtySeq {
		return nil, 0, false
	}
	var missed []retainedOutputChunk
	expectedPrev := matched.ptySeq
	for _, ch := range r.chunks {
		if ch.EndSeq <= matched.ptySeq {
			continue
		}
		if ch.EndSeq > currentPtySeq {
			break
		}
		if ch.EndSeq != expectedPrev+1 {
			return nil, 0, false
		}
		if currentCols > 0 && currentRows > 0 && ch.Cols > 0 && ch.Rows > 0 && (ch.Cols != currentCols || ch.Rows != currentRows) {
			return nil, 0, false
		}
		cp := append([]byte(nil), ch.Data...)
		missed = append(missed, retainedOutputChunk{
			EndSeq: ch.EndSeq,
			Cols:   ch.Cols,
			Rows:   ch.Rows,
			Data:   cp,
		})
		expectedPrev = ch.EndSeq
	}
	if expectedPrev != currentPtySeq {
		return nil, 0, false
	}
	return missed, currentPtySeq, true
}

// ---------- Mobile `terminal.subscribe` & Streaming Subscriptions ----------

type terminalSubscribeParams struct {
	Terminal string `json:"terminal"`
	Client   *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"client"`
	Viewport *struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	} `json:"viewport"`
	Capabilities *struct {
		TerminalBinaryStream int `json:"terminalBinaryStream"`
		MobileInputLeaseOnly int `json:"mobileInputLeaseOnly"`
		OutputAck            int `json:"outputAck"`
		ReplayEnd            int `json:"replayEnd"`
	} `json:"capabilities"`
	Resume *struct {
		StreamToken string `json:"streamToken"`
		Units       uint64 `json:"units"`
	} `json:"resume"`
	SnapshotByteBudget *int `json:"snapshotByteBudget"`
}

func (m *multiplex) handleTerminalSubscribeRPC(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	principal := c.Principal()
	if rpcErr := authorizeCallerForMethod(&principal, "terminal.subscribe"); rpcErr != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}
	if m.server.terminal == nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("runtime_error", "Native terminal host is not configured"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}
	var p terminalSubscribeParams
	if json.Unmarshal(req.Params, &p) != nil || p.Terminal == "" {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("invalid_argument", "terminal handle is required"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}

	t := m.server.terminal
	records, err := t.host.ListSessions(ctx)
	if err != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: ptyFailure(err), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}
	found := false
	dim := orcarpc.ViewportSize{Cols: 80, Rows: 24}
	for _, session := range records.Sessions {
		if session.SessionID == p.Terminal {
			_, found = t.liveRecord(session)
			if session.Cols > 0 && session.Rows > 0 {
				dim = orcarpc.ViewportSize{Cols: int(session.Cols), Rows: int(session.Rows)}
			}
			break
		}
	}
	if !found {
		m.server.logDiag("pty_error", map[string]any{"op": "terminal.subscribe", "handle": p.Terminal, "error": "terminal_not_found"})
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("terminal_not_found", "Terminal not found"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}
	clientType := ""
	clientID := ""
	if p.Client != nil {
		clientType = p.Client.Type
		clientID = p.Client.ID
	}
	subIsMobile := isMobileCaller(&principal, clientType)
	mobileID := ""
	if subIsMobile {
		mobileID = resolveMobileClientID(&principal, clientID)
	}
	leaseOnly := subIsMobile && p.Capabilities != nil && p.Capabilities.MobileInputLeaseOnly == 1 && mobileID != ""
	snapshotBudget := 0
	if p.SnapshotByteBudget != nil && *p.SnapshotByteBudget > 0 {
		snapshotBudget = *p.SnapshotByteBudget
	}
	resizedOnSub := false
	if !leaseOnly && p.Viewport != nil && validViewport(orcarpc.ViewportSize{Cols: p.Viewport.Cols, Rows: p.Viewport.Rows}) {
		if p.Viewport.Cols != dim.Cols || p.Viewport.Rows != dim.Rows {
			dim = orcarpc.ViewportSize{Cols: p.Viewport.Cols, Rows: p.Viewport.Rows}
			release := m.holdOutput(p.Terminal)
			_ = t.host.Resize(ctx, p.Terminal, uint16(dim.Cols), uint16(dim.Rows))
			// Viewers already on this PTY take the new grid ahead of its redraw.
			// This stream starts from a snapshot taken at it.
			m.notifyTerminalResized(ctx, p.Terminal, dim.Cols, dim.Rows, "apply-layout")
			release()
			resizedOnSub = true
		}
	} else if !leaseOnly && m.server.streamTokens != nil {
		m.server.streamTokens.notePtyGeometry(p.Terminal, dim.Cols, dim.Rows)
	}
	if err := t.attachStream(ctx, p.Terminal, dim); err != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: ptyFailure(err), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(ctx, b)
	}

	m.ensureConnectionStreamMap(c)
	streamID := m.nextSubStreamID.Add(1)
	if streamID == 0 {
		streamID = m.nextSubStreamID.Add(1)
	}

	streamCtx, cancel := context.WithCancel(c.Context())
	s := &terminalStream{
		id:                 streamID,
		subReqID:           req.ID,
		conn:               c,
		handle:             p.Terminal,
		isMobile:           subIsMobile,
		leaseOnly:          leaseOnly,
		snapshotByteBudget: snapshotBudget,
		mobileClientID:     mobileID,
		lastCols:           dim.Cols,
		lastRows:           dim.Rows,
		pending:            make(chan ptyhost.StreamFrame, 512),
		resyncWake:         make(chan struct{}, 1),
		// No credit window: subscribe clients acknowledge output through
		// terminal.ackOutput (resume bookkeeping), never with OpAck, so a
		// window would stall the stream after 256 KiB and every stall
		// ended in a full snapshot that replaced the phone's screen.
		// Overflow still falls back to a resync snapshot.
		cancel: cancel,
	}
	// Hold `s.mu` across publication into `m.streams[c]`, `"subscribed"` emission, and initial snapshot / resumed replay
	// so concurrent `notifyTerminalResized` cannot interleave binary frames ahead of `"subscribed"` or `OpMetadata(replayEnd)`.
	// Lock order invariant: `s.mu` is always outer and `m.mu` is always inner.
	s.mu.Lock()
	sUnlocked := false
	unlockStream := func() {
		if !sUnlocked {
			sUnlocked = true
			s.mu.Unlock()
		}
	}
	defer unlockStream()

	var replacedTokens []string
	m.mu.Lock()
	if m.streams[c] == nil {
		m.mu.Unlock()
		cancel()
		return c.Context().Err()
	}
	if mobileID != "" {
		// Evict any superseded subscription on the same `(terminal, mobileClientID)` key
		// before publishing the replacement stream (e.g. Native Chat lease -> Terminal view).
		for prevID, prev := range m.streams[c] {
			if prev != nil && prev.subReqID != "" && prev.handle == p.Terminal && prev.mobileClientID == mobileID {
				prev.cancel()
				if prev.streamToken != "" {
					replacedTokens = append(replacedTokens, prev.streamToken)
				}
				delete(m.streams[c], prevID)
			}
		}
	}
	m.streams[c][streamID] = s
	m.mu.Unlock()
	if m.server.streamTokens != nil {
		for _, tok := range replacedTokens {
			m.server.streamTokens.releaseLive(tok)
		}
	}

	cleanupFailedStream := func(tok string) {
		m.mu.Lock()
		if m.streams[c] != nil && m.streams[c][streamID] == s {
			delete(m.streams[c], streamID)
		}
		m.mu.Unlock()
		cancel()
		if tok != "" && m.server.streamTokens != nil {
			m.server.streamTokens.releaseLive(tok)
		}
	}

	if leaseOnly {
		subJSON, _ := json.Marshal(map[string]any{
			"type":      "subscribed",
			"streamId":  nil,
			"lines":     []string{},
			"truncated": false,
		})
		respBytes, _ := json.Marshal(orcarpc.Response{
			ID:        req.ID,
			OK:        true,
			Streaming: true,
			Result:    subJSON,
			Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
		})
		if err := c.SendText(ctx, respBytes); err != nil {
			cleanupFailedStream("")
			return err
		}
		unlockStream()
		go m.publishStream(streamCtx, c, s)
		return nil
	}

	var missedChunks []retainedOutputChunk
	var anchorSeq uint64
	resumed := false
	if p.Resume != nil && p.Resume.StreamToken != "" && !resizedOnSub && m.server.streamTokens != nil {
		currentPtySeq := t.snapshotMetadata(ctx, p.Terminal).Seq
		if claimedChunks, claimedAnchor, ok := m.server.streamTokens.claimResume(
			p.Resume.StreamToken,
			principal.DeviceID,
			p.Terminal,
			p.Resume.Units,
			currentPtySeq,
			dim.Cols,
			dim.Rows,
		); ok {
			missedChunks = claimedChunks
			anchorSeq = claimedAnchor
			resumed = true
		}
	}

	var initialSnap parsedHostSnapshot
	var initialSnapOK bool
	if !resumed {
		initialSnap, initialSnapOK = m.fetchBudgetedSnapshot(streamCtx, s, defaultSnapshotScrollbackRows, "", "")
		if initialSnapOK {
			anchorSeq = initialSnap.Seq
			if initialSnap.Cols > 0 && initialSnap.Rows > 0 {
				dim = orcarpc.ViewportSize{Cols: initialSnap.Cols, Rows: initialSnap.Rows}
			}
		}
	}

	wantOutputAck := p.Capabilities != nil && p.Capabilities.OutputAck == 1
	wantReplayEnd := p.Capabilities != nil && p.Capabilities.ReplayEnd == 1

	streamToken := ""
	if wantOutputAck && principal.DeviceID != "" && m.server.streamTokens != nil {
		streamToken = m.server.streamTokens.registerLive(principal.DeviceID, p.Terminal, anchorSeq, dim.Cols, dim.Rows)
	}
	s.seq = anchorSeq
	if resumed {
		s.initialSnapshotSent = true
	}
	m.mu.Lock()
	stillActive := m.streams[c] != nil && m.streams[c][streamID] == s
	if stillActive {
		s.streamToken = streamToken
	}
	m.mu.Unlock()
	if !stillActive {
		cleanupFailedStream(streamToken)
		return c.Context().Err()
	}

	subPayload := map[string]any{
		"type":        "subscribed",
		"streamId":    streamID,
		"lines":       []string{},
		"truncated":   false,
		"cols":        dim.Cols,
		"rows":        dim.Rows,
		"displayMode": "auto",
	}
	if resumed {
		subPayload["resumed"] = true
		if wantReplayEnd {
			subPayload["replayEnd"] = true
			subPayload["replayedChunks"] = len(missedChunks)
			subPayload["replayPtySeq"] = anchorSeq
		}
	}
	if streamToken != "" {
		subPayload["outputAck"] = true
		subPayload["streamToken"] = streamToken
	}
	subJSON, _ := json.Marshal(subPayload)
	respBytes, _ := json.Marshal(orcarpc.Response{
		ID:        req.ID,
		OK:        true,
		Streaming: true,
		Result:    subJSON,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	if err := c.SendText(ctx, respBytes); err != nil {
		cleanupFailedStream(streamToken)
		return err
	}

	if resumed {
		var replayedUnits uint64
		for _, ch := range missedChunks {
			replayedUnits += whatwgUTF16Units(ch.Data)
			m.server.streamTokens.noteOutput(streamToken, ch.EndSeq, dim.Cols, dim.Rows, ch.Data)
			if err := sendTerm(streamCtx, c, orcarpc.OpOutput, streamID, ch.EndSeq, ch.Data); err != nil {
				cleanupFailedStream(streamToken)
				return err
			}
		}
		if wantReplayEnd {
			barrierJSON, _ := json.Marshal(map[string]any{
				"replayEnd":     true,
				"replayedUnits": replayedUnits,
				"replayPtySeq":  anchorSeq,
			})
			if err := sendTerm(streamCtx, c, orcarpc.OpMetadata, streamID, anchorSeq, barrierJSON); err != nil {
				cleanupFailedStream(streamToken)
				return err
			}
		}
	} else {
		if !initialSnapOK {
			if err := streamNotice(streamCtx, c, s.id, "Terminal snapshot unavailable"); err != nil {
				cleanupFailedStream(streamToken)
				return err
			}
		} else {
			if err := m.sendParsedSnapshotLocked(streamCtx, c, s, initialSnap, "", ""); err != nil {
				cleanupFailedStream(streamToken)
				return err
			}
			m.answerSwallowedPreSnapshotQueriesLocked(streamCtx, s, initialSnap.Seq)
		}
	}
	unlockStream()
	if subIsMobile {
		m.markMobileViewport(streamCtx, p.Terminal, mobileID, dim.Cols, dim.Rows, true)
	}
	if resizedOnSub {
		m.notifyStreamsResized(streamCtx, p.Terminal, s, dim.Cols, dim.Rows, "apply-layout")
	}
	go m.publishStream(streamCtx, c, s)
	return nil
}

// answerSwallowedPreSnapshotQueriesLocked drains buffered `s.pending` data frames already
// covered by `snapSeq` (`seq <= snapSeq`) while preserving post-snapshot frames in FIFO order,
// and replies to any terminal query (`CPR \x1b[6n`, `DSR \x1b[5n`, `DA1 \x1b[c`, `KKP \x1b[?u`)
// that arrived during the resize/snapshot window (where snapshots strip queries and desktop
// suppresses replies while mobile owns the viewport).
func (m *multiplex) answerSwallowedPreSnapshotQueriesLocked(ctx context.Context, s *terminalStream, snapSeq uint64) {
	if m == nil || m.server == nil || m.server.terminal == nil || m.server.terminal.host == nil || s == nil || snapSeq == 0 {
		return
	}
	n := len(s.pending)
	if n == 0 {
		return
	}
	var kept []ptyhost.StreamFrame
	var swallowed []byte
	for i := 0; i < n; i++ {
		select {
		case f := <-s.pending:
			if f.Kind == ptyhost.StreamDataFrame {
				if seq, ok := streamFrameSeq(f); ok && seq <= snapSeq {
					swallowed = append(swallowed, f.Data...)
					continue
				}
			}
			kept = append(kept, f)
		default:
		}
	}
	for _, f := range kept {
		select {
		case s.pending <- f:
		default:
			s.resync.Store(true)
		}
	}
	if len(swallowed) == 0 || bytes.IndexByte(swallowed, 0x1b) < 0 {
		return
	}
	var reply strings.Builder
	if bytes.Contains(swallowed, []byte("\x1b[?u")) {
		reply.WriteString("\x1b[?0u")
	}
	if bytes.Contains(swallowed, []byte("\x1b[c")) || bytes.Contains(swallowed, []byte("\x1b[0c")) {
		reply.WriteString("\x1b[?62;22c")
	}
	if bytes.Contains(swallowed, []byte("\x1b[5n")) {
		reply.WriteString("\x1b[0n")
	}
	if bytes.Contains(swallowed, []byte("\x1b[6n")) {
		row, col := 1, 1
		if vis, err := m.server.terminal.visibleSnapshot(ctx, s.handle); err == nil && vis.Rows > 0 {
			for r := len(vis.VisibleProjection.Lines) - 1; r >= 0; r-- {
				if strings.TrimSpace(vis.VisibleProjection.Lines[r]) != "" {
					row = min(vis.Rows, r+1)
					break
				}
			}
		}
		fmt.Fprintf(&reply, "\x1b[%d;%dR", row, col)
	}
	if reply.Len() > 0 {
		_ = m.server.terminal.host.Write(ctx, s.handle, reply.String())
	}
}

// ---------- Pairing, Peer Desktops, Client Events & Mobile Git Handlers ----------

func (s *runtimeServer) buildRuntimeStatus(principal *paired.Principal, rawParams json.RawMessage) any {
	var p struct {
		Probe bool `json:"probe"`
	}
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	if p.Probe {
		return map[string]any{
			"runtimeId":   s.id,
			"graphStatus": "ready",
		}
	}

	platform := statusPlatformName()
	machine := computerName()
	var configured string
	if json.Unmarshal(s.readSettingsMap(context.Background())["machineName"], &configured) == nil && strings.TrimSpace(configured) != "" {
		machine = strings.TrimSpace(configured)
	}

	liveLeaves := 0
	if s.terminal != nil && s.terminal.host != nil {
		if sess, err := s.terminal.host.ListSessions(context.Background()); err == nil {
			for _, it := range sess.Sessions {
				if it.IsAlive {
					liveLeaves++
				}
			}
		}
	}

	var desc *orcarpc.HostDescriptor
	if ident := s.currentIdentity(); ident != nil && ident.Descriptor.InstallationID != "" {
		cp := ident.Descriptor
		desc = &cp
	}

	caps := make([]string, 0, len(ServerAdvertisedCapabilities)+5)
	caps = append(caps, ServerAdvertisedCapabilities...)
	if s.hasValidMobileWebBundle() {
		caps = append(caps, MobileWebBundleCapability)
	}
	desktopWindowStatus := "unavailable"
	if s.ensureBrowserHost().isAttached() {
		caps = append(caps,
			BrowserScreencastCapability,
			BrowserTabCreateKnownIDCapability,
			BrowserMobileStopCapability,
			BrowserStopHardReloadCapability,
		)
		desktopWindowStatus = "ready"
	}

	appVer := BuildVersion
	if principal != nil {
		appVer = PairedCompatAppVersion
	}

	var termWinShell string
	if runtime.GOOS == "windows" {
		cfg := s.readHostWindowsShellSettings(context.Background())
		termWinShell = cfg.DefaultShell
		if canon, ok := orcad.CanonicalizeWindowsShellOverride(termWinShell); ok {
			termWinShell = canon
		}
		if orcad.IsWindowsGitBashShell(termWinShell) && orcad.ResolveGitBashPath() == "" {
			termWinShell = orcad.WindowsShellPowerShell
		}
		if termWinShell == "" {
			termWinShell = orcad.WindowsShellPowerShell
		}
	}

	res := orcarpc.StatusResult{
		RuntimeID:            s.id,
		PID:                  os.Getpid(),
		AppVersion:           appVer,
		Version:              appVer,
		HostPlatform:         platform,
		TerminalWindowsShell: termWinShell,
		MachineName:          machine,
		HostDescriptor:       desc,
		RemoteUpdateSupport: &orcarpc.RemoteUpdateSupport{
			InstallMode: "unsupported-headless-serve",
			Automatic:   false,
			Reason:      "updater-unavailable",
		},
		DesktopWindowStatus:               desktopWindowStatus,
		FloatingWorkspaceEnabled:          false,
		RendererGraphEpoch:                1,
		GraphStatus:                       "ready",
		AuthoritativeWindowID:             0,
		LiveTabCount:                      liveLeaves,
		LiveLeafCount:                     liveLeaves,
		RuntimeProtocolVersion:            3,
		ProtocolVersion:                   3,
		MinCompatibleRuntimeClientVersion: 2,
		MinCompatibleMobileVersion:        2,
		Capabilities:                      caps,
	}
	if principal == nil {
		// Local owner socket: include UserDataDir, omit DeviceScope!
		res.UserDataDir = s.root
	} else {
		res.DeviceScope = principal.Scope
		res.PairedDeviceID = principal.DeviceID
	}
	return res
}

func (s *runtimeServer) dispatchOwnerPairing(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "pairing.relayStatus", "pairing.relaySession":
		if !fromDesktopApp(ctx) || s.cloudRelay == nil {
			return nil, rpcError("forbidden", "Orca Relay requires the local desktop app")
		}
		var g orcarpc.RelaySession
		if json.Unmarshal(req.Params, &g) != nil || g.ProfileID == "" {
			return nil, rpcError("invalid_argument", "Missing Relay profile")
		}
		if req.Method == "pairing.relaySession" && g.Stop {
			s.cloudRelay.StopSession(g.SessionID)
			return map[string]bool{"ready": false}, nil
		}
		store := s.catalog.currentStore()
		if store == nil || store.ActiveProfileID() != g.ProfileID || s.currentIdentity() == nil {
			return nil, rpcError("forbidden", "Inactive Relay profile")
		}
		if req.Method == "pairing.relaySession" {
			if g.SessionID == "" || s.cloudRelay.Configure(s.runCtx, g) != nil {
				return nil, rpcError("invalid_argument", "Invalid Relay session")
			}
		}
		return map[string]any{"publicKeyB64": s.currentIdentity().PublicKeyB64, "ready": s.cloudRelay.Ready(), "sessionId": s.cloudRelay.SessionID()}, nil
	case "pairing.createOffer":
		var p orcarpc.CreatePairingOfferParams
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid pairing.createOffer parameters")
		}
		scope := p.Scope
		if scope == "" {
			scope = "mobile"
		}
		reach := p.Reach
		if reach == "" {
			if p.Address == "127.0.0.1" {
				reach = "this-computer"
			} else {
				reach = "network"
			}
		}
		if reach == "relay" {
			if scope != "mobile" || !fromDesktopApp(ctx) || s.cloudRelay == nil {
				return nil, rpcError("forbidden", "Relay pairing requires the local desktop app")
			}
			if !s.cloudRelay.Ready() {
				return orcarpc.CreatePairingOfferResult{Scope: scope, Reason: "relay_offline", Guidance: "Check your Orca Cloud account in Settings → Profiles, then retry once Relay is connected."}, nil
			}
		}
		caller := s.pairingOfferCaller(ctx, scope, reach)
		if p.EmbeddedTailnetOnly && reach != "network" {
			return nil, rpcError("invalid_argument", "Embedded Tailscale requires network reach")
		}
		if p.RequireTailnet && reach != "network" {
			return nil, rpcError("invalid_argument", "Tailscale pairing requires network reach")
		}
		var desc *orcarpc.HostDescriptor
		pubB64 := ""
		if ident := s.currentIdentity(); ident != nil {
			cp := ident.Descriptor
			desc = &cp
			pubB64 = ident.PublicKeyB64
		}

		if reach == "relay" {
			offer, err := s.cloudRelay.CreateOffer(ctx, caller.ownerApp, fmt.Sprintf("ws://127.0.0.1:%d", s.currentWSPort()), pubB64)
			if err != nil {
				return nil, rpcError("runtime_error", err.Error())
			}
			return offer, nil
		}
		explicitAddr := firstNonempty(p.Address, s.pairingAddress)
		var tailnetEndpoint string
		var tailnetStatus orcarpc.TailnetStatus
		if reach == "network" && (p.EmbeddedTailnetOnly || p.RequireTailnet || explicitAddr == "") {
			tailnetStatus = s.tailnet.status(ctx)
			switch {
			case p.EmbeddedTailnetOnly:
				tailnetEndpoint = tailnetStatus.Endpoint
				if tailnetEndpoint == "" {
					return orcarpc.CreatePairingOfferResult{
						Scope: scope, Reason: "tailnet_not_ready",
						Guidance: "Connect Embedded Tailscale in Settings → Runtime, then retry pairing.",
					}, nil
				}
			case p.RequireTailnet:
				if tailnetStatus.Enabled && tailnetStatus.Endpoint != "" {
					tailnetEndpoint = tailnetStatus.Endpoint
				} else if hostTS := detectHostTailscaleIPv4(); hostTS != "" {
					explicitAddr = hostTS
				} else {
					return orcarpc.CreatePairingOfferResult{
						Scope: scope, Reason: "tailnet_not_ready",
						Guidance: "Connect Tailscale on this computer, or enable Embedded Tailscale in Settings → Runtime, then retry pairing.",
					}, nil
				}
			default:
				if tailnetStatus.Enabled && tailnetStatus.Endpoint != "" {
					tailnetEndpoint = tailnetStatus.Endpoint
				}
			}
		}
		var excludedPorts []int
		if reach == "network" && tailnetEndpoint == "" && s.dynListener != nil {
			if err := s.dynListener.WidenToNetwork(); err != nil {
				if s.opts.PinnedPort > 0 || s.opts.PinnedBind != "" {
					return nil, rpcError("runtime_error", err.Error())
				}
				excludedPorts = append(excludedPorts, s.currentWSPort())
				if _, rErr := s.rebindDynamicListenerExcluding(s.opts, false, true, excludedPorts); rErr != nil {
					return nil, rpcError("runtime_error", rErr.Error())
				}
			}
		}

		resolveOfferEndpoint := func() (string, string, int) {
			port := s.currentWSPort()
			advHost := "127.0.0.1"
			if reach == "network" {
				bindHost := ""
				if s.dynListener != nil {
					bindHost = s.dynListener.BindHost()
				}
				if bindHost != "" && (strings.EqualFold(bindHost, "localhost") || net.ParseIP(bindHost).IsLoopback()) &&
					(explicitAddr == "" || (paired.IsLocalInterfaceIP(explicitAddr) && !net.ParseIP(explicitAddr).IsLoopback())) {
					advHost = bindHost
				} else {
					advHost = paired.CandidateAdvertisedHostWithTailscale(explicitAddr, bindHost, detectHostTailscaleIPv4)
				}
			} else if s.dynListener != nil {
				if bh := s.dynListener.BindHost(); bh != "" && bh != "0.0.0.0" && bh != "::" {
					advHost = bh
				}
			}
			return "ws://" + net.JoinHostPort(advHost, strconv.Itoa(port)), advHost, port
		}

		offerEndpoint, advHost, curPort := resolveOfferEndpoint()
		if tailnetEndpoint != "" {
			offerEndpoint, advHost = tailnetEndpoint, ""
		}
		if reach == "network" && tailnetEndpoint == "" && s.dynListener != nil && advHost != "" {
			bh := strings.TrimSpace(s.dynListener.BindHost())
			bhIP := net.ParseIP(bh)
			advIP := net.ParseIP(advHost)
			if bh != "" && bh != "0.0.0.0" && bh != "::" && bhIP != nil && !bhIP.IsLoopback() && advIP != nil && !bhIP.Equal(advIP) {
				return orcarpc.CreatePairingOfferResult{
					Available: false,
					Scope:     scope,
					Reason:    "pinned_bind_mismatch",
					Guidance:  fmt.Sprintf("Runtime WebSocket listener is pinned to %s and cannot accept connections on %s. Restart orcad without --bind %s, or switch Network route.", bh, advHost, bh),
				}, nil
			}
		}
		isLoopbackAdv := tailnetEndpoint == "" && (strings.EqualFold(advHost, "localhost") || net.ParseIP(advHost).IsLoopback())
		if reach == "network" && isLoopbackAdv {
			if scope == "mobile" {
				if tailnetStatus.Enabled && tailnetStatus.Endpoint == "" && s.opts.PinnedBind == "" {
					return orcarpc.CreatePairingOfferResult{
						Scope:    scope,
						Reason:   "tailnet_not_ready",
						Guidance: "Connect Tailscale on this computer, or finish signing in to Embedded Tailscale in Settings → Runtime, then retry pairing.",
					}, nil
				}
				return orcarpc.CreatePairingOfferResult{
					Scope:    scope,
					Reason:   "loopback_only",
					Guidance: "Your phone cannot reach a loopback address. Connect both devices to Tailscale and restart orcad.",
				}, nil
			}
			if p.RequireTailnet || (explicitAddr != "" && paired.IsLocalInterfaceIP(explicitAddr) && !net.ParseIP(explicitAddr).IsLoopback()) {
				return orcarpc.CreatePairingOfferResult{
					Scope:    scope,
					Reason:   "loopback_only",
					Guidance: "Host Network Bind Policy is set to Loopback (127.0.0.1). Switch it to Automatic in Settings → Runtime, then retry pairing.",
				}, nil
			}
			if explicitAddr == "" && tailnetStatus.Enabled && tailnetStatus.Endpoint == "" && s.opts.PinnedBind == "" {
				return orcarpc.CreatePairingOfferResult{
					Scope:    scope,
					Reason:   "tailnet_not_ready",
					Guidance: "Connect Tailscale on this computer, or finish signing in to Embedded Tailscale in Settings → Runtime, then retry pairing.",
				}, nil
			}
		}
		if reach == "network" && pubB64 != "" && paired.IsLocalInterfaceIP(advHost) {
			for attempt := 0; attempt < 3; attempt++ {
				probeStatus, shadowDetail := verifyLocalEndpointMatchesIdentity(ctx, offerEndpoint, pubB64)
				if probeStatus == endpointProbeOK {
					break
				}
				if s.dynListener == nil || s.opts.PinnedPort > 0 || s.opts.PinnedBind != "" {
					if probeStatus == endpointProbeRefused {
						return orcarpc.CreatePairingOfferResult{
							Available: false,
							Scope:     scope,
							Reason:    "interface_unreachable",
							Guidance:  fmt.Sprintf("Endpoint %s could not be reached on this network interface (%s). Check your firewall or bind address settings, or switch Network route.", offerEndpoint, shadowDetail),
						}, nil
					}
					return orcarpc.CreatePairingOfferResult{
						Available: false,
						Scope:     scope,
						Reason:    "port_shadowed",
						Guidance:  fmt.Sprintf("Endpoint %s is currently answered by another process (%s). Stop the conflicting process or restart without a pinned port.", offerEndpoint, shadowDetail),
					}, nil
				}
				excludedPorts = append(excludedPorts, curPort)
				if _, rErr := s.rebindDynamicListenerExcluding(s.opts, false, true, excludedPorts); rErr != nil {
					return nil, rpcError("runtime_error", rErr.Error())
				}
				offerEndpoint, _, curPort = resolveOfferEndpoint()
			}
		}

		rotate := p.Rotate != nil && *p.Rotate
		grantDC := p.GrantDesktopControl != nil && *p.GrantDesktopControl
		var ttl time.Duration // a terminal's offer, as a headless server's, keeps the default
		if caller.desktop && reach == "network" {
			ttl = paired.RuntimeOfferTTL
			if scope == "mobile" {
				ttl = paired.MobileOfferTTL
			}
		}
		out, err := s.registry.CreateOffer(paired.CreateOfferRequest{
			Scope:               scope,
			Reach:               reach,
			EmbeddedTailnet:     tailnetEndpoint != "",
			GrantDesktopControl: grantDC,
			OwnerApp:            caller.ownerApp,
			TerminalOffer:       caller.terminal,
			TTL:                 ttl,
			Rotate:              rotate,
		}, offerEndpoint, pubB64, desc)
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error())
		}
		if rotate || grantDC {
			profile.RecordPostCutoverMutation(s.root, "grants_updated")
		}
		if caller.terminal && (scope != "runtime" || reach != "this-computer") {
			s.notifyDesktopPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingOfferedByCLI, DeviceID: out.DeviceID, Scope: scope})
		}
		return out, nil

	case "pairing.listDevices":
		return orcarpc.ListDevicesResult{Devices: s.registry.ListSanitizedDevices()}, nil

	case "pairing.revokeDevice":
		var p struct {
			DeviceID string `json:"deviceId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.DeviceID) == "" {
			return nil, rpcError("invalid_argument", "deviceId is required")
		}
		revoked, err := s.registry.RevokeDevice(p.DeviceID)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		if len(revoked) > 0 {
			profile.RecordPostCutoverMutation(s.root, "device_revoked")
			profile.RecordPostCutoverMutation(s.root, "relay_revoke_queued")
		}
		return map[string]any{"revoked": len(revoked) > 0, "revokedDeviceIds": revoked}, nil

	case "pairing.rotateHostIdentity":
		if err := paired.RotateHostIdentityUnderLock(s.root, ""); err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		s.reloadAfterCutoverRollback()
		profile.RecordPostCutoverMutation(s.root, "host_key_rotated")
		return map[string]any{"ok": true, "publicKeyB64": s.currentIdentity().PublicKeyB64}, nil

	case "pairing.getDirectEndpoints":
		return map[string]any{"v": 1, "endpoints": s.directEndpoints(ctx)}, nil

	case "pairing.getEndpoints":
		return map[string]any{"v": 1, "relay": nil, "directEndpoints": s.directEndpoints(ctx)}, nil

	case "profile.rollbackCutover":
		var p struct {
			SourceRoot string `json:"sourceRoot"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		// Quiesce background automations and close persistent SQLite handles before rollback modifies files under s.root.
		if s.automations != nil {
			s.automations.Quiesce()
		}
		_ = s.catalog.Close()
		if err := profile.RollbackSourceCutoverWithMode(ctx, s.root, p.SourceRoot, true); err != nil {
			if profile.HasCommittedMigration(s.root) {
				if reopened, rErr := profile.OpenManagedStore(ctx, s.root); rErr == nil && s.catalog.state != nil {
					s.catalog.state.mu.Lock()
					s.catalog.state.store = reopened
					s.catalog.state.mu.Unlock()
					if s.automations != nil && s.runCtx != nil {
						s.automations.Start(s.runCtx)
					}
				}
			}
			return nil, rpcError("rollback_failed", err.Error())
		}
		s.reloadAfterCutoverRollback()
		return map[string]any{"ok": true}, nil
	}
	return nil, rpcError("method_not_found", "Unknown pairing method: "+req.Method)
}

func (s *runtimeServer) dispatchPairedSelfAndMobileExtras(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "rpc.readStagedReply":
		callerID := ""
		if principal != nil {
			callerID = principal.DeviceID
		}
		out, rpcErr := s.stagedReplies.readChunk(callerID, req.Params)
		return out, rpcErr, true

	case "pairing.registerDeviceKey":
		if principal == nil {
			return nil, rpcError("forbidden", "pairing.registerDeviceKey requires a paired WebSocket session"), true
		}
		var p struct {
			DevicePublicKeyB64 string `json:"devicePublicKeyB64"`
			DeviceProofB64     string `json:"deviceProofB64"`
			DeviceLabel        string `json:"deviceLabel"`
			Ephemeral          bool   `json:"ephemeral"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.DevicePublicKeyB64 == "" || p.DeviceProofB64 == "" {
			return nil, rpcError("invalid_argument", "devicePublicKeyB64 and deviceProofB64 are required"), true
		}
		newID, rev, err := s.registry.RegisterDeviceKey(*principal, p.DevicePublicKeyB64, p.DeviceProofB64, p.DeviceLabel, p.Ephemeral)
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error()), true
		}
		if !p.Ephemeral {
			profile.RecordPostCutoverMutation(s.root, "device_key_registered")
		}
		return map[string]any{"deviceId": newID, "credentialRevision": rev}, nil, true

	case "pairing.exchangeTicket":
		if principal == nil {
			return nil, rpcError("forbidden", "pairing.exchangeTicket requires a paired WebSocket session"), true
		}
		var p struct {
			DeviceToken string `json:"deviceToken"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.DeviceToken == "" {
			return nil, rpcError("invalid_argument", "deviceToken is required"), true
		}
		devID, err := s.registry.ExchangeTicket(*principal, p.DeviceToken)
		if err != nil {
			return nil, rpcError("invalid_argument", err.Error()), true
		}
		profile.RecordPostCutoverMutation(s.root, "ticket_exchanged")
		return map[string]any{"deviceId": devID}, nil, true

	case "pairing.declareOrcaAccount":
		if principal == nil {
			return nil, rpcError("forbidden", "pairing.declareOrcaAccount requires a paired runtime session"), true
		}
		var p struct {
			Account          json.RawMessage `json:"account"`
			ClientInstanceID string          `json:"clientInstanceId"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid declareOrcaAccount parameters"), true
		}
		if err := s.registry.DeclareOrcaAccount(*principal, p.Account, p.ClientInstanceID); err != nil {
			return nil, rpcError("invalid_argument", err.Error()), true
		}
		return map[string]any{}, nil, true

	case "pairing.getDirectEndpoints":
		return map[string]any{"v": 1, "endpoints": s.directEndpoints(ctx)}, nil, true

	case "pairing.getEndpoints", "pairing.provisionRelay":
		out, err := s.cloudRelay.PhoneRPC(ctx, principal, req.Method, req.Params)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		if req.Method == "pairing.getEndpoints" && out["relay"] == nil {
			out["directEndpoints"] = s.directEndpoints(ctx)
		}
		return out, nil, true

	case "orcad.declareClient":
		return map[string]any{"ok": true}, nil, true

	case "orcad.peerDesktops":
		return map[string]any{"desktops": []any{}}, nil, true

	case "remotes.list":
		cat, err := orcarpc.ReadSavedRemoteCatalog(s.root)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		return map[string]any{"remotes": cat.Summaries()}, nil, true

	case "terminal.openInputSession":
		var p struct {
			Terminal string `json:"terminal"`
			Client   *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"client"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Terminal == "" {
			return nil, rpcError("invalid_argument", "terminal is required"), true
		}
		if principal == nil || principal.Scope != "mobile" || s.terminal == nil || (p.Client != nil && p.Client.Type != "" && p.Client.Type != "mobile") {
			return map[string]any{"inputSessionId": nil}, nil, true
		}
		rec, rpcErr := s.terminal.lookupLiveRecord(ctx, p.Terminal)
		if rpcErr != nil {
			return map[string]any{"inputSessionId": nil}, nil, true
		}
		sid, err := s.inputSessions.openSession(principal.DeviceID, rec)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error()), true
		}
		return map[string]any{"inputSessionId": sid}, nil, true

	case "terminal.ackOutput":
		if principal == nil {
			return map[string]any{"credited": false}, nil, true
		}
		var p struct {
			StreamToken string `json:"streamToken"`
			Units       uint64 `json:"units"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.StreamToken == "" {
			return nil, rpcError("invalid_argument", "streamToken is required"), true
		}
		ok := s.streamTokens.ackOutput(p.StreamToken, principal.DeviceID, p.Units)
		return map[string]any{"credited": ok}, nil, true

	case "terminal.updateViewport":
		if s.terminal == nil {
			return nil, rpcError("runtime_error", "Native terminal host is not configured"), true
		}
		var p struct {
			Terminal string                   `json:"terminal"`
			Cols     int                      `json:"cols"`
			Rows     int                      `json:"rows"`
			Viewport *orcarpc.ViewportSize    `json:"viewport"`
			Client   *orcarpc.MultiplexClient `json:"client"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Terminal == "" {
			return nil, rpcError("invalid_argument", "valid terminal handle and viewport dimensions are required"), true
		}
		dim := orcarpc.ViewportSize{Cols: p.Cols, Rows: p.Rows}
		if p.Viewport != nil && (p.Viewport.Cols > 0 || p.Viewport.Rows > 0) {
			dim = *p.Viewport
		}
		if !validViewport(dim) {
			return nil, rpcError("invalid_argument", "valid terminal handle and viewport dimensions are required"), true
		}
		clientType := ""
		clientID := ""
		if p.Client != nil {
			clientType = p.Client.Type
			clientID = p.Client.ID
		}
		callerMobile := isMobileCaller(principal, clientType)
		if !callerMobile && s.mux != nil && s.mux.isMobileFitHeld(p.Terminal) {
			return map[string]any{"ok": true, "updated": false, "applied": false}, nil, true
		}
		release := s.mux.holdOutput(p.Terminal)
		if err := s.terminal.host.Resize(ctx, p.Terminal, uint16(dim.Cols), uint16(dim.Rows)); err != nil {
			release()
			return nil, ptyFailure(err), true
		}
		seq := s.terminal.snapshotMetadata(ctx, p.Terminal).Seq
		if s.mux != nil {
			if callerMobile {
				activeMob, activeMobID := s.mux.hasActiveMobileStream(p.Terminal)
				mobID := resolveMobileClientID(principal, firstNonempty(clientID, activeMobID))
				s.mux.markMobileViewport(ctx, p.Terminal, mobID, dim.Cols, dim.Rows, activeMob)
			}
			s.mux.notifyTerminalResized(ctx, p.Terminal, dim.Cols, dim.Rows, "apply-layout")
		}
		release()
		return map[string]any{"ok": true, "updated": true, "applied": true, "seq": seq}, nil, true

	case "terminal.setDisplayMode":
		var p struct {
			Terminal string                   `json:"terminal"`
			Mode     string                   `json:"mode"`
			Viewport *orcarpc.ViewportSize    `json:"viewport"`
			Client   *orcarpc.MultiplexClient `json:"client"`
		}
		_ = json.Unmarshal(req.Params, &p)
		mode := firstNonempty(strings.TrimSpace(p.Mode), "auto")
		var seq uint64
		if p.Terminal != "" && s.terminal != nil && s.terminal.host != nil {
			clientType := ""
			clientID := ""
			if p.Client != nil {
				clientType = p.Client.Type
				clientID = p.Client.ID
			}
			callerMobile := isMobileCaller(principal, clientType)
			if p.Viewport != nil && validViewport(*p.Viewport) {
				release := s.mux.holdOutput(p.Terminal)
				_ = s.terminal.host.Resize(ctx, p.Terminal, uint16(p.Viewport.Cols), uint16(p.Viewport.Rows))
				if s.mux != nil {
					if callerMobile && mode != "desktop" {
						activeMob, activeMobID := s.mux.hasActiveMobileStream(p.Terminal)
						mobID := resolveMobileClientID(principal, firstNonempty(clientID, activeMobID))
						s.mux.markMobileViewport(ctx, p.Terminal, mobID, p.Viewport.Cols, p.Viewport.Rows, activeMob)
					} else if mode == "desktop" {
						s.mux.reclaimForDesktop(ctx, p.Terminal)
					}
					s.mux.notifyTerminalResized(ctx, p.Terminal, p.Viewport.Cols, p.Viewport.Rows, "apply-layout")
				}
				release()
			} else if s.mux != nil && mode == "desktop" {
				s.mux.reclaimForDesktop(ctx, p.Terminal)
			}
			seq = s.terminal.snapshotMetadata(ctx, p.Terminal).Seq
		}
		return map[string]any{"mode": mode, "displayMode": mode, "seq": seq}, nil, true

	case "terminal.getAutoRestoreFit":
		var ms any = nil
		if s.mux != nil {
			if v := s.mux.getAutoRestoreFitMS(); v != nil {
				ms = *v
			}
		}
		return map[string]any{"enabled": ms != nil, "ms": ms}, nil, true

	case "terminal.setAutoRestoreFit":
		var p struct {
			MS *int64 `json:"ms"`
		}
		_ = json.Unmarshal(req.Params, &p)
		var out any = nil
		if s.mux != nil {
			if v := s.mux.setAutoRestoreFitMS(p.MS); v != nil {
				out = *v
			}
		}
		return map[string]any{"ok": true, "ms": out}, nil, true

	case "desktop.controlStatus", "desktop.getBounds":
		return map[string]any{"available": true}, nil, true

	case "runtime.clientEvents.unsubscribe", "session.tabs.unsubscribe", "session.tabs.unsubscribeAll":
		return map[string]any{"ok": true}, nil, true
	}
	return nil, nil, false
}

type endpointProbeResult int

const (
	endpointProbeOK endpointProbeResult = iota
	endpointProbeRefused
	endpointProbeShadowed
)

func verifyLocalEndpointMatchesIdentity(parent context.Context, endpoint, expectedPubB64 string) (status endpointProbeResult, detail string) {
	pctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()

	conn, _, err := websocket.Dial(pctx, endpoint, nil)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			// Sandbox / local firewall blocked outgoing self-probe; do not misclassify as port shadowing.
			return endpointProbeOK, ""
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return endpointProbeRefused, "connection refused on advertised interface"
		}
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "operation not permitted") {
			return endpointProbeOK, ""
		}
		if strings.Contains(low, "refused") {
			return endpointProbeRefused, err.Error()
		}
		if strings.Contains(low, "status") || strings.Contains(low, "upgrade") {
			return endpointProbeShadowed, err.Error()
		}
		return endpointProbeOK, ""
	}
	defer conn.CloseNow()

	_, hello, err := orcarpc.NewLegacyClientE2EEV2Session("direct", "")
	if err != nil {
		return endpointProbeOK, ""
	}
	helloBytes, err := json.Marshal(hello)
	if err != nil {
		return endpointProbeOK, ""
	}
	if err := conn.Write(pctx, websocket.MessageText, helloBytes); err != nil {
		return endpointProbeShadowed, "handshake write failed"
	}
	msgType, rawReady, err := conn.Read(pctx)
	if err != nil || msgType != websocket.MessageText {
		return endpointProbeShadowed, "non-E2EE responder on port"
	}
	var ready orcarpc.E2EEV2Ready
	if json.Unmarshal(rawReady, &ready) != nil || ready.Type != "e2ee_ready" {
		return endpointProbeShadowed, "unexpected handshake response"
	}
	if ready.DesktopPublicKeyB64 != expectedPubB64 {
		return endpointProbeShadowed, "mismatched E2EE host public key"
	}
	return endpointProbeOK, ""
}

func (s *runtimeServer) directEndpoints(ctx context.Context) []string {
	embedded := s.tailnet.status(ctx).Endpoint
	var out []string
	if embedded != "" {
		out = append(out, embedded)
	}
	port := s.currentWSPort()
	if s.dynListener != nil {
		if bh := s.dynListener.BindHost(); bh != "" && bh != "0.0.0.0" && bh != "::" {
			native := "ws://" + net.JoinHostPort(bh, strconv.Itoa(port))
			if native != embedded {
				out = append(out, native)
			}
			return out
		}
	}
	seen := make(map[string]bool)
	if embedded != "" {
		seen[embedded] = true
	}
	add := func(host string) {
		if host == "" {
			return
		}
		ep := "ws://" + net.JoinHostPort(host, strconv.Itoa(port))
		if !seen[ep] {
			seen[ep] = true
			out = append(out, ep)
		}
	}
	nativeStart := len(out)
	if s.pairingAddress != "" {
		add(s.pairingAddress)
	}
	if ts := detectHostTailscaleIPv4(); ts != "" {
		add(ts)
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
					if v4 := ipNet.IP.To4(); v4 != nil && v4.IsPrivate() {
						add(v4.String())
					}
				}
			}
		}
	}
	if len(out) == nativeStart {
		add("127.0.0.1")
	}
	return out
}

func computeTerminalInputSHA(text string, enter, interrupt bool) string {
	h := sha256.New()
	h.Write([]byte(text))
	h.Write([]byte{0})
	if enter {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	if interrupt {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)
}

// Streaming helpers on multiplex for `runtime.clientEvents.subscribe`, `session.tabs.subscribe*`, `runtime.clientCapabilities.update`, and `terminal.unsubscribe`.
func (m *multiplex) handleStreamingControlRPC(ctx context.Context, c *paired.Connection, req localrpc.Request) (bool, error) {
	switch req.Method {
	case "runtime.clientCapabilities.update":
		var p struct {
			ClientCapabilities []string `json:"clientCapabilities"`
			Capabilities       []string `json:"capabilities"`
		}
		_ = json.Unmarshal(req.Params, &p)
		caps := p.ClientCapabilities
		if len(caps) == 0 {
			caps = p.Capabilities
		}
		c.SetClientCapabilities(caps)
		m.server.ensureMobileRelay().forwardClientCapabilities(c.Principal().ConnectionID, caps)
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"ok":true}`), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)

	case "runtime.clientEvents.subscribe":
		return true, m.server.subscribeClientEvents(ctx, c, req)

	case "notifications.subscribe", "notifications.unsubscribe", "notifications.reportDesktopPresence":
		return true, m.server.handleMobileNotificationStream(ctx, c, req)

	case "runtime.clientEvents.unsubscribe":
		var p struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		m.server.unsubscribeClientEvents(c, p.SubscriptionID)
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"ok":true}`), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)

	case "session.tabs.subscribe", "session.tabs.subscribeAll":
		all := req.Method == "session.tabs.subscribeAll"
		var p struct {
			Worktree string `json:"worktree"`
		}
		if !all && (json.Unmarshal(req.Params, &p) != nil || p.Worktree == "") {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("invalid_argument", "worktree is required"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		// Register before returning to the reader. Updates wait for the initial
		// snapshot, but keystrokes need not wait for the PTY inventory.
		q := m.connUnaryQueue(c)
		if err := q.acquire(ctx, c); err != nil {
			return true, err
		}
		wt := strings.TrimPrefix(p.Worktree, "id:")
		subID, _ := orcad.NewUUIDv4()
		var initial sync.Mutex
		initial.Lock()
		m.server.registerSessionTabSubscriber(c, req.ID, subID, wt, all, func(b []byte) {
			initial.Lock()
			defer initial.Unlock()
			_ = c.SendText(c.Context(), b)
		})
		go func() {
			defer func() { <-q.sem }()
			defer initial.Unlock()
			var readyJSON json.RawMessage
			if all {
				_, snaps := m.server.catalog.allTabSnapshots(ctx, "")
				readyJSON, _ = json.Marshal(map[string]any{
					"type": "snapshots", "subscriptionId": subID, "snapshots": snaps,
				})
			} else {
				snap := m.server.catalog.selectedTabsSnapshot(ctx, wt)
				m.server.logDiag("tab_subscribe", map[string]any{"worktree": snap.Worktree, "subId": subID, "tabs": len(snap.Tabs)})
				// The wire carries both the snapshot and its fields at top level.
				raw, _ := json.Marshal(snap)
				fields := make(map[string]json.RawMessage)
				_ = json.Unmarshal(raw, &fields)
				fields["type"] = json.RawMessage(`"snapshot"`)
				fields["subscriptionId"], _ = json.Marshal(subID)
				fields["snapshot"] = raw
				readyJSON, _ = json.Marshal(fields)
			}
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: readyJSON, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			_ = c.SendText(ctx, b)
		}()
		return true, nil

	case "browser.screencast":
		return true, m.server.ensureBrowserHost().handleScreencastSubscribe(ctx, c, req)

	case "terminal.subscribe", "terminal.unsubscribe":
		// Standalone subscriptions allocate IDs in the same stream map, and
		// legacy unsubscribe can address several binary streams by handle.
		m.mu.Lock()
		var pending []chan struct{}
		if q := m.unaryQueues[c]; q != nil {
			for _, done := range q.attaching {
				pending = append(pending, done)
			}
		}
		m.mu.Unlock()
		for _, done := range pending {
			select {
			case <-done:
			case <-ctx.Done():
				return true, ctx.Err()
			}
		}
		if req.Method == "terminal.subscribe" {
			return true, m.handleTerminalSubscribeRPC(ctx, c, req)
		}
		var p struct {
			RequestID      string `json:"requestId"`
			SubscriptionID string `json:"subscriptionId"`
			Terminal       string `json:"terminal"`
			StreamID       uint32 `json:"streamId"`
			Client         *struct {
				ID string `json:"id"`
			} `json:"client"`
		}
		_ = json.Unmarshal(req.Params, &p)
		callerClientID := ""
		if p.Client != nil {
			callerClientID = strings.TrimSpace(p.Client.ID)
		}
		var tokensToRelease []string
		var orphanHandles []string
		var closedMobileHandles []string
		m.mu.Lock()
		if connStreams := m.streams[c]; connStreams != nil {
			for id, st := range connStreams {
				match := false
				if p.RequestID != "" {
					// Request-scoped unsubscribe strictly targets that subscription request so a
					// delayed unsubscribe never tears down a newer resubscription on the same handle.
					match = st.subReqID == p.RequestID
				} else if p.StreamID != 0 {
					match = id == p.StreamID
				} else if p.Terminal != "" {
					match = st.handle == p.Terminal && (callerClientID == "" || st.mobileClientID == "" || st.mobileClientID == callerClientID)
				} else if p.SubscriptionID != "" {
					if st.handle == p.SubscriptionID || (st.mobileClientID != "" && st.handle+":"+st.mobileClientID == p.SubscriptionID) {
						match = true
					} else if callerClientID != "" && st.handle+":"+callerClientID == p.SubscriptionID {
						match = true
					} else if strings.HasPrefix(p.SubscriptionID, st.handle+":") && st.subReqID != "" {
						match = true
					}
				}
				if match {
					st.cancel()
					if st.streamToken != "" {
						tokensToRelease = append(tokensToRelease, st.streamToken)
					}
					if st.isMobile {
						closedMobileHandles = append(closedMobileHandles, st.handle)
					}
					h := st.handle
					delete(connStreams, id)
					if !m.hasActiveSubscribersLocked(h) {
						orphanHandles = append(orphanHandles, h)
					}
				}
			}
		}
		m.mu.Unlock()
		for _, mh := range closedMobileHandles {
			m.onMobileStreamClosed(mh)
		}
		for _, tok := range tokensToRelease {
			m.server.streamTokens.releaseLive(tok)
		}
		if m.server.terminal != nil {
			for _, h := range orphanHandles {
				_ = m.server.terminal.host.Detach(ctx, h)
			}
		}
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"unsubscribed":true}`), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)

	case "network.portForward":
		return true, m.server.portForwards.attach(ctx, c, req)

	case "network.browserTunnel":
		return true, m.server.portForwards.attachBrowserTunnel(ctx, c, req)

	case "orchestration.workerDockSubscribe":
		if m.server.orchestration == nil {
			b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("runtime_error", "Orchestration hub unavailable"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
			return true, c.SendText(ctx, b)
		}
		return true, m.server.orchestration.subscribeDock(ctx, c, m.server.id, req)

	case "layout.subscribe",
		"orchestration.workerApprovalsSubscribe",
		"accounts.subscribe",
		"accounts.antigravityChatSignInSubscribe",
		"accounts.antigravityLoginSubscribe",
		"orcaAccount.subscribe",
		"nativeChat.subscribe",
		"agentCliUpdate.subscribe",
		"managedRuntime.subscribe",
		"terminal.subscribeClaudeAgentViews",
		"workspaceCleanup.scanStream":
		subID, _ := orcad.NewUUIDv4()
		readyJSON, _ := json.Marshal(map[string]any{
			"type":           "ready",
			"subscriptionId": subID,
			"items":          []any{},
		})
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: readyJSON, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return true, c.SendText(ctx, b)
	}
	if m.server.agentSessions != nil {
		if handled, err := m.server.agentSessions.handleStreamingRPC(ctx, c, req); handled {
			return true, err
		}
	}
	return false, nil
}

// Unused atomic import guard if needed:
var _ atomic.Uint32
