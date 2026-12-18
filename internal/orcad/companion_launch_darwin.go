//go:build darwin

package orcad

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// launchCompanion starts orcad as its own launchd job on macOS.
//
// A child process, even in its own session, stays one of the app's
// subordinate processes. When the app quits (for example while an update
// swaps the bundle) loginwindow can terminate those subordinates, which takes
// Orcad and every terminal down with it. A launchd job is not owned by the
// app. Without a GUI launchd domain (SSH, CI) orcad falls back to a detached
// child.
func launchCompanion(cmd *exec.Cmd, stateDir, logPath string, logf func(string, ...any)) (*companionProcess, error) {
	if os.Getenv("GORCA_ORCAD_LAUNCHD") == "0" {
		return startChildCompanion(cmd)
	}
	p, err := launchdCompanion(cmd, stateDir, logPath)
	if err == nil {
		return p, nil
	}
	if errors.Is(err, ErrRuntimeExitUnconfirmed) {
		return nil, err
	}
	if logf != nil {
		logf("orcad: launchd start unavailable, starting a detached child: %v", err)
	}
	return startChildCompanion(cmd)
}

var (
	launchdPIDRe  = regexp.MustCompile(`(?m)^\s*pid = (\d+)\s*$`)
	launchdExitRe = regexp.MustCompile(`(?m)^\s*last exit code = (-?\d+)`)
)

func launchdCompanion(cmd *exec.Cmd, stateDir, logPath string) (*companionProcess, error) {
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if err := exec.Command("launchctl", "print", domain).Run(); err != nil {
		return nil, fmt.Errorf("no launchd GUI domain: %w", err)
	}
	nonce := make([]byte, 6)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(stateDir))
	label := fmt.Sprintf("dev.gorca.orcad.%s.%s", hex.EncodeToString(digest[:6]), hex.EncodeToString(nonce))
	plistPath := filepath.Join(stateDir, "orcad-"+hex.EncodeToString(nonce)+".plist")
	if err := WritePrivateFileAtomic(plistPath, launchdPlist(label, cmd, logPath)); err != nil {
		return nil, err
	}
	// launchd keeps the job definition in memory once it is loaded.
	defer os.Remove(plistPath)
	target := domain + "/" + label
	if out, err := exec.Command("launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil {
		// A failed bootstrap may still have registered the uniquely named job.
		if exec.Command("launchctl", "print", target).Run() == nil {
			if cleanupErr := exec.Command("launchctl", "bootout", target).Run(); cleanupErr != nil {
				return nil, fmt.Errorf("%w: launchd bootstrap cleanup: %v", ErrRuntimeExitUnconfirmed, cleanupErr)
			}
		}
		return nil, fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, _ := exec.Command("launchctl", "print", target).Output()
		if m := launchdPIDRe.FindSubmatch(out); m != nil {
			pid, _ := strconv.Atoi(string(m[1]))
			proc, err := os.FindProcess(pid)
			if err != nil {
				if cleanupErr := exec.Command("launchctl", "bootout", target).Run(); cleanupErr != nil {
					return nil, fmt.Errorf("%w: launchd job cleanup: %v", ErrRuntimeExitUnconfirmed, cleanupErr)
				}
				return nil, err
			}
			startedAt, _ := ProcessStartTimeMS(pid)
			return &companionProcess{pid: pid, startedAt: startedAt, exit: watchLaunchdExit(pid, startedAt, target), proc: proc}, nil
		}
		if m := launchdExitRe.FindSubmatch(out); m != nil {
			// The job ran and exited before its PID could be observed.
			code, _ := strconv.Atoi(string(m[1]))
			exit := make(chan error, 1)
			exit <- exitResult(code)
			_ = exec.Command("launchctl", "bootout", target).Run()
			return &companionProcess{exit: exit}, nil
		}
		if time.Now().After(deadline) {
			if err := exec.Command("launchctl", "bootout", target).Run(); err != nil {
				return nil, fmt.Errorf("%w: launchd job cleanup: %v", ErrRuntimeExitUnconfirmed, err)
			}
			return nil, errors.New("launchd did not start orcad")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func exitResult(code int) error {
	if code == 0 {
		return nil
	}
	return &companionExitError{code: code}
}

// watchLaunchdExit reports the job's exit; orcad is launchd's child, not ours.
func watchLaunchdExit(pid int, startedAt int64, target string) <-chan error {
	exit := make(chan error, 1)
	go func() {
		for {
			if startedAt > 0 {
				if !IsSameLiveProcess(pid, startedAt) {
					break
				}
			} else if err := unix.Kill(pid, 0); err != nil && !errors.Is(err, unix.EPERM) {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(ctx, "launchctl", "print", target).Output()
		code := 0
		if m := launchdExitRe.FindSubmatch(out); m != nil {
			code, _ = strconv.Atoi(string(m[1]))
		}
		_ = exec.CommandContext(ctx, "launchctl", "bootout", target).Run()
		exit <- exitResult(code)
	}()
	return exit
}

func launchdPlist(label string, cmd *exec.Cmd, logPath string) []byte {
	var b bytes.Buffer
	str := func(s string) {
		b.WriteString("<string>")
		_ = xml.EscapeText(&b, []byte(s))
		b.WriteString("</string>")
	}
	key := func(s string) { b.WriteString("<key>" + s + "</key>") }
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>`)
	key("Label")
	str(label)
	key("ProgramArguments")
	b.WriteString("<array>")
	str(cmd.Path)
	for _, arg := range cmd.Args[1:] {
		str(arg)
	}
	b.WriteString("</array>")
	key("EnvironmentVariables")
	b.WriteString("<dict>")
	for _, kv := range cmd.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			key(xmlEscape(k))
			str(v)
		}
	}
	b.WriteString("</dict>")
	if cmd.Dir != "" {
		key("WorkingDirectory")
		str(cmd.Dir)
	}
	key("StandardOutPath")
	str(logPath)
	key("StandardErrorPath")
	str(logPath)
	key("RunAtLoad")
	b.WriteString("<true/>")
	key("KeepAlive")
	b.WriteString("<false/>")
	// Orcad's PTY host must outlive any Orcad restart.
	key("AbandonProcessGroup")
	b.WriteString("<true/>")
	key("ProcessType")
	str("Interactive")
	b.WriteString("</dict></plist>\n")
	return b.Bytes()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// companionExitError reports the exit code of an orcad that is not our child.
type companionExitError struct{ code int }

func (e *companionExitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }
func (e *companionExitError) ExitCode() int { return e.code }
