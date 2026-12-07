package terminalpane

import (
	"testing"
	"time"
)

// The output clock must flush deferred background output, and must stay asleep
// while no output is waiting so an idle terminal costs no timer wakeups.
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

	conn.appendStreamOutput([]byte("background output"))
	if !pending() {
		t.Fatal("background output should wait for the clock")
	}
	deadline := time.Now().Add(5 * time.Second)
	for pending() {
		if time.Now().After(deadline) {
			t.Fatal("output clock never flushed deferred output")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Once flushed, nothing may be queued for the clock until new output arrives.
	time.Sleep(3 * outputClockPeriod)
	if n := len(m.clockWake); n != 0 {
		t.Fatalf("idle clock has %d queued wakeups", n)
	}
}
