package orcadserver

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestPairedTerminalWritesOneBackgroundReplyPerProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	node := startLivePairedTestNode(t, "background-reply")
	term := node.server.terminal
	const handle = "term_background_reply"
	const incarnation = handle + "-fixture"
	host := newFakeLivePTYHarness()
	host.upsert(ptyhost.Session{SessionID: handle, IncarnationID: incarnation, IsAlive: true, Cols: 80, Rows: 24})
	writes := make(chan string, 16)
	host.onWrite = func(_ string, text string) { writes <- text }
	term.host, _ = newTerminalProtocolFixture(t, ctx, host)
	term.listSessionsOverride = host.list
	if err := orcad.WritePrivateFileAtomic(filepath.Join(term.dir, handle+".json"), mustJSON(orcarpc.TerminalInfo{
		Handle: handle, PtyID: handle, IncarnationID: incarnation,
	})); err != nil {
		t.Fatal(err)
	}

	connect := func(scope string) *orcarpc.WSClient {
		t.Helper()
		offer, err := node.server.registry.CreateOffer(paired.CreateOfferRequest{Scope: scope, Reach: "network"},
			node.wsURL, node.server.identity.PublicKeyB64, &node.server.identity.Descriptor)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := orcarpc.DecodePairingOffer(offer.PairingURL)
		if err != nil {
			t.Fatal(err)
		}
		pin, err := orcarpc.DecodeBase64Key32(parsed.PublicKeyB64)
		if err != nil {
			t.Fatal(err)
		}
		client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint: node.wsURL, DeviceToken: parsed.DeviceToken, PinnedDesktopPub: pin,
		})
		t.Cleanup(func() { _ = client.Close() })
		if err := client.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		return client
	}
	await := func(frames <-chan orcarpc.TerminalStreamFrame, opcode orcarpc.TerminalStreamOpcode) orcarpc.TerminalStreamFrame {
		t.Helper()
		for {
			select {
			case frame := <-frames:
				if frame.Opcode == orcarpc.OpError {
					t.Fatalf("terminal stream error: %s", frame.Payload)
				}
				if frame.Opcode == opcode {
					return frame
				}
			case <-ctx.Done():
				t.Fatalf("timed out waiting for terminal frame %d", opcode)
			}
		}
	}
	desktop := func(id string) func(uint64, string) {
		t.Helper()
		mux := orcarpc.NewTerminalMultiplexer(connect("runtime"), id)
		frames := make(chan orcarpc.TerminalStreamFrame, 16)
		stream, err := mux.Subscribe(ctx, handle, 80, 24, "", func(frame orcarpc.TerminalStreamFrame) { frames <- frame })
		if err != nil {
			t.Fatal(err)
		}
		await(frames, orcarpc.OpSnapshotEnd)
		return func(seq uint64, p string) {
			t.Helper()
			if err := mux.SendInput(stream, seq, []byte(p)); err != nil {
				t.Fatal(err)
			}
			ack := await(frames, orcarpc.OpInputAck)
			if ack.Seq != seq || orcarpc.DecodeInputAck(ack.Payload) != orcarpc.InputAckApplied {
				t.Fatalf("input %d not acknowledged: %+v", seq, ack)
			}
		}
	}
	local, remote := desktop("host-view"), desktop("paired-view")
	phone := connect("mobile")
	mobile := func(p string, want int) {
		t.Helper()
		var response struct {
			Send struct {
				Accepted     bool
				BytesWritten int
			}
		}
		err := phone.Call(ctx, "terminal.send", map[string]any{
			"terminal": handle, "text": p, "inputKind": "query-reply",
		}, &response)
		if err != nil || !response.Send.Accepted || response.Send.BytesWritten != want {
			t.Fatalf("mobile reply: accepted=%v bytes=%d err=%v, want %d written", response.Send.Accepted, response.Send.BytesWritten, err, want)
		}
	}
	var outputSeq uint64
	output := func(text string) {
		outputSeq++
		node.server.mux.routeTerminalFrame(ptyhost.StreamFrame{
			Kind: ptyhost.StreamDataFrame, Seq: outputSeq,
			Event: ptyhost.StreamEvent{SessionID: handle}, Data: []byte(text),
		})
	}
	const reply = "\x1b]11;rgb:1717/1919/1d1d\x1b\\"
	const phoneReply = "\x1b]11;rgb:f/f/f\a"
	const cursorReply = "\x1b[12;1R"
	output("\x1b]11;")
	output("?\x1b")
	output("\\")
	local(1, reply)
	remote(1, reply)
	mobile(phoneReply, 0)
	output("\x1b]11;?\a")
	local(1, reply) // Retrying an acknowledged input must not consume the fresh probe.
	mobile(phoneReply, len(phoneReply))
	remote(2, reply)
	mobile(cursorReply, len(cursorReply))
	local(2, "11;rgb:1717/1919/1d1d\r") // Printable text is not a terminal reply.

	for _, want := range []string{reply, phoneReply, cursorReply, "11;rgb:1717/1919/1d1d\r"} {
		select {
		case got := <-writes:
			if got != want {
				t.Fatalf("PTY write %q, want %q", got, want)
			}
		default:
			t.Fatalf("PTY never received %q", want)
		}
	}
	select {
	case extra := <-writes:
		t.Fatalf("unsolicited write to PTY: %q", extra)
	default:
	}
}
