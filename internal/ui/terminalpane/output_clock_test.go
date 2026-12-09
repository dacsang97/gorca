package terminalpane

import (
	"testing"
	"time"
)

// The output clock must flush the first post-idle deferred batch immediately, coalesce
// back-to-back follow-up bursts relative to the last flush, and stay completely asleep
// while no output is waiting so an idle terminal costs zero timer wakeups.
func TestOutputClockFlushesDeferredOutputAndSleepsWhenIdle(t *testing.T) {
	m := NewManager(nil, ManagerCallbacks{})
	conn := NewOrcadTermConn(nil, 1, nil, nil)
	conn.EnableOutputClock(m.clockWake)
	m.mu.Lock()
	m.sessions["h"] = &PaneSession{Handle: "h", Conn: conn}
	m.ensureOutputClockLocked()
	m.mu.Unlock()
	t.Cleanup(m.CloseAll)

	pending := func() bool {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return conn.pendingClockSignal
	}

	// 1. First batch after idle flushes immediately without waiting a full outputClockPeriod.
	start1 := time.Now()
	conn.appendStreamOutput([]byte("post-idle batch 1"))
	deadline := time.Now().Add(2 * time.Second)
	for pending() {
		if time.Now().After(deadline) {
			t.Fatal("output clock never flushed post-idle batch 1")
		}
		time.Sleep(250 * time.Microsecond)
	}
	if firstDelay := time.Since(start1); firstDelay >= outputClockPeriod/2 {
		t.Fatalf("post-idle first batch waited %v, want immediate flush (< %v)", firstDelay, outputClockPeriod/2)
	}

	// 2. Immediate follow-up batch within outputClockPeriod coalesces until the next period boundary.
	start2 := time.Now()
	conn.appendStreamOutput([]byte("follow-up batch 2"))
	if !pending() {
		t.Fatal("follow-up output within outputClockPeriod should coalesce on the clock")
	}
	deadline = time.Now().Add(5 * time.Second)
	for pending() {
		if time.Now().After(deadline) {
			t.Fatal("output clock never flushed coalesced batch 2")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if secondDelay := time.Since(start2); secondDelay < outputClockPeriod/3 {
		t.Fatalf("coalesced follow-up batch flushed too early (%v < %v)", secondDelay, outputClockPeriod/3)
	}

	// 3. Once flushed, nothing may be queued for the clock until new output arrives.
	time.Sleep(3 * outputClockPeriod)
	if n := len(m.clockWake); n != 0 {
		t.Fatalf("idle clock has %d queued wakeups", n)
	}
}
