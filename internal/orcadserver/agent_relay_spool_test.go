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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// fullDiskFile takes room more bytes, then fails the way a full disk does: after part of a line.
type fullDiskFile struct {
	bytes.Buffer
	room  int
	full  error
	stuck bool // the file cannot be truncated either
}

func (f *fullDiskFile) Write(p []byte) (int, error) {
	if len(p) <= f.room {
		f.room -= len(p)
		return f.Buffer.Write(p)
	}
	n, _ := f.Buffer.Write(p[:f.room])
	f.room = 0
	return n, &fs.PathError{Op: "write", Path: "stdout.ndjson", Err: f.full}
}

func (f *fullDiskFile) Truncate(size int64) error {
	if f.stuck {
		return f.full
	}
	f.Buffer.Truncate(int(size))
	return nil
}

// aFullDiskError is the error this system gives when a disk is full.
func aFullDiskError(t *testing.T) error {
	t.Helper()
	err := testDiskFullErrno
	if !orcad.IsDiskFull(&fs.PathError{Op: "write", Path: "x", Err: err}) {
		t.Fatalf("%v is not read as a full disk", err)
	}
	return err
}

func newTestSpool(f *fullDiskFile) *relaySpool {
	return &relaySpool{file: f, wait: 10 * time.Second, retry: time.Millisecond, limit: 1 << 20, mark: func(bool) error { return nil }}
}

func (s *relaySpool) writeTestLines(t *testing.T, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if err := s.writeLine([]byte(line), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Lines the file cannot take stay in memory, where orcad reads on at the same offsets, and reach
// the file once there is room.
func TestRelaySpoolHoldsLinesWhileTheDiskIsFull(t *testing.T) {
	const first, rest = "{\"a\":1}\n", "{\"turn\":\"ended\"}\n{\"b\":2}\n"
	f := &fullDiskFile{room: 10, full: aFullDiskError(t)}
	s := newTestSpool(f)
	var marks []bool
	s.mark = func(held bool) error { marks = append(marks, held); return nil }
	s.writeTestLines(t, first, "{\"turn\":\"ended\"}\n", "{\"b\":2}\n")
	if f.String() != first {
		t.Fatalf("the file holds %q", f.String())
	}
	at := int64(len(first))
	if got := string(s.readHeld(at, 5)) + string(s.readHeld(at+5, 1<<20)); got != rest {
		t.Fatalf("memory holds %q, want %q", got, rest)
	}
	if s.readHeld(0, 100) != nil {
		t.Fatal("lines in the file were served from memory")
	}

	f.room = 1 << 20
	done := make(chan struct{})
	defer close(done)
	go s.retryUntil(done)
	if err := s.finish(nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.String() != first+rest || len(s.held) != 0 {
		t.Fatalf("the file holds %q, %d bytes still in memory", f.String(), len(s.held))
	}
	if !slices.Equal(marks, []bool{true, false}) {
		t.Fatalf("marks: %v", marks)
	}
}

// A piece of a line that a full disk kept in the file goes before the file is written on.
func TestRelaySpoolTakesATornLineBackLater(t *testing.T) {
	f := &fullDiskFile{room: 10, stuck: true, full: aFullDiskError(t)}
	s := newTestSpool(f)
	s.writeTestLines(t, "{\"a\":1}\n", "{\"b\":2}\n")
	f.room, f.stuck = 1<<20, false
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
	if f.String() != "{\"a\":1}\n{\"b\":2}\n" || len(s.held) != 0 {
		t.Fatalf("the file holds %q", f.String())
	}
}

// With no room for an exit record, orcad still learns that the relay ended and why.
func TestRelayEndIsToldWithoutRoomForItsRecord(t *testing.T) {
	dir := t.TempDir()
	if err := prepareRelayForFullDisk(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := readRelayExit(dir); ok || relayExited(dir) || relayHoldsLines(dir) {
		t.Fatal("a relay that just started reads as ended or holding lines")
	}
	if err := markRelayHeld(dir)(true); err != nil || !relayHoldsLines(dir) {
		t.Fatalf("held lines are not told: %v", err)
	}
	if err := setRelayState(dir, relayStateEnded); err != nil {
		t.Fatal(err)
	}
	if rec, ok := readRelayExit(dir); !ok || rec.Error != diskFullReason || !relayExited(dir) {
		t.Fatalf("exit: %+v %v", rec, ok)
	}
}

// The relay may end once orcad has read every line, on a disk that stays full.
func TestRelaySpoolEndsOnceItsLinesWereRead(t *testing.T) {
	f := &fullDiskFile{full: aFullDiskError(t)}
	s := newTestSpool(f)
	s.writeTestLines(t, "{\"a\":1}\n")
	s.wait = 20 * time.Millisecond
	if err := s.finish(nil); !orcad.IsDiskFull(err) {
		t.Fatalf("lines nobody read were dropped without a word: %v", err)
	}
	held := s.readHeld(0, 100)
	s.readHeld(int64(len(held)), 100)
	if err := s.finish(nil); err != nil {
		t.Fatal(err)
	}
}

func TestRelaySpoolGivesUpWhenMemoryIsFullToo(t *testing.T) {
	full := aFullDiskError(t)
	f := &fullDiskFile{room: 10, full: full}
	s := newTestSpool(f)
	s.limit, s.wait = 4, 20*time.Millisecond
	s.writeTestLines(t, "{\"a\":1}\n")
	if err := s.writeLine([]byte("{\"turn\":\"ended\"}\n"), nil); !errors.Is(err, full) {
		t.Fatalf("a disk that stays full: %v", err)
	}
	if f.String() != "{\"a\":1}\n" {
		t.Fatalf("a partial line was left: %q", f.String())
	}

	s.wait = time.Hour
	stop := make(chan struct{})
	close(stop)
	if err := s.writeLine([]byte("{\"b\":2}\n"), stop); !errors.Is(err, errRelaySpoolStopped) {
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

// A relay on a disk that is really full passes every line on, and writes them to its file once there
// is room. It fills a disk image, so it runs only when asked for.
func TestRelayOnAFullVolume(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("GORCA_TEST_FULL_VOLUME") == "" {
		t.Skip("set GORCA_TEST_FULL_VOLUME=1 on macOS to fill a disk image")
	}
	for name, free := range map[string]bool{"stays full": false, "gets room": true} {
		t.Run(name, func(t *testing.T) { testRelayOnAFullVolume(t, free) })
	}
}

func testRelayOnAFullVolume(t *testing.T, free bool) {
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

	c := newScriptedChat(t)
	c.m.relayRoot = mount
	dir := filepath.Join(mount, "chat")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := prepareRelayForFullDisk(dir); err != nil {
		t.Fatal(err)
	}
	c.drv.script["done"] = []agentwire.Event{{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed}}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	goOn := filepath.Join(base, "go")
	exited := startTestRelayWorker(t, ctx, dir, `while [ ! -e "$0" ]; do sleep 0.05; done
i=0; while [ $i -lt 3000 ]; do printf '%01000d\n' $i; i=$((i+1)); done; echo done`, goOn)

	filler, err := os.Create(filepath.Join(mount, "filler"))
	if err != nil {
		t.Fatal(err)
	}
	for size := 1 << 20; size > 0; size /= 16 {
		for block := make([]byte, size); ; {
			if _, err = filler.Write(block); err != nil {
				break
			}
		}
		_ = filler.Sync() // or room for metadata is left
	}
	_ = filler.Close()
	if !orcad.IsDiskFull(err) {
		t.Fatalf("the volume is not full: %v", err)
	}
	if err := os.WriteFile(goOn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for !relayHoldsLines(dir) {
		select {
		case <-exited:
			t.Fatal("the relay ended without its lines")
		case <-ctx.Done():
			t.Fatal("the disk never filled up")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if free {
		if err := os.Remove(filler.Name()); err != nil {
			t.Fatal(err)
		}
	} else {
		c.m.startRelayTailer(ctx, "chat", dir, 0)
	}
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("the relay kept running")
	}
	if free {
		c.m.startRelayTailer(ctx, "chat", dir, 0) // every line is in the file now
	}
	for working := true; working; time.Sleep(10 * time.Millisecond) {
		if ctx.Err() != nil {
			t.Fatal("the turn never ended")
		}
		c.m.mu.Lock()
		working = c.rec.AwaitingTurnEnd || c.m.watchers["chat"] != nil
		c.m.mu.Unlock()
	}
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	if c.rec.LastTurnError != "" || c.rec.AppliedRelayLines != 3001 {
		t.Fatalf("%d lines reached the chat, error %q", c.rec.AppliedRelayLines, c.rec.LastTurnError)
	}
	spool, err := os.ReadFile(filepath.Join(dir, "stdout.ndjson"))
	if err != nil || (len(spool) > 0 && spool[len(spool)-1] != '\n') || (free && int64(len(spool)) != c.rec.AppliedRelayBytes) {
		t.Fatalf("the file has %d bytes of %d (%v)", len(spool), c.rec.AppliedRelayBytes, err)
	}
}
