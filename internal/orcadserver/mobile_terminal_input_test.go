package orcadserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestPipelinedMobileTerminalInputReachesPTYInOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix peer credentials")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	node := startLivePairedTestNode(t, "mobile-input")
	term := node.server.terminal
	const handle = "term_vietnamese_input"
	const incarnation = "live-pty"
	host := newFakeLivePTYHarness()
	host.upsert(ptyhost.Session{SessionID: handle, IncarnationID: incarnation, IsAlive: true})
	type write struct{ handle, text string }
	writes := make(chan write, 16)
	host.onWrite = func(handle, text string) {
		writes <- write{handle, text}
	}
	term.host, _ = newTerminalProtocolFixture(t, ctx, host)
	term.listSessionsOverride = host.list
	term.inputSessions = node.server.inputSessions
	if err := orcad.WritePrivateFileAtomic(filepath.Join(term.dir, handle+".json"), mustJSON(orcarpc.TerminalInfo{
		Handle: handle, PtyID: handle, IncarnationID: incarnation,
	})); err != nil {
		t.Fatal(err)
	}

	offer, err := node.server.registry.CreateOffer(paired.CreateOfferRequest{Scope: "mobile", Reach: "network"},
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
	replies := make(chan string, 16)
	phone := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: node.wsURL, DeviceToken: parsed.DeviceToken, PinnedDesktopPub: pin,
		TextHandler: func(text string) { replies <- text },
	})
	t.Cleanup(func() { _ = phone.Close() })
	if err := phone.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	open := func() string {
		t.Helper()
		var result struct{ InputSessionID string }
		if err := phone.Call(ctx, "terminal.openInputSession", map[string]string{"terminal": handle}, &result); err != nil || result.InputSessionID == "" {
			t.Fatalf("open input session: %v", err)
		}
		return result.InputSessionID
	}
	send := func(id, session string, seq int, text string) {
		t.Helper()
		err := phone.SendRawText(string(mustJSON(map[string]any{
			"id": id, "method": "terminal.send",
			"params": map[string]any{
				"terminal": handle, "text": text,
				"inputSequence": map[string]any{"sessionId": session, "seq": seq},
			},
		})))
		if err != nil {
			t.Fatal(err)
		}
	}
	receipt := func(id string, accepted bool, bytes int, deduplicated bool) {
		t.Helper()
		select {
		case text := <-replies:
			var reply struct {
				ID     string
				OK     bool
				Result struct {
					Send struct {
						Accepted     bool
						BytesWritten int
						Deduplicated bool
					}
				}
			}
			if err := json.Unmarshal([]byte(text), &reply); err != nil {
				t.Fatal(err)
			}
			got := reply.Result.Send
			if reply.ID != id || !reply.OK || got.Accepted != accepted || got.BytesWritten != bytes || got.Deduplicated != deduplicated {
				t.Fatalf("input %s: want accepted=%v bytes=%d deduplicated=%v; got %s", id, accepted, bytes, deduplicated, text)
			}
		case <-ctx.Done():
			t.Fatalf("did not receive input receipt %s: %v", id, ctx.Err())
		}
	}

	session := open()
	// Telex-style input replaces the last two keys with a precomposed vowel.
	// Also pass a decomposed vowel; the host must preserve its bytes.
	chunks := []string{"t", "i", "e", "s", "\x7f\x7fế", "n", "g", " Vie\u0323\u0302t\r"}
	for i, text := range chunks {
		send(strconv.Itoa(i+1), session, i+1, text)
	}
	for i, text := range chunks {
		receipt(strconv.Itoa(i+1), true, len(text), false)
	}
	send("retry", session, 5, chunks[4])
	receipt("retry", true, len(chunks[4]), true)
	send("gap", session, 10, "must not reach PTY")
	receipt("gap", false, 0, false)
	send("after-gap", session, 9, "must not reach PTY")
	receipt("after-gap", false, 0, false)
	const recovery = "được"
	send("fresh", open(), 1, recovery)
	receipt("fresh", true, len(recovery), false)

	for _, text := range append(chunks, recovery) {
		select {
		case got := <-writes:
			if got != (write{handle, text}) {
				t.Fatalf("PTY got %+v, want %s %q", got, handle, text)
			}
		default:
			t.Fatalf("PTY did not receive %q", text)
		}
	}
	select {
	case got := <-writes:
		t.Fatalf("unexpected PTY write %+v", got)
	default:
	}
}
