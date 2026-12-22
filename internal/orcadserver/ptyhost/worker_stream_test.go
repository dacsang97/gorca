package ptyhost

import (
	"bytes"
	"testing"
)

type writeLog struct {
	bytes.Buffer
	writes int
}

func (w *writeLog) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

func TestWriteStreamJoinsWaitingFramesInOrder(t *testing.T) {
	sub := &streamSubscriber{ch: make(chan []byte, 512), framing: binaryFramingV2}
	var want []byte
	for i := range 300 {
		frame := encodeWorkerBinaryDataV2Frame("s", uint64(i), bytes.Repeat([]byte{byte(i)}, 1024))
		want = append(want, frame...)
		sub.ch <- frame
	}
	close(sub.ch)
	sub.overflow.Store(true)

	var out writeLog
	(&daemonWorker{stopCh: make(chan struct{})}).writeStream(&out, sub, make(chan struct{}))

	// The overflow notice follows the first write; every frame stays whole.
	overflow := encodeWorkerBinaryOverflowFrame("")
	got := out.Bytes()
	at := bytes.Index(got, overflow)
	if at < 0 {
		t.Fatal("overflow notice was not sent")
	}
	got = append(bytes.Clone(got[:at]), got[at+len(overflow):]...)
	if !bytes.Equal(got, want) {
		t.Fatalf("stream differs: %d bytes, want %d", len(got), len(want))
	}
	if out.writes > 10 {
		t.Fatalf("%d writes for %d waiting bytes", out.writes, len(want))
	}
}
