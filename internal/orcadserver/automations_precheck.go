package orcadserver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	precheckTailMaxBytes     = 16000
	precheckTailMaxCodeUnits = 4000
	precheckExitMargin       = 15 * time.Second
)

type tailRingBuffer struct {
	mu        sync.Mutex
	buf       []byte
	maxBytes  int
	truncated bool
}

func newTailRingBuffer(maxBytes int) *tailRingBuffer {
	return &tailRingBuffer{maxBytes: maxBytes}
}

func (b *tailRingBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n >= b.maxBytes {
		b.buf = append(b.buf[:0], p[n-b.maxBytes:]...)
		b.truncated = true
		return n, nil
	}
	if len(b.buf)+n > b.maxBytes {
		drop := len(b.buf) + n - b.maxBytes
		copy(b.buf, b.buf[drop:])
		b.buf = b.buf[:len(b.buf)-drop]
		b.truncated = true
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *tailRingBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	raw := append([]byte(nil), b.buf...)
	trunc := b.truncated
	b.mu.Unlock()

	// Advance past any leading continuation byte if ring wrap split a multi-byte UTF-8 sequence.
	for len(raw) > 0 && !utf8.RuneStart(raw[0]) {
		raw = raw[1:]
		trunc = true
	}
	s := strings.ToValidUTF8(string(raw), "\ufffd")
	if utf16CodeUnitLen(s) > precheckTailMaxCodeUnits {
		// Keep the TAIL 4,000 UTF-16 code units.
		s = sliceTailUTF16CodeUnits(s, precheckTailMaxCodeUnits)
		trunc = true
	}
	return s, trunc
}

func sliceTailUTF16CodeUnits(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	runes := []rune(s)
	units := 0
	start := len(runes)
	for start > 0 {
		r := runes[start-1]
		cost := 1
		if r > 0xFFFF {
			cost = 2
		}
		if units+cost > maxUnits {
			break
		}
		units += cost
		start--
	}
	return string(runes[start:])
}

func buildScrubbedNonInteractiveEnv(s *runtimeServer) []string {
	var instID, rtID, launcher, root string
	if s != nil {
		rtID = s.id
		launcher = s.cliLauncher
		root = s.root
		if id := s.currentIdentity(); id != nil {
			instID = id.InstallationID
		}
	}
	envMap, toDelete := BuildChildProcessEnv(ChildEnvParams{
		LauncherPath:   launcher,
		UserDataRoot:   root,
		InstallationID: instID,
		RuntimeID:      rtID,
		ExtraEnv: map[string]string{
			"CI":                  "1",
			"GIT_TERMINAL_PROMPT": "0",
			"GCM_INTERACTIVE":     "never",
			"SSH_BATCH_MODE":      "yes",
		},
	})

	deleteSet := make(map[string]bool, len(toDelete))
	for _, k := range toDelete {
		deleteSet[strings.ToUpper(k)] = true
	}

	merged := make(map[string]string, 64)
	origKey := make(map[string]string, 64)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		uk := strings.ToUpper(k)
		if deleteSet[uk] || isInheritedOrcaIdentityKey(k) {
			continue
		}
		merged[uk] = v
		origKey[uk] = k
	}
	for k, v := range envMap {
		uk := strings.ToUpper(k)
		merged[uk] = v
		if origKey[uk] == "" {
			origKey[uk] = k
		}
	}

	out := make([]string, 0, len(merged))
	for uk, v := range merged {
		out = append(out, origKey[uk]+"="+v)
	}
	return out
}

func nonInteractiveShellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		if ps, err := exec.LookPath("powershell.exe"); err == nil {
			return exec.CommandContext(ctx, ps, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", command)
		}
		return exec.CommandContext(ctx, "cmd.exe", "/D", "/S", "/C", command)
	}
	sh := strings.TrimSpace(os.Getenv("SHELL"))
	if sh == "" {
		sh = "/bin/sh"
	}
	if _, err := os.Stat(sh); err != nil {
		sh = "/bin/sh"
	}
	return exec.CommandContext(ctx, sh, "-lc", command)
}

// RunAutomationPrecheck executes `pc.Command` in `cwd` using a scrubbed non-interactive environment
// (`CI=1`, `GIT_TERMINAL_PROMPT=0`, `GCM_INTERACTIVE=never`), bounded `timeoutSeconds` (`[1, 600]`),
// process-group/tree termination on timeout/cancel, and `16KB`/`4000`-UTF16 tail capture.
func RunAutomationPrecheck(ctx context.Context, s *runtimeServer, pc AutomationPrecheck, cwd string) AutomationPrecheckResult {
	startedAt := time.Now().UnixMilli()
	timeoutSec := clampAutomationInt(pc.TimeoutSeconds, 1, MaxAutomationPrecheckTimeoutSecs)
	timeoutDur := time.Duration(timeoutSec) * time.Second

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Do not pass runCtx directly to CommandContext so we can terminate the entire process group/tree cleanly rather than only the leader PID.
	cmd := nonInteractiveShellCommand(context.Background(), pc.Command)
	cmd.Dir = cwd
	cmd.Env = buildScrubbedNonInteractiveEnv(s)
	stdinR, stdinW, pErr := os.Pipe()
	if pErr == nil {
		_ = stdinW.Close()
		cmd.Stdin = stdinR
		defer stdinR.Close()
	}

	stdoutBuf := newTailRingBuffer(precheckTailMaxBytes)
	stderrBuf := newTailRingBuffer(precheckTailMaxBytes)
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf
	configurePrecheckProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		completedAt := time.Now().UnixMilli()
		errStr := err.Error()
		return AutomationPrecheckResult{
			Command:     pc.Command,
			ExitCode:    nil,
			TimedOut:    false,
			DurationMS:  max(int64(0), completedAt-startedAt),
			Stdout:      "",
			Stderr:      "",
			Error:       &errStr,
			StartedAt:   startedAt,
			CompletedAt: completedAt,
		}
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	timedOut := false
	var waitErr error
	timer := time.NewTimer(timeoutDur)
	defer timer.Stop()

	select {
	case waitErr = <-waitCh:
	case <-timer.C:
		timedOut = true
		stopKill := terminatePrecheckProcessTree(cmd)
		select {
		case waitErr = <-waitCh:
		case <-time.After(precheckExitMargin):
		}
		stopKill()
	case <-runCtx.Done():
		stopKill := terminatePrecheckProcessTree(cmd)
		select {
		case waitErr = <-waitCh:
		case <-time.After(3 * time.Second):
		}
		stopKill()
	}

	completedAt := time.Now().UnixMilli()
	stdoutStr, stdoutTrunc := stdoutBuf.Snapshot()
	stderrStr, stderrTrunc := stderrBuf.Snapshot()

	var exitCode *int
	var errPtr *string
	if timedOut {
		msg := "Precheck command timed out"
		errPtr = &msg
	} else if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code := exitErr.ExitCode()
			exitCode = &code
		} else {
			msg := waitErr.Error()
			errPtr = &msg
		}
	} else {
		zero := 0
		exitCode = &zero
	}

	return AutomationPrecheckResult{
		Command:         pc.Command,
		ExitCode:        exitCode,
		TimedOut:        timedOut,
		DurationMS:      max(int64(0), completedAt-startedAt),
		Stdout:          stdoutStr,
		Stderr:          stderrStr,
		StdoutTruncated: stdoutTrunc,
		StderrTruncated: stderrTrunc,
		Error:           errPtr,
		StartedAt:       startedAt,
		CompletedAt:     completedAt,
	}
}
