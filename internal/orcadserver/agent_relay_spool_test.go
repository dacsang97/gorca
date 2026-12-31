package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// fullDiskFile takes room more bytes, then fails the way a full disk does: after part of a line.
type fullDiskFile struct {
	bytes.Buffer
	room, failures, freeAfter int
	full                      error
}

func (f *fullDiskFile) Write(p []byte) (int, error) {
	if len(p) <= f.room {
		f.room -= len(p)
		return f.Buffer.Write(p)
	}
	n, _ := f.Buffer.Write(p[:f.room])
	f.room = 0
	if f.failures++; f.failures == f.freeAfter {
		f.room = 1 << 20
	}
	return n, &fs.PathError{Op: "write", Path: "stdout.ndjson", Err: f.full}
}

func (f *fullDiskFile) Truncate(size int64) error { f.Buffer.Truncate(int(size)); return nil }

// aFullDiskError is the error this system gives when a disk is full.
func aFullDiskError(t *testing.T) error {
	t.Helper()
	err := testDiskFullErrno
	if !orcad.IsDiskFull(&fs.PathError{Op: "write", Path: "x", Err: err}) {
		t.Fatalf("%v is not read as a full disk", err)
	}
	return err
}

func TestRelaySpoolKeepsLinesWholeThroughAFullDisk(t *testing.T) {
	f := &fullDiskFile{room: 10, freeAfter: 3, full: aFullDiskError(t)}
	s := &relaySpool{file: f, wait: 10 * time.Second, retry: time.Millisecond}
	for _, line := range []string{"{\"a\":1}\n", "{\"turn\":\"ended\"}\n", "{\"b\":2}\n"} {
		if err := s.writeLine([]byte(line), nil); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := f.String(), "{\"a\":1}\n{\"turn\":\"ended\"}\n{\"b\":2}\n"; got != want {
		t.Fatalf("spool holds %q, want %q", got, want)
	}
}

func TestRelaySpoolGivesUpAndLeavesNoPartialLine(t *testing.T) {
	full := aFullDiskError(t)
	f := &fullDiskFile{room: 10, full: full}
	s := &relaySpool{file: f, wait: 20 * time.Millisecond, retry: time.Millisecond}
	if err := s.writeLine([]byte("{\"a\":1}\n"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.writeLine([]byte("{\"turn\":\"ended\"}\n"), nil); !errors.Is(err, full) {
		t.Fatalf("a disk that stays full: %v", err)
	}
	if f.String() != "{\"a\":1}\n" {
		t.Fatalf("a partial line was left: %q", f.String())
	}

	s.wait = time.Hour
	stop := make(chan struct{})
	close(stop)
	if err := s.writeLine([]byte("{\"turn\":\"ended\"}\n"), stop); !errors.Is(err, errRelaySpoolStopped) {
		t.Fatalf("a stopped relay kept waiting: %v", err)
	}
}

// The message that failed says the disk is full, not which folder could not be made.
func TestChatSaysTheDiskIsFull(t *testing.T) {
	e := newMailEnv(t)
	full := aFullDiskError(t)
	e.m.relaySendForTest = func(context.Context, string, string, string, string, string, string, string, string, []string, string, string, string, []string) error {
		return &fs.PathError{Op: "mkdir", Path: "/secret/chat-relay/sess", Err: full}
	}
	_, rpcErr := e.m.submitTurn(t.Context(), e.alphaHome, json.RawMessage(`"hello"`), "msg-full")
	if rpcErr == nil || rpcErr.Message != diskFullReason {
		t.Fatalf("send on a full disk: %v", rpcErr)
	}
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	rec := e.m.sessions[e.alphaHome]
	if rec.AwaitingTurnEnd || !strings.Contains(rec.LastTurnError, diskFullReason) {
		t.Fatalf("turn after a full disk: working=%v error=%q", rec.AwaitingTurnEnd, rec.LastTurnError)
	}
}

// A relay on a disk that is really full ends its provider and says why. It fills a disk image, and
// takes a minute, so it runs only when asked for.
func TestRelayOnAFullVolume(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("GORCA_TEST_FULL_VOLUME") == "" {
		t.Skip("set GORCA_TEST_FULL_VOLUME=1 on macOS to fill a disk image")
	}
	base := makeShortTestDir(t, "gp-full-")
	image, mount := filepath.Join(base, "d.dmg"), filepath.Join(base, "v")
	for _, args := range [][]string{
		{"create", "-size", "20m", "-fs", "APFS", "-volname", "gorcafull", image},
		{"attach", image, "-nobrowse", "-mountpoint", mount},
	} {
		if out, err := exec.Command("hdiutil", args...).CombinedOutput(); err != nil {
			t.Fatalf("hdiutil %v: %v %s", args, err, out)
		}
	}
	t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-force", mount).Run() })
	dir := filepath.Join(mount, "relay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareRelayDiskFullExit(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	exited := startTestRelayWorker(t, ctx, dir, `while :; do printf '{"line":"%01000d"}\n' 1; done`)
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("the relay kept running on a full disk")
	}
	if !relayExited(dir) {
		t.Fatal("orcad cannot tell that the relay ended")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "exit.json"))
	if err != nil || !strings.Contains(string(raw), "disk is full") {
		t.Fatalf("exit record: %s (%v)", raw, err)
	}
	spool, err := os.ReadFile(filepath.Join(dir, "stdout.ndjson"))
	if err != nil || len(spool) == 0 || spool[len(spool)-1] != '\n' {
		t.Fatalf("the spool ends inside a line (%d bytes, %v)", len(spool), err)
	}
}
