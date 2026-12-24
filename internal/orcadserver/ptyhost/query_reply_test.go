package ptyhost

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScanTerminalQueriesAcrossSplits(t *testing.T) {
	input := "x\x1b[c y\x1b[?u\x1b[5n\x1b]10;?\x07\x1b]11;?\x1b\\tail\x1b]2;long-title-" + strings.Repeat("z", 80) + "\x07end\x1b[?1049h"
	want := []terminalQueryKind{queryDA1, queryKittyFlags, queryDSRStatus, queryOSCColor, queryOSCColor}
	for split := 0; split <= len(input); split++ {
		var got []terminalQueryKind
		var tail []byte
		for _, chunk := range []string{input[:split], input[split:]} {
			queries, next := scanTerminalQueries([]byte(chunk), tail)
			got = append(got, queries...)
			tail = next
		}
		if len(got) != len(want) {
			t.Fatalf("split %d: queries = %v, want %v (tail %q)", split, got, want, tail)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("split %d: queries = %v, want %v", split, got, want)
			}
		}
		if len(tail) != 0 {
			t.Fatalf("split %d: leftover tail %q", split, tail)
		}
	}
}

func TestSplitQueryReplyTokens(t *testing.T) {
	payload := "\x1b[?62;22c\x1b[?7u\x1b[0n\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\\x1b]11;rgb:0d0d/1111/1717\x07"
	toks, ok := splitQueryReplyTokens([]byte(payload))
	if !ok {
		t.Fatal("complete query replies not recognized")
	}
	want := []terminalQueryKind{queryDA1, queryKittyFlags, queryDSRStatus, queryOSCColor, queryOSCColor}
	if len(toks) != len(want) {
		t.Fatalf("tokens = %d, want %d", len(toks), len(want))
	}
	for i := range want {
		if toks[i].kind != want[i] {
			t.Fatalf("token %d kind = %v, want %v", i, toks[i].kind, want[i])
		}
	}
	for _, bad := range []string{
		"hello\r",
		"\x1b[99;5:3u",
		"\x1b[?62;22cheaded",
		"\x1b[6n",
		"\x1b[?62;22",
		"\x1b]52;c;Zg==\x07",
	} {
		if toks, ok := splitQueryReplyTokens([]byte(bad)); ok {
			t.Fatalf("splitQueryReplyTokens(%q) = %v, want not a reply", bad, toks)
		}
	}
}

func TestIsKittyKeyInput(t *testing.T) {
	for _, yes := range []string{
		"\x1b[99;5:3u",
		"\x1b[99;5u",
		"\x1b[99;5:3u\x1b[97;1:1u",
		"\x1b[57399;5u",
	} {
		if !isKittyKeyInput([]byte(yes)) {
			t.Errorf("isKittyKeyInput(%q) = false, want true", yes)
		}
	}
	for _, no := range []string{
		"",
		"\x03",
		"\x1b[A",
		"\x1b[?7u",
		"\x1b[27;5;99~",
		"\x1b[200~\x1b[99;5u\x1b[201~",
		"\x1b[99;5:3",
		"a\x1b[99;5u",
	} {
		if isKittyKeyInput([]byte(no)) {
			t.Errorf("isKittyKeyInput(%q) = true, want false", no)
		}
	}
}

func TestVTKittyKeyboardFlagsFollowCodex(t *testing.T) {
	v := newVTState(80, 24, "")
	// Codex pushes flags 7 on the primary screen and again after entering
	// the alternate screen, then pops them on exit.
	v.Feed([]byte("\x1b[?2004h\x1b[>4;0m\x1b[>7u\x1b[?1004h\x1b[?1049h\x1b[>4;0m\x1b[>7u"))
	if got := v.kittyKeyboardFlags(); got != 7 {
		t.Fatalf("kitty flags while codex runs = %d, want 7", got)
	}
	v.Feed([]byte("\x1b[<1u\x1b[?1007l\x1b[?1049l\x1b[<1u\x1b[<u\x1b[>4;0m\x1b[?2004l\x1b[?1004l\x1b[c\x1b[?25h"))
	if got := v.kittyKeyboardFlags(); got != 0 {
		t.Fatalf("kitty flags after codex exits = %d, want 0", got)
	}
	// CSI = flags ; mode u sets (1), ORs (2), or clears (3).
	v.Feed([]byte("\x1b[>5u"))
	v.Feed([]byte("\x1b[=2;2u"))
	if got := v.kittyKeyboardFlags(); got != 7 {
		t.Fatalf("kitty flags after OR = %d, want 7", got)
	}
	v.Feed([]byte("\x1b[=1;3u"))
	if got := v.kittyKeyboardFlags(); got != 6 {
		t.Fatalf("kitty flags after clear = %d, want 6", got)
	}
	v.Feed([]byte("\x1b[=0;1u"))
	if got := v.kittyKeyboardFlags(); got != 0 {
		t.Fatalf("kitty flags after set = %d, want 0", got)
	}
}

type fakePTYBackend struct {
	mu     sync.Mutex
	fg     int32
	alive  bool
	writes [][]byte
	done   chan struct{}
}

func newFakePTYBackend(fg int32) *fakePTYBackend {
	return &fakePTYBackend{fg: fg, alive: true, done: make(chan struct{})}
}

func (f *fakePTYBackend) Done() <-chan struct{} { return f.done }
func (f *fakePTYBackend) Spawn(context.Context, BridgeSpawnRequest) (BridgeSpawnResponse, error) {
	return BridgeSpawnResponse{}, nil
}

func (f *fakePTYBackend) Write(_ uint32, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, append([]byte(nil), data...))
	return nil
}

func (f *fakePTYBackend) WriteFenced(_ uint32, expectedFgPgid int32, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if expectedFgPgid > 0 && f.fg != expectedFgPgid {
		return nil
	}
	f.writes = append(f.writes, append([]byte(nil), data...))
	return nil
}
func (f *fakePTYBackend) Resize(context.Context, uint32, uint16, uint16) error { return nil }
func (f *fakePTYBackend) Clear(context.Context, uint32) error                  { return nil }
func (f *fakePTYBackend) Dispose(context.Context, uint32) error                { return nil }
func (f *fakePTYBackend) Shutdown(context.Context) error                       { return nil }
func (f *fakePTYBackend) Inspect(_ context.Context, ptyID uint32) (BridgeInspectResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resp := BridgeInspectResponse{PtyID: ptyID, Alive: f.alive}
	if f.fg > 0 {
		fg := f.fg
		resp.FgPgid = &fg
	}
	return resp, nil
}

func (f *fakePTYBackend) setFg(fg int32) {
	f.mu.Lock()
	f.fg = fg
	f.mu.Unlock()
}

func (f *fakePTYBackend) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var sb strings.Builder
	for _, w := range f.writes {
		sb.Write(w)
	}
	f.writes = nil
	return sb.String()
}

func newGatedWorker(t *testing.T, fg int32) (*daemonWorker, *workerSession, *fakePTYBackend) {
	t.Helper()
	backend := newFakePTYBackend(fg)
	sess := &workerSession{
		ptyID:     1,
		sessionID: "term",
		pid:       500,
		fgPgid:    fg,
		alive:     true,
		vt:        newVTState(80, 24, ""),
	}
	w := &daemonWorker{
		bridge:           backend,
		sessionsByPtyID:  map[uint32]*workerSession{1: sess},
		sessionsByHandle: map[string]*workerSession{"term": sess},
		streams: map[*streamSubscriber]struct{}{
			{ch: make(chan []byte, 32), framing: binaryFraming}: {},
		},
	}
	return w, sess, backend
}

func workerWrite(t *testing.T, w *daemonWorker, data string) {
	t.Helper()
	payload, err := json.Marshal(map[string]string{"sessionId": "term", "data": data})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.handleControl(t.Context(), "write", payload); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerDropsStaleKittyInputAfterTUIExit(t *testing.T) {
	w, sess, backend := newGatedWorker(t, 100)
	sess.vt.Feed([]byte("\x1b[>7u"))
	workerWrite(t, w, "\x1b[99;5u")
	if got := backend.take(); got != "\x1b[99;5u" {
		t.Fatalf("live kitty key = %q, want forwarded", got)
	}
	sess.vt.Feed([]byte("\x1b[<u"))
	workerWrite(t, w, "\x1b[99;5:3u")
	if got := backend.take(); got != "" {
		t.Fatalf("stale kitty release = %q, want dropped", got)
	}
	workerWrite(t, w, "\x03")
	if got := backend.take(); got != "\x03" {
		t.Fatalf("legacy ctrl-c = %q, want forwarded", got)
	}
}

func TestWorkerGatesQueryRepliesByAsker(t *testing.T) {
	const (
		shellPgid int32 = 500
		codexPgid int32 = 100
	)

	t.Run("asker already gone in the read", func(t *testing.T) {
		w, sess, backend := newGatedWorker(t, codexPgid)
		// Codex emits DA1 then exits before the PTY read is sampled: the
		// foreground has already returned to the root shell.
		sess.fgPgid = codexPgid
		w.onPtyData(1, shellPgid, []byte("\x1b[c\x1b[?25h"))
		workerWrite(t, w, "\x1b[?62;22c")
		if got := backend.take(); got != "" {
			t.Fatalf("reply to exited asker = %q, want dropped", got)
		}
	})

	t.Run("asker exits before the reply arrives", func(t *testing.T) {
		w, sess, backend := newGatedWorker(t, codexPgid)
		w.onPtyData(1, codexPgid, []byte("\x1b[c"))
		backend.setFg(shellPgid)
		sess.mu.Lock()
		sess.fgPgid = shellPgid
		sess.mu.Unlock()
		workerWrite(t, w, "\x1b[?62;22c")
		if got := backend.take(); got != "" {
			t.Fatalf("reply after asker exited = %q, want dropped", got)
		}
	})

	t.Run("live asker receives the reply", func(t *testing.T) {
		w, _, backend := newGatedWorker(t, codexPgid)
		w.onPtyData(1, codexPgid, []byte("\x1b[c\x1b[?u\x1b]10;?\x07"))
		workerWrite(t, w, "\x1b[?62;22c\x1b[?7u\x1b]10;rgb:e6e6/e6e6/e6e6\x07")
		if got, want := backend.take(), "\x1b[?62;22c\x1b[?7u\x1b]10;rgb:e6e6/e6e6/e6e6\x07"; got != want {
			t.Fatalf("live query replies = %q, want %q", got, want)
		}
	})

	t.Run("ordinary input is not gated", func(t *testing.T) {
		w, _, backend := newGatedWorker(t, codexPgid)
		w.onPtyData(1, codexPgid, []byte("\x1b[c"))
		workerWrite(t, w, "echo hi\r")
		if got := backend.take(); got != "echo hi\r" {
			t.Fatalf("ordinary input = %q, want forwarded", got)
		}
	})

	t.Run("unattached reply to exited asker is dropped", func(t *testing.T) {
		w, sess, backend := newGatedWorker(t, codexPgid)
		w.streams = map[*streamSubscriber]struct{}{}
		sess.fgPgid = codexPgid
		start := time.Now()
		w.onPtyData(1, shellPgid, []byte("\x1b[c\x1b[?25h"))
		if elapsed := time.Since(start); elapsed > terminalQueryAskerGrace/2 {
			t.Fatalf("exited asker waited %v, want no grace wait", elapsed)
		}
		if got := backend.take(); got != "" {
			t.Fatalf("unattached reply to exited asker = %q, want dropped", got)
		}
	})
}

// TestWorkerDropsCodexExitReplyAndStaleRelease replays the terminal byte
// sequences captured from Codex on startup and exit. Codex emits DA1 after
// leaving the alternate screen and pushing off Kitty keyboard flags, yet stays
// alive for ~300ms; a reply written to its PTY during that shutdown lands in
// the shell instead.
func TestWorkerDropsCodexExitReplyAndStaleRelease(t *testing.T) {
	const (
		shellPgid    int32 = 500
		codexPgid    int32 = 100
		codexStartup       = "\x1b[?2004h\x1b[>4;0m\x1b[>7u\x1b[?1004h\x1b[?u\x1b[8$p\x1b[?1007$p\x1b[c\x1b[6n\x1b]10;?\x1b\\\x1b]11;?\x1b\\\x1b[?2026h\x1b[?25l\x1b[?1049h\x1b[>4;0m\x1b[>7u\x1b[?1007l"
		codexExit          = "\x1b[?2026l\x1b[1;1H\x1b[J\x1b]0;\x07\x1b[?1006l\x1b[?1015l\x1b[?1003l\x1b[?1002l\x1b[?1000l\x1b[<1u\x1b[?1007l\x1b[?1049l\x1b[<1u\x1b[<u\x1b[>4;0m\x1b[?2004l\x1b[?1004l\x1b[c\x1b[?25h\x1b]7501;state=clear\x1b\\\x1b[?25h"
	)
	w, sess, backend := newGatedWorker(t, codexPgid)
	sess.fgPgid = codexPgid

	w.onPtyData(1, codexPgid, []byte(codexStartup))
	backend.take() // server cursor report
	workerWrite(t, w, "\x1b[?62;22c\x1b[?7u\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\\x1b]11;rgb:0d0d/1111/1717\x1b\\")
	if got, want := backend.take(), "\x1b[?62;22c\x1b[?7u\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\\x1b]11;rgb:0d0d/1111/1717\x1b\\"; got != want {
		t.Fatalf("startup query replies = %q, want %q", got, want)
	}

	// Exit output arrives while codex is still the foreground process.
	w.onPtyData(1, codexPgid, []byte(codexExit))
	if got := backend.take(); got != "" {
		t.Fatalf("teardown server replies = %q, want none", got)
	}
	workerWrite(t, w, "\x1b[?62;22c")
	workerWrite(t, w, "\x1b[99;5:3u")
	if got := backend.take(); got != "" {
		t.Fatalf("codex exit reply/release = %q, want dropped", got)
	}
	workerWrite(t, w, "\x03")
	if got := backend.take(); got != "\x03" {
		t.Fatalf("post-exit ctrl-c = %q, want forwarded", got)
	}
}

func TestWorkerOrdersOSC11BeforeCPRSentinel(t *testing.T) {
	const ghPgid int32 = 200
	t.Run("same read holds CPR until OSC 11 reply", func(t *testing.T) {
		w, _, backend := newGatedWorker(t, ghPgid)
		w.onPtyData(1, ghPgid, []byte("\x1b]11;?\x1b\\\x1b[6n"))
		if got := backend.take(); got != "" {
			t.Fatalf("CPR arrived before OSC 11 reply: %q", got)
		}
		workerWrite(t, w, "\x1b]11;rgb:2828/2c2c/3434\x1b\\")
		want := "\x1b]11;rgb:2828/2c2c/3434\x1b\\\x1b[1;1R"
		if got := backend.take(); got != want {
			t.Fatalf("replies = %q, want %q", got, want)
		}
	})

	t.Run("split read holds CPR until OSC 11 reply", func(t *testing.T) {
		w, _, backend := newGatedWorker(t, ghPgid)
		w.onPtyData(1, ghPgid, []byte("\x1b]11;?\x1b\\"))
		w.onPtyData(1, ghPgid, []byte("\x1b[6n"))
		if got := backend.take(); got != "" {
			t.Fatalf("split CPR arrived before OSC 11 reply: %q", got)
		}
		workerWrite(t, w, "\x1b]11;rgb:2828/2c2c/3434\x1b\\")
		want := "\x1b]11;rgb:2828/2c2c/3434\x1b\\\x1b[1;1R"
		if got := backend.take(); got != want {
			t.Fatalf("replies = %q, want %q", got, want)
		}
	})

	t.Run("timeout flushes CPR and drops late OSC 11 reply", func(t *testing.T) {
		w, _, backend := newGatedWorker(t, ghPgid)
		w.onPtyData(1, ghPgid, []byte("\x1b]11;?\x1b\\\x1b[6n"))
		deadline := time.Now().Add(pendingCPRTimeout + 250*time.Millisecond)
		var got string
		for time.Now().Before(deadline) {
			if got = backend.take(); got != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got != "\x1b[1;1R" {
			t.Fatalf("timeout flush = %q, want CPR %q", got, "\x1b[1;1R")
		}
		workerWrite(t, w, "\x1b]11;rgb:2828/2c2c/3434\x1b\\")
		if late := backend.take(); late != "" {
			t.Fatalf("late OSC 11 reply after CPR sentinel = %q, want dropped", late)
		}
	})
}
