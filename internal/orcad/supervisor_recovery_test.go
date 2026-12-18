package orcad

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRuntimeUpdateGateCancellationAndRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSupervisor(SupervisorOptions{})
		updateCtx, release, err := s.BeginRuntimeUpdate(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		inside, err := s.acquireStartGate(updateCtx)
		if err != nil {
			t.Fatal(err)
		}
		cancelCtx, cancel := context.WithCancel(updateCtx)
		blocked := make(chan error, 1)
		go func() {
			unlock, err := s.acquireStartGate(cancelCtx)
			if err == nil {
				unlock()
			}
			blocked <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-blocked; !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting update start = %v, want canceled", err)
		}
		inside()
		competing := make(chan func(), 1)
		go func() {
			_, unlock, err := s.BeginRuntimeUpdate(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			competing <- unlock
		}()
		synctest.Wait()
		select {
		case <-competing:
			t.Fatal("competing update acquired reserved gate")
		default:
		}
		release()
		release()
		unlockCompeting := <-competing
		oldCtx, cancelOld := context.WithCancel(updateCtx)
		oldStart := make(chan error, 1)
		go func() {
			unlock, err := s.acquireStartGate(oldCtx)
			if err == nil {
				unlock()
			}
			oldStart <- err
		}()
		synctest.Wait()
		select {
		case err := <-oldStart:
			t.Fatalf("released context bypassed competing update: %v", err)
		default:
		}
		cancelOld()
		if err := <-oldStart; !errors.Is(err, context.Canceled) {
			t.Fatalf("released context start = %v, want canceled", err)
		}
		unlockCompeting()
	})
}

func TestConsumeStopRequestTargetsIncarnation(t *testing.T) {
	root := t.TempDir()
	started, ok := ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("cannot read process identity")
	}
	target := &RuntimeMetadata{PID: os.Getpid(), StartedAt: started, RuntimeID: "first"}
	other := &RuntimeMetadata{PID: os.Getpid(), StartedAt: started, RuntimeID: "second"}
	if _, err := writeTargetedStopRequest(root, target); err != nil {
		t.Fatal(err)
	}
	if _, err := writeTargetedStopRequest(root, other); !errors.Is(err, os.ErrExist) {
		t.Fatalf("competing request overwrote incumbent request: %v", err)
	}
	if ConsumeStopRequest(root, other) {
		t.Fatal("consumed request intended for another runtime")
	}
	if !ConsumeStopRequest(root, target) || ConsumeStopRequest(root, target) {
		t.Fatal("matching request was not consumed exactly once")
	}
	stale := *target
	stale.StartedAt -= 60_000
	if _, err := writeTargetedStopRequest(root, &stale); err != nil {
		t.Fatal(err)
	}
	if ConsumeStopRequest(root, target) {
		t.Fatal("consumed stale process request")
	}
	if _, err := os.Stat(StopRequestPath(root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale request not removed: %v", err)
	}
	if err := os.WriteFile(StopRequestPath(root), []byte("stop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !ConsumeStopRequest(root, target) {
		t.Fatal("legacy stop request was not consumed")
	}
	if err := os.WriteFile(StopRequestPath(root), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !ConsumeStopRequest(root, target) {
		t.Fatal("empty legacy stop request was not consumed")
	}
	if err := os.WriteFile(StopRequestPath(root), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquireOrcadInstanceLock(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ConsumeStopRequest(root, target) {
		t.Fatal("fresh lock retained a stale legacy stop request")
	}
}

func TestForceStopRuntimeIdentityAndPreservesChild(t *testing.T) {
	profile, ready := t.TempDir(), filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperStubbornOrcaBlockerProcess$")
	cmd.Env = append(os.Environ(), "GORCA_TEST_STUBBORN_MODE=parent", "GORCA_TEST_STUBBORN_PROFILE="+profile, "GORCA_TEST_STUBBORN_READY="+ready)
	HideConsoleWindow(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(ready); err == nil {
			childPID, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if childPID > 1 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if childPID <= 1 {
		t.Fatal("fixture child did not start")
	}
	child, err := os.FindProcess(childPID)
	if err != nil {
		t.Fatal(err)
	}
	childStarted, ok := ProcessStartTimeMS(childPID)
	if !ok {
		t.Fatal("cannot read child identity")
	}
	t.Cleanup(func() {
		if isExactLiveRuntime(childPID, childStarted) {
			_ = child.Kill()
		}
	})
	started, ok := ProcessStartTimeMS(cmd.Process.Pid)
	if !ok {
		t.Fatal("cannot read runtime identity")
	}
	meta := &RuntimeMetadata{PID: cmd.Process.Pid, StartedAt: started, RuntimeID: "incumbent"}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateFileAtomic(RuntimeMetadataPath(profile), raw); err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor(SupervisorOptions{UserDataDir: profile, Probe: func(context.Context, *RuntimeMetadata) error {
		return errors.New("unresponsive")
	}})
	waitCtx, cancelWait := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelWait()
	if _, err := s.Start(waitCtx); !errors.Is(err, ErrRuntimeExitUnconfirmed) {
		t.Fatalf("unresponsive profile owner did not prevent duplicate startup: %v", err)
	}
	if err := s.ForceStopRuntime(t.Context(), meta); err == nil {
		t.Fatal("force trusted uncorroborated metadata without a profile lock or known process")
	}
	s.info = &RuntimeInfo{UserDataDir: profile, PID: meta.PID, Metadata: meta}
	// Cancellation before ownership must still request a stop if this same
	// process publishes its profile later.
	if err := os.Remove(RuntimeMetadataPath(profile)); err != nil {
		t.Fatal(err)
	}
	go s.stopCanceledCompanionWhenOwned(profile, "", &companionProcess{
		pid: meta.PID, startedAt: meta.StartedAt, exit: exited,
	})
	if err := WritePrivateFileAtomic(RuntimeMetadataPath(profile), raw); err != nil {
		t.Fatal(err)
	}
	requestDeadline := time.Now().Add(2 * time.Second)
	for !ConsumeStopRequest(profile, meta) {
		if time.Now().After(requestDeadline) {
			t.Fatal("late runtime did not receive a targeted stop request")
		}
		time.Sleep(20 * time.Millisecond)
	}
	wrong := *meta
	wrong.RuntimeID = "replacement"
	if err := s.ForceStopRuntime(t.Context(), &wrong); err == nil {
		t.Fatal("accepted mismatched runtime identity")
	}
	wrong = *meta
	wrong.StartedAt -= 60_000
	if err := s.ForceStopRuntime(t.Context(), &wrong); err == nil {
		t.Fatal("accepted mismatched process incarnation")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.ForceStopRuntime(canceled, meta); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled force stop = %v", err)
	}
	if err := CompleteManagedStop(canceled, profile, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled managed stop = %v", err)
	}
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 50*time.Millisecond)
	if err := CompleteManagedStop(waitCtx, profile, time.Second); !errors.Is(err, context.DeadlineExceeded) {
		stopWaiting()
		t.Fatalf("managed stop timeout = %v", err)
	}
	stopWaiting()
	if !IsSameLiveProcess(meta.PID, meta.StartedAt) {
		t.Fatal("identity mismatch or cancellation killed runtime")
	}
	// A runtime can remove both files during shutdown before its process exits.
	if err := os.Remove(RuntimeMetadataPath(profile)); err != nil {
		t.Fatal(err)
	}
	short, cancelShort := context.WithTimeout(t.Context(), 80*time.Millisecond)
	if err := s.ForceStopRuntime(short, meta); !errors.Is(err, context.DeadlineExceeded) {
		cancelShort()
		t.Fatalf("cached identity with missing metadata = %v", err)
	}
	cancelShort()
	replacement, err := json.Marshal(&RuntimeMetadata{PID: childPID, StartedAt: childStarted, RuntimeID: "replacement"})
	if err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateFileAtomic(RuntimeMetadataPath(profile), replacement); err != nil {
		t.Fatal(err)
	}
	ctx, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	if err := s.ForceStopRuntime(ctx, meta); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("runtime remained alive after force stop")
	}
	if !IsSameLiveProcess(childPID, childStarted) {
		t.Fatal("force stop killed the detached terminal child")
	}
	// A process we started but lost before readiness has no runtime ID.
	// Unknown caller-supplied tuples must not authorize a signal.
	unpublished := &RuntimeMetadata{PID: childPID, StartedAt: childStarted}
	if err := s.ForceStopRuntime(ctx, unpublished); err == nil {
		t.Fatal("force accepted an unverified launch")
	}
	if err := os.Remove(RuntimeMetadataPath(profile)); err != nil {
		t.Fatal(err)
	}
	s.pending = unpublished
	if err := s.ForceStopRuntime(ctx, s.UnconfirmedRuntime()); err != nil {
		t.Fatalf("could not recover the pre-readiness launch: %v", err)
	}
	if s.UnconfirmedRuntime() != nil || IsSameLiveProcess(childPID, childStarted) {
		t.Fatal("canceled launch still present after force stop")
	}
}
