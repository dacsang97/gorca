package orcad

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHelperStubbornOrcaBlockerProcess(t *testing.T) {
	mode := os.Getenv("GORCA_TEST_STUBBORN_MODE")
	if mode == "" {
		return
	}
	// Ignore SIGTERM / SIGINT to simulate a tray-minimized Orca.exe / hung background process.
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGTERM, os.Interrupt)

	switch mode {
	case "parent":
		profileDir := os.Getenv("GORCA_TEST_STUBBORN_PROFILE")
		readyFile := os.Getenv("GORCA_TEST_STUBBORN_READY")
		lease, err := AcquireProfileStateRuntimeAdmission(profileDir)
		if err != nil {
			os.Exit(2)
		}
		defer lease.Release()

		childReady := readyFile + ".child"
		child := exec.Command(os.Args[0], "-test.run=^TestHelperStubbornOrcaBlockerProcess$")
		child.Env = append(os.Environ(),
			"GORCA_TEST_STUBBORN_MODE=child",
			"GORCA_TEST_STUBBORN_CHILD_READY="+childReady,
		)
		HideConsoleWindow(child)
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		deadline := time.Now().Add(5 * time.Second)
		var childPIDBytes []byte
		for time.Now().Before(deadline) {
			if raw, rErr := os.ReadFile(childReady); rErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
				childPIDBytes = raw
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if len(childPIDBytes) == 0 {
			_ = child.Process.Kill()
			os.Exit(4)
		}
		_ = os.WriteFile(readyFile, childPIDBytes, 0o600)
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "child":
		childReady := os.Getenv("GORCA_TEST_STUBBORN_CHILD_READY")
		_ = os.WriteFile(childReady, []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
}

func TestTerminateVerifiedProcessTreeCleansStubbornParentAndHelperChild(t *testing.T) {
	profileDir := t.TempDir()
	readyFile := filepath.Join(t.TempDir(), "ready.pid")

	parent := exec.Command(os.Args[0], "-test.run=^TestHelperStubbornOrcaBlockerProcess$")
	parent.Env = append(os.Environ(),
		"GORCA_TEST_STUBBORN_MODE=parent",
		"GORCA_TEST_STUBBORN_PROFILE="+profileDir,
		"GORCA_TEST_STUBBORN_READY="+readyFile,
	)
	HideConsoleWindow(parent)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	parentExited := make(chan error, 1)
	go func() { parentExited <- parent.Wait() }()
	t.Cleanup(func() {
		if parent.Process != nil {
			_ = parent.Process.Kill()
		}
	})

	var childPID int
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(readyFile); err == nil {
			if pid, pErr := strconv.Atoi(strings.TrimSpace(string(raw))); pErr == nil && pid > 1 {
				childPID = pid
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID <= 1 {
		t.Fatal("timed out waiting for stubborn parent + child helper fixture")
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(childPID); err == nil {
			_ = p.Kill()
		}
	})

	parentPID := parent.Process.Pid
	parentStartMS, ok1 := ProcessStartTimeMS(parentPID)
	childStartMS, ok2 := ProcessStartTimeMS(childPID)
	if !ok1 || !ok2 {
		t.Fatalf("expected live start timestamps for parent (%d, ok=%v) and child (%d, ok=%v)", parentPID, ok1, childPID, ok2)
	}

	roots := InspectVerifiedProfileProcesses(profileDir)
	if len(roots) == 0 {
		t.Fatalf("expected InspectVerifiedProfileProcesses to discover stubborn parent PID %d", parentPID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	stopped, err := TerminateVerifiedProcessTree(ctx, roots, 250*time.Millisecond)
	if err != nil {
		t.Fatalf("TerminateVerifiedProcessTree failed: %v", err)
	}
	if stopped < 2 {
		t.Fatalf("expected at least 2 stopped processes (parent + helper child), got %d", stopped)
	}

	select {
	case <-parentExited:
	case <-time.After(3 * time.Second):
		t.Fatal("parent process was not reaped after TerminateVerifiedProcessTree")
	}
	if IsSameLiveProcess(parentPID, parentStartMS) {
		t.Fatalf("stubborn parent PID %d remained alive", parentPID)
	}
	waitChild := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitChild) && IsSameLiveProcess(childPID, childStartMS) {
		time.Sleep(30 * time.Millisecond)
	}
	if IsSameLiveProcess(childPID, childStartMS) {
		t.Fatalf("stubborn helper child PID %d remained alive", childPID)
	}
}
