package ptyhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestManagedWorkerAfterProtectedPIDReuse(t *testing.T) {
	// System is present even when OpenProcess denies access to its handle.
	const systemPID = 4
	started := snapshotStartTimeMS(systemPID)
	if started <= 0 {
		t.Fatal("missing System creation time")
	}
	if want, ok := orcad.ProcessStartTimeMS(os.Getpid()); !ok || snapshotStartTimeMS(os.Getpid()) != want {
		t.Fatal("snapshot and worker PID file use different clocks")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := makeShortPtyTestDir(t)
	publish := func(ms int64) {
		t.Helper()
		raw, err := json.Marshal(Identity{PID: systemPID, StartedAtMS: float64(ms), LaunchNonce: "previous-worker"})
		if err != nil {
			t.Fatal(err)
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(dir, "host.pid"), raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, ms := range []int64{0, started, started + 1} {
		publish(ms)
		if _, err := discoverWorker(ctx, dir); err == nil {
			t.Fatalf("allowed replacement with inconclusive start time %d", ms)
		}
	}
	publish(started - time.Hour.Milliseconds())
	endpoint, err := hostEndpoint(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, closePipe, err := bindWorkerListener(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, err = discoverWorker(ctx, dir)
	closePipe()
	if err == nil {
		t.Fatal("stale PID allowed replacement of an occupied pipe")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client, err := StartManagedWithWorkerExec(ctx, self, NativePTYBinarySentinel, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if retired, err := client.RetireIdle(ctx, client.Identity()); err != nil || !retired {
		t.Fatalf("new worker did not accept authenticated idle retirement: %v, %v", retired, err)
	}
}
