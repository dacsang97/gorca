package ptyhost

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const exitedSnapshotTTL = 5 * time.Second

type exitedSnapshotEntry struct {
	snap      vtSnapshotPayload
	expiresAt time.Time
}

type streamSubscriber struct {
	ch       chan []byte
	framing  string
	overflow atomic.Bool
}

type workerSession struct {
	ptyID         uint32
	sessionID     string
	incarnationID string
	cwd           string
	cols          uint16
	rows          uint16
	pid           uint32
	pidStartID    string
	fgPgid        int32
	createdAt     uint64
	vt            *vtState
	exited        chan struct{} // Lazily installed under daemonWorker.mu for a fenced kill.
	resume        *resumePane

	mu              sync.Mutex
	spawned         bool
	alive           bool
	exitSent        bool
	pendingQueries  []pendingTerminalQuery
	queryTail       []byte
	pendingCPR      []byte
	pendingCPRFg    int32
	pendingCPRGen   uint64
	pendingCPRTimer *time.Timer
	teardownUntil   time.Time
}

// SGR motion with no buttons held (35 plus any Shift, Alt and Ctrl bits).
// Match only complete reports so text, bracketed pastes and clicks pass through.
var sgrHover = regexp.MustCompile(`^(?:\x1b\[<(?:35|39|43|47|51|55|59|63);[0-9]+;[0-9]+M)+$`)

func (v *vtState) staleMouseMotion(data string) bool {
	if !strings.HasPrefix(data, "\x1b[<") || !sgrHover.MatchString(data) {
		return false
	}
	// A remote client can still be sending motion while the application's
	// mouse reset is travelling back to it. The shell would echo those bytes.
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.mouseTracking != 1003
}

type daemonWorker struct {
	stateDir  string
	ptyBinary string
	endpoint  string
	tokenPath string
	pidPath   string
	token     string
	identity  Identity
	bridge    PTYBackend
	resume    *resumeWorker
	cleanupLn func()

	nextPtyID    atomic.Uint32
	activeConns  atomic.Int32
	lastActiveMS atomic.Int64

	mu               sync.Mutex
	sessionsByHandle map[string]*workerSession
	sessionsByPtyID  map[uint32]*workerSession
	exitedSnaps      map[string]exitedSnapshotEntry
	streams          map[*streamSubscriber]struct{}
	retiring         bool

	stopOnce sync.Once
	stopCh   chan struct{}
}

// RunDaemonWorker runs the detached pure-Go PTY daemon worker (`orcad --pty-daemon-worker <stateDir>`).
// It owns a single `orca-terminal-host --pty-bridge` child process + headless Go VT/scrollback state
// and serves the authenticated `v68` (`v67`-compatible) local socket/pipe protocol so active shells
// survive `orcad` restarts.
func RunDaemonWorker(stateDir, ptyBinary, launchNonce string) int {
	ctx, cancel := context.WithCancel(context.Background())
	scrubResumeToken()
	defer cancel()

	if stateDir == "" {
		fmt.Fprintln(os.Stderr, "[gorca-pty-worker] stateDir is required")
		return 1
	}
	absDir, err := filepath.Abs(stateDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] resolve stateDir: %v\n", err)
		return 1
	}
	if err := orcad.EnsurePrivateDir(absDir); err != nil {
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] secure stateDir: %v\n", err)
		return 1
	}
	endpoint, err := hostEndpoint(absDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] resolve endpoint: %v\n", err)
		return 1
	}

	ln, cleanupLn, err := bindWorkerListener(ctx, endpoint)
	if err != nil {
		if errors.Is(err, errEndpointOccupied) {
			return daemonExitOccupied
		}
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] bind endpoint: %v\n", err)
		return 1
	}

	token, err := orcad.NewUUIDv4()
	if err != nil {
		cleanupLn()
		return 1
	}
	if launchNonce == "" {
		launchNonce, _ = newClientID()
	}
	tokenPath := filepath.Join(absDir, "host.token")
	pidPath := filepath.Join(absDir, "host.pid")
	if err := orcad.WritePrivateFileAtomic(tokenPath, []byte(token+"\n")); err != nil {
		cleanupLn()
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] write token: %v\n", err)
		return 1
	}

	pid := os.Getpid()
	startedMS, ok := orcad.ProcessStartTimeMS(pid)
	if !ok || startedMS <= 0 {
		startedMS = time.Now().UnixMilli()
	}
	selfExe, _ := os.Executable()
	if resolvedSelf, rErr := filepath.EvalSymlinks(selfExe); rErr == nil && resolvedSelf != "" {
		selfExe = resolvedSelf
	}
	ident := Identity{
		PID:             pid,
		StartedAtMS:     float64(startedMS),
		LaunchNonce:     launchNonce,
		EntryPath:       ptyBinary,
		AppVersion:      orcad.GoCandidateVersion,
		SpawnerExecPath: selfExe,
	}
	if info, err := os.Stat(selfExe); err == nil {
		ident.WorkerModTimeNS = info.ModTime().UnixNano()
	}
	identRaw, _ := json.Marshal(ident)
	if err := orcad.WritePrivateFileAtomic(pidPath, identRaw); err != nil {
		_ = os.Remove(tokenPath)
		cleanupLn()
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] write pid record: %v\n", err)
		return 1
	}

	w := &daemonWorker{
		stateDir:         absDir,
		ptyBinary:        ptyBinary,
		endpoint:         endpoint,
		tokenPath:        tokenPath,
		pidPath:          pidPath,
		token:            token,
		identity:         ident,
		cleanupLn:        cleanupLn,
		sessionsByHandle: make(map[string]*workerSession),
		sessionsByPtyID:  make(map[uint32]*workerSession),
		exitedSnaps:      make(map[string]exitedSnapshotEntry),
		streams:          make(map[*streamSubscriber]struct{}),
		stopCh:           make(chan struct{}),
	}
	// All generations share the profile's opt-in and one-shot resume records.
	w.resume = newResumeWorker(workerRoot(absDir))
	if w.resume != nil {
		defer w.resume.dir.Close()
	}
	w.lastActiveMS.Store(time.Now().UnixMilli())

	bridge, err := startPTYBackend(ctx, ptyBinary, absDir, w.onPtyData, w.onPtyEvent)
	if err != nil {
		_ = os.Remove(tokenPath)
		_ = os.Remove(pidPath)
		cleanupLn()
		fmt.Fprintf(os.Stderr, "[gorca-pty-worker] start pty backend: %v\n", err)
		return 1
	}
	w.bridge = bridge
	// Accept unblocks during shutdown. Join the cleanup before main exits
	// instead of racing it to os.Exit and leaving stale pid/token records.
	defer w.shutdown()
	go func() {
		select {
		case <-bridge.Done():
			w.shutdown()
		case <-w.stopCh:
		}
	}()
	go w.runLifecycleJanitor()

	for {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return 0
		}
		go w.serveConn(ctx, conn)
	}
}

func (w *daemonWorker) isRetiring() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.retiring
}

const workerUnattachedIdleTTL = 15 * time.Second

func (w *daemonWorker) hasLiveSessionsOrTombstones() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, s := range w.sessionsByHandle {
		if s == nil {
			continue
		}
		s.mu.Lock()
		alive := s.alive
		s.mu.Unlock()
		if alive {
			return true
		}
	}
	if len(w.exitedSnaps) > 0 {
		w.pruneExitedSnapsLocked(time.Now())
		if len(w.exitedSnaps) > 0 {
			return true
		}
	}
	return false
}

func (w *daemonWorker) ownsPIDRecord() bool {
	raw, err := os.ReadFile(w.pidPath)
	var rec Identity
	return err == nil && json.Unmarshal(raw, &rec) == nil && rec.SameInstance(w.identity)
}

// runLifecycleJanitor prevents orphaned detached `--pty-daemon-worker` and `orca-terminal-host`
// processes from lingering forever when `orcad` exits abnormally or a profile directory is deleted,
// while keeping any worker that owns live PTY sessions alive across `orcad` restarts.
func (w *daemonWorker) runLifecycleJanitor() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			if w.resume != nil {
				w.resume.prune(time.Now())
			}
			if w.activeConns.Load() > 0 {
				w.lastActiveMS.Store(time.Now().UnixMilli())
				continue
			}
			// If our stateDir itself was removed from disk while no client is attached, no future
			// orcad can ever dial our endpoint again; shut down cleanly to prevent zombie helpers.
			if _, err := os.Stat(w.stateDir); errors.Is(err, os.ErrNotExist) {
				w.shutdown()
				return
			}
			if w.hasLiveSessionsOrTombstones() {
				w.lastActiveMS.Store(time.Now().UnixMilli())
				continue
			}
			if !w.ownsPIDRecord() || time.Since(time.UnixMilli(w.lastActiveMS.Load())) >= workerUnattachedIdleTTL {
				w.mu.Lock()
				idle := w.activeConns.Load() == 0 && len(w.sessionsByHandle) == 0 && len(w.exitedSnaps) == 0
				if idle {
					w.retiring = true
				}
				w.mu.Unlock()
				if idle {
					w.shutdown()
					return
				}
			}
		}
	}
}

func (w *daemonWorker) shutdown() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
		if w.ownsPIDRecord() {
			_ = os.Remove(w.tokenPath)
			_ = os.Remove(w.pidPath)
		}
		if w.cleanupLn != nil {
			w.cleanupLn()
		}
		if w.bridge != nil {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = w.bridge.Shutdown(shutCtx)
			cancel()
		}
		w.mu.Lock()
		for sub := range w.streams {
			delete(w.streams, sub)
			close(sub.ch)
		}
		w.mu.Unlock()
	})
}

func (w *daemonWorker) broadcastFrame(raw []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.broadcastFrameLocked(raw)
}

func (w *daemonWorker) broadcastFrameLocked(raw []byte) {
	for sub := range w.streams {
		select {
		case sub.ch <- raw:
		default:
			sub.overflow.Store(true)
		}
	}
}

func (w *daemonWorker) broadcastDataFrame(sessionID string, seq uint64, data []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.streams) == 0 {
		return
	}
	var v1Frame, v2Frame []byte
	for sub := range w.streams {
		var raw []byte
		if sub.framing == binaryFramingV2 {
			if v2Frame == nil {
				v2Frame = encodeWorkerBinaryDataV2Frame(sessionID, seq, data)
			}
			raw = v2Frame
		} else {
			if v1Frame == nil {
				v1Frame = encodeWorkerBinaryDataFrame(sessionID, seq, data)
			}
			raw = v1Frame
		}
		select {
		case sub.ch <- raw:
		default:
			sub.overflow.Store(true)
		}
	}
}

func encodeWorkerBinaryDataV2Frame(sessionID string, seq uint64, data []byte) []byte {
	handleLen := len(sessionID)
	bodyLen := 8 + 2 + handleLen + len(data)
	buf := make([]byte, 5+bodyLen)
	buf[0] = byte(StreamDataV2Frame)
	binary.BigEndian.PutUint32(buf[1:5], uint32(bodyLen))
	binary.BigEndian.PutUint64(buf[5:13], seq)
	binary.BigEndian.PutUint16(buf[13:15], uint16(handleLen))
	copy(buf[15:15+handleLen], sessionID)
	copy(buf[15+handleLen:], data)
	return buf
}

func encodeWorkerBinaryOverflowFrame(sessionID string) []byte {
	meta, _ := json.Marshal(StreamEvent{
		Type:      "event",
		Event:     "overflow",
		SessionID: sessionID,
	})
	buf := make([]byte, 5+len(meta))
	buf[0] = byte(StreamEventFrame)
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(meta)))
	copy(buf[5:], meta)
	return buf
}

func encodeWorkerBinaryDataFrame(sessionID string, seq uint64, data []byte) []byte {
	payloadJSON, _ := json.Marshal(map[string]uint64{"seq": seq})
	meta, _ := json.Marshal(StreamEvent{
		Type:      "event",
		Event:     "data",
		SessionID: sessionID,
		Payload:   payloadJSON,
	})
	bodyLen := 2 + len(meta) + len(data)
	buf := make([]byte, 5+bodyLen)
	buf[0] = byte(StreamDataFrame)
	binary.BigEndian.PutUint32(buf[1:5], uint32(bodyLen))
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(meta)))
	copy(buf[7:7+len(meta)], meta)
	copy(buf[7+len(meta):], data)
	return buf
}

func encodeWorkerBinaryExitFrame(sessionID string, exitCode uint32, signal *uint32, closed bool) []byte {
	payloadJSON, _ := json.Marshal(map[string]any{
		"exitCode": exitCode,
		"signal":   signal,
		"closed":   closed,
	})
	meta, _ := json.Marshal(StreamEvent{
		Type:      "event",
		Event:     "exit",
		SessionID: sessionID,
		Payload:   payloadJSON,
	})
	buf := make([]byte, 5+len(meta))
	buf[0] = byte(StreamEventFrame)
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(meta)))
	copy(buf[5:], meta)
	return buf
}

func encodeWorkerBinaryMetaFrame(sessionID, title, agentStatus string, fgPgid int32) []byte {
	payload := map[string]any{
		"title":       title,
		"agentStatus": agentStatus,
	}
	if fgPgid > 0 {
		payload["fgPgid"] = fgPgid
	}
	payloadJSON, _ := json.Marshal(payload)
	meta, _ := json.Marshal(StreamEvent{
		Type:      "event",
		Event:     "meta",
		SessionID: sessionID,
		Payload:   payloadJSON,
	})
	buf := make([]byte, 5+len(meta))
	buf[0] = byte(StreamEventFrame)
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(meta)))
	copy(buf[5:], meta)
	return buf
}

func (w *daemonWorker) onPtyData(ptyID uint32, fgPgid int32, data []byte) {
	w.mu.Lock()
	sess := w.sessionsByPtyID[ptyID]
	hasStreams := len(w.streams) > 0
	w.mu.Unlock()
	if sess == nil {
		return
	}
	sess.mu.Lock()
	prevFg := sess.fgPgid
	rootPid := sess.pid
	teardownUntil := sess.teardownUntil
	fgChanged := false
	if fgPgid > 0 && sess.fgPgid != fgPgid {
		sess.fgPgid = fgPgid
		fgChanged = true
	}
	sess.mu.Unlock()
	askerFg := fgPgid
	if askerFg == 0 {
		askerFg = prevFg
	}
	askerExited := false
	if fgPgid > 0 && rootPid > 0 && fgPgid == int32(rootPid) && prevFg != 0 && prevFg != int32(rootPid) {
		// The foreground returned to the root shell. A query in this read
		// belongs to the command that just exited; answering it would write
		// the reply into the shell that now owns the PTY.
		askerFg = prevFg
		askerExited = true
	}
	prevAlt := sess.vt.altScreenOn()
	prevKitty := sess.vt.kittyKeyboardFlags()
	var report func(string)
	if sess.resume != nil {
		report = func(body string) { w.resume.capture(sess.resume, body, time.Now().Unix()) }
	}
	seq, titleChanged, statusChanged, title, agentStatus, statusQuery, output, cursorReplies := sess.vt.feedWithResumeOutput(data, report)
	now := time.Now()
	postAlt := sess.vt.altScreenOn()
	postKitty := sess.vt.kittyKeyboardFlags()
	modeReset := prevAlt && !postAlt || prevKitty > 0 && postKitty == 0
	modeEnabled := !prevAlt && postAlt || prevKitty == 0 && postKitty > 0
	if modeReset {
		teardownUntil = now.Add(terminalTeardownWindow)
	} else if modeEnabled {
		teardownUntil = time.Time{}
	}
	sess.mu.Lock()
	sess.teardownUntil = teardownUntil
	sess.mu.Unlock()
	replyExited := askerExited || modeReset || now.Before(teardownUntil)
	queryTailBefore := sess.queryTailSnapshot()
	deferCPR := hasStreams && len(cursorReplies) != 0 && !replyExited &&
		(sess.hasLivePendingQuery(queryOSCColor, now) || oscColorBeforeCPR(data, queryTailBefore))
	sess.recordPTYQueries(data, askerFg, replyExited)
	if !hasStreams && w.bridge != nil {
		w.deliverUnattachedReplies(sess, answerUnattachedQueries(output), askerFg, replyExited)
	}
	if len(cursorReplies) != 0 && w.bridge != nil && !replyExited {
		if deferCPR {
			w.holdCursorReply(sess, cursorReplies, askerFg)
		} else {
			// Reply before publishing output. A slow or second viewer must
			// never send a cursor report into the shell that takes over later.
			if askerFg > 0 {
				_ = w.bridge.WriteFenced(ptyID, askerFg, cursorReplies)
			} else {
				_ = w.bridge.Write(ptyID, cursorReplies)
			}
		}
	}
	if statusQuery && w.bridge != nil && !replyExited {
		if askerFg > 0 {
			_ = w.bridge.WriteFenced(ptyID, askerFg, []byte(programStatusQueryReply))
		} else {
			_ = w.bridge.Write(ptyID, []byte(programStatusQueryReply))
		}
	}
	w.broadcastDataFrame(sess.sessionID, seq, output)
	if titleChanged || statusChanged || fgChanged {
		w.broadcastFrame(encodeWorkerBinaryMetaFrame(sess.sessionID, title, agentStatus, fgPgid))
	}
}

func (w *daemonWorker) pruneExitedSnapsLocked(now time.Time) {
	for id, entry := range w.exitedSnaps {
		if now.After(entry.expiresAt) {
			delete(w.exitedSnaps, id)
		}
	}
}

func (w *daemonWorker) onPtyEvent(evt BridgeEvent) {
	if evt.Event != "exit" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	sess := w.sessionsByPtyID[evt.PtyID]
	if sess == nil {
		return
	}
	w.closeResume(sess)
	now := time.Now()
	exitCode := int(evt.ExitCode)
	cause := ExitCause{ExitCode: &exitCode}
	if evt.Signal != nil {
		signal := int(*evt.Signal)
		cause.Signal = &signal
	}
	// A requested close is not a successful agent exit, even if the shell
	// handles SIGHUP and returns zero before the fenced wait completes.
	if sess.exited != nil {
		cause = ExitCause{Closed: true}
	}
	w.rememberExitLocked(sess, now, cause)
	delete(w.sessionsByPtyID, evt.PtyID)
	if w.sessionsByHandle[sess.sessionID] == sess {
		delete(w.sessionsByHandle, sess.sessionID)
	}
	sess.mu.Lock()
	sess.alive = false
	alreadySent := sess.exitSent
	sess.exitSent = true
	sess.pendingQueries = nil
	sess.queryTail = nil
	if sess.pendingCPRTimer != nil {
		sess.pendingCPRTimer.Stop()
		sess.pendingCPRTimer = nil
	}
	sess.pendingCPR = nil
	sess.pendingCPRFg = 0
	sess.pendingCPRGen++
	sess.mu.Unlock()
	if !alreadySent {
		w.broadcastFrameLocked(encodeWorkerBinaryExitFrame(sess.sessionID, evt.ExitCode, evt.Signal, cause.Closed))
	}
	if sess.exited != nil {
		close(sess.exited)
	}
}

// maxStreamWrite bounds how many waiting frames go out in one write.
const maxStreamWrite = 64 * 1024

// writeStream sends sub's frames until the connection or worker ends. A PTY
// read is often only 1 KiB, so under load the frames already waiting are
// written together: one system call each lets the queue fill up, and an
// overflow costs the viewer a whole new snapshot.
func (w *daemonWorker) writeStream(conn io.Writer, sub *streamSubscriber, connClosed <-chan struct{}) {
	overflowFrame := encodeWorkerBinaryOverflowFrame("")
	var batch []byte
	for {
		select {
		case <-w.stopCh:
			return
		case <-connClosed:
			return
		case frame, ok := <-sub.ch:
			if !ok {
				return
			}
			out := frame
			if len(sub.ch) > 0 {
				batch = append(batch[:0], frame...)
				for len(batch) < maxStreamWrite && len(sub.ch) > 0 {
					// This is the only receiver, so a waiting frame, or the
					// zero value of a closed channel, is there to take.
					batch = append(batch, <-sub.ch...)
				}
				out = batch
			}
			if _, err := conn.Write(out); err != nil {
				return
			}
			if sub.overflow.CompareAndSwap(true, false) {
				if _, err := conn.Write(overflowFrame); err != nil {
					return
				}
			}
		}
	}
}

func (w *daemonWorker) serveConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	reader := bufio.NewScanner(conn)
	reader.Buffer(make([]byte, 4096), maxFrameBytes)
	if !reader.Scan() {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var hello struct {
		Type          string `json:"type"`
		Version       int    `json:"version"`
		Token         string `json:"token"`
		ClientID      string `json:"clientId"`
		Role          string `json:"role"`
		StreamFraming string `json:"streamFraming"`
	}
	if json.Unmarshal(reader.Bytes(), &hello) != nil || hello.Type != "hello" {
		_ = json.NewEncoder(conn).Encode(map[string]any{"type": "hello", "ok": false, "error": "Invalid hello"})
		return
	}
	if hello.Version != protocolVersion && hello.Version != 67 {
		_ = json.NewEncoder(conn).Encode(map[string]any{"type": "hello", "ok": false, "error": "Protocol version mismatch"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(hello.Token), []byte(w.token)) != 1 {
		_ = json.NewEncoder(conn).Encode(map[string]any{"type": "hello", "ok": false, "error": "Unauthorized"})
		return
	}
	w.mu.Lock()
	if w.retiring {
		w.mu.Unlock()
		return
	}
	w.activeConns.Add(1)
	w.mu.Unlock()
	w.lastActiveMS.Store(time.Now().UnixMilli())
	defer func() {
		w.activeConns.Add(-1)
		w.lastActiveMS.Store(time.Now().UnixMilli())
	}()

	acceptedFraming := ""
	if hello.Role == "stream" && (hello.StreamFraming == binaryFraming || hello.StreamFraming == binaryFramingV2) {
		acceptedFraming = hello.StreamFraming
	}
	if err := json.NewEncoder(conn).Encode(map[string]any{
		"type":           "hello",
		"ok":             true,
		"daemonIdentity": w.identity,
		"streamFraming":  acceptedFraming,
	}); err != nil {
		return
	}

	if hello.Role == "stream" {
		if acceptedFraming != binaryFraming && acceptedFraming != binaryFramingV2 {
			_, _ = io.Copy(io.Discard, conn)
			return
		}
		sub := &streamSubscriber{
			ch:      make(chan []byte, 512),
			framing: acceptedFraming,
		}
		w.mu.Lock()
		select {
		case <-w.stopCh:
			w.mu.Unlock()
			return
		default:
			w.streams[sub] = struct{}{}
		}
		w.mu.Unlock()
		defer func() {
			w.mu.Lock()
			if _, ok := w.streams[sub]; ok {
				delete(w.streams, sub)
				close(sub.ch)
			}
			w.mu.Unlock()
		}()

		connClosed := make(chan struct{})
		go func() {
			defer close(connClosed)
			_, _ = io.Copy(io.Discard, conn)
		}()
		w.writeStream(conn, sub, connClosed)
		return
	}

	for reader.Scan() {
		var req struct {
			ID      string          `json:"id"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(reader.Bytes(), &req) != nil || req.ID == "" {
			continue
		}
		payload, rpcErr := w.handleControl(ctx, req.Type, req.Payload)
		var resp map[string]any
		if rpcErr != nil {
			resp = map[string]any{
				"id":    req.ID,
				"ok":    false,
				"error": rpcErr.Error(),
			}
		} else {
			resp = map[string]any{
				"id":      req.ID,
				"ok":      true,
				"payload": payload,
			}
		}
		err := json.NewEncoder(conn).Encode(resp)
		if req.Type == "shutdownIfIdle" && w.isRetiring() {
			// Even a lost acknowledgement must not strand a worker that has
			// already stopped accepting sessions.
			w.shutdown()
			return
		}
		if err != nil {
			return
		}
	}
}

func (w *daemonWorker) handleControl(ctx context.Context, method string, rawPayload json.RawMessage) (any, error) {
	switch method {
	case "createOrAttach":
		var req struct {
			CreateRequest
			SkipSnapshot bool `json:"skipSnapshot"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || strings.TrimSpace(req.SessionID) == "" {
			return nil, errors.New("sessionId is required")
		}
		w.mu.Lock()
		existing := w.sessionsByHandle[req.SessionID]
		if existing != nil {
			existing.mu.Lock()
			alive := existing.alive
			existing.mu.Unlock()
			if alive {
				w.mu.Unlock()
				if req.AttachOnly && req.SkipSnapshot {
					return struct{}{}, nil
				}
				snap := existing.vt.snapshot(2000, false)
				snapRaw, _ := json.Marshal(snap)
				pidVal := existing.pid
				return CreateResult{
					IsNew:               false,
					Snapshot:            snapRaw,
					PID:                 &pidVal,
					PIDStartIdentity:    existing.pidStartID,
					ShellState:          "ready",
					IncarnationID:       existing.incarnationID,
					CWDReadableByDaemon: true,
				}, nil
			}
		}
		if req.AttachOnly {
			w.mu.Unlock()
			return nil, errors.New("terminal session not found")
		}
		if w.retiring {
			w.mu.Unlock()
			return nil, errors.New("terminal daemon is retiring")
		}

		cols, rows := req.Cols, req.Rows
		if cols == 0 {
			cols = 80
		}
		if rows == 0 {
			rows = 24
		}
		ptyID := w.nextPtyID.Add(1)
		incID, _ := orcad.NewUUIDv4()
		sess := &workerSession{
			ptyID:         ptyID,
			sessionID:     req.SessionID,
			incarnationID: incID,
			cwd:           req.CWD,
			cols:          cols,
			rows:          rows,
			createdAt:     uint64(time.Now().UnixMilli()),
			vt:            newVTState(int(cols), int(rows), req.CWD),
			alive:         true,
		}
		if w.resume != nil {
			sess.resume = w.resume.newPane(req.SessionID, incID)
		}
		if req.HistorySeed != "" {
			sess.vt.Feed([]byte(req.HistorySeed))
		}
		w.sessionsByPtyID[ptyID] = sess
		w.sessionsByHandle[req.SessionID] = sess
		w.mu.Unlock()

		file, args := resolveShellCommand(req.CreateRequest)
		envPairs := buildBridgeEnvPairs(req.Env, req.EnvToDelete)
		if runtime.GOOS == "windows" && orcad.IsGitForWindowsBashPath(file) && !hasEnvKeyCaseInsensitive(envPairs, "CHERE_INVOKING") {
			envPairs = append(envPairs, [2]string{"CHERE_INVOKING", "1"})
		}
		resuming := false
		if sess.resume != nil {
			envPairs = append(envPairs, [2]string{resumeTokenEnv, sess.resume.token})
			if saved := w.resume.consume(req.ResumeFrom); saved != nil && req.Command == "" && len(req.TerminalShellArgs) == 0 {
				if resumeArgs := resumeShellArgs(file, saved); resumeArgs != nil {
					args, resuming = resumeArgs, true
				}
			}
		}
		spawnCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		spawnRes, err := w.bridge.Spawn(spawnCtx, BridgeSpawnRequest{
			PtyID: ptyID,
			File:  file,
			Args:  args,
			CWD:   req.CWD,
			Env:   envPairs,
			Cols:  cols,
			Rows:  rows,
		})
		cancel()
		if err != nil {
			w.mu.Lock()
			delete(w.sessionsByPtyID, ptyID)
			if w.sessionsByHandle[req.SessionID] == sess {
				delete(w.sessionsByHandle, req.SessionID)
			}
			w.mu.Unlock()
			w.closeResume(sess)
			if resuming || (sess.resume != nil && strings.Contains(err.Error(), sess.resume.token)) {
				return nil, &RPCError{Method: "spawn", Message: "could not start PTY"}
			}
			return nil, err
		}

		pidStartStr := ""
		if spawnRes.PIDStartIdentity != nil {
			pidStartStr = strconv.FormatUint(*spawnRes.PIDStartIdentity, 10)
		}
		sess.mu.Lock()
		sess.pid = spawnRes.PID
		sess.pidStartID = pidStartStr
		sess.spawned = true
		sess.mu.Unlock()
		if sess.resume != nil {
			var start uint64
			if spawnRes.PIDStartIdentity != nil {
				start = *spawnRes.PIDStartIdentity
			}
			w.resume.ready(sess.resume, resumeProcessID{PID: int(spawnRes.PID), Start: start})
		}

		snap := sess.vt.snapshot(2000, false)
		snapRaw, _ := json.Marshal(snap)
		pidCopy := spawnRes.PID
		cwdOK := false
		if req.CWD != "" {
			if st, sErr := os.Stat(req.CWD); sErr == nil && st.IsDir() {
				cwdOK = true
			}
		}
		return CreateResult{
			IsNew:               true,
			Snapshot:            snapRaw,
			PID:                 &pidCopy,
			PIDStartIdentity:    pidStartStr,
			ShellState:          "ready",
			HistorySeeded:       req.HistorySeed != "",
			LaunchAgent:         req.LaunchAgent,
			IncarnationID:       incID,
			CWDReadableByDaemon: cwdOK,
		}, nil

	case "listSessions":
		w.mu.Lock()
		// Never hold the worker-wide lock while waiting for another pane's
		// VT parser. The write path only needs it to look up its own session.
		live := make([]*workerSession, 0, len(w.sessionsByHandle))
		for _, s := range w.sessionsByHandle {
			if s != nil {
				live = append(live, s)
			}
		}
		w.mu.Unlock()
		sort.Slice(live, func(i, j int) bool { return live[i].sessionID < live[j].sessionID })
		sessions := make([]Session, 0, len(live))
		for _, s := range live {
			s.mu.Lock()
			alive := s.alive
			pid := s.pid
			fgPgid := s.fgPgid
			cols := s.cols
			rows := s.rows
			s.mu.Unlock()
			if !alive {
				continue
			}
			meta := s.vt.meta()
			cwdCopy := meta.CWD
			if cwdCopy == "" {
				cwdCopy = s.cwd
			}
			pidCopy := pid
			sessions = append(sessions, Session{
				FgPgid:             fgPgid,
				SessionID:          s.sessionID,
				IncarnationID:      s.incarnationID,
				State:              "running",
				ShellState:         "ready",
				AtPrompt:           meta.AtPrompt,
				IsAlive:            true,
				TerminalHandle:     s.sessionID,
				PID:                &pidCopy,
				CWD:                &cwdCopy,
				Cols:               cols,
				Rows:               rows,
				CreatedAt:          s.createdAt,
				LastTitle:          meta.LastTitle,
				AgentStatus:        meta.AgentStatus,
				AgentSessionOwners: []json.RawMessage{},
			})
		}
		return ListResult{
			Sessions:      sessions,
			LiveRelays:    0,
			RunningRelays: 0,
		}, nil

	case "write":
		var req struct {
			SessionID string `json:"sessionId"`
			Data      string `json:"data"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || req.SessionID == "" {
			return nil, errors.New("sessionId is required")
		}
		w.mu.Lock()
		sess := w.sessionsByHandle[req.SessionID]
		w.mu.Unlock()
		if sess == nil {
			return nil, errors.New("terminal session not found")
		}
		if req.Data != "" && !sess.vt.staleMouseMotion(req.Data) {
			if err := w.writeTerminalInput(sess, req.Data); err != nil {
				return nil, err
			}
		}
		return map[string]any{}, nil

	case "resize":
		var req struct {
			SessionID string `json:"sessionId"`
			Cols      uint16 `json:"cols"`
			Rows      uint16 `json:"rows"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || req.SessionID == "" || req.Cols == 0 || req.Rows == 0 {
			return nil, errors.New("invalid resize request")
		}
		w.mu.Lock()
		sess := w.sessionsByHandle[req.SessionID]
		var tombstone *vtSnapshotPayload
		if sess == nil && w.exitedSnaps != nil {
			now := time.Now()
			w.pruneExitedSnapsLocked(now)
			if entry, ok := w.exitedSnaps[req.SessionID]; ok {
				cp := entry.snap
				tombstone = &cp
			}
		}
		w.mu.Unlock()
		if sess == nil {
			if tombstone != nil {
				return map[string]any{"snapshot": *tombstone}, nil
			}
			return nil, errors.New("terminal session not found")
		}
		sess.mu.Lock()
		unchanged := sess.cols == req.Cols && sess.rows == req.Rows
		sess.cols = req.Cols
		sess.rows = req.Rows
		sess.mu.Unlock()
		if unchanged {
			return map[string]any{}, nil
		}
		sess.vt.Resize(int(req.Cols), int(req.Rows))
		if err := w.bridge.Resize(ctx, sess.ptyID, req.Cols, req.Rows); err != nil {
			return nil, err
		}
		return map[string]any{}, nil

	case "detach":
		return map[string]any{}, nil

	case "clear", "clearScrollback":
		var req struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || req.SessionID == "" {
			return nil, errors.New("sessionId is required")
		}
		w.mu.Lock()
		sess := w.sessionsByHandle[req.SessionID]
		w.mu.Unlock()
		if sess != nil {
			sess.vt.ClearScrollback()
			_ = w.bridge.Clear(ctx, sess.ptyID)
		}
		return map[string]any{}, nil

	case "kill", "killFenced":
		var req struct {
			SessionID             string  `json:"sessionId"`
			ExpectedIncarnationID *string `json:"expectedIncarnationId"`
			RequireNoAgentOwner   *bool   `json:"requireNoAgentOwner"`
			RequireUnattached     *bool   `json:"requireUnattached"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || req.SessionID == "" {
			return nil, errors.New("sessionId is required")
		}
		if method == "killFenced" || req.ExpectedIncarnationID != nil || req.RequireNoAgentOwner != nil || req.RequireUnattached != nil {
			if req.ExpectedIncarnationID == nil || strings.TrimSpace(*req.ExpectedIncarnationID) == "" {
				return nil, errors.New("expectedIncarnationId is required for fenced kill")
			}
			noAgent := req.RequireNoAgentOwner != nil && *req.RequireNoAgentOwner
			unattached := req.RequireUnattached != nil && *req.RequireUnattached
			return w.killFenced(ctx, req.SessionID, *req.ExpectedIncarnationID, noAgent || unattached)
		}
		w.mu.Lock()
		sess := w.sessionsByHandle[req.SessionID]
		if sess == nil {
			w.mu.Unlock()
			return KillResult{Outcome: "already_gone"}, nil
		}
		if _, native := w.bridge.(*NativePTYBackend); native {
			// Do not let the idle reaper exit before the native child has
			// actually been reaped, even on an ordinary terminal.close.
			incarnation := sess.incarnationID
			w.mu.Unlock()
			return w.killFenced(ctx, req.SessionID, incarnation, false)
		}
		w.closeResume(sess)
		w.rememberExitLocked(sess, time.Now(), ExitCause{Closed: true})
		delete(w.sessionsByHandle, req.SessionID)
		delete(w.sessionsByPtyID, sess.ptyID)
		w.mu.Unlock()

		sess.mu.Lock()
		sess.alive = false
		alreadySent := sess.exitSent
		sess.exitSent = true
		sess.mu.Unlock()

		dispCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = w.bridge.Dispose(dispCtx, sess.ptyID)
		cancel()
		if !alreadySent {
			w.broadcastFrame(encodeWorkerBinaryExitFrame(sess.sessionID, 0, nil, true))
		}
		return KillResult{Outcome: "killed"}, nil

	case "getSnapshot":
		var req struct {
			SessionID         string `json:"sessionId"`
			ScrollbackRows    int    `json:"scrollbackRows"`
			VisibleProjection bool   `json:"visibleProjection"`
			MetadataOnly      bool   `json:"metadataOnly"`
			CursorRadius      int    `json:"cursorRadius"`
		}
		if err := json.Unmarshal(rawPayload, &req); err != nil || req.SessionID == "" {
			return nil, errors.New("sessionId is required")
		}
		w.mu.Lock()
		sess := w.sessionsByHandle[req.SessionID]
		var tombstone *vtSnapshotPayload
		if sess == nil && w.exitedSnaps != nil {
			now := time.Now()
			w.pruneExitedSnapsLocked(now)
			if entry, ok := w.exitedSnaps[req.SessionID]; ok {
				cp := entry.snap
				tombstone = &cp
			}
		}
		w.mu.Unlock()
		if sess == nil {
			if tombstone != nil {
				return map[string]any{"snapshot": *tombstone}, nil
			}
			return nil, errors.New("terminal session not found")
		}
		if req.MetadataOnly {
			meta := sess.vt.meta()
			return map[string]any{"snapshot": vtSnapshotPayload{
				OutputSequence: meta.OutputSequence,
				Modes:          vtModes{AlternateScreen: meta.AltScreen},
			}}, nil
		}
		rows := req.ScrollbackRows
		if rows <= 0 && !req.VisibleProjection {
			rows = 2000
		}
		snap := sess.vt.snapshotWithCursor(rows, req.VisibleProjection, req.CursorRadius)
		return map[string]any{"snapshot": snap}, nil

	case "shutdownIfIdle":
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, s := range w.sessionsByHandle {
			s.mu.Lock()
			alive := s.alive
			s.mu.Unlock()
			if alive {
				return map[string]any{"retiring": false}, nil
			}
		}
		w.retiring = true
		return map[string]any{"retiring": true}, nil

	default:
		return nil, fmt.Errorf("unsupported PTY method %q", method)
	}
}

func (w *daemonWorker) rememberExitLocked(sess *workerSession, now time.Time, cause ExitCause) {
	w.pruneExitedSnapsLocked(now)
	if w.exitedSnaps == nil {
		w.exitedSnaps = make(map[string]exitedSnapshotEntry)
	}
	snap := sess.vt.snapshot(2000, false)
	snap.Exit = &cause
	w.exitedSnaps[sess.sessionID] = exitedSnapshotEntry{snap: snap, expiresAt: now.Add(exitedSnapshotTTL)}
}

func (w *daemonWorker) killFenced(ctx context.Context, sessionID, incarnationID string, requireProtection bool) (KillResult, error) {
	w.mu.Lock()
	sess := w.sessionsByHandle[sessionID]
	if sess == nil {
		w.mu.Unlock()
		return KillResult{Outcome: "already_gone"}, nil
	}
	if sess.incarnationID != incarnationID {
		w.mu.Unlock()
		return KillResult{Outcome: "skipped", Reason: "incarnation_mismatch"}, nil
	}
	// Stream connections receive every PTY's events, and this worker has no
	// authoritative per-terminal viewer or agent-owner inventory.
	if requireProtection {
		w.mu.Unlock()
		return KillResult{Outcome: "skipped", Reason: "unsupported"}, nil
	}
	sess.mu.Lock()
	spawned := sess.spawned
	sess.mu.Unlock()
	if !spawned {
		w.mu.Unlock()
		return KillResult{Outcome: "skipped", Reason: "spawn_pending"}, nil
	}
	if sess.exited == nil {
		sess.exited = make(chan struct{})
	}
	exited := sess.exited
	w.closeResume(sess)
	w.mu.Unlock()

	// The bridge acknowledges disposal before the native child has exited.
	// Keep the worker inventory intact until the exit event; even bridge
	// Inspect reports absent as soon as disposal removes its native handle.
	dispCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := w.bridge.Dispose(dispCtx, sess.ptyID); err != nil {
		w.mu.Lock()
		if sess.exited == exited && w.sessionsByPtyID[sess.ptyID] == sess {
			sess.exited = nil
		}
		w.mu.Unlock()
		return KillResult{}, fmt.Errorf("dispose PTY session: %w", err)
	}
	select {
	case <-exited:
		return KillResult{Outcome: "killed"}, nil
	case <-w.bridge.Done():
		return KillResult{}, errors.New("PTY bridge closed before confirming exit")
	case <-dispCtx.Done():
		return KillResult{}, fmt.Errorf("confirm PTY exit: %w", dispCtx.Err())
	}
}

func hasEnvKeyCaseInsensitive(pairs [][2]string, key string) bool {
	for _, kv := range pairs {
		if strings.EqualFold(kv[0], key) {
			return true
		}
	}
	return false
}

func resolveShellCommand(req CreateRequest) (string, []string) {
	shell := strings.TrimSpace(req.ShellOverride)
	if runtime.GOOS == "windows" {
		if req.TerminalWindowsWSLDistro != "" && (shell == "" || orcad.IsWSLShellName(shell)) {
			if wslPath, err := exec.LookPath("wsl.exe"); err == nil {
				args := []string{"-d", req.TerminalWindowsWSLDistro}
				if req.Command != "" {
					args = append(args, "--", "sh", "-lc", req.Command)
				}
				return wslPath, args
			}
		}
		if canon, ok := orcad.CanonicalizeWindowsShellOverride(shell); ok {
			shell = canon
		}
		switch {
		case shell == "":
			if p := orcad.ResolveWindowsPowerShellLaunch(
				orcad.WindowsShellPowerShell,
				req.TerminalWindowsPowerShellImplementation,
				orcad.ResolvePwshPath(),
				orcad.ResolveWindowsPowerShellPath(),
			); p != "" {
				shell = p
			} else if p := orcad.ResolveWindowsCmdPath(); p != "" {
				shell = p
			} else {
				shell = "cmd.exe"
			}
		case orcad.IsWindowsGitBashShell(shell) || strings.EqualFold(shell, "bash.exe") || strings.EqualFold(shell, "bash"):
			if gb := orcad.ResolveGitBashPath(); gb != "" {
				shell = gb
			} else if p := orcad.ResolveWindowsPowerShellLaunch(
				orcad.WindowsShellPowerShell,
				req.TerminalWindowsPowerShellImplementation,
				orcad.ResolvePwshPath(),
				orcad.ResolveWindowsPowerShellPath(),
			); p != "" {
				shell = p
			} else {
				shell = "powershell.exe"
			}
		case strings.EqualFold(shell, orcad.WindowsShellPowerShell):
			if p := orcad.ResolveWindowsPowerShellLaunch(
				orcad.WindowsShellPowerShell,
				req.TerminalWindowsPowerShellImplementation,
				orcad.ResolvePwshPath(),
				orcad.ResolveWindowsPowerShellPath(),
			); p != "" {
				shell = p
			}
		case strings.EqualFold(shell, orcad.WindowsShellPwsh):
			if p := orcad.ResolveWindowsPowerShellLaunch(
				orcad.WindowsShellPwsh,
				orcad.WindowsShellPwsh,
				orcad.ResolvePwshPath(),
				orcad.ResolveWindowsPowerShellPath(),
			); p != "" {
				shell = p
			}
		case strings.EqualFold(shell, orcad.WindowsShellCmd):
			if p := orcad.ResolveWindowsCmdPath(); p != "" {
				shell = p
			}
		case orcad.IsWSLShellName(shell):
			if wslPath, err := exec.LookPath("wsl.exe"); err == nil {
				shell = wslPath
			}
		}
		if len(req.TerminalShellArgs) > 0 {
			return shell, req.TerminalShellArgs
		}
		base := strings.ToLower(filepath.Base(shell))
		if orcad.IsGitForWindowsBashPath(shell) || base == "bash.exe" || base == "bash" {
			if req.Command != "" {
				return shell, []string{"-lc", req.Command}
			}
			return shell, []string{"--login", "-i"}
		}
		if base == "wsl.exe" || base == "wsl" {
			var args []string
			if req.TerminalWindowsWSLDistro != "" {
				args = append(args, "-d", req.TerminalWindowsWSLDistro)
			}
			if req.Command != "" {
				args = append(args, "--", "sh", "-lc", req.Command)
			}
			return shell, args
		}
		if strings.Contains(base, "pwsh") || strings.Contains(base, "powershell") {
			if req.Command != "" {
				return shell, []string{"-NoLogo", "-Command", req.Command}
			}
			return shell, []string{"-NoLogo"}
		}
		if strings.Contains(base, "cmd") {
			if req.Command != "" {
				return shell, []string{"/C", req.Command}
			}
			return shell, []string{"/K", "chcp 65001 > nul"}
		}
		return shell, nil
	}

	if shell == "" {
		shell = strings.TrimSpace(os.Getenv("SHELL"))
	}
	if shell == "" {
		for _, cand := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				shell = cand
				break
			}
		}
		if shell == "" {
			shell = "/bin/sh"
		}
	}
	if len(req.TerminalShellArgs) > 0 {
		return shell, req.TerminalShellArgs
	}
	if req.Command != "" {
		return shell, []string{"-lc", req.Command}
	}
	return shell, []string{"-l"}
}

func buildBridgeEnvPairs(extra map[string]string, toDelete []string) [][2]string {
	merged := make(map[string]string, 64)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" && !strings.EqualFold(k, resumeTokenEnv) {
			merged[k] = v
		}
	}
	for _, del := range toDelete {
		if runtime.GOOS == "windows" {
			for existing := range merged {
				if strings.EqualFold(existing, del) {
					delete(merged, existing)
				}
			}
		} else {
			delete(merged, del)
		}
	}
	for k, v := range extra {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.EqualFold(k, resumeTokenEnv) {
			continue
		}
		if runtime.GOOS == "windows" {
			for existing := range merged {
				if existing != k && strings.EqualFold(existing, k) {
					delete(merged, existing)
				}
			}
		}
		merged[k] = v
	}
	if merged["TERM"] == "" {
		merged["TERM"] = "xterm-256color"
	}
	if merged["COLORTERM"] == "" {
		merged["COLORTERM"] = "truecolor"
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([][2]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, [2]string{k, merged[k]})
	}
	return pairs
}
