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
	if c.control == nil || c.stream == nil || expected.PID <= 0 || expected.LaunchNonce == "" {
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
		return orcad.IsSameLiveProcess(rec.PID, startedInt), false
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
