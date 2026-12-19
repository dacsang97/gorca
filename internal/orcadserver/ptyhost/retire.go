// Package ptyhost speaks the control protocol shared by Orca's PTY daemons (v63..v68).
package ptyhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	protocolVersion   = 68
	controlLineLimit  = 16 * 1024
	retirementTimeout = 5 * time.Second
)

// Identity identifies one daemon instance rather than a reusable PID.
// Note: Node's daemon-entry.js serializes startedAtMs as a float64 (`Date.now() - process.uptime() * 1000`),
// while Rust orca-terminal-host serializes an integer ms timestamp. Using float64 decodes both cleanly.
type Identity struct {
	PID             int     `json:"pid"`
	StartedAtMS     float64 `json:"startedAtMs"`
	LaunchNonce     string  `json:"launchNonce"`
	EntryPath       string  `json:"entryPath,omitempty"`
	AppVersion      string  `json:"appVersion,omitempty"`
	SpawnerExecPath string  `json:"spawnerExecPath,omitempty"`
	WorkerModTimeNS int64   `json:"workerModTimeNs,omitempty"`
}

// SameInstance compares the immutable instance tuple (PID, StartedAtMS, LaunchNonce),
// ignoring optional metadata fields that may differ between PID files and hello replies.
func (id Identity) SameInstance(other Identity) bool {
	if id.PID <= 0 || other.PID <= 0 || id.PID != other.PID {
		return false
	}
	if id.LaunchNonce == "" || id.LaunchNonce != other.LaunchNonce {
		return false
	}
	if id.StartedAtMS > 0 && other.StartedAtMS > 0 {
		return math.Abs(id.StartedAtMS-other.StartedAtMS) < 1.0
	}
	return id.StartedAtMS == 0 && other.StartedAtMS == 0
}

// RetirementOutcome classifies the 3-path PTY daemon retirement contract (Red Team #6).
type RetirementOutcome string

const (
	RetirementAlreadyExited RetirementOutcome = "already_exited"
	RetirementRetiredIdle   RetirementOutcome = "retired_idle"
	RetirementDeferredBusy  RetirementOutcome = "deferred_busy"
)

// RetireIdle asks an already authenticated paired client to atomically retire
// only when it has no live PTYs. Requiring Client (rather than a raw control
// socket) preserves the host's control+stream attachment invariant.
func RetireIdle(ctx context.Context, client *Client, expected Identity) (bool, error) {
	if client == nil {
		return false, errors.New("PTY retirement requires an authenticated paired client")
	}
	return client.RetireIdle(ctx, expected)
}

func (c *Client) RetireIdle(ctx context.Context, expected Identity) (bool, error) {
	if c.managed != nil {
		if err := c.managed.acquire(ctx); err != nil {
			return false, err
		}
		defer c.managed.release()
		current := c.managed.current.Load()
		if current == nil {
			return false, nil
		}
		return c.managed.retire(ctx, current, expected)
	}
	c.control.mu.Lock()
	hasControl := c.control.conn != nil || c.endpoint != ""
	c.control.mu.Unlock()
	if !hasControl || c.stream == nil || expected.PID <= 0 || expected.LaunchNonce == "" {
		return false, errors.New("PTY retirement requires an authenticated paired client and endpoint identity")
	}
	if !c.identity.SameInstance(expected) {
		return false, errors.New("PTY endpoint did not authenticate as the expected daemon")
	}
	ctx, cancel := context.WithTimeout(ctx, retirementTimeout)
	defer cancel()
	var reply struct {
		Retiring *bool `json:"retiring"`
	}
	if err := c.Call(ctx, "shutdownIfIdle", struct{}{}, &reply); err != nil {
		return false, err
	}
	if reply.Retiring == nil {
		return false, errors.New("PTY daemon did not confirm its retirement decision")
	}
	return *reply.Retiring, nil
}

// CoordinateDaemonRetirement handles wire v63..v67 daemons fail-closed:
//   - Inspects BOTH the `.pid` file (supporting JSON Identity, `startedAtMs: null`, and legacy bare integer PID)
//     AND the Unix socket / Named Pipe endpoint (even when `.pid` is ENOENT!).
//   - Fails closed on EACCES/EPERM process or file errors rather than misclassifying a live daemon as exited.
//   - Separates: (1) already-quit daemons, (2) live idle daemons retired via paired control+stream followed by
//     verified process AND endpoint exit, and (3) busy daemons with active shells.
func CoordinateDaemonRetirement(ctx context.Context, wireVersion int, endpoint, tokenPath, pidPath string) (RetirementOutcome, error) {
	if wireVersion <= 0 {
		wireVersion = protocolVersion
	}

	var pidRec Identity
	pidAlive := false
	var startedInt int64

	pidRaw, err := os.ReadFile(pidPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read PTY daemon PID file: %w", err)
		}
	} else {
		parsed, pErr := parseDaemonPidRecord(pidRaw)
		if pErr != nil {
			return "", pErr
		}
		pidRec = parsed
		alive, unverifiable := orcad.ProbeProcessAlive(pidRec.PID)
		if unverifiable {
			return "", fmt.Errorf("cannot verify source PTY daemon PID %d state (permission denied)", pidRec.PID)
		}
		if alive {
			if pidRec.StartedAtMS > 0 {
				startedInt = int64(math.Round(pidRec.StartedAtMS))
				pidAlive = orcad.IsSameLiveProcess(pidRec.PID, startedInt)
			} else {
				pidAlive = true
			}
		}
	}

	epExists, epErr := daemonEndpointPresent(endpoint)
	if epErr != nil {
		return "", epErr
	}
	if !pidAlive && !epExists {
		return RetirementAlreadyExited, nil
	}

	token, tokErr := readHostToken(tokenPath)
	if tokErr != nil {
		stillAlive, unv := checkPidRecordStillAlive(pidRec, startedInt)
		if unv {
			return "", fmt.Errorf("cannot verify source PTY daemon PID %d after token error: %w", pidRec.PID, tokErr)
		}
		if !stillAlive && !daemonEndpointListening(ctx, endpoint) {
			return RetirementAlreadyExited, nil
		}
		return "", tokErr
	}

	var peer orcad.PeerExpectation
	if pidAlive && pidRec.PID > 0 && startedInt > 0 {
		peer = orcad.PeerExpectation{PID: pidRec.PID, StartedAtMS: startedInt}
	}

	client, dialErr := DialOptions(ctx, endpoint, token, wireVersion, "", peer)
	if dialErr != nil {
		stillAlive, unv := checkPidRecordStillAlive(pidRec, startedInt)
		if unv {
			return "", dialErr
		}
		if !stillAlive && isDeadDaemonEndpointError(dialErr) {
			return RetirementAlreadyExited, nil
		}
		return "", dialErr
	}

	expected := client.Identity()
	if pidAlive && pidRec.PID > 0 && pidRec.LaunchNonce != "" && pidRec.StartedAtMS > 0 {
		expected = pidRec
	}
	retiring, retireErr := client.RetireIdle(ctx, expected)
	_ = client.Close()
	if retireErr != nil {
		return "", retireErr
	}
	if !retiring {
		return RetirementDeferredBusy, nil
	}

	// Wait until BOTH the retiring daemon process AND its socket/pipe endpoint have terminated!
	targetStarted := int64(math.Round(expected.StartedAtMS))
	waitDeadline := time.Now().Add(retirementTimeout)
	for time.Now().Before(waitDeadline) {
		procAlive, unv := checkPidRecordStillAlive(expected, targetStarted)
		epListening := daemonEndpointListening(ctx, endpoint)
		if !unv && !procAlive && !epListening {
			return RetirementRetiredIdle, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	procAlive, unv := checkPidRecordStillAlive(expected, targetStarted)
	if !unv && !procAlive && !daemonEndpointListening(ctx, endpoint) {
		return RetirementRetiredIdle, nil
	}
	return "", errors.New("PTY daemon acknowledged shutdownIfIdle but did not exit before timeout")
}

// ForceRetireDaemon retires a source PTY daemon even when it still owns active terminal sessions:
//   - First attempts clean idle retirement (`CoordinateDaemonRetirement`).
//   - If busy, connects over the authenticated control socket, disposes active sessions, and retries `RetireIdle`.
//   - If still running (or legacy/unresponsive), terminates the verified daemon PID + helper tree and waits for exit.
func ForceRetireDaemon(ctx context.Context, wireVersion int, endpoint, tokenPath, pidPath string) (RetirementOutcome, error) {
	if wireVersion <= 0 {
		wireVersion = protocolVersion
	}
	outcome, err := CoordinateDaemonRetirement(ctx, wireVersion, endpoint, tokenPath, pidPath)
	if err == nil && (outcome == RetirementAlreadyExited || outcome == RetirementRetiredIdle) {
		return outcome, nil
	}

	var target Identity
	var targetStarted int64
	if pidRaw, readErr := os.ReadFile(pidPath); readErr == nil {
		if parsed, pErr := parseDaemonPidRecord(pidRaw); pErr == nil && parsed.PID > 0 {
			target = parsed
			if parsed.StartedAtMS > 0 {
				targetStarted = int64(math.Round(parsed.StartedAtMS))
			} else if ms, ok := orcad.ProcessStartTimeMS(parsed.PID); ok && ms > 0 {
				targetStarted = ms
				target.StartedAtMS = float64(ms)
			}
		}
	}

	if wireVersion >= 63 {
		if token, tokErr := readHostToken(tokenPath); tokErr == nil {
			var peer orcad.PeerExpectation
			if target.PID > 0 && targetStarted > 0 {
				peer = orcad.PeerExpectation{PID: target.PID, StartedAtMS: targetStarted}
			}
			if client, dialErr := DialOptions(ctx, endpoint, token, wireVersion, "", peer); dialErr == nil {
				ident := client.Identity()
				if target.PID <= 0 && ident.PID > 0 {
					target = ident
					if ident.StartedAtMS > 0 {
						targetStarted = int64(math.Round(ident.StartedAtMS))
					} else if ms, ok := orcad.ProcessStartTimeMS(ident.PID); ok && ms > 0 {
						targetStarted = ms
					}
				}
				var list ListResult
				if client.Call(ctx, "listSessions", struct{}{}, &list) == nil {
					for _, sess := range list.Sessions {
						handle := sess.SessionID
						if handle == "" {
							handle = sess.TerminalHandle
						}
						if handle != "" {
							var killRes map[string]any
							_ = client.Call(ctx, "kill", map[string]any{"sessionId": handle}, &killRes)
						}
					}
				}
				retiring, rErr := client.RetireIdle(ctx, ident)
				_ = client.Close()
				if rErr == nil && retiring {
					waitDeadline := time.Now().Add(2 * time.Second)
					for time.Now().Before(waitDeadline) {
						procAlive, unv := checkPidRecordStillAlive(target, targetStarted)
						if !unv && !procAlive && !daemonEndpointListening(ctx, endpoint) {
							return RetirementRetiredIdle, nil
						}
						time.Sleep(30 * time.Millisecond)
					}
				}
			}
		}
	}

	if target.PID > 1 && targetStarted > 0 {
		_, _ = orcad.TerminateVerifiedProcessTree(ctx, []orcad.VerifiedProcess{{
			PID:         target.PID,
			StartedAtMS: targetStarted,
			Role:        "orca-terminal-host",
		}}, 800*time.Millisecond)
	}

	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		procAlive, unv := checkPidRecordStillAlive(target, targetStarted)
		if !unv && !procAlive && !daemonEndpointListening(ctx, endpoint) {
			_ = os.Remove(pidPath)
			_ = os.Remove(tokenPath)
			if runtime.GOOS != "windows" && endpoint != "" {
				_ = os.Remove(endpoint)
			}
			return RetirementRetiredIdle, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}

	procAlive, unv := checkPidRecordStillAlive(target, targetStarted)
	if !unv && !procAlive && !daemonEndpointListening(ctx, endpoint) {
		_ = os.Remove(pidPath)
		_ = os.Remove(tokenPath)
		if runtime.GOOS != "windows" && endpoint != "" {
			_ = os.Remove(endpoint)
		}
		return RetirementRetiredIdle, nil
	}
	if err != nil {
		return "", err
	}
	return RetirementDeferredBusy, errors.New("source PTY daemon remained active after forced retirement")
}

func parseDaemonPidRecord(raw []byte) (Identity, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return Identity{}, errors.New("empty PTY daemon PID record")
	}
	if strings.HasPrefix(trimmed, "{") {
		var rawDoc struct {
			PID         int      `json:"pid"`
			StartedAtMS *float64 `json:"startedAtMs"`
			LaunchNonce string   `json:"launchNonce"`
		}
		if err := json.Unmarshal([]byte(trimmed), &rawDoc); err != nil || rawDoc.PID <= 0 {
			return Identity{}, errors.New("unreadable PTY daemon PID record")
		}
		out := Identity{
			PID:         rawDoc.PID,
			LaunchNonce: rawDoc.LaunchNonce,
		}
		if rawDoc.StartedAtMS != nil && *rawDoc.StartedAtMS > 0 {
			out.StartedAtMS = *rawDoc.StartedAtMS
		}
		return out, nil
	}
	if barePID, err := strconv.Atoi(trimmed); err == nil && barePID > 0 {
		return Identity{PID: barePID}, nil
	}
	return Identity{}, errors.New("unreadable PTY daemon PID record")
}

func checkPidRecordStillAlive(rec Identity, startedInt int64) (alive bool, unverifiable bool) {
	if rec.PID <= 0 {
		return false, false
	}
	a, unv := orcad.ProbeProcessAlive(rec.PID)
	if unv {
		return true, true
	}
	if !a {
		return false, false
	}
	if startedInt > 0 {
		actual, ok := orcad.ProcessStartTimeMS(rec.PID)
		if !ok {
			return true, true
		}
		return orcad.StartTimesWithinTolerance(actual, startedInt), false
	}
	return true, false
}

func daemonEndpointPresent(endpoint string) (bool, error) {
	if strings.TrimSpace(endpoint) == "" {
		return false, nil
	}
	if runtime.GOOS == "windows" {
		_, err := os.Stat(endpoint)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			// On Windows, ERROR_PIPE_BUSY or access errors mean a Named Pipe server instance exists!
			return true, nil
		}
		return true, nil
	}
	_, err := os.Lstat(endpoint)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func daemonEndpointListening(ctx context.Context, endpoint string) bool {
	present, err := daemonEndpointPresent(endpoint)
	if err != nil {
		return true
	}
	if !present {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	dctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	conn, dErr := dialEndpoint(dctx, endpoint, orcad.PeerExpectation{})
	if dErr != nil {
		return !isDeadDaemonEndpointError(dErr)
	}
	_ = conn.Close()
	return true
}

func isDeadDaemonEndpointError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "connection refused") || strings.Contains(low, "no such file") || strings.Contains(low, "cannot find the file")
}

func readControlReply(reader *bufio.Scanner, target any) error {
	if !reader.Scan() {
		if err := reader.Err(); err != nil {
			return err
		}
		return errors.New("connection closed without a reply")
	}
	if err := json.Unmarshal(reader.Bytes(), target); err != nil {
		return errors.New("invalid daemon control reply")
	}
	return nil
}
