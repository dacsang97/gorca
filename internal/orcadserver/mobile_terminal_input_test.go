package orcadserver

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestPipelinedMobileTerminalInputReachesPTYInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ledger := &inputSessionLedger{byID: make(map[string]*inputSessionRecord)}
		term := orcarpc.TerminalInfo{Handle: "term_1", PtyID: "term_1", IncarnationID: "pty_1"}
		const deviceID = "phone"
		session, err := ledger.openSession(deviceID, term)
		if err != nil {
			t.Fatal(err)
		}

		var queue pairedUnaryQueue
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		written := make(chan byte, 8)
		const text = "abc123\r\n" // The upstream phone can issue eight sends without waiting for a receipt.
		for i := range len(text) {
			if !queue.enqueueTerminalSend(ctx, func() {
				if i == 0 {
					close(firstStarted)
					select {
					case <-releaseFirst:
					case <-ctx.Done():
						return
					}
				}
				seq := uint64(i + 1)
				sha := computeTerminalInputSHA(text[i:i+1], false, false)
				if _, duplicate, allowed := ledger.checkBeforeWrite(session, seq, deviceID, term, sha); allowed && !duplicate {
					written <- text[i]
					ledger.recordApplied(session, seq, sha, 1)
				}
			}) {
				t.Fatalf("input %d was refused at enqueue", i+1)
			}
			if i == 0 {
				<-firstStarted
			}
		}
		synctest.Wait()
		close(releaseFirst)
		synctest.Wait()
		if len(written) != len(text) {
			t.Fatalf("PTY received %d of %d writes; a sequence gap blocks the session", len(written), len(text))
		}
		for i := range len(text) {
			if got := <-written; got != text[i] {
				t.Fatalf("PTY write %d = %q, want %q", i+1, got, text[i])
			}
		}
	})
}
