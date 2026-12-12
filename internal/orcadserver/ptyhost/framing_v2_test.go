package ptyhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

func TestDialRedialsBinaryV1WhenLegacyWorkerDeclinesV2(t *testing.T) {
	dir := makeShortPtyTestDir(t)
	endpoint, err := hostEndpoint(dir)
	if err != nil {
		t.Fatalf("hostEndpoint: %v", err)
	}
	ln, cleanup, err := bindWorkerListener(context.Background(), endpoint)
	if err != nil {
		t.Fatalf("bindWorkerListener: %v", err)
	}
	defer cleanup()

	startedMS, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok || startedMS <= 0 {
		startedMS = time.Now().UnixMilli()
	}
	ident := Identity{
		PID:         os.Getpid(),
		StartedAtMS: float64(startedMS),
		LaunchNonce: "legacy-nonce",
	}
	const token = "test-legacy-token"

	var (
		mu             sync.Mutex
		sawV2Declined  bool
		sawV1Redial    bool
		legacyStreamCh = make(chan []byte, 4)
	)
	done := make(chan struct{})
	defer close(done)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				if !sc.Scan() {
					return
				}
				var hello struct {
					Role          string `json:"role"`
					StreamFraming string `json:"streamFraming"`
				}
				_ = json.Unmarshal(sc.Bytes(), &hello)
				if hello.Role == "control" {
					_ = json.NewEncoder(c).Encode(map[string]any{
						"type":           "hello",
						"ok":             true,
						"daemonIdentity": ident,
						"streamFraming":  "",
					})
					<-done
					return
				}
				if hello.StreamFraming != binaryFraming {
					// Simulate v0.2.0 worker behavior: reply streamFraming:"" and sink into io.Copy(io.Discard, c).
					mu.Lock()
					sawV2Declined = true
					mu.Unlock()
					_ = json.NewEncoder(c).Encode(map[string]any{
						"type":           "hello",
						"ok":             true,
						"daemonIdentity": ident,
						"streamFraming":  "",
					})
					_, _ = io.Copy(io.Discard, c)
					return
				}
				mu.Lock()
				sawV1Redial = true
				mu.Unlock()
				_ = json.NewEncoder(c).Encode(map[string]any{
					"type":           "hello",
					"ok":             true,
					"daemonIdentity": ident,
					"streamFraming":  binaryFraming,
				})
				for frame := range legacyStreamCh {
					if _, err := c.Write(frame); err != nil {
						return
					}
				}
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Dial(ctx, endpoint, token)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer client.Close()

	legacyStreamCh <- encodeWorkerBinaryDataFrame("term-1", 7, []byte("hello legacy"))
	select {
	case frame := <-client.Events():
		if frame.Kind != StreamDataFrame || frame.Event.SessionID != "term-1" || string(frame.Data) != "hello legacy" {
			t.Fatalf("unexpected frame: %+v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for binary-v1 frame")
	}

	mu.Lock()
	declined, redialed := sawV2Declined, sawV1Redial
	mu.Unlock()
	if !declined || !redialed {
		t.Fatalf("expected v2 decline + v1 redial, got declined=%v redialed=%v", declined, redialed)
	}
}

func TestBinaryV2RoundTripAndMixedSubscribers(t *testing.T) {
	v2Raw := encodeWorkerBinaryDataV2Frame("term-v2", 42, []byte("fast bytes"))
	frame, err := readBinaryFrame(bytes.NewReader(v2Raw))
	if err != nil {
		t.Fatalf("readBinaryFrame(v2): %v", err)
	}
	if frame.Kind != StreamDataFrame || frame.Seq != 42 || frame.Event.SessionID != "term-v2" || string(frame.Data) != "fast bytes" {
		t.Fatalf("unexpected decoded v2 frame: %+v", frame)
	}

	w := &daemonWorker{
		streams: make(map[*streamSubscriber]struct{}),
	}
	sub1 := &streamSubscriber{ch: make(chan []byte, 4), framing: binaryFraming}
	sub2 := &streamSubscriber{ch: make(chan []byte, 4), framing: binaryFramingV2}
	w.streams[sub1] = struct{}{}
	w.streams[sub2] = struct{}{}

	w.broadcastDataFrame("sess-mix", 9, []byte("payload"))
	f1, err := readBinaryFrame(bytes.NewReader(<-sub1.ch))
	if err != nil || f1.Event.SessionID != "sess-mix" || string(f1.Data) != "payload" {
		t.Fatalf("sub1 bad frame: %+v err=%v", f1, err)
	}
	f2, err := readBinaryFrame(bytes.NewReader(<-sub2.ch))
	if err != nil || f2.Seq != 9 || f2.Event.SessionID != "sess-mix" || string(f2.Data) != "payload" {
		t.Fatalf("sub2 bad frame: %+v err=%v", f2, err)
	}
}

func TestVTStateQueryStripWideWidthAndMeta(t *testing.T) {
	vt := newVTState(20, 4, "/tmp")
	// Feed query sequences mixed with normal text and wide CJK + combining marks.
	vt.Feed([]byte("hi\x1b[c\x1b[6n\x1b]10;?\x07 Việt 日本語🚀\r\n"))
	meta := vt.meta()
	if meta.CWD != "/tmp" {
		t.Fatalf("meta.CWD = %q, want /tmp", meta.CWD)
	}
	snap := vt.snapshot(10, true)
	if strings.Contains(snap.ScrollbackANSI, "\x1b[c") || strings.Contains(snap.ScrollbackANSI, "\x1b[6n") || strings.Contains(snap.ScrollbackANSI, "10;?") {
		t.Fatalf("rawPrimary retained terminal queries: %q", snap.ScrollbackANSI)
	}

	// Exceed fastRawReplayCap (32 KiB) to exercise rendered grid snapshot path + prefix hygiene.
	vt.Feed(bytes.Repeat([]byte("A"), 33*1024))
	snap2 := vt.snapshot(10, true)
	if !strings.HasPrefix(snap2.SnapshotANSI, "\x18\x1b\\\x1b[?2026l") {
		t.Fatalf("SnapshotANSI missing resync hygiene prefix: %q", snap2.SnapshotANSI[:min(24, len(snap2.SnapshotANSI))])
	}

	replies := answerUnattachedQueries([]byte("\x1b[c\x1b[6\x18\x1b[5n\x1b[?u\x1b]10;?\x07"))
	if len(replies) != 4 || string(replies[1]) != "\x1b[0n" || string(replies[2]) != "\x1b[?0u" {
		t.Fatalf("unexpected detached replies after cancelled cursor probe: %q", replies)
	}
}

func TestVTCursorReportPreservesOutputAcrossSplits(t *testing.T) {
	const input = "界\x1b[6nnext\x1b[6nend"
	for split := 0; split <= len(input); split++ {
		v := newVTState(80, 24, "")
		var forwarded, replies []byte
		for _, chunk := range []string{input[:split], input[split:]} {
			_, _, _, _, _, _, out, cpr := v.feedWithResumeOutput([]byte(chunk), nil)
			forwarded = append(forwarded, out...)
			replies = append(replies, cpr...)
		}
		if string(replies) != "\x1b[1;3R\x1b[1;7R" {
			t.Fatalf("split %d: incorrect cursor reports: %q", split, replies)
		}
		for _, output := range []string{string(forwarded), v.snapshot(0, true).ScrollbackANSI} {
			if strings.Contains(output, "\x1b[6n") || !strings.Contains(output, "next") || !strings.Contains(output, "end") {
				t.Fatalf("split %d: unexpected live or replay output: %q", split, output)
			}
		}
	}
}
