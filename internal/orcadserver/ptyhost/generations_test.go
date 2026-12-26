package ptyhost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Replace a worker at the stable packaged path while the previous executable
// is still running. Do not touch the test binary itself or its timestamps.
func installTestWorker(t *testing.T, path string, modified time.Time) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(path+".new", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err != nil || closeErr != nil {
		t.Fatalf("stage worker: %v, %v", err, closeErr)
	}
	if err := os.Chtimes(out.Name(), modified, modified); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(out.Name(), path); err != nil {
		t.Fatal(err)
	}
}

func waitWorkerExit(t *testing.T, id Identity) {
	t.Helper()
	deadline := time.Now().Add(exitedSnapshotTTL + 2*time.Second)
	for orcad.IsSameLiveProcess(id.PID, int64(id.StartedAtMS)) {
		if time.Now().After(deadline) {
			t.Fatalf("worker %d still running after its last shell closed", id.PID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestManagedNativeWorkersSurviveRepeatedUpdatesAndDrain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell and atomic replacement of a running executable")
	}
	base := makeShortPtyTestDir(t)
	dir := filepath.Join(base, "native-pty")
	worker := filepath.Join(base, "orcad")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	start := func() *Client {
		t.Helper()
		client, err := StartManagedWithWorkerExec(ctx, worker, NativePTYBinarySentinel, dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = client.Close()
			id := client.Identity()
			if orcad.IsSameLiveProcess(id.PID, int64(id.StartedAtMS)) {
				proc, _ := os.FindProcess(id.PID)
				_ = proc.Kill()
			}
		})
		return client
	}
	var client *Client
	var output strings.Builder
	run := func(handle, command, want string) {
		t.Helper()
		if err := client.Write(ctx, handle, command+"\n"); err != nil {
			t.Fatal(err)
		}
		output.Reset()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		for !strings.Contains(output.String(), want) {
			select {
			case event, open := <-client.Events():
				if !open {
					t.Fatalf("stream closed: %v", client.StreamError())
				}
				if event.Event.SessionID == handle {
					output.Write(event.Data)
				}
			case <-deadline.C:
				t.Fatalf("%s: expected %q from shell, got %q", handle, want, output.String())
			}
		}
	}
	var owners []Identity
	var created []CreateResult
	handles := []string{"term_first", "term_second", "term_third"}
	stamp := time.Now().Add(-time.Minute)
	for i, handle := range handles {
		if client != nil {
			_ = client.Close() // The old Orcad has left, not its PTYs.
		}
		installTestWorker(t, worker, stamp.Add(time.Duration(i)*time.Second))
		client = start()
		for _, prior := range owners {
			if client.Identity().SameInstance(prior) {
				t.Fatalf("stale build still owns new shells: %d", prior.PID)
			}
		}
		owners = append(owners, client.Identity())
		res, err := client.CreateOrAttach(ctx, CreateRequest{SessionID: handle, ShellOverride: "/bin/sh", CWD: base})
		if err != nil || !res.IsNew || res.PID == nil || res.IncarnationID == "" {
			t.Fatalf("create %s: %+v, %v", handle, res, err)
		}
		created = append(created, res)
		run(handle, "export LIVE="+handle+"; printf 'ready:%s\\n' \"$LIVE\"", "ready:"+handle)
		var fresh ListResult
		if err := client.Call(ctx, "listSessions", struct{}{}, &fresh); err != nil || len(fresh.Sessions) != 1 || fresh.Sessions[0].SessionID != handle {
			t.Fatalf("fresh-worker inventory: %+v, %v", fresh, err)
		}
	}
	_ = client.Close()
	client = start()
	if !client.Identity().SameInstance(owners[2]) {
		t.Fatal("a restart with unchanged binaries spawned an extra worker")
	}
	for i, handle := range handles {
		attached, err := client.CreateOrAttach(ctx, CreateRequest{SessionID: handle, AttachOnly: true})
		if err != nil || attached.IsNew || attached.PID == nil || *attached.PID != *created[i].PID || attached.IncarnationID != created[i].IncarnationID {
			t.Fatalf("shell changed after update: %s: %+v, %v", handle, attached, err)
		}
		run(handle, "printf 'preserved:%s\\n' \"$LIVE\"", "preserved:"+handle)
	}
	for _, i := range []int{1, 0} {
		result, err := client.KillFenced(ctx, handles[i], created[i].IncarnationID, false, false)
		if err != nil || result.Outcome != "killed" {
			t.Fatalf("close %s: %+v, %v", handles[i], result, err)
		}
	}
	exited := make(map[string]bool)
	for len(exited) < 2 {
		select {
		case frame, ok := <-client.Events():
			if !ok {
				t.Fatal("terminal stream ended during handover")
			}
			if frame.Event.Event == "exit" {
				exited[frame.Event.SessionID] = true
			}
		case <-ctx.Done():
			t.Fatal("did not receive both exit events")
		}
	}
	for _, handle := range handles[:2] {
		snapshot, err := client.Snapshot(ctx, handle, 80)
		if !exited[handle] || err != nil || !strings.Contains(string(snapshot), "preserved:"+handle) {
			t.Fatalf("lost final output from %s: %v, %s", handle, err, snapshot)
		}
	}
	waitWorkerExit(t, owners[0])
	waitWorkerExit(t, owners[1])
	list, err := client.ListSessions(ctx)
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].SessionID != handles[2] {
		t.Fatalf("current shell lost after drain: %+v, %v", list, err)
	}
	run(handles[2], "printf 'still:%s\\n' \"$LIVE\"", "still:"+handles[2])
	if result, err := client.KillFenced(ctx, handles[2], created[2].IncarnationID, false, false); err != nil || result.Outcome != "killed" {
		t.Fatalf("close current: %+v, %v", result, err)
	}
	if retired, err := client.RetireIdle(ctx, owners[2]); err != nil || !retired {
		t.Fatalf("retire current: %v, %v", retired, err)
	}
	waitWorkerExit(t, owners[2])
}

func TestManagedPrimaryParksWhileOlderWorkerRunsAndWakesOnCreate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell and atomic replacement of a running executable")
	}
	base := makeShortPtyTestDir(t)
	dir := filepath.Join(base, "native-pty")
	worker := filepath.Join(base, "orcad")
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var workers []Identity
	t.Cleanup(func() {
		for _, id := range workers {
			if orcad.IsSameLiveProcess(id.PID, int64(id.StartedAtMS)) {
				if proc, err := os.FindProcess(id.PID); err == nil {
					_ = proc.Kill()
				}
			}
		}
	})
	start := func(stamp time.Time) *Client {
		t.Helper()
		installTestWorker(t, worker, stamp)
		c, err := StartManagedWithWorkerExec(ctx, worker, NativePTYBinarySentinel, dir)
		if err != nil {
			t.Fatal(err)
		}
		workers = append(workers, c.Identity())
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	create := func(c *Client, id string) CreateResult {
		t.Helper()
		res, err := c.CreateOrAttach(ctx, CreateRequest{SessionID: id, ShellOverride: "/bin/sh", CWD: base})
		if err != nil || !res.IsNew {
			t.Fatalf("create %s: %+v, %v", id, res, err)
		}
		return res
	}
	stamp := time.Now().Add(-time.Minute)
	older := start(stamp)
	create(older, "term_old")
	_ = older.Close()
	c := start(stamp.Add(time.Second))
	current := c.Identity()
	stream := c.Events()
	create(c, "term_current")
	now := time.Now()
	c.managed.checkIdle(ctx, now)
	c.managed.checkIdle(ctx, now.Add(2*managedPrimaryIdleTTL))
	if !c.Identity().SameInstance(current) {
		t.Fatal("idle sweep retired a worker with a live terminal")
	}
	if err := c.Kill(ctx, "term_current"); err != nil {
		t.Fatal(err)
	}
	waitFrame := func(match func(StreamFrame) bool) {
		t.Helper()
		for {
			select {
			case frame, ok := <-stream:
				if !ok {
					t.Fatal("managed stream closed")
				}
				if match(frame) {
					return
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitFrame(func(frame StreamFrame) bool {
		return frame.Event.SessionID == "term_current" && frame.Event.Event == "exit"
	})
	c.managed.checkIdle(ctx, now)
	c.managed.checkIdle(ctx, now.Add(managedPrimaryIdleTTL-time.Second))
	if !c.Identity().SameInstance(current) {
		t.Fatal("worker retired before idle grace elapsed")
	}
	c.managed.checkIdle(ctx, now.Add(managedPrimaryIdleTTL))
	if c.Identity().PID != 0 {
		t.Fatal("primary did not park with only an older terminal open")
	}
	waitWorkerExit(t, current)

	list, err := c.ListSessions(ctx)
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].SessionID != "term_old" || c.Identity().PID != 0 {
		t.Fatalf("parked inventory should retain the older terminal without waking the primary: %+v, %v", list, err)
	}
	if _, err := c.CreateOrAttach(ctx, CreateRequest{SessionID: "term_missing", AttachOnly: true}); err == nil || c.Identity().PID != 0 {
		t.Fatal("attach to missing terminal woke the primary")
	}
	writeAndObserve := func(handle, word string) {
		t.Helper()
		if err := c.Write(ctx, handle, "printf '%s%s\\n' '"+word+"' '-output'\n"); err != nil {
			t.Fatal(err)
		}
		var output strings.Builder
		waitFrame(func(frame StreamFrame) bool {
			if frame.Event.SessionID != handle {
				return false
			}
			output.Write(frame.Data)
			return strings.Contains(output.String(), word+"-output")
		})
	}
	writeAndObserve("term_old", "preserved")
	create(c, "term_new")
	replacement := c.Identity()
	workers = append(workers, replacement)
	if replacement.PID == 0 || replacement.SameInstance(current) || replacement.SameInstance(workers[0]) {
		t.Fatalf("new terminal did not get a fresh worker: %+v", replacement)
	}
	writeAndObserve("term_new", "resumed")
}

func TestManagedInventoryHonorsUpdateDeadline(t *testing.T) {
	host := &drainingHost{gate: make(chan struct{}, 1)}
	host.gate <- struct{}{} // another request is waiting on an unresponsive host
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	err := host.appendSessions(ctx, &ListResult{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked update returned %v", err)
	}
}

// A worker that was killed leaves its records behind; the next start clears that generation.
func TestManagedStartClearsKilledGenerations(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := makeShortPtyTestDir(t)
	dead := filepath.Join(base, generationPrefix+"dead")
	if err := os.Mkdir(dead, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := exec.Command(self, "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Identity{PID: gone.Process.Pid, StartedAtMS: 1, LaunchNonce: "killed"})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"host.pid": raw, "host.token": []byte("token\n")} {
		if err := os.WriteFile(filepath.Join(dead, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := StartManagedWithWorkerExec(ctx, self, NativePTYBinarySentinel, base)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	defer client.RetireIdle(ctx, client.Identity())
	if _, err := os.Stat(dead); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("killed generation still there: %v", err)
	}
}

func TestManagedWorkerRefusesUnverifiedLiveOwner(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := makeShortPtyTestDir(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := StartManagedWithWorkerExec(ctx, self, NativePTYBinarySentinel, base)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	defer client.RetireIdle(ctx, client.Identity())
	pidPath := filepath.Join(base, "host.pid")
	record := client.Identity()
	record.LaunchNonce = "not-the-listening-worker"
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := orcad.WritePrivateFileAtomic(pidPath, raw); err != nil {
		t.Fatal(err)
	}
	if other, err := StartManagedWithWorkerExec(ctx, self, NativePTYBinarySentinel, base); err == nil {
		_ = other.Close()
		t.Fatal("accepted an unverified owner or spawned a duplicate worker")
	}
	if _, err := client.ListSessions(ctx); err != nil {
		t.Fatalf("refusing adoption damaged the existing connection: %v", err)
	}
}
